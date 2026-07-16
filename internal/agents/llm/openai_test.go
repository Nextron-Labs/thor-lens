package llm

import (
	"testing"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

func TestNewOpenAIClientUsesCurrentDefaultModel(t *testing.T) {
	client := NewOpenAIClient(ProviderConfig{})

	if client.model != agentconfig.DefaultOpenAIModel {
		t.Fatalf("model = %q, want %q", client.model, agentconfig.DefaultOpenAIModel)
	}
}
