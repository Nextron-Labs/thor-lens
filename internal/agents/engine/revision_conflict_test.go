package engine

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// These tests run two investigations of the same events at once, as a batch
// of runs does, against one fake case. Each run's annotations change an event
// while the other run analyzes it.

// conflictSignals are the points of the scripted interleaving. Each is closed
// once; waiting for one that never comes fails the test instead of hanging.
type conflictSignals struct {
	mu      sync.Mutex
	signals map[string]chan struct{}
	failed  chan string
}

func newConflictSignals() *conflictSignals {
	return &conflictSignals{signals: make(map[string]chan struct{}), failed: make(chan string, 16)}
}

func (s *conflictSignals) channel(name string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.signals[name] == nil {
		s.signals[name] = make(chan struct{})
	}
	return s.signals[name]
}

func (s *conflictSignals) signal(name string) {
	ch := s.channel(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func (s *conflictSignals) wait(name string) {
	select {
	case <-s.channel(name):
	case <-time.After(10 * time.Second):
		s.failed <- "timed out waiting for " + name
	}
}

// sharedCase holds the annotations both runs read and write. before and
// after are called around each write with "<run>:<kind>:<event>".
type sharedCase struct {
	mu     sync.Mutex
	events map[string]*mcpclient.Event
	before func(string)
	after  func(string)
}

// caseView is one run's MCP client of the shared case.
type caseView struct {
	emptyCaseClient
	shared *sharedCase
	run    string
}

func (v *caseView) GetEvent(_ context.Context, eventID string) (*mcpclient.Event, error) {
	v.shared.mu.Lock()
	defer v.shared.mu.Unlock()
	event, ok := v.shared.events[eventID]
	if !ok {
		return nil, mcpclient.ErrEventNotFound
	}
	copy := *event
	copy.Tags = append([]mcpclient.Tag(nil), event.Tags...)
	copy.Comments = append([]mcpclient.Comment(nil), event.Comments...)
	return &copy, nil
}

func (v *caseView) write(kind, eventID string, apply func(*mcpclient.Event)) error {
	point := fmt.Sprintf("%s:%s:%s", v.run, kind, eventID)
	v.shared.before(point)
	v.shared.mu.Lock()
	apply(v.shared.events[eventID])
	v.shared.mu.Unlock()
	v.shared.after(point)
	return nil
}

func (v *caseView) AddTag(_ context.Context, eventID, tag, category string) error {
	return v.write("tag", eventID, func(event *mcpclient.Event) {
		event.Tags = append(event.Tags, mcpclient.Tag{Name: tag, Category: category})
	})
}

func (v *caseView) AddComment(_ context.Context, eventID, comment string) error {
	return v.write("comment", eventID, func(event *mcpclient.Event) {
		event.Comments = append(event.Comments, mcpclient.Comment{Comment: comment, Category: "agent"})
	})
}

// conflictModel concludes every event suspicious and proposes a tag and a
// comment of its own run. analyzing is called at the start of each analysis
// with "<run>:analyze:<event>:<n>", n counting the analyses of that event.
type conflictModel struct {
	assessmentVerdictModel
	run       string
	mu        sync.Mutex
	analyses  map[string]int
	analyzing func(string)
}

func (m *conflictModel) AnalyzeEvent(ctx context.Context, event llm.EventData, context []llm.EventData) (*llm.Analysis, error) {
	m.mu.Lock()
	m.analyses[event.EventID]++
	n := m.analyses[event.EventID]
	m.mu.Unlock()
	m.analyzing(fmt.Sprintf("%s:analyze:%s:%d", m.run, event.EventID, n))
	return m.assessmentVerdictModel.AnalyzeEvent(ctx, event, context)
}

// Two parallel runs over the same two events. Run a's analysis of event x is
// overtaken twice by run b's tag and then its comment, and run b's analysis of
// event y twice by run a's. Each conflict means the analysis must be repeated
// on the changed annotations, but neither run has done anything wrong, so
// neither loses the event: both runs finish their analyses of both events and
// write their annotations.
func TestParallelRunsFinishTheirAnalysesDespiteRevisionConflicts(t *testing.T) {
	shared := &sharedCase{events: map[string]*mcpclient.Event{
		"x": {EventID: "x", ObjectType: "file", Title: "Dropped file x", Entity: `C:\Temp\x.exe`, TimeKind: "UNTIMED", TsPrecision: "none"},
		"y": {EventID: "y", ObjectType: "file", Title: "Dropped file y", Entity: `C:\Temp\y.exe`, TimeKind: "UNTIMED", TsPrecision: "none"},
	}}
	signals := newConflictSignals()
	// waitBefore: a point that must wait for another; signalAfter: the
	// signal a point gives once it is done.
	waitBefore := map[string]string{
		// x: a analyzes x first; b's tag lands during a's first analysis, b's
		// comment during a's second.
		"a:analyze:x:1": "b:tag:x",
		"b:analyze:x:1": "a:analyze:x:1",
		"b:comment:x":   "a:analyze:x:2",
		"a:analyze:x:2": "b:comment:x",
		// y: the same with the runs' roles swapped.
		"b:analyze:y:1": "a:tag:y",
		"a:analyze:y:1": "b:analyze:y:1",
		"a:comment:y":   "b:analyze:y:2",
		"b:analyze:y:2": "a:comment:y",
	}
	signalAtStart := map[string]bool{"a:analyze:x:1": true, "a:analyze:x:2": true, "b:analyze:y:1": true, "b:analyze:y:2": true}
	at := func(point string) {
		if signalAtStart[point] {
			signals.signal(point)
		}
		if other, ok := waitBefore[point]; ok {
			signals.wait(other)
		}
	}
	shared.before = at
	shared.after = signals.signal

	type runResult struct {
		run         string
		engine      *Engine
		assessments *[]EventAssessment
		err         error
	}
	newRun := func(run string) (*Engine, *[]EventAssessment) {
		model := &conflictModel{run: run, analyses: make(map[string]int), analyzing: at}
		model.analysis = &llm.Analysis{Summary: "Dropped binary", Severity: "high", Disposition: "suspicious", Confidence: 0.9}
		model.plan = &llm.ActionPlan{Actions: []llm.Action{
			{Type: "tag", Value: run + "-review"},
			{Type: "comment", Value: "Run " + run + " found a dropped binary."},
		}}
		var mu sync.Mutex
		assessments := &[]EventAssessment{}
		engine := newAssessmentVerdictEngine(nil, model.analysis, func(_ context.Context, assessment EventAssessment) (AssessmentWriteOutcome, error) {
			mu.Lock()
			defer mu.Unlock()
			*assessments = append(*assessments, assessment)
			return AssessmentWriteOutcome{Recorded: true, MaterialChange: true}, nil
		})
		engine.mcpClient = &caseView{shared: shared, run: run}
		engine.llmClient = model
		engine.control.state = StateRunning
		engine.control.stopCh = make(chan struct{})
		engine.limits.maxSteps = 100
		engine.limits.maxLLMCalls = 100
		engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "x", Description: "Review x", Priority: 1})
		engine.state.AddTodo(TodoItem{Type: "investigate", EventID: "y", Description: "Review y", Priority: 2})
		return engine, assessments
	}

	results := make(chan runResult, 2)
	for _, run := range []string{"a", "b"} {
		engine, assessments := newRun(run)
		go func() {
			results <- runResult{run: run, engine: engine, assessments: assessments, err: engine.investigationLoop(context.Background())}
		}()
	}
	for range 2 {
		var result runResult
		select {
		case result = <-results:
		case <-time.After(30 * time.Second):
			t.Fatal("the runs did not finish")
		}
		run := result.run
		if result.err != nil {
			t.Errorf("run %s: investigationLoop() error = %v", run, result.err)
		}
		progress := result.engine.state.GetProgress()
		if progress.Processed != 2 || progress.Failed != 0 || progress.Pending != 0 {
			t.Errorf("run %s: progress = %+v, want both events processed and none failed", run, progress)
		}
		assessed := map[string]bool{}
		for _, assessment := range *result.assessments {
			assessed[assessment.EventID] = true
		}
		if !assessed["x"] || !assessed["y"] {
			t.Errorf("run %s: assessed %v, want both events", run, assessed)
		}
	}
	close(signals.failed)
	for failure := range signals.failed {
		t.Error(failure)
	}

	shared.mu.Lock()
	defer shared.mu.Unlock()
	for _, id := range []string{"x", "y"} {
		tags := map[string]bool{}
		for _, tag := range shared.events[id].Tags {
			tags[tag.Name] = true
		}
		if !tags["a-review"] || !tags["b-review"] {
			t.Errorf("event %s tags = %+v, want both runs' tags", id, shared.events[id].Tags)
		}
	}
}
