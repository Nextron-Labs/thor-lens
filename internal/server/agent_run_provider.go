package server

import (
	"errors"
	"net/url"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	agentruntime "github.com/NextronSystems/thor-lens/internal/agents/runtime"
)

// checkRunProvider resolves the model provider a run with cfg would use, as
// its worker does, so that a start the worker could not carry out is refused
// with 400 instead of being accepted and failing at once. It only reads cfg:
// nothing is sent to the provider.
func checkRunProvider(cfg *config.Config) error {
	provider, err := agentruntime.ResolveProvider(cfg)
	if err != nil {
		return agentErrorf(errAgentInvalidRequest, "%w; set one up in Agent Management, Configure LLM", err)
	}
	if err := checkProviderEndpoint(provider.Config.BaseURL); err != nil {
		return agentErrorf(errAgentInvalidRequest, "default LLM provider %s has no usable endpoint: base_url %w", provider.Name(), err)
	}
	return nil
}

// checkProviderEndpoint accepts an empty base URL, which selects the
// provider's default endpoint, and an absolute http or https URL with a host.
// The error never repeats the URL, which may hold a password.
func checkProviderEndpoint(baseURL string) error {
	if baseURL == "" {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Hostname() == "" {
		return errors.New("is not an absolute URL")
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return errors.New("must use http or https")
	}
	return nil
}
