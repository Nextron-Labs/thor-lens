package server

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	agentruntime "github.com/NextronSystems/thor-lens/internal/agents/runtime"
)

// agentConnectionCheckRequest is the body of POST /api/agents/config/test: the
// name of a provider and its settings as a save would send them.
type agentConnectionCheckRequest struct {
	Provider string                     `json:"provider"`
	Settings agentconfig.ProviderConfig `json:"settings"`
}

// agentConnectionCheckResponse says whether the model answered, and otherwise
// why not. A provider that cannot be reached is an answer, not a failed
// request.
type agentConnectionCheckResponse struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// HandleTestAgentConnection sends one short request without case data to a
// model provider with the settings in the body, which it does not store. The
// settings pass the checks of a save, and a blank key stands for the stored one
// under the same rule: only for the endpoint it was stored for.
//
// The model may take minutes to load, so this handler must run outside the
// query-generation lease (see newCaseAPIHandler).
func (h *APIHandler) HandleTestAgentConnection(w http.ResponseWriter, r *http.Request) {
	var request agentConnectionCheckRequest
	if err := decodeJSONBody(w, r, &request); err != nil {
		writeBodyError(w, err, fmt.Sprintf("Invalid request: %v", err))
		return
	}
	if !agentconfig.IsSupportedProvider(request.Provider) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("provider %q is not supported", request.Provider))
		return
	}
	existing, err := h.agentService.GetConfigRaw()
	if err != nil {
		writeInternalError(w, r, "Failed to load existing configuration", err)
		return
	}

	// The stored configuration with the one provider replaced.
	cfg := *existing
	for _, provider := range cfg.Providers.Named() {
		if provider.Name == request.Provider {
			*provider.Settings = request.Settings
			provider.Settings.Enabled = true
		}
	}
	cfg.DefaultProvider = request.Provider
	agentconfig.ApplyDefaults(&cfg)
	if err := agentconfig.Validate(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}
	if _, err := applyStoredAPIKeys(&cfg, existing); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("Invalid agent configuration: %v", err))
		return
	}
	agentconfig.ExpandEnv(&cfg)
	provider, err := agentruntime.ResolveProvider(&cfg)
	if err == nil {
		err = checkProviderEndpoint(provider.Config.BaseURL)
	}
	if err != nil {
		writeJSON(w, agentConnectionCheckResponse{Error: err.Error()})
		return
	}

	started := time.Now()
	err = llm.CheckConnection(r.Context(), provider.ID, provider.Config)
	if r.Context().Err() != nil {
		// The dialog was closed; nobody reads the answer.
		return
	}
	response := agentConnectionCheckResponse{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}
	if err != nil {
		response.Error = connectionCheckError(err)
	}
	writeJSON(w, response)
}

// connectionCheckError is what the dialog shows of err: for a provider's
// refusal its status and message, without the raw answer.
func connectionCheckError(err error) string {
	var providerErr *llm.ProviderError
	if errors.As(err, &providerErr) {
		return providerErr.Cause()
	}
	return err.Error()
}
