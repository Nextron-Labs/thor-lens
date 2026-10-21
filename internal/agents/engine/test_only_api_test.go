package engine

// Shorthands and read accessors that production code does not use but tests
// still call. Production adds todos through Engine.addTodo (AddTodoWithLimit),
// never inspects the queue head or the failed set, and reads neither the
// thinking log size nor the skipped-pattern total.

// AddTodo adds an item to the investigation queue without a discovery cap.
func (s *InvestigationState) AddTodo(item TodoItem) bool {
	return s.AddTodoWithLimit(item, 0)
}

// PeekTodo returns the highest priority todo without removing it.
func (s *InvestigationState) PeekTodo() *TodoItem {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.todoQueue.Peek()
}

// isEventTerminallyFailed reports whether an event exhausted its todo retries.
func (s *InvestigationState) isEventTerminallyFailed(eventID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()

	return s.failedEvents[eventID]
}

// Count returns the number of entries.
func (tl *ThinkingLog) Count() int {
	tl.mu.RLock()
	defer tl.mu.RUnlock()

	return len(tl.entries)
}

// GetSkippedCount returns the total number of skipped events.
func (pt *PatternTracker) GetSkippedCount() int {
	pt.mu.Lock()
	defer pt.mu.Unlock()

	count := 0
	for _, info := range pt.patterns {
		if info.Count > pt.threshold {
			count += info.Count - pt.threshold
		}
	}
	return count
}
