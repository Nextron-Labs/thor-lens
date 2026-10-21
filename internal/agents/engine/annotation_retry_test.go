package engine

import (
	"context"
	"errors"
	"testing"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

type failingAnnotationClient struct {
	assessmentVerdictClient
	failAction string
	failures   int
	attempts   map[string]int
}

func (c *failingAnnotationClient) attempt(action string) error {
	c.attempts[action]++
	if c.failAction == action && c.failures > 0 {
		c.failures--
		return errors.New("annotation store unavailable")
	}
	return nil
}

func (c *failingAnnotationClient) AddTag(ctx context.Context, eventID, tag, category string) error {
	if err := c.attempt("tag"); err != nil {
		return err
	}
	c.event.Tags = append(c.event.Tags, mcpclient.Tag{Name: tag, Category: category})
	return c.assessmentVerdictClient.AddTag(ctx, eventID, tag, category)
}

func (c *failingAnnotationClient) AddComment(ctx context.Context, eventID, comment string) error {
	if err := c.attempt("comment"); err != nil {
		return err
	}
	c.event.Comments = append(c.event.Comments, mcpclient.Comment{Comment: comment, Category: "agent"})
	return c.assessmentVerdictClient.AddComment(ctx, eventID, comment)
}

func (c *failingAnnotationClient) SetBookmark(_ context.Context, _ string, bookmarked bool) error {
	if err := c.attempt("bookmark"); err != nil {
		return err
	}
	c.event.Bookmarked = bookmarked
	return nil
}

func TestAnnotationFailuresRetryMissingWritesAndReportTerminalFailure(t *testing.T) {
	for _, action := range []string{"tag", "comment", "bookmark"} {
		for _, persistent := range []bool{false, true} {
			name := action + "/transient"
			if persistent {
				name = action + "/persistent"
			}
			t.Run(name, func(t *testing.T) {
				client := &failingAnnotationClient{
					assessmentVerdictClient: assessmentVerdictClient{event: mcpclient.Event{
						EventID: "event", ObjectType: "file", TimeKind: "UNTIMED", Title: "Suspicious file",
					}},
					failAction: action, failures: 1, attempts: make(map[string]int),
				}
				if persistent {
					client.failures = maxTodoAttempts
				}
				assessmentWrites := 0
				engine := newAssessmentVerdictEngine(&client.assessmentVerdictClient, &llm.Analysis{
					Summary: "Suspicious artifact", Severity: "high", Disposition: "suspicious", Confidence: 0.95,
				}, func(context.Context, EventAssessment) (AssessmentWriteOutcome, error) {
					assessmentWrites++
					if assessmentWrites == 1 {
						return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
					}
					// Identical assessments in the same run are already stored and
					// do not write another revision. Missing annotations still need
					// to be completed after the earlier partial attempt.
					return AssessmentWriteOutcome{SameRunRevision: true}, nil
				})
				engine.mcpClient = client
				engine.llmClient.(*assessmentVerdictModel).plan.Actions = []llm.Action{
					{Type: "tag", Value: "review"}, {Type: "comment", Value: "Review this artifact."}, {Type: "bookmark", Value: true},
				}
				engine.control.state = StateRunning
				engine.control.pauseCh = make(chan struct{})
				engine.control.resumeCh = make(chan struct{})
				engine.control.stopCh = make(chan struct{})
				engine.limits.maxSteps = 100
				engine.limits.maxLLMCalls = 100
				engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "event", Description: "Review event"})
				if err := engine.investigationLoop(context.Background()); err != nil {
					t.Fatal(err)
				}
				wantAttempts := 2
				if persistent {
					wantAttempts = maxTodoAttempts
				}
				if client.attempts[action] != wantAttempts || assessmentWrites != wantAttempts {
					t.Fatalf("mutation attempts=%#v assessments=%d, want %d attempts", client.attempts, assessmentWrites, wantAttempts)
				}
				progress := engine.state.GetProgress()
				if progress.Pending != 0 || progress.TotalDiscovered != 1 || progress.Skipped != 0 {
					t.Fatalf("unexpected progress: %+v", progress)
				}
				if persistent {
					if progress.Processed != 0 || progress.Failed != 1 || !engine.HasIncompleteWork() || engine.state.IsEventProcessed("event") {
						t.Fatalf("failed mutation reported as complete: %+v", progress)
					}
				} else {
					if progress.Processed != 1 || progress.Failed != 0 || engine.HasIncompleteWork() || !engine.state.IsEventProcessed("event") {
						t.Fatalf("recovered mutation not completed: %+v", progress)
					}
					if len(client.tagsAdded) != 1 || len(client.commentsAdded) != 1 || !client.event.Bookmarked {
						t.Fatalf("retry did not finish exactly one set of annotations: %+v", client)
					}
					stats := engine.state.GetStats()
					if stats.TagsApplied != 1 || stats.CommentsAdded != 1 || stats.BookmarksSet != 1 {
						t.Fatalf("retry inflated mutation statistics: %+v", stats)
					}
				}
				for _, earlier := range []string{"tag", "comment", "bookmark"} {
					if earlier == action {
						break
					}
					if client.attempts[earlier] != 1 {
						t.Fatalf("successful %s was repeated on retry: %#v", earlier, client.attempts)
					}
				}
			})
		}
	}
}
