package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultOpenAIModel             = "gpt-5.6-terra"
	DefaultAnthropicModel          = "claude-sonnet-4-6"
	DefaultOpenRouterModel         = "google/gemini-3.5-flash"
	DefaultOllamaModel             = "gemma4:31b"
	DefaultOllamaCloudModel        = "gemma4:cloud"
	DefaultOllamaBaseURL           = "http://localhost:11434"
	DefaultOllamaCloudURL          = "https://ollama.com/api"
	DefaultLLMTimeoutSeconds       = 120
	DefaultLLMRetryAttempts        = 2
	DefaultStructuredOutputRetries = 1
	DefaultLLMMaxOutputTokens      = 4096
	MaxLLMTimeoutSeconds           = 3600
	MaxLLMRetryAttempts            = 10
	MaxStructuredOutputRetries     = 3
	MaxLLMOutputTokens             = 1000000
)

// Config represents the agent configuration
type Config struct {
	Providers       ProvidersConfig     `yaml:"providers" json:"providers"`
	DefaultProvider string              `yaml:"default_provider,omitempty" json:"default_provider"`
	LLM             LLMConfig           `yaml:"llm" json:"llm"`
	DefaultLimits   DefaultLimitsConfig `yaml:"default_limits" json:"default_limits"`
	Safety          SafetyConfig        `yaml:"safety" json:"safety"`
	MCP             MCPConfig           `yaml:"mcp" json:"mcp"`
}

// LLMConfig controls request reliability for every configured provider.
type LLMConfig struct {
	TimeoutSeconds          int `yaml:"timeout_seconds" json:"timeout_seconds"`
	RetryAttempts           int `yaml:"retry_attempts" json:"retry_attempts"`
	StructuredOutputRetries int `yaml:"structured_output_retries" json:"structured_output_retries"`
	MaxOutputTokens         int `yaml:"max_output_tokens" json:"max_output_tokens"`
}

// ProvidersConfig holds LLM provider settings
type ProvidersConfig struct {
	OpenAI     ProviderConfig `yaml:"openai" json:"openai"`
	Anthropic  ProviderConfig `yaml:"anthropic" json:"anthropic"`
	OpenRouter ProviderConfig `yaml:"openrouter" json:"openrouter"`
	Ollama     ProviderConfig `yaml:"ollama" json:"ollama"`
	Gemini     ProviderConfig `yaml:"gemini" json:"gemini"`
}

// ProviderConfig holds settings for a single provider
type ProviderConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	APIKey  string `yaml:"api_key" json:"api_key,omitempty"`
	Model   string `yaml:"model" json:"model"`
	BaseURL string `yaml:"base_url" json:"base_url,omitempty"`
	Cloud   bool   `yaml:"cloud,omitempty" json:"cloud,omitempty"`
}

// DefaultLimitsConfig holds default execution limits
type DefaultLimitsConfig struct {
	MaxEventsPerStep      int `yaml:"max_events_per_step" json:"max_events_per_step"`
	MaxEventsPerExpansion int `yaml:"max_events_per_expansion" json:"max_events_per_expansion"`
	MaxTotalActions       int `yaml:"max_total_actions" json:"max_total_actions"`
	MaxContextTokens      int `yaml:"max_context_tokens" json:"max_context_tokens"`
	RateLimitRPM          int `yaml:"rate_limit_rpm" json:"rate_limit_rpm"`
}

// SafetyConfig holds safety settings
type SafetyConfig struct {
	RequireCloudExplicit bool            `yaml:"require_cloud_explicit" json:"require_cloud_explicit"`
	Redaction            RedactionConfig `yaml:"redaction" json:"redaction"`
}

// RedactionConfig holds redaction settings
type RedactionConfig struct {
	StripHostnames bool `yaml:"strip_hostnames" json:"strip_hostnames"`
	StripUsernames bool `yaml:"strip_usernames" json:"strip_usernames"`
	StripPaths     bool `yaml:"strip_paths" json:"strip_paths"`
	StripIPs       bool `yaml:"strip_ips" json:"strip_ips"`
}

// MCPConfig holds MCP server connection settings
type MCPConfig struct {
	ServerURL      string `yaml:"server_url" json:"server_url"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds"`
	RetryAttempts  int    `yaml:"retry_attempts" json:"retry_attempts"`
}

// LoadConfig loads configuration from a YAML file
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	// Expand environment variables
	expanded := os.ExpandEnv(string(data))

	var config Config
	if err := yaml.Unmarshal([]byte(expanded), &config); err != nil {
		return nil, fmt.Errorf("failed to parse config YAML: %w", err)
	}

	// Apply defaults
	applyDefaults(&config)
	applyLegacyDefaultProvider(&config)
	if err := Validate(&config); err != nil {
		return nil, fmt.Errorf("invalid agent config: %w", err)
	}

	return &config, nil
}

// LoadDefaultConfig loads configuration from default location
func LoadDefaultConfig() (*Config, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}

	defaultPath := filepath.Join(homeDir, ".thorlens-agents", "config.yaml")

	// If default config doesn't exist, return a config with defaults
	if _, err := os.Stat(defaultPath); os.IsNotExist(err) {
		config := &Config{}
		applyDefaults(config)
		return config, nil
	}

	return LoadConfig(defaultPath)
}

// ApplyDefaults sets default values for configuration (exported for use by server)
func ApplyDefaults(config *Config) {
	applyDefaults(config)
}

// Validate checks provider-independent LLM reliability controls after defaults
// have been applied. Bounds prevent configuration values from being displayed
// or persisted when the runtime would silently substitute or cap them.
func Validate(config *Config) error {
	if config == nil {
		return fmt.Errorf("configuration is required")
	}

	if value := config.LLM.TimeoutSeconds; value < 1 || value > MaxLLMTimeoutSeconds {
		return fmt.Errorf("llm.timeout_seconds must be between 1 and %d", MaxLLMTimeoutSeconds)
	}
	if value := config.LLM.RetryAttempts; value < 1 || value > MaxLLMRetryAttempts {
		return fmt.Errorf("llm.retry_attempts must be between 1 and %d", MaxLLMRetryAttempts)
	}
	if value := config.LLM.StructuredOutputRetries; value < 1 || value > MaxStructuredOutputRetries {
		return fmt.Errorf("llm.structured_output_retries must be between 1 and %d", MaxStructuredOutputRetries)
	}
	if value := config.LLM.MaxOutputTokens; value < 1 || value > MaxLLMOutputTokens {
		return fmt.Errorf("llm.max_output_tokens must be between 1 and %d", MaxLLMOutputTokens)
	}
	if config.DefaultProvider == "" {
		if hasEnabledProvider(config) {
			return fmt.Errorf("default_provider is required when an LLM provider is enabled")
		}
	} else {
		if !IsSupportedProvider(config.DefaultProvider) {
			return fmt.Errorf("default_provider %q is not supported", config.DefaultProvider)
		}
		if !ProviderEnabled(config, config.DefaultProvider) {
			return fmt.Errorf("default_provider %q is not enabled", config.DefaultProvider)
		}
	}

	return nil
}

var supportedProviderOrder = []string{"openai", "anthropic", "openrouter", "ollama"}

// IsSupportedProvider reports whether the agent runtime implements a provider.
func IsSupportedProvider(name string) bool {
	for _, provider := range supportedProviderOrder {
		if name == provider {
			return true
		}
	}
	return false
}

// ProviderEnabled reports whether a named provider is enabled.
func ProviderEnabled(config *Config, name string) bool {
	if config == nil {
		return false
	}
	switch name {
	case "openai":
		return config.Providers.OpenAI.Enabled
	case "anthropic":
		return config.Providers.Anthropic.Enabled
	case "openrouter":
		return config.Providers.OpenRouter.Enabled
	case "ollama":
		return config.Providers.Ollama.Enabled
	default:
		return false
	}
}

func hasEnabledProvider(config *Config) bool {
	for _, provider := range supportedProviderOrder {
		if ProviderEnabled(config, provider) {
			return true
		}
	}
	return false
}

// applyLegacyDefaultProvider migrates configurations written before
// default_provider existed while preserving their former provider priority.
func applyLegacyDefaultProvider(config *Config) {
	if config.DefaultProvider != "" {
		return
	}
	for _, provider := range supportedProviderOrder {
		if ProviderEnabled(config, provider) {
			config.DefaultProvider = provider
			return
		}
	}
}

// applyDefaults sets default values for configuration
func applyDefaults(config *Config) {
	if config.LLM.TimeoutSeconds == 0 {
		config.LLM.TimeoutSeconds = DefaultLLMTimeoutSeconds
	}
	if config.LLM.RetryAttempts == 0 {
		config.LLM.RetryAttempts = DefaultLLMRetryAttempts
	}
	if config.LLM.StructuredOutputRetries == 0 {
		config.LLM.StructuredOutputRetries = DefaultStructuredOutputRetries
	}
	if config.LLM.MaxOutputTokens == 0 {
		config.LLM.MaxOutputTokens = DefaultLLMMaxOutputTokens
	}

	if config.DefaultLimits.MaxEventsPerStep == 0 {
		config.DefaultLimits.MaxEventsPerStep = 100
	}
	if config.DefaultLimits.MaxEventsPerExpansion == 0 {
		config.DefaultLimits.MaxEventsPerExpansion = 10
	}
	if config.DefaultLimits.MaxTotalActions == 0 {
		config.DefaultLimits.MaxTotalActions = 500
	}
	if config.DefaultLimits.MaxContextTokens == 0 {
		config.DefaultLimits.MaxContextTokens = 8000
	}
	if config.DefaultLimits.RateLimitRPM == 0 {
		config.DefaultLimits.RateLimitRPM = 60
	}

	if config.MCP.ServerURL == "" {
		config.MCP.ServerURL = "http://127.0.0.1:8080/sse"
	}
	if config.MCP.TimeoutSeconds == 0 {
		config.MCP.TimeoutSeconds = 30
	}
	if config.MCP.RetryAttempts == 0 {
		config.MCP.RetryAttempts = 3
	}

	ollamaBaseURL := strings.TrimRight(strings.TrimSpace(config.Providers.Ollama.BaseURL), "/")
	if strings.EqualFold(ollamaBaseURL, "https://ollama.com") || strings.EqualFold(ollamaBaseURL, DefaultOllamaCloudURL) {
		config.Providers.Ollama.Cloud = true
	}
	if config.Providers.Ollama.Cloud {
		if ollamaBaseURL == "" || strings.EqualFold(ollamaBaseURL, DefaultOllamaBaseURL) || strings.EqualFold(ollamaBaseURL, "https://ollama.com") {
			config.Providers.Ollama.BaseURL = DefaultOllamaCloudURL
		}
		if config.Providers.Ollama.Model == "" || config.Providers.Ollama.Model == DefaultOllamaModel {
			config.Providers.Ollama.Model = DefaultOllamaCloudModel
		}
	} else if config.Providers.Ollama.BaseURL == "" {
		config.Providers.Ollama.BaseURL = DefaultOllamaBaseURL
	}
	if config.Providers.OpenAI.Model == "" {
		config.Providers.OpenAI.Model = DefaultOpenAIModel
	}
	if config.Providers.Anthropic.Model == "" {
		config.Providers.Anthropic.Model = DefaultAnthropicModel
	}
	if config.Providers.OpenRouter.BaseURL == "" {
		config.Providers.OpenRouter.BaseURL = "https://openrouter.ai/api/v1"
	}
	if config.Providers.OpenRouter.Model == "" {
		config.Providers.OpenRouter.Model = DefaultOpenRouterModel
	}
	if config.Providers.Ollama.Model == "" {
		config.Providers.Ollama.Model = DefaultOllamaModel
	}

	if config.Safety.RequireCloudExplicit {
		// Default is true, already set
	}
}

// ExpandEnvVars expands environment variables in a string
func ExpandEnvVars(s string) string {
	return os.ExpandEnv(s)
}

// IsCloudProvider checks if a provider name is a cloud provider
func IsCloudProvider(name string) bool {
	cloudProviders := []string{"openai", "anthropic", "openrouter", "ollama_cloud", "gemini"}
	name = strings.ToLower(name)
	for _, p := range cloudProviders {
		if name == p {
			return true
		}
	}
	return false
}
