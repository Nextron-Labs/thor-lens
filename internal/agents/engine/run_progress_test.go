package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// progressRecordingClient records the run's progress while a query runs, as
// the progress endpoint reads it while the run works.
type progressRecordingClient struct {
	recordingForensicClient
	engine  *Engine
	current []string
}

func (c *progressRecordingClient) SearchEvents(ctx context.Context, params mcpclient.SearchParams) ([]mcpclient.Event, error) {
	c.current = append(c.current, c.engine.GetProgress().CurrentTodo)
	return c.recordingForensicClient.SearchEvents(ctx, params)
}

// "Current" is the todo being processed, not the next one in the queue, and
// no todo once the queue is done.
func TestProgressNamesTheTodoBeingProcessed(t *testing.T) {
	client := &progressRecordingClient{}
	engine := newSlowLookupEngine(client, time.Minute, "first", "second")
	client.engine = engine
	sc := &scenario.Scenario{ID: "progress", Name: "progress", Mission: "Look up two terms"}

	if err := engine.Run(context.Background(), sc, "run-progress"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	want := []string{"lookup first", "lookup second"}
	if strings.Join(client.current, "|") != strings.Join(want, "|") {
		t.Fatalf("current todo while each query ran = %q, want %q", client.current, want)
	}
	if current := engine.GetProgress().CurrentTodo; current != "" {
		t.Fatalf("current todo after the run = %q, want none", current)
	}
}

// A run that is paused is not using its runtime: time spent paused does not
// count against max_runtime.
func TestPausedTimeDoesNotCountAgainstTheRuntime(t *testing.T) {
	const maxRuntime = 500 * time.Millisecond
	engine := newSlowLookupEngine(&recordingForensicClient{}, maxRuntime, "first", "second")
	resumed := make(chan error, 1)
	paused := false
	engine.SetOnProgress(func(TodoProgress) {
		if paused {
			return
		}
		paused = true
		if err := engine.Pause(); err != nil {
			resumed <- err
			return
		}
		go func() {
			time.Sleep(2 * maxRuntime)
			resumed <- engine.Resume()
		}()
	})
	sc := &scenario.Scenario{ID: "pause", Name: "pause", Mission: "Look up two terms"}

	if err := engine.Run(context.Background(), sc, "run-pause"); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	resumeErr := <-resumed

	if engine.LimitReached() {
		t.Fatalf("run stopped at %q although it was active for less than %s", engine.CompletionReason(), maxRuntime)
	}
	if progress := engine.GetProgress(); progress.Processed != 2 || progress.Pending != 0 {
		t.Fatalf("progress = %+v, want both queries processed after the resume", progress)
	}
	if resumeErr != nil {
		t.Fatalf("pause or resume error = %v", resumeErr)
	}
}

// The assessment is the result of the analysis. A failed follow-up call, the
// action decision, does not discard it.
func TestFailedFollowUpCallKeepsTheAssessment(t *testing.T) {
	client := &phaseClient{details: []eventDetail{{event: phaseEvent()}}}
	engine, assessments := newPhaseEngine(client, &phaseModel{decideErr: errors.New("model unavailable")})

	err := engine.investigateEvent(context.Background(), &TodoItem{ID: "todo", Type: "investigate", EventID: "event"})

	if err == nil || err.Error() != "LLM action decision failed: model unavailable" {
		t.Fatalf("investigateEvent() error = %v, want the failed decision", err)
	}
	if len(*assessments) != 1 || (*assessments)[0].Verdict != "suspicious" || (*assessments)[0].Summary != "Dropped binary" {
		t.Fatalf("assessments = %+v, want the analysis recorded once", *assessments)
	}
	if len(client.tagsAdded) != 0 || engine.state.IsEventProcessed("event") {
		t.Fatalf("tags = %v, processed = %t; want no annotation and the event left for a retry", client.tagsAdded, engine.state.IsEventProcessed("event"))
	}
}
