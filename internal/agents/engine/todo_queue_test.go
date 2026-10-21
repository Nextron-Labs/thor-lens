package engine

import (
	"strings"
	"testing"
)

func TestTodoQueueIsFIFOForEqualPriority(t *testing.T) {
	type discovered struct {
		label    string
		priority int
	}
	tests := []struct {
		name  string
		todos []discovered // in discovery order
		want  string       // labels in pop order
	}{
		{
			name: "equal priority",
			todos: []discovered{
				{"a", 20}, {"b", 20}, {"c", 20}, {"d", 20}, {"e", 20}, {"f", 20}, {"g", 20}, {"h", 20},
			},
			want: "abcdefgh",
		},
		{
			name: "mixed priorities",
			todos: []discovered{
				{"d", 2}, {"a", 1}, {"e", 2}, {"b", 1}, {"g", 3}, {"f", 2}, {"c", 1}, {"h", 3},
			},
			want: "abcdefgh", // lower numbers first, discovery order within each number
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := NewInvestigationState("run", "scenario", "mission", nil)
			for _, todo := range tt.todos {
				if !state.AddTodo(TodoItem{Description: todo.label, Priority: todo.priority}) {
					t.Fatalf("AddTodo(%s) rejected", todo.label)
				}
			}

			if got := popTodoLabels(state); got != tt.want {
				t.Fatalf("pop order = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRequeuedTodoKeepsItsPlaceAmongEqualPriorities(t *testing.T) {
	state := NewInvestigationState("run", "scenario", "mission", nil)
	for _, label := range []string{"a", "b", "c"} {
		state.AddTodo(TodoItem{Description: label, Priority: 20})
	}

	// "a" is in flight when "d" is discovered; a retry or an interruption then
	// returns it to the queue. It was discovered first, so it is still next.
	inFlight := state.PopTodo()
	if inFlight == nil || inFlight.Description != "a" {
		t.Fatalf("first todo = %#v, want a", inFlight)
	}
	state.AddTodo(TodoItem{Description: "d", Priority: 20})
	if !state.requeueTodo(inFlight) {
		t.Fatal("requeueTodo() rejected the in-flight todo")
	}

	if got := popTodoLabels(state); got != "abcd" {
		t.Fatalf("pop order = %s, want abcd", got)
	}
	if got := state.GetProgress().TotalDiscovered; got != 4 {
		t.Fatalf("TotalDiscovered = %d, want 4: a requeue is not a new discovery", got)
	}
}

// popTodoLabels drains the queue and returns the todo descriptions in pop order.
func popTodoLabels(state *InvestigationState) string {
	var order strings.Builder
	for todo := state.PopTodo(); todo != nil; todo = state.PopTodo() {
		order.WriteString(todo.Description)
	}
	return order.String()
}
