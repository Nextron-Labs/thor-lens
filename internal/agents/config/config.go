package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/rs/zerolog/log"
	"gopkg.in/yaml.v3"
)

const (
	DefaultOpenAIModel             = "gpt-5.6-terra"
	DefaultAnthropicModel          = "claude-sonnet-4-6"
	DefaultOpenRouterModel         = "google/gemini-3.5-flash"
	DefaultOllamaModel             = "gemma4:31b"
	DefaultOllamaCloudModel        = "gemma4:cloud"
	DefaultOpenAIBaseURL           = "https://api.openai.com/v1"
	DefaultAnthropicBaseURL        = "https://api.anthropic.com"
	DefaultOpenRouterBaseURL       = "https://openrouter.ai/api/v1"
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

// ProviderOpenAICompatible is the name of the provider for a server that
// speaks the OpenAI chat API, usually one on this machine or network.
const ProviderOpenAICompatible = "openai_compatible"

// Config represents the agent configuration
type Config struct {
	Providers       ProvidersConfig     `yaml:"providers" json:"providers"`
	DefaultProvider string              `yaml:"default_provider,omitempty" json:"default_provider"`
	LLM             LLMConfig           `yaml:"llm" json:"llm"`
	DefaultLimits   DefaultLimitsConfig `yaml:"default_limits" json:"default_limits"`
	Safety          SafetyConfig        `yaml:"safety" json:"safety"`
	// MCP is retired and ignored: nothing ever read it. The agents CLI takes
	// --server and the server hands workers its own endpoint. The key stays so
	// that existing configuration files and older clients still load and save;
	// applyDefaults clears it, so neither a saved file nor the settings API
	// carries it any more.
	MCP MCPConfig `yaml:"mcp,omitempty" json:"mcp,omitzero"`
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
	// OpenAICompatible is a server that speaks the OpenAI chat API, such as
	// oMLX, LM Studio, vLLM or llama.cpp. It has no default endpoint or model,
	// and its key is optional.
	OpenAICompatible ProviderConfig `yaml:"openai_compatible" json:"openai_compatible"`
	Gemini           ProviderConfig `yaml:"gemini" json:"gemini"`
}

// ProviderConfig holds settings for a single provider
type ProviderConfig struct {
	Enabled bool   `yaml:"enabled" json:"enabled"`
	APIKey  string `yaml:"api_key" json:"api_key,omitempty"`
	Model   string `yaml:"model" json:"model"`
	BaseURL string `yaml:"base_url" json:"base_url,omitempty"`
	Cloud   bool   `yaml:"cloud,omitempty" json:"cloud,omitempty"`
	// HasKey is not a setting and is never written to the file. The settings
	// API reports with it whether a key is stored, since it never returns the
	// key; a save with has_key false and no api_key removes the stored key.
	HasKey *bool `yaml:"-" json:"has_key,omitempty"`
}

// NamedProvider is one provider block of the configuration and its key in the
// file.
type NamedProvider struct {
	Name     string
	Settings *ProviderConfig
}

// Named lists every provider block in file order, Gemini's included.
func (p *ProvidersConfig) Named() []NamedProvider {
	return []NamedProvider{
		{"openai", &p.OpenAI},
		{"anthropic", &p.Anthropic},
		{"openrouter", &p.OpenRouter},
		{"ollama", &p.Ollama},
		{ProviderOpenAICompatible, &p.OpenAICompatible},
		{"gemini", &p.Gemini},
	}
}

// DefaultLimitsConfig bounds the evidence context sent to the model.
type DefaultLimitsConfig struct {
	MaxEventsPerExpansion int `yaml:"max_events_per_expansion" json:"max_events_per_expansion"`
	MaxContextTokens      int `yaml:"max_context_tokens" json:"max_context_tokens"`
}

// SafetyConfig holds safety settings
type SafetyConfig struct {
	// RequireCloudExplicit is deprecated and ignored. Cloud providers no longer
	// need explicit approval: enabling and selecting one is the decision. The key
	// stays so that existing configuration files and older clients still load
	// and save; applyDefaults clears it, so a saved file drops it.
	RequireCloudExplicit bool            `yaml:"require_cloud_explicit,omitempty" json:"require_cloud_explicit,omitempty"`
	Redaction            RedactionConfig `yaml:"redaction" json:"redaction"`
}

// RedactionConfig holds redaction settings
type RedactionConfig struct {
	StripHostnames bool `yaml:"strip_hostnames" json:"strip_hostnames"`
	StripUsernames bool `yaml:"strip_usernames" json:"strip_usernames"`
	StripPaths     bool `yaml:"strip_paths" json:"strip_paths"`
	StripIPs       bool `yaml:"strip_ips" json:"strip_ips"`
}

// MCPConfig is the retired mcp block; see Config.MCP.
type MCPConfig struct {
	ServerURL      string `yaml:"server_url" json:"server_url"`
	TimeoutSeconds int    `yaml:"timeout_seconds" json:"timeout_seconds"`
	RetryAttempts  int    `yaml:"retry_attempts" json:"retry_attempts"`
}

// LoadConfig loads configuration from a YAML file. ${NAME} references in API
// keys are replaced by the value of the environment variable NAME; a reference
// in any other setting makes the file invalid.
func LoadConfig(path string) (*Config, error) {
	return loadConfig(path, true)
}

// LoadConfigRaw loads configuration like LoadConfig, with the same defaults and
// validation, but leaves ${NAME} references as written. The settings UI reads
// and saves this form so that saving never replaces a reference with the
// secret it stands for.
func LoadConfigRaw(path string) (*Config, error) {
	return loadConfig(path, false)
}

func loadConfig(path string, expandEnv bool) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	var config Config
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config YAML: %w", err)
	}
	warnUnknownKeys(path, data)

	// Expand environment references in the parsed values, so that neither a
	// literal $ nor the content of a variable can change how the file parses.
	// Config holds only plain values (HasKey, its one pointer, is never read
	// from a file), so the copy is independent. Defaults and
	// validation always judge this expanded form, which is what workers use,
	// so that LoadConfig and LoadConfigRaw accept and reject the same files.
	expanded := config
	expandConfigEnv(&expanded)
	applyDefaults(&expanded)
	applyLegacyDefaultProvider(&expanded)
	if err := Validate(&expanded); err != nil {
		return nil, fmt.Errorf("invalid agent config: %w", err)
	}
	if expandEnv {
		return &expanded, nil
	}

	applyDefaults(&config)
	applyLegacyDefaultProvider(&config)
	return &config, nil
}

// warnUnknownKeys logs the keys of data that are not settings. The lenient
// decode in loadConfig ignores them, so a misspelled key would otherwise leave
// its setting at the default without a word; files stay loadable.
func warnUnknownKeys(path string, data []byte) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	var strict Config
	if err := decoder.Decode(&strict); err != nil && !errors.Is(err, io.EOF) {
		log.Warn().Err(err).Str("path", path).Msg("Agent configuration has keys that are not settings; they are ignored")
	}
}

// LoadDefaultConfig loads configuration from default location
func LoadDefaultConfig() (*Config, error) {
	return loadDefaultConfig(LoadConfig)
}

// LoadDefaultConfigRaw is LoadDefaultConfig without environment expansion, like
// LoadConfigRaw.
func LoadDefaultConfigRaw() (*Config, error) {
	return loadDefaultConfig(LoadConfigRaw)
}

func loadDefaultConfig(load func(path string) (*Config, error)) (*Config, error) {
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

	cfg, err := load(defaultPath)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", defaultPath, err)
	}
	return cfg, nil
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
	if err := checkEnvReferences(config); err != nil {
		return err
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

var supportedProviderOrder = []string{"openai", "anthropic", "openrouter", "ollama", ProviderOpenAICompatible}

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
	case ProviderOpenAICompatible:
		return config.Providers.OpenAICompatible.Enabled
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

	if config.DefaultLimits.MaxEventsPerExpansion == 0 {
		config.DefaultLimits.MaxEventsPerExpansion = 10
	}
	if config.DefaultLimits.MaxContextTokens == 0 {
		config.DefaultLimits.MaxContextTokens = 8000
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
		config.Providers.OpenRouter.BaseURL = DefaultOpenRouterBaseURL
	}
	if config.Providers.OpenRouter.Model == "" {
		config.Providers.OpenRouter.Model = DefaultOpenRouterModel
	}
	if config.Providers.Ollama.Model == "" {
		config.Providers.Ollama.Model = DefaultOllamaModel
	}

	// The cloud-approval setting and the mcp block no longer exist. Drop what
	// an existing file holds so that saving the configuration does not keep a
	// stale "true" that looks like a safeguard, or an MCP URL that is not used.
	config.Safety.RequireCloudExplicit = false
	config.MCP = MCPConfig{}
}

// envRefPattern matches a ${NAME} environment reference. Only this braced form
// with a plain identifier is a reference; a bare $, $NAME, $$ or a shell-style
// ${NAME:-default} stays literal.
var envRefPattern = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)

// expandEnvRefs replaces every ${NAME} reference in s with the value of the
// environment variable NAME. A variable that is not set becomes empty.
func expandEnvRefs(s string) string {
	return envRefPattern.ReplaceAllStringFunc(s, func(ref string) string {
		return os.Getenv(ref[len("${") : len(ref)-len("}")])
	})
}

// ExpandEnv replaces the ${NAME} references in the API keys, as LoadConfig
// does, in a configuration that was not read from a file.
func ExpandEnv(config *Config) {
	expandConfigEnv(config)
}

// expandConfigEnv expands ${NAME} references in the API keys, the only
// settings that may hold one.
func expandConfigEnv(config *Config) {
	for _, provider := range config.Providers.Named() {
		provider.Settings.APIKey = expandEnvRefs(provider.Settings.APIKey)
	}
}

// checkEnvReferences refuses a ${NAME} reference outside an API key. Only keys
// are expanded, so such a reference would reach a model request as written,
// where earlier releases put the value of the variable: a model name or base
// URL could carry any variable of the server's environment into a request and
// into the run record.
func checkEnvReferences(config *Config) error {
	if ref := envRefPattern.FindString(config.DefaultProvider); ref != "" {
		return envReferenceError("default_provider", ref)
	}
	for _, provider := range config.Providers.Named() {
		if ref := envRefPattern.FindString(provider.Settings.Model); ref != "" {
			return envReferenceError("providers."+provider.Name+".model", ref)
		}
		if ref := envRefPattern.FindString(provider.Settings.BaseURL); ref != "" {
			return envReferenceError("providers."+provider.Name+".base_url", ref)
		}
	}
	return nil
}

func envReferenceError(setting, ref string) error {
	return fmt.Errorf("%s contains the environment reference %s; references are expanded only in api_key", setting, ref)
}
