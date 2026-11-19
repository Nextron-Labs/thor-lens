package llm

import "testing"

// A model that writes an example or a draft before its answer ends with the
// answer, so of several JSON values that fit the schema the last one is taken.
func TestStructuredOutputTakesTheLastJSONValueThatFitsTheSchema(t *testing.T) {
	tests := []struct {
		name   string
		answer string
	}{
		{name: "draft before the answer", answer: "Draft: {\"ok\":false}\nFinal answer: {\"ok\":true}"},
		{name: "example before the answer", answer: "The format is {\"ok\": false}. Answer:\n```json\n{\"ok\":true}\n```"},
		{name: "answer after prose with a placeholder", answer: "{\"ok\":false} was wrong; corrected {json}: {\"ok\":true}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, calls, err := decodeStructuredAnswer(t, tt.answer)
			if err != nil {
				t.Fatalf("ChatStructured() error = %v", err)
			}
			if !result.OK {
				t.Fatalf("ChatStructured() decoded %#v, want the last value {\"ok\":true}", result)
			}
			if calls != 1 {
				t.Fatalf("model calls = %d, want 1 without a corrective retry", calls)
			}
		})
	}
}

// A value that does not fit the schema after the answer does not replace it,
// and a cut-off value after it does not hide it.
func TestStructuredOutputKeepsTheLastFittingValue(t *testing.T) {
	tests := []struct {
		name   string
		answer string
	}{
		{name: "array after the answer", answer: "{\"ok\":true}\nSee [1, 2]."},
		{name: "placeholder after the answer", answer: "{\"ok\":true} as {json}"},
		{name: "cut-off value after the answer", answer: "{\"ok\":true}\nAlso {\"ok\": fal"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, _, err := decodeStructuredAnswer(t, tt.answer)
			if err != nil || !result.OK {
				t.Fatalf("ChatStructured() = %#v, %v; want {\"ok\":true}", result, err)
			}
		})
	}
}
