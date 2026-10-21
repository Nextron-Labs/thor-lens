package engine

import (
	"container/heap"
	"fmt"
	"strings"
	"sync"
	"time"
)

// InvestigationState manages the runtime state for an investigation
type InvestigationState struct {
	RunID           string
	ScenarioID      string
	Mission         string
	Goals           []Goal
	todoQueue       *TodoQueue
	SeenPatterns    map[string]int  // Pattern key -> occurrence count
	ProcessedEvents map[string]bool // Event IDs already handled
	QueuedEvents    map[string]bool // Event IDs already waiting for investigation
	failedEvents    map[string]bool // Event IDs whose todos exhausted their retries
	rootSeedEvents  map[string]struct{}
	Stats           ExecutionStats
	StartedAt       time.Time
	mu              sync.RWMutex
}

// Goal represents a specific objective to achieve
type Goal struct {
	ID              string     `json:"id" yaml:"id"`
	Description     string     `json:"description" yaml:"description"`
	SuccessCriteria string     `json:"success_criteria" yaml:"success_criteria"`
	Achieved        bool       `json:"achieved"`
	AchievedAt      *time.Time `json:"achieved_at,omitempty"`
}

// TodoItem represents an item in the investigation queue
type TodoItem struct {
	ID               string                 `json:"id"`
	Type             string                 `json:"type"` // "query", "investigate", "action"
	Description      string                 `json:"description"`
	Priority         int                    `json:"priority"` // Lower = more important (1 = highest priority)
	Depth            int                    `json:"depth"`    // Link-expansion depth; seed events start at zero
	Source           string                 `json:"source"`   // What triggered this todo
	EventID          string                 `json:"event_id,omitempty"`
	SeedEventID      string                 `json:"seed_event_id,omitempty"`      // Root high-score pivot for this branch
	ParentEventID    string                 `json:"parent_event_id,omitempty"`    // Exact event that discovered this item
	Relationship     string                 `json:"relationship,omitempty"`       // Why the child may be related to its parent/seed
	CandidateFamily  string                 `json:"candidate_family,omitempty"`   // Independent score-shadow behavior/artifact budget
	DiscoveryFamily  string                 `json:"discovery_family,omitempty"`   // Engine-admitted deterministic discovery family
	RelationType     string                 `json:"relation_type,omitempty"`      // Engine-verified structured relationship class
	EvidenceEventIDs []string               `json:"evidence_event_ids,omitempty"` // Exact evidence rows supporting the relationship
	Metadata         map[string]interface{} `json:"metadata,omitempty"`
	CreatedAt        time.Time              `json:"created_at"`
	Attempts         int                    `json:"attempts,omitempty"` // Failed processing attempts
	index            int                    // Used by heap
	seq              uint64                 // Discovery order, set on first push; breaks priority ties
}

// PromoteQueuedEvent raises an already queued investigation to a more urgent
// priority. This lets an event first seen as a deferred duplicate become a real
// pivot when later context or an LLM next step identifies that exact event.
func (s *InvestigationState) PromoteQueuedEvent(eventID string, priority, depth int, source string) bool {
	return s.PromoteQueuedEventWithLineage(eventID, priority, depth, source, "", "", "")
}

// PromoteQueuedEventWithLineage raises an existing event todo while preserving
// the seed branch and relationship that made it relevant.
func (s *InvestigationState) PromoteQueuedEventWithLineage(eventID string, priority, depth int, source, seedEventID, parentEventID, relationship string) bool {
	return s.PromoteQueuedEventWithProof(eventID, priority, depth, source, seedEventID, parentEventID, relationship, "", "", nil)
}

// PromoteQueuedEventWithProof promotes an existing event while replacing its
// lineage with a stronger engine-owned, structured proof. Model prose is never
// allowed to populate RelationType or EvidenceEventIDs.
func (s *InvestigationState) PromoteQueuedEventWithProof(
	eventID string,
	priority, depth int,
	source, seedEventID, parentEventID, relationship, candidateFamily, relationType string,
	evidenceEventIDs []string,
) bool {
	if eventID == "" {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for i, item := range s.todoQueue.items {
		if item.EventID != eventID || (item.Type != "investigate" && item.Type != "event") {
			continue
		}
		changed := false
		if priority < item.Priority {
			item.Priority = priority
			changed = true
		}
		if depth < item.Depth {
			item.Depth = depth
			changed = true
		}
		if source != "" {
			item.Source = source
		}
		if seedEventID != "" {
			item.SeedEventID = seedEventID
		}
		if parentEventID != "" {
			item.ParentEventID = parentEventID
		}
		if relationship != "" {
			item.Relationship = relationship
		}
		if candidateFamily != "" {
			item.CandidateFamily = candidateFamily
		}
		if relationType != "" {
			item.RelationType = relationType
		}
		if len(evidenceEventIDs) > 0 {
			item.EvidenceEventIDs = append([]string(nil), evidenceEventIDs...)
		}
		if changed {
			heap.Fix(s.todoQueue, i)
		}
		return true
	}
	return false
}

// GetQueuedEvent returns a copy of an investigation todo already waiting for
// the event. Callers use the copy to compare branch ownership before changing
// priority or lineage.
func (s *InvestigationState) GetQueuedEvent(eventID string) *TodoItem {
	if eventID == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, item := range s.todoQueue.items {
		if item.EventID == eventID && (item.Type == "investigate" || item.Type == "event") {
			copy := *item
			return &copy
		}
	}
	return nil
}

// ExecutionStats tracks statistics during execution
type ExecutionStats struct {
	EventsAnalyzed  int `json:"events_analyzed"`
	TagsApplied     int `json:"tags_applied"`
	CommentsAdded   int `json:"comments_added"`
	BookmarksSet    int `json:"bookmarks_set"`
	LLMCalls        int `json:"llm_calls"`
	MCPCalls        int `json:"mcp_calls"`
	TodosProcessed  int `json:"todos_processed"`
	TodosSkipped    int `json:"todos_skipped"`
	TodosFailed     int `json:"todos_failed"`
	StepsTaken      int `json:"steps_taken"`
	MaxDepthReached int `json:"max_depth_reached"`
	PatternsFound   int `json:"patterns_found"`
}

// TodoProgress represents the current state of the todo queue
type TodoProgress struct {
	TotalDiscovered int    `json:"total_discovered"`
	Processed       int    `json:"processed"`
	Pending         int    `json:"pending"`
	Skipped         int    `json:"skipped"`
	Failed          int    `json:"failed"`
	CurrentTodo     string `json:"current_todo,omitempty"`
}

// NewInvestigationState creates a new investigation state
func NewInvestigationState(runID, scenarioID, mission string, goals []Goal) *InvestigationState {
	return &InvestigationState{
		RunID:           runID,
		ScenarioID:      scenarioID,
		Mission:         mission,
		Goals:           goals,
		todoQueue:       NewTodoQueue(),
		SeenPatterns:    make(map[string]int),
		ProcessedEvents: make(map[string]bool),
		QueuedEvents:    make(map[string]bool),
		failedEvents:    make(map[string]bool),
		rootSeedEvents:  make(map[string]struct{}),
		StartedAt:       time.Now(),
	}
}

// RegisterScoreShadowRootSeed records an exact event selected by the engine's
// initial high-score harvest. A todo cannot make itself a trusted root merely
// by copying its event ID into SeedEventID.
func (s *InvestigationState) RegisterScoreShadowRootSeed(eventID string) {
	eventID = strings.ToLower(strings.TrimSpace(eventID))
	if eventID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rootSeedEvents == nil {
		s.rootSeedEvents = make(map[string]struct{})
	}
	s.rootSeedEvents[eventID] = struct{}{}
}

// IsScoreShadowRootSeedRegistered reports whether the engine admitted the
// exact event ID as an initial high-score root in this investigation run.
func (s *InvestigationState) IsScoreShadowRootSeedRegistered(eventID string) bool {
	eventID = strings.ToLower(strings.TrimSpace(eventID))
	if eventID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, registered := s.rootSeedEvents[eventID]
	return registered
}

// AddTodo adds an item to the investigation queue.
func (s *InvestigationState) AddTodo(item TodoItem) bool {
	return s.AddTodoWithLimit(item, 0)
}

// AddTodoWithLimit adds an item unless it is a duplicate or the discovery cap is reached.
func (s *InvestigationState) AddTodoWithLimit(item TodoItem, maxTotal int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if maxTotal > 0 && s.todoQueue.totalAdd >= maxTotal {
		return false
	}
	if item.EventID != "" && (item.Type == "investigate" || item.Type == "event") {
		if s.ProcessedEvents[item.EventID] || s.QueuedEvents[item.EventID] || s.failedEvents[item.EventID] {
			return false
		}
		s.QueuedEvents[item.EventID] = true
	}

	if item.ID == "" {
		item.ID = generateTodoID()
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now()
	}

	s.todoQueue.Push(&item)
	return true
}

// requeueTodo returns a previously discovered todo to the queue without
// increasing the discovery total. It is used for bounded retries and when an
// in-flight todo is interrupted by a stop, cancellation, or execution limit.
func (s *InvestigationState) requeueTodo(item *TodoItem) bool {
	if item == nil {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if item.EventID != "" && (item.Type == "investigate" || item.Type == "event") {
		if s.ProcessedEvents[item.EventID] || s.QueuedEvents[item.EventID] || s.failedEvents[item.EventID] {
			return false
		}
		s.QueuedEvents[item.EventID] = true
	}

	s.todoQueue.pushExisting(item)
	return true
}

// PopTodo removes and returns the highest priority todo
func (s *InvestigationState) PopTodo() *TodoItem {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.todoQueue.Len() == 0 {
		return nil
	}
	item := heap.Pop(s.todoQueue)
	if item == nil {
		return nil
	}
	todo := item.(*TodoItem)
	if todo.EventID != "" {
		delete(s.QueuedEvents, todo.EventID)
	}
	return todo
}

// PeekTodo returns the highest priority todo without removing it
func (s *InvestigationState) PeekTodo() *TodoItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.todoQueue.Peek()
}

// HasPendingTodos returns true if there are todos remaining
func (s *InvestigationState) HasPendingTodos() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.todoQueue.Len() > 0
}

// GetProgress returns the current todo progress
func (s *InvestigationState) GetProgress() TodoProgress {
	s.mu.RLock()
	defer s.mu.RUnlock()

	pending := s.todoQueue.Len()
	current := ""
	if item := s.todoQueue.Peek(); item != nil {
		current = item.Description
	}

	return TodoProgress{
		TotalDiscovered: s.todoQueue.totalAdd,
		Processed:       s.Stats.TodosProcessed,
		Pending:         pending,
		Skipped:         s.Stats.TodosSkipped,
		Failed:          s.Stats.TodosFailed,
		CurrentTodo:     current,
	}
}

// HasIncompleteWork reports whether the investigation ended with queued work
// or terminally failed todos. Retries themselves do not inflate this count.
func (s *InvestigationState) HasIncompleteWork() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.todoQueue.Len() > 0 || s.Stats.TodosFailed > 0
}

// MarkEventProcessed marks an event as processed
func (s *InvestigationState) MarkEventProcessed(eventID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.ProcessedEvents[eventID] = true
	delete(s.QueuedEvents, eventID)
}

// IsEventProcessed checks if an event has been processed
func (s *InvestigationState) IsEventProcessed(eventID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.ProcessedEvents[eventID]
}

// markTodoFailed records a terminal todo failure and prevents a failed event
// todo from being discovered again later in the same investigation.
func (s *InvestigationState) markTodoFailed(todo *TodoItem) {
	if todo == nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.Stats.TodosFailed++
	if todo.EventID != "" {
		s.failedEvents[todo.EventID] = true
		delete(s.QueuedEvents, todo.EventID)
	}
}

// isEventTerminallyFailed reports whether an event exhausted its todo retries.
func (s *InvestigationState) isEventTerminallyFailed(eventID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.failedEvents[eventID]
}

// RecordPattern records a pattern occurrence and returns the count
func (s *InvestigationState) RecordPattern(patternKey string) int {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.SeenPatterns[patternKey]++
	return s.SeenPatterns[patternKey]
}

// GetPatternCount returns how many times a pattern has been seen
func (s *InvestigationState) GetPatternCount(patternKey string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.SeenPatterns[patternKey]
}

// IncrementStat increments a statistic counter
func (s *InvestigationState) IncrementStat(stat string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch stat {
	case "events_analyzed":
		s.Stats.EventsAnalyzed++
	case "tags_applied":
		s.Stats.TagsApplied++
	case "comments_added":
		s.Stats.CommentsAdded++
	case "bookmarks_set":
		s.Stats.BookmarksSet++
	case "llm_calls":
		s.Stats.LLMCalls++
	case "mcp_calls":
		s.Stats.MCPCalls++
	case "todos_processed":
		s.Stats.TodosProcessed++
	case "todos_skipped":
		s.Stats.TodosSkipped++
	case "patterns_found":
		s.Stats.PatternsFound++
	}
}

// RecordStep captures the exact attempt count used by the step budget and the
// deepest todo actually processed. Unlike todos_processed, attempts include
// skipped, interrupted, and retried work.
func (s *InvestigationState) RecordStep(depth int) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.Stats.StepsTaken++
	if depth > s.Stats.MaxDepthReached {
		s.Stats.MaxDepthReached = depth
	}
}

// GetStats returns a copy of the current statistics
func (s *InvestigationState) GetStats() ExecutionStats {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.Stats
}

// MarkGoalAchieved marks a goal as achieved
func (s *InvestigationState) MarkGoalAchieved(goalID string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	for i := range s.Goals {
		if s.Goals[i].ID == goalID {
			s.Goals[i].Achieved = true
			s.Goals[i].AchievedAt = &now
			break
		}
	}
}

// AllGoalsAchieved returns true if all goals are achieved
func (s *InvestigationState) AllGoalsAchieved() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, goal := range s.Goals {
		if !goal.Achieved {
			return false
		}
	}
	return len(s.Goals) > 0
}

// --- TodoQueue (priority queue implementation) ---

// TodoQueue is a priority queue for TodoItems
type TodoQueue struct {
	items    []*TodoItem
	totalAdd int
	mu       sync.RWMutex
}

// NewTodoQueue creates a new todo queue
func NewTodoQueue() *TodoQueue {
	tq := &TodoQueue{
		items: make([]*TodoItem, 0),
	}
	heap.Init(tq)
	return tq
}

// Len returns the number of items in the queue
func (tq *TodoQueue) Len() int {
	return len(tq.items)
}

// Less compares priority (lower number = higher priority, like P1 > P2 > P3).
// container/heap is not stable, so equal priorities fall back to discovery order.
func (tq *TodoQueue) Less(i, j int) bool {
	a, b := tq.items[i], tq.items[j]
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	return a.seq < b.seq
}

// Swap swaps two items
func (tq *TodoQueue) Swap(i, j int) {
	tq.items[i], tq.items[j] = tq.items[j], tq.items[i]
	tq.items[i].index = i
	tq.items[j].index = j
}

// Push adds an item to the queue (heap.Interface)
func (tq *TodoQueue) Push(x interface{}) {
	item := x.(*TodoItem)
	tq.push(item, true)
}

// pushExisting adds an already-discovered item back to the queue without
// changing the total discovery count.
func (tq *TodoQueue) pushExisting(item *TodoItem) {
	tq.push(item, false)
}

func (tq *TodoQueue) push(item *TodoItem, countDiscovery bool) {
	item.index = len(tq.items)
	tq.items = append(tq.items, item)
	if countDiscovery {
		tq.totalAdd++
		// Only the first push assigns the position, so a requeued item keeps its place.
		item.seq = uint64(tq.totalAdd)
	}
	heap.Fix(tq, item.index)
}

// Pop removes and returns the highest priority item (heap.Interface)
func (tq *TodoQueue) Pop() interface{} {
	if len(tq.items) == 0 {
		return nil
	}
	old := tq.items
	n := len(old)
	item := old[n-1]
	old[n-1] = nil
	item.index = -1
	tq.items = old[0 : n-1]
	return item
}

// Peek returns the highest priority item without removing it
func (tq *TodoQueue) Peek() *TodoItem {
	if len(tq.items) == 0 {
		return nil
	}
	return tq.items[0]
}

// --- Helpers ---

var todoCounter int
var todoCounterMu sync.Mutex

func generateTodoID() string {
	todoCounterMu.Lock()
	defer todoCounterMu.Unlock()
	todoCounter++
	return fmt.Sprintf("todo-%s-%d", time.Now().Format("20060102-150405"), todoCounter)
}
