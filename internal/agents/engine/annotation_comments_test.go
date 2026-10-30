package engine

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// commentTexts lists the comment texts in order.
func commentTexts(comments []mcpclient.Comment) []string {
	texts := make([]string, 0, len(comments))
	for _, comment := range comments {
		texts = append(texts, comment.Comment)
	}
	return texts
}

func TestSelectAnnotationCommentsKeepsTheNewestHumanCommentsFirst(t *testing.T) {
	comment := func(text, category string) mcpclient.Comment {
		return mcpclient.Comment{Comment: text, Category: category}
	}
	tests := []struct {
		name     string
		comments []mcpclient.Comment
		limit    int
		want     []string
	}{
		{
			name:     "within the limit",
			comments: []mcpclient.Comment{comment("a1", "agent"), comment("h1", "human")},
			limit:    2,
			want:     []string{"a1", "h1"},
		},
		{
			name:     "no limit",
			comments: []mcpclient.Comment{comment("a1", "agent"), comment("h1", "human"), comment("a2", "agent")},
			want:     []string{"a1", "h1", "a2"},
		},
		{
			name: "human comments before newer agent comments",
			comments: []mcpclient.Comment{
				comment("h1", "human"), comment("a1", "agent"), comment("h2", "Human"), comment("a2", "agent"), comment("a3", "agent"),
			},
			limit: 3,
			want:  []string{"h1", "h2", "a3"},
		},
		{
			name:     "a comment without a category is human",
			comments: []mcpclient.Comment{comment("a1", "agent"), comment("h1", " "), comment("a2", "agent")},
			limit:    1,
			want:     []string{"h1"},
		},
		{
			name: "other categories only fill what is left",
			comments: []mcpclient.Comment{
				comment("o1", "import"), comment("a1", "agent"), comment("o2", "import"), comment("h1", "human"),
			},
			limit: 3,
			want:  []string{"a1", "o2", "h1"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commentTexts(selectAnnotationComments(tt.comments, tt.limit)); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("selectAnnotationComments() = %v, want %v", got, tt.want)
			}
		})
	}
}

// Of 25 comments the model sees 20: every human comment and the newest agent
// comments, in the order they were written, and the count of the others.
func TestExistingCommentsBeyondTheCapAreCountedAndKeepTheirOrder(t *testing.T) {
	engine := &Engine{config: &agentconfig.Config{}}
	event := &mcpclient.Event{EventID: "finding"}
	written := time.Date(2026, 3, 14, 3, 0, 0, 0, time.UTC)
	var want []string
	for index := range maxAnnotationComments + 5 {
		category := "agent"
		if index%3 == 0 {
			category = "human"
		}
		text := fmt.Sprintf("%s-%02d", category, index)
		event.Comments = append(event.Comments, mcpclient.Comment{
			Comment: text, Category: category, CreatedAt: written.Add(time.Duration(index) * time.Minute),
		})
		// The five oldest agent comments are left out.
		if category == "human" || index > 7 {
			want = append(want, text)
		}
	}

	annotations := engine.prepareEventData(event).Annotations
	if annotations == nil {
		t.Fatal("the model saw no existing annotations")
	}
	var got []string
	for _, comment := range annotations.Comments {
		got = append(got, comment.Text)
	}
	if !reflect.DeepEqual(got, want) || annotations.OmittedCommentCount != 5 {
		t.Fatalf("model saw comments %v and omitted_comment_count %d, want %v and 5", got, annotations.OmittedCommentCount, want)
	}
	if first := annotations.Comments[0]; first.Category != "human" || first.CreatedAt != "2026-03-14T03:00:00Z" {
		t.Fatalf("first comment = %+v, want the human comment with its RFC 3339 time", first)
	}
}
