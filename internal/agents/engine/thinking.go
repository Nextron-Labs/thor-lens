package engine

import (
	"sync"
	"time"
)

// ThinkingPhase represents the phase of agent thinking
type ThinkingPhase string

const (
	PhasePlanning  ThinkingPhase = "planning"
	PhaseQuerying  ThinkingPhase = "querying"
	PhaseAnalyzing ThinkingPhase = "analyzing"
	PhaseDeciding  ThinkingPhase = "deciding"
	PhaseActing    ThinkingPhase = "acting"
	PhaseChecking  ThinkingPhase = "checking"
	PhaseSkipping  ThinkingPhase = "skipping"
	PhasePaused    ThinkingPhase = "paused"
	PhaseResumed   ThinkingPhase = "resumed"
	PhaseError     ThinkingPhase = "error"
	PhaseComplete  ThinkingPhase = "complete"
)

// ThinkingEntry represents a single thinking/reasoning entry
type ThinkingEntry struct {
	Timestamp   time.Time      `json:"timestamp"`
	Phase       ThinkingPhase  `json:"phase"`
	Kind        string         `json:"kind,omitempty"`
	Summary     string         `json:"summary"`
	Details     string         `json:"details,omitempty"`
	EventID     string         `json:"event_id,omitempty"`
	TodoID      string         `json:"todo_id,omitempty"`
	ToolName    string         `json:"tool_name,omitempty"`
	Query       string         `json:"query,omitempty"`
	ResultCount *int           `json:"result_count,omitempty"`
	Decision    string         `json:"decision,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
	LLMPrompt   string         `json:"llm_prompt,omitempty"`   // Only populated in debug mode
	LLMResponse string         `json:"llm_response,omitempty"` // Only populated in debug mode
}

// ThinkingLog captures and streams agent reasoning
type ThinkingLog struct {
	entries    []ThinkingEntry
	listeners  map[int]chan ThinkingEntry
	listenerID int
	debugMode  bool
	maxEntries int
	mu         sync.RWMutex
}

// NewThinkingLog creates a new thinking log
func NewThinkingLog(debugMode bool) *ThinkingLog {
	return &ThinkingLog{
		entries:    make([]ThinkingEntry, 0, 100),
		listeners:  make(map[int]chan ThinkingEntry),
		debugMode:  debugMode,
		maxEntries: 1000, // Keep last 1000 entries max
	}
}

// Add adds a thinking entry and notifies listeners
func (tl *ThinkingLog) Add(phase ThinkingPhase, summary, details string) {
	tl.AddWithContext(phase, summary, details, "", "")
}

// AddWithContext adds a thinking entry with event/todo context
func (tl *ThinkingLog) AddWithContext(phase ThinkingPhase, summary, details, eventID, todoID string) {
	entry := ThinkingEntry{
		Timestamp: time.Now(),
		Phase:     phase,
		Summary:   summary,
		Details:   details,
		EventID:   eventID,
		TodoID:    todoID,
	}

	tl.addEntry(entry)
}

// AddStructured records an operationally meaningful trace entry. It is used
// for exact tool requests/results and decisions, never for hidden reasoning.
func (tl *ThinkingLog) AddStructured(entry ThinkingEntry) {
	if entry.Timestamp.IsZero() {
		entry.Timestamp = time.Now()
	}
	tl.addEntry(entry)
}

// AddWithLLM adds a thinking entry with LLM prompt/response (debug mode only)
func (tl *ThinkingLog) AddWithLLM(phase ThinkingPhase, summary, details, prompt, response string) {
	entry := ThinkingEntry{
		Timestamp: time.Now(),
		Phase:     phase,
		Summary:   summary,
		Details:   details,
	}

	// Only include LLM details in debug mode
	if tl.debugMode {
		entry.LLMPrompt = prompt
		entry.LLMResponse = response
	}

	tl.addEntry(entry)
}

func (tl *ThinkingLog) addEntry(entry ThinkingEntry) {
	tl.mu.Lock()

	// Add to entries
	tl.entries = append(tl.entries, entry)

	// Trim if too many entries
	if len(tl.entries) > tl.maxEntries {
		tl.entries = tl.entries[len(tl.entries)-tl.maxEntries:]
	}

	// Get listeners snapshot
	listeners := make([]chan ThinkingEntry, 0, len(tl.listeners))
	for _, ch := range tl.listeners {
		listeners = append(listeners, ch)
	}
	tl.mu.Unlock()

	// Notify listeners (non-blocking)
	for _, ch := range listeners {
		select {
		case ch <- entry:
		default:
			// Channel full, skip
		}
	}
}

// Subscribe creates a channel that receives new thinking entries
func (tl *ThinkingLog) Subscribe() (int, <-chan ThinkingEntry) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	tl.listenerID++
	id := tl.listenerID
	ch := make(chan ThinkingEntry, 1000)
	tl.listeners[id] = ch

	return id, ch
}

// Unsubscribe removes a listener
func (tl *ThinkingLog) Unsubscribe(id int) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	if ch, ok := tl.listeners[id]; ok {
		close(ch)
		delete(tl.listeners, id)
	}
}

// GetRecent returns the most recent N entries
func (tl *ThinkingLog) GetRecent(n int) []ThinkingEntry {
	tl.mu.RLock()
	defer tl.mu.RUnlock()

	if n <= 0 || len(tl.entries) == 0 {
		return nil
	}

	if n > len(tl.entries) {
		n = len(tl.entries)
	}

	result := make([]ThinkingEntry, n)
	copy(result, tl.entries[len(tl.entries)-n:])
	return result
}

// GetAll returns all entries
func (tl *ThinkingLog) GetAll() []ThinkingEntry {
	tl.mu.RLock()
	defer tl.mu.RUnlock()

	result := make([]ThinkingEntry, len(tl.entries))
	copy(result, tl.entries)
	return result
}

// Clear removes all entries (called on completion unless debug mode)
func (tl *ThinkingLog) Clear() {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	tl.entries = tl.entries[:0]
}

// Count returns the number of entries
func (tl *ThinkingLog) Count() int {
	tl.mu.RLock()
	defer tl.mu.RUnlock()

	return len(tl.entries)
}

// IsDebugMode returns whether debug mode is enabled
func (tl *ThinkingLog) IsDebugMode() bool {
	return tl.debugMode
}

// SetDebugMode enables or disables debug mode
func (tl *ThinkingLog) SetDebugMode(enabled bool) {
	tl.mu.Lock()
	defer tl.mu.Unlock()

	tl.debugMode = enabled
}
