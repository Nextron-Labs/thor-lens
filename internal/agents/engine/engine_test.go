package engine

import "testing"

func TestPriorityFromScore(t *testing.T) {
	tests := []struct {
		name  string
		score float64
		want  int
	}{
		{name: "critical", score: 100, want: 0},
		{name: "high", score: 80, want: 20},
		{name: "none", score: 0, want: 100},
		{name: "clamps low", score: -10, want: 100},
		{name: "clamps high", score: 150, want: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := priorityFromScore(tt.score); got != tt.want {
				t.Fatalf("priorityFromScore(%g) = %d, want %d", tt.score, got, tt.want)
			}
		})
	}
}

func TestTodoQueuePopsLowerPriorityFirst(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	state.AddTodo(TodoItem{Description: "low score", Priority: priorityFromScore(10)})
	state.AddTodo(TodoItem{Description: "high score", Priority: priorityFromScore(90)})

	first := state.PopTodo()
	if first == nil {
		t.Fatal("PopTodo() returned nil")
	}
	if first.Description != "high score" {
		t.Fatalf("first todo = %q, want high score", first.Description)
	}
}
