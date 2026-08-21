package scenario

import (
	"strings"
	"testing"
)

func TestAnnotationContextValidationAndDefault(t *testing.T) {
	for _, test := range []struct {
		name      string
		value     string
		effective string
	}{
		{name: "default", effective: AnnotationContextAll},
		{name: "all", value: AnnotationContextAll, effective: AnnotationContextAll},
		{name: "human only", value: AnnotationContextHumanOnly, effective: AnnotationContextHumanOnly},
		{name: "none", value: AnnotationContextNone, effective: AnnotationContextNone},
	} {
		t.Run(test.name, func(t *testing.T) {
			scenario := &Scenario{
				ID:                "annotation-test",
				Name:              "Annotation test",
				Mission:           "Review one event.",
				AnnotationContext: test.value,
			}
			if err := scenario.Validate(); err != nil {
				t.Fatalf("Validate() error = %v", err)
			}
			if got := scenario.EffectiveAnnotationContext(); got != test.effective {
				t.Fatalf("EffectiveAnnotationContext() = %q, want %q", got, test.effective)
			}
		})
	}

	invalid := &Scenario{
		ID: "annotation-test", Name: "Annotation test", Mission: "Review one event.",
		AnnotationContext: "strong_context",
	}
	err := invalid.Validate()
	if err == nil {
		t.Fatal("Validate() accepted an unknown annotation_context")
	}
	for _, value := range []string{AnnotationContextAll, AnnotationContextHumanOnly, AnnotationContextNone} {
		if !strings.Contains(err.Error(), value) {
			t.Fatalf("validation error %q does not list %q", err, value)
		}
	}
}
