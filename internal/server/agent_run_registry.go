package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	mcpprotocol "github.com/NextronSystems/thor-lens/internal/mcp/protocol"
)

// externalRunIdleTimeout ends the registration of a run registered over MCP
// (begin_agent_run) that has made no call with its token for this long, so a
// run whose process died without end_agent_run cannot be attributed to later.
// A run's model calls take minutes at most, and it calls MCP between them.
const externalRunIdleTimeout = 30 * time.Minute

// agentRunRegistry holds, in memory, the agent runs of the active case that
// may attribute annotations to themselves, each with a secret token. Built-in
// runs are registered while their worker runs; runs of other clients from
// begin_agent_run to end_agent_run or until they are idle for
// externalRunIdleTimeout. Nothing is persisted: a restart or a case switch
// ends every registration, and the next attributed write of such a run is
// refused.
type agentRunRegistry struct {
	mu   sync.Mutex
	runs map[string]*registeredAgentRun
	now  func() time.Time
}

type registeredAgentRun struct {
	scenarioID string
	tokenHash  [sha256.Size]byte
	// external runs come from begin_agent_run and expire when idle; built-in
	// runs end with their worker.
	external bool
	// lastSeen is when the run last showed its token.
	lastSeen time.Time
}

func newAgentRunRegistry() *agentRunRegistry {
	return &agentRunRegistry{runs: make(map[string]*registeredAgentRun), now: time.Now}
}

// register adds runID and returns its token.
func (r *agentRunRegistry) register(runID, scenarioID string, external bool) (string, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", fmt.Errorf("create run token: %w", err)
	}
	token := hex.EncodeToString(secret[:])
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.runs[runID]; exists {
		return "", fmt.Errorf("run %s is already registered", runID)
	}
	r.runs[runID] = &registeredAgentRun{scenarioID: scenarioID, tokenHash: sha256.Sum256([]byte(token)), external: external, lastSeen: r.now()}
	return token, nil
}

// unregister ends the registration of runID and reports whether it had one.
func (r *agentRunRegistry) unregister(runID string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	_, registered := r.runs[runID]
	delete(r.runs, runID)
	return registered
}

// liveLocked returns runID's registration, ending it first when it expired.
func (r *agentRunRegistry) liveLocked(runID string) *registeredAgentRun {
	run := r.runs[runID]
	if run != nil && run.external && r.now().Sub(run.lastSeen) > externalRunIdleTimeout {
		delete(r.runs, runID)
		return nil
	}
	return run
}

// checkLocked returns runID's registration when token is its token.
func (r *agentRunRegistry) checkLocked(runID, token string) (*registeredAgentRun, error) {
	run := r.liveLocked(runID)
	switch {
	case run == nil:
		return nil, fmt.Errorf("run %s is not a registered, running agent run (it was never registered, has ended, expired after %v without a call, or the service restarted since)", runID, externalRunIdleTimeout)
	case token == "":
		return nil, fmt.Errorf("the request carries no %s header for run %s", mcpprotocol.AgentRunTokenHeader, runID)
	}
	if hash := sha256.Sum256([]byte(token)); subtle.ConstantTimeCompare(hash[:], run.tokenHash[:]) != 1 {
		return nil, fmt.Errorf("the %s header does not hold the token of run %s", mcpprotocol.AgentRunTokenHeader, runID)
	}
	return run, nil
}

// Begin registers a run of another client, such as thorlens-agents.
func (r *agentRunRegistry) Begin(scenarioID string) (string, string, error) {
	runID := "mcp-" + generateRunID()
	token, err := r.register(runID, scenarioID, true)
	return runID, token, err
}

// Verify accepts provenance of runID and scenarioID from a request with
// token, and counts as a call of the run.
func (r *agentRunRegistry) Verify(runID, scenarioID, token string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, err := r.checkLocked(runID, token)
	if err != nil {
		return err
	}
	if run.scenarioID != scenarioID {
		return fmt.Errorf("run %s was registered for scenario %s, not %s", runID, run.scenarioID, scenarioID)
	}
	run.lastSeen = r.now()
	return nil
}

// End ends the registration of runID. Only a run of another client ends this
// way; a built-in run ends with its worker.
func (r *agentRunRegistry) End(runID, token string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	run, err := r.checkLocked(runID, token)
	if err != nil {
		return err
	}
	if !run.external {
		return fmt.Errorf("run %s is a built-in run; stop it in Agent Management", runID)
	}
	delete(r.runs, runID)
	return nil
}

// touch renews the run whose token a request carries.
func (r *agentRunRegistry) touch(token string) {
	if r == nil || token == "" {
		return
	}
	hash := sha256.Sum256([]byte(token))
	r.mu.Lock()
	defer r.mu.Unlock()
	for runID, run := range r.runs {
		if subtle.ConstantTimeCompare(hash[:], run.tokenHash[:]) == 1 && r.liveLocked(runID) != nil {
			run.lastSeen = r.now()
		}
	}
}
