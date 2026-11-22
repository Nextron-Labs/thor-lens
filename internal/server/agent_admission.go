package server

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

const (
	// DefaultMaxAgentRuns is how many agent runs may be active at once
	// unless --max-agent-runs says otherwise: the four built-in scenarios
	// started together as one batch. Runs share the provider's rate limit
	// and the case, and runs on the same events re-analyze each other's
	// annotations, so more parallel runs mostly cost more.
	DefaultMaxAgentRuns = 4
	// MaxAgentRunsLimit bounds --max-agent-runs.
	MaxAgentRunsLimit = 64
)

// errAgentTooManyRuns is the kind of a start refused because the most runs
// the service allows are active (429).
var errAgentTooManyRuns = errors.New("too many active agent runs")

// SetMaxActiveRuns sets how many runs may be active at once; zero or less
// sets DefaultMaxAgentRuns.
func (s *AgentService) SetMaxActiveRuns(limit int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.maxActiveRuns = limit
}

// MaxActiveRuns returns the cap of active runs, which is also the most
// scenarios a batch may name.
func (s *AgentService) MaxActiveRuns() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.activeRunLimit()
}

// activeRunLimit is the cap of active runs. The caller holds s.mu.
func (s *AgentService) activeRunLimit() int {
	if s.maxActiveRuns <= 0 {
		return DefaultMaxAgentRuns
	}
	return s.maxActiveRuns
}

// runAdmission holds places among the active runs for starts in progress.
type runAdmission struct {
	service *AgentService
	mu      sync.Mutex
	places  int
}

// admitRuns holds places for count runs, or refuses them all when the runs
// that are active, including starts in progress, leave fewer places. A run
// is active from its start until its worker returns: pending, running,
// paused or stopping.
func (s *AgentService) admitRuns(count int, refusal func(active, limit int) error) (*runAdmission, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.activeRunLimit()
	active := len(s.workers) + s.admittedRuns
	if active+count > limit {
		return nil, refusal(active, limit)
	}
	s.admittedRuns += count
	return &runAdmission{service: s, places: count}, nil
}

// releaseOne gives back the place of a start that has ended: the run is a
// registered worker now, or did not start.
func (a *runAdmission) releaseOne() { a.release(1) }

// releaseAll gives back the places still held.
func (a *runAdmission) releaseAll() { a.release(-1) }

func (a *runAdmission) release(count int) {
	a.mu.Lock()
	if count < 0 || count > a.places {
		count = a.places
	}
	a.places -= count
	a.mu.Unlock()
	a.service.mu.Lock()
	a.service.admittedRuns -= count
	a.service.mu.Unlock()
}

// StartRun starts a new agent execution (single scenario) when the cap of
// active runs has room for it.
func (s *AgentService) StartRun(ctx context.Context, scenarioPath string, agentConfig *config.Config, dryRun bool, maxActions int) (string, error) {
	admission, err := s.admitRuns(1, func(active, limit int) error {
		return agentErrorf(errAgentTooManyRuns,
			"%d of %d agent runs are active, the most this service allows (--max-agent-runs); start this run when one of them has ended",
			active, limit)
	})
	if err != nil {
		return "", err
	}
	defer admission.releaseAll()
	return s.startAdmittedRun(ctx, scenarioPath, agentConfig, dryRun, maxActions, nil)
}

// eventSeedRequest is the event a run starts from and the dimensions the
// analyst asked for.
type eventSeedRequest struct {
	seed       scenario.EventSeed
	dimensions []string
}

// StartEventInvestigation starts a run of a scenario that starts from an
// event (event_investigation), with that event as its seed.
func (s *AgentService) StartEventInvestigation(ctx context.Context, scenarioPath string, agentConfig *config.Config, dryRun bool, maxActions int, seed scenario.EventSeed, dimensions []string) (string, error) {
	admission, err := s.admitRuns(1, func(active, limit int) error {
		return agentErrorf(errAgentTooManyRuns,
			"%d of %d agent runs are active, the most this service allows (--max-agent-runs); start this investigation when one of them has ended",
			active, limit)
	})
	if err != nil {
		return "", err
	}
	defer admission.releaseAll()
	return s.startAdmittedRun(ctx, scenarioPath, agentConfig, dryRun, maxActions, &eventSeedRequest{seed: seed, dimensions: dimensions})
}

// admitBatch holds places for the runs of a batch: all of them, or none.
func (s *AgentService) admitBatch(count int) (*runAdmission, error) {
	return s.admitRuns(count, func(active, limit int) error {
		return agentErrorf(errAgentTooManyRuns,
			"%d of %d agent runs are active, the most this service allows (--max-agent-runs), and this batch needs %d; none of its runs started",
			active, limit, count)
	})
}

// batchScenarioPaths returns the scenario files of a batch, each once, in
// the order the request names them: paths that resolve to the same file are
// one. A batch with more files than may be active at once could never be
// admitted, so it is refused.
func (s *AgentService) batchScenarioPaths(scenarioPaths []string) ([]string, error) {
	s.mu.RLock()
	limit := s.activeRunLimit()
	s.mu.RUnlock()

	seenPaths := make(map[string]bool, len(scenarioPaths))
	seenFiles := make(map[string]bool, len(scenarioPaths))
	var unique []string
	for _, scenarioPath := range scenarioPaths {
		if seenPaths[scenarioPath] {
			continue
		}
		seenPaths[scenarioPath] = true
		// A path that does not resolve is kept as written; its start fails.
		file := strings.TrimSpace(scenarioPath)
		if resolved, err := s.resolveScenarioPath(scenarioPath); err == nil {
			file = resolved
		}
		if seenFiles[file] {
			continue
		}
		seenFiles[file] = true
		unique = append(unique, scenarioPath)
		if len(unique) > limit {
			return nil, agentErrorf(errAgentInvalidRequest,
				"a batch may start at most %d runs, as many as may be active at once (--max-agent-runs); this one names more scenarios", limit)
		}
	}
	return unique, nil
}

// EventInvestigationScenario loads the scenario at scenarioPath and reports
// why an event investigation cannot run it, if it cannot.
func (s *AgentService) EventInvestigationScenario(scenarioPath string) (*scenario.Scenario, error) {
	resolved, err := s.resolveScenarioPath(scenarioPath)
	if err != nil {
		return nil, errors.New("the scenario " + scenarioPath + " is not in the scenario directory; restart the service to write the built-in scenarios again")
	}
	sc, err := scenario.LoadScenario(resolved)
	if err == nil {
		err = sc.Validate()
	}
	if err != nil {
		return nil, errors.New("the scenario " + scenarioPath + " is not valid: " + err.Error())
	}
	if sc.EventInvestigation == nil {
		return nil, errors.New("the scenario " + scenarioPath + " does not start from an event: it has no event_investigation section")
	}
	return sc, nil
}
