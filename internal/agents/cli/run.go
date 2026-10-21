package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
	"github.com/spf13/cobra"
)

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Execute a scenario",
	Long: `Execute an investigation scenario against a running THOR Lens MCP server.

Examples:
  thorlens-agents run --server http://127.0.0.1:8080/mcp --scenario ./scenarios/built-in/top-score-neighborhood.yaml --dry-run
  thorlens-agents run --server http://127.0.0.1:8080/mcp --scenario ./scenarios/built-in/persistence-sweep.yaml --debug

The built-in scenarios live in ./scenarios/built-in/; "thorlens-agents list --scenario-dir ./scenarios"
shows what is available.`,
	PreRunE: normalizeRunServer,
	RunE:    runExecute,
}

var (
	runServer     string
	runConfig     string
	runScenario   string
	runDryRun     bool
	runDebug      bool
	runAllowCloud bool
	runMaxActions int
)

func init() {
	runCmd.Flags().StringVar(&runServer, "server", "http://127.0.0.1:8080/mcp", "MCP server URL")
	runCmd.Flags().StringVar(&runConfig, "config", "", "Path to agent config YAML (default: ./config/agent_config.yaml)")
	runCmd.Flags().StringVar(&runScenario, "scenario", "", "Path to scenario YAML file (required)")
	runCmd.Flags().BoolVar(&runDryRun, "dry-run", false, "Run the investigation without applying annotations")
	runCmd.Flags().BoolVar(&runDebug, "debug", false, "Enable verbose debug output")
	runCmd.Flags().BoolVar(&runAllowCloud, "allow-cloud", false, "Allow forensic data to be sent to a cloud LLM provider")
	runCmd.Flags().IntVar(&runMaxActions, "max-actions", 0, "Override max total actions limit (0 = use scenario default)")

	runCmd.MarkFlagRequired("scenario")
}

// normalizeRunServer rejects a --server value that is not an http(s) URL and
// maps the legacy spellings (a bare host, /sse) to the /mcp endpoint, so the
// run header and the client agree on the URL that is really used.
func normalizeRunServer(cmd *cobra.Command, args []string) error {
	server, err := mcpclient.NormalizeURL(runServer)
	if err != nil {
		return fmt.Errorf("invalid --server: %w", err)
	}
	runServer = server
	return nil
}

func runExecute(cmd *cobra.Command, args []string) error {
	startTime := time.Now()

	// Print header
	fmt.Println()
	fmt.Println("╔══════════════════════════════════════════════════════════════╗")
	fmt.Println("║  THOR Lens Agent - Scenario Execution                        ║")
	fmt.Println("╚══════════════════════════════════════════════════════════════╝")
	fmt.Println()

	// Debug helper - always print to stdout
	debug := func(format string, args ...interface{}) {
		if runDebug {
			fmt.Printf("[DEBUG %s] "+format+"\n", append([]interface{}{time.Now().Format("15:04:05")}, args...)...)
		}
	}

	debug("Server: %s", runServer)
	debug("Scenario: %s", runScenario)
	debug("Config: %s", runConfig)
	debug("Dry run: %v", runDryRun)
	debug("Allow cloud: %v", runAllowCloud)
	debug("Max actions: %d", runMaxActions)

	// Load config
	var cfg *agentconfig.Config
	var err error
	if runConfig != "" {
		debug("Loading config from: %s", runConfig)
		cfg, err = agentconfig.LoadConfig(runConfig)
		if err != nil {
			return fmt.Errorf("failed to load config: %w", err)
		}
	} else {
		// Try default locations
		defaultConfigPath := "config/agent_config.yaml"
		debug("Trying default config path: %s", defaultConfigPath)
		cfg, err = agentconfig.LoadConfig(defaultConfigPath)
		if err != nil {
			debug("No config found, using defaults")
			cfg = &agentconfig.Config{}
			agentconfig.ApplyDefaults(cfg)
		}
	}

	debug("Config loaded - OpenAI enabled: %v, Model: %s", cfg.Providers.OpenAI.Enabled, cfg.Providers.OpenAI.Model)

	// Check LLM config
	if !cfg.Providers.OpenAI.Enabled && !cfg.Providers.Anthropic.Enabled &&
		!cfg.Providers.OpenRouter.Enabled && !cfg.Providers.Ollama.Enabled {
		fmt.Println("⚠️  WARNING: No LLM provider enabled!")
		fmt.Println("   Configure an LLM in config/agent_config.yaml or ~/.thorlens-agents/config.yaml")
		fmt.Println()
	}

	if cfg.Providers.OpenAI.Enabled && cfg.Providers.OpenAI.APIKey == "" {
		fmt.Println("⚠️  WARNING: OpenAI enabled but no API key configured!")
		fmt.Println()
	}

	// Load scenario
	fmt.Printf("📋 Loading scenario: %s\n", runScenario)
	sc, err := scenario.LoadScenario(runScenario)
	if err != nil {
		return fmt.Errorf("failed to load scenario: %w", err)
	}

	// Validate scenario
	if err := sc.Validate(); err != nil {
		return fmt.Errorf("scenario validation failed: %w", err)
	}

	fmt.Printf("   ├─ ID: %s\n", sc.ID)
	fmt.Printf("   ├─ Name: %s\n", sc.Name)
	fmt.Printf("   ├─ Version: %s\n", sc.Version)

	// Check scenario type
	hasMission := sc.Mission != ""
	hasSteps := len(sc.Steps) > 0

	debug("Scenario loaded - has_mission: %v, has_steps: %v", hasMission, hasSteps)

	if hasMission {
		fmt.Printf("   ├─ Type: Mission-based (dynamic planning)\n")
		fmt.Printf("   ├─ Goals: %d\n", len(sc.Goals))
		for i, g := range sc.Goals {
			fmt.Printf("   │   [%d] %s\n", i+1, g.Description)
		}
		if sc.Limits != nil {
			fmt.Printf("   ├─ Limits:\n")
			if sc.Limits.MaxRuntime != "" {
				fmt.Printf("   │   ├─ Max runtime: %s\n", sc.Limits.MaxRuntime)
			}
			if sc.Limits.MaxLLMCalls > 0 {
				fmt.Printf("   │   └─ Max LLM calls: %d\n", sc.Limits.MaxLLMCalls)
			}
		}
		fmt.Println("   │")
		fmt.Println("   ├─ Mission:")
		for _, line := range strings.Split(strings.TrimSpace(sc.Mission), "\n") {
			fmt.Printf("   │   %s\n", line)
		}
	} else if hasSteps {
		return fmt.Errorf("step-based scenarios are not implemented; use a mission-based scenario")
	}

	fmt.Printf("   └─ Description: %s\n", sc.Description)
	fmt.Println()

	// Check MCP server connectivity
	fmt.Printf("🔌 MCP Server: %s\n", runServer)
	fmt.Println()

	// Dry-run still performs read-only investigation and LLM analysis.
	if runDryRun {
		fmt.Println("🔍 DRY RUN MODE - annotations will not be changed")
		fmt.Println()
	}

	// Create engine config
	debug("Creating engine configuration...")

	// Determine LLM provider and config
	var llmProvider llm.Provider
	var llmConfig llm.ProviderConfig

	switch cfg.DefaultProvider {
	case "openai":
		if !cfg.Providers.OpenAI.Enabled {
			return fmt.Errorf("default LLM provider OpenAI is not enabled")
		}
		if cfg.Providers.OpenAI.APIKey == "" {
			return fmt.Errorf("default LLM provider OpenAI has no API key configured")
		}
		if cfg.Safety.RequireCloudExplicit && !runAllowCloud {
			return fmt.Errorf("OpenAI requires explicit cloud approval; rerun with --allow-cloud")
		}
		llmProvider = llm.ProviderOpenAI
		llmConfig = llm.ProviderConfig{
			APIKey:  cfg.Providers.OpenAI.APIKey,
			Model:   cfg.Providers.OpenAI.Model,
			BaseURL: cfg.Providers.OpenAI.BaseURL,
		}
		debug("Using OpenAI provider, model: %s", llmConfig.Model)
	case "anthropic":
		if !cfg.Providers.Anthropic.Enabled {
			return fmt.Errorf("default LLM provider Anthropic is not enabled")
		}
		if cfg.Providers.Anthropic.APIKey == "" {
			return fmt.Errorf("default LLM provider Anthropic has no API key configured")
		}
		if cfg.Safety.RequireCloudExplicit && !runAllowCloud {
			return fmt.Errorf("Anthropic requires explicit cloud approval; rerun with --allow-cloud")
		}
		llmProvider = llm.ProviderAnthropic
		llmConfig = llm.ProviderConfig{
			APIKey:  cfg.Providers.Anthropic.APIKey,
			Model:   cfg.Providers.Anthropic.Model,
			BaseURL: cfg.Providers.Anthropic.BaseURL,
		}
		debug("Using Anthropic provider, model: %s", llmConfig.Model)
	case "openrouter":
		if !cfg.Providers.OpenRouter.Enabled {
			return fmt.Errorf("default LLM provider OpenRouter is not enabled")
		}
		if cfg.Providers.OpenRouter.APIKey == "" {
			return fmt.Errorf("default LLM provider OpenRouter has no API key configured")
		}
		if cfg.Safety.RequireCloudExplicit && !runAllowCloud {
			return fmt.Errorf("OpenRouter requires explicit cloud approval; rerun with --allow-cloud")
		}
		llmProvider = llm.ProviderOpenRouter
		llmConfig = llm.ProviderConfig{
			APIKey:  cfg.Providers.OpenRouter.APIKey,
			Model:   cfg.Providers.OpenRouter.Model,
			BaseURL: cfg.Providers.OpenRouter.BaseURL,
		}
		debug("Using OpenRouter provider, model: %s", llmConfig.Model)
	case "ollama":
		if !cfg.Providers.Ollama.Enabled {
			return fmt.Errorf("default LLM provider Ollama is not enabled")
		}
		if cfg.Providers.Ollama.Cloud {
			if cfg.Providers.Ollama.APIKey == "" {
				return fmt.Errorf("default LLM provider Ollama Cloud has no API key configured")
			}
			if cfg.Safety.RequireCloudExplicit && !runAllowCloud {
				return fmt.Errorf("Ollama Cloud requires explicit cloud approval; rerun with --allow-cloud")
			}
		}
		llmProvider = llm.ProviderOllama
		llmConfig = llm.ProviderConfig{
			APIKey:  cfg.Providers.Ollama.APIKey,
			BaseURL: cfg.Providers.Ollama.BaseURL,
			Model:   cfg.Providers.Ollama.Model,
			Cloud:   cfg.Providers.Ollama.Cloud,
		}
		debug("Using Ollama provider, model: %s", llmConfig.Model)
	case "":
		return fmt.Errorf("no default LLM provider configured")
	default:
		return fmt.Errorf("default LLM provider %q is not supported", cfg.DefaultProvider)
	}

	// Apply the provider-independent reliability controls after selecting the
	// provider so CLI runs behave the same as runs started through the server.
	llmConfig.MaxTokens = cfg.LLM.MaxOutputTokens
	llmConfig.TimeoutSeconds = cfg.LLM.TimeoutSeconds
	llmConfig.RetryAttempts = cfg.LLM.RetryAttempts
	llmConfig.StructuredOutputRetries = cfg.LLM.StructuredOutputRetries

	// Parse limits from scenario
	maxRuntime := 30 * time.Minute
	if sc.Limits != nil && sc.Limits.MaxRuntime != "" {
		if d, err := sc.Limits.ParseMaxRuntime(); err == nil && d > 0 {
			maxRuntime = d
		}
	}

	maxLLMCalls := 100
	if sc.Limits != nil && sc.Limits.MaxLLMCalls > 0 {
		maxLLMCalls = sc.Limits.MaxLLMCalls
	}

	maxActions := 500
	if runMaxActions > 0 {
		maxActions = runMaxActions
	} else if sc.Limits != nil && sc.Limits.MaxTotalActions > 0 {
		maxActions = sc.Limits.MaxTotalActions
	}

	patternThreshold := 5
	if sc.Limits != nil && sc.Limits.SkipPatternThreshold > 0 {
		patternThreshold = sc.Limits.SkipPatternThreshold
	}
	maxSteps := 0
	maxDepth := 0
	if sc.Limits != nil {
		maxSteps = sc.Limits.MaxSteps
		maxDepth = sc.Limits.MaxDepth
	}

	debug("Engine limits: maxRuntime=%v, maxLLMCalls=%d, maxActions=%d, maxSteps=%d, maxDepth=%d, patternThreshold=%d",
		maxRuntime, maxLLMCalls, maxActions, maxSteps, maxDepth, patternThreshold)

	engineCfg := engine.EngineConfig{
		MCPServerURL:     runServer,
		LLMProvider:      llmProvider,
		LLMConfig:        llmConfig,
		AgentConfig:      cfg,
		DebugMode:        runDebug,
		MaxRuntime:       maxRuntime,
		MaxLLMCalls:      maxLLMCalls,
		MaxActions:       maxActions,
		MaxSteps:         maxSteps,
		MaxDepth:         maxDepth,
		PatternThreshold: patternThreshold,
		DryRun:           runDryRun,
	}

	// Create engine
	fmt.Println("🚀 Starting investigation engine...")
	fmt.Println()

	eng, err := engine.NewEngine(engineCfg)
	if err != nil {
		return fmt.Errorf("failed to create engine: %w", err)
	}

	// Generate run ID
	runID := fmt.Sprintf("cli-run-%d", time.Now().UnixNano())
	debug("Run ID: %s", runID)

	// Set up callbacks to print progress
	eng.SetOnStateChange(func(state engine.ControlState) {
		debug("Engine state changed: %s", state)
	})

	eng.SetOnProgress(func(progress engine.TodoProgress) {
		if runDebug {
			debug("Progress: %d/%d todos (pending: %d, skipped: %d, failed: %d)",
				progress.Processed, progress.TotalDiscovered, progress.Pending, progress.Skipped, progress.Failed)
		}
	})

	// Subscribe to thinking log for real-time output
	thinkingID, thinkingCh := eng.GetThinkingLog().Subscribe()
	defer eng.GetThinkingLog().Unsubscribe(thinkingID)

	// Print thinking entries in a goroutine
	go func() {
		for entry := range thinkingCh {
			phaseIcon := getPhaseIcon(string(entry.Phase))
			fmt.Printf("%s [%s] %s\n", phaseIcon, entry.Phase, entry.Summary)
			if entry.Details != "" && runDebug {
				fmt.Printf("   └─ %s\n", entry.Details)
			}
		}
	}()

	// Run the engine
	ctx := context.Background()
	err = eng.Run(ctx, sc, runID)

	// Wait a moment for thinking log to flush
	time.Sleep(100 * time.Millisecond)

	fmt.Println()

	if err != nil {
		// Cobra prints the returned error once, on stderr.
		return fmt.Errorf("investigation failed: %w", err)
	}

	// Print summary
	stats := eng.GetState().GetStats()
	progress := eng.GetProgress()
	partial := eng.HasIncompleteWork() || eng.LimitReached()
	partialMessage := partialOutcomeMessage(stats.TodosFailed, progress.Pending, eng.LimitReached(), eng.CompletionReason())
	elapsed := time.Since(startTime)

	fmt.Println("╔══════════════════════════════════════════════════════════════╗")
	if partial {
		fmt.Println("║  Investigation Partial                                       ║")
	} else {
		fmt.Println("║  Investigation Complete                                      ║")
	}
	fmt.Println("╚══════════════════════════════════════════════════════════════╝")
	fmt.Println()
	if partial {
		fmt.Printf("⚠️  %s\n\n", partialMessage)
	}
	fmt.Printf("📊 Statistics:\n")
	fmt.Printf("   ├─ Events analyzed:  %d\n", stats.EventsAnalyzed)
	fmt.Printf("   ├─ Tags applied:     %d\n", stats.TagsApplied)
	fmt.Printf("   ├─ Comments added:   %d\n", stats.CommentsAdded)
	fmt.Printf("   ├─ Bookmarks set:    %d\n", stats.BookmarksSet)
	fmt.Printf("   ├─ LLM calls:        %d\n", stats.LLMCalls)
	fmt.Printf("   ├─ MCP calls:        %d\n", stats.MCPCalls)
	fmt.Printf("   ├─ Todos processed:  %d\n", stats.TodosProcessed)
	fmt.Printf("   ├─ Todos skipped:    %d\n", stats.TodosSkipped)
	fmt.Printf("   ├─ Todos failed:     %d\n", stats.TodosFailed)
	fmt.Printf("   └─ Todos pending:    %d\n", progress.Pending)
	fmt.Println()
	fmt.Printf("⏱️  Duration: %v\n", elapsed.Round(time.Millisecond))
	fmt.Println()

	// Write debug log if requested
	if runDebug {
		logFile := fmt.Sprintf("agent-debug-%s.log", time.Now().Format("20060102-150405"))
		f, err := os.Create(logFile)
		if err == nil {
			defer f.Close()
			fmt.Fprintf(f, "THOR Lens Agent Debug Log\n")
			fmt.Fprintf(f, "========================\n")
			fmt.Fprintf(f, "Time: %s\n", time.Now().Format(time.RFC3339))
			fmt.Fprintf(f, "Run ID: %s\n", runID)
			fmt.Fprintf(f, "Server: %s\n", runServer)
			fmt.Fprintf(f, "Scenario: %s\n", runScenario)
			fmt.Fprintf(f, "Scenario ID: %s\n", sc.ID)
			fmt.Fprintf(f, "Duration: %v\n", elapsed)
			fmt.Fprintf(f, "\nStatistics:\n")
			fmt.Fprintf(f, "  Events analyzed: %d\n", stats.EventsAnalyzed)
			fmt.Fprintf(f, "  Tags applied: %d\n", stats.TagsApplied)
			fmt.Fprintf(f, "  Comments added: %d\n", stats.CommentsAdded)
			fmt.Fprintf(f, "  Bookmarks set: %d\n", stats.BookmarksSet)
			fmt.Fprintf(f, "  LLM calls: %d\n", stats.LLMCalls)
			fmt.Fprintf(f, "  MCP calls: %d\n", stats.MCPCalls)
			fmt.Fprintf(f, "  Todos processed: %d\n", stats.TodosProcessed)
			fmt.Fprintf(f, "  Todos skipped: %d\n", stats.TodosSkipped)
			fmt.Fprintf(f, "  Todos failed: %d\n", stats.TodosFailed)
			fmt.Fprintf(f, "  Todos pending: %d\n", progress.Pending)
			fmt.Fprintf(f, "\nThinking Log:\n")
			for _, entry := range eng.GetThinkingLog().GetAll() {
				fmt.Fprintf(f, "[%s] %s: %s\n", entry.Timestamp.Format("15:04:05"), entry.Phase, entry.Summary)
				if entry.Details != "" {
					fmt.Fprintf(f, "  Details: %s\n", entry.Details)
				}
			}
			fmt.Printf("📄 Debug log written to: %s\n", logFile)
		}
	}

	if partial {
		return fmt.Errorf("investigation completed partially: %s", partialMessage)
	}
	return nil
}

func partialOutcomeMessage(todosFailed, todosPending int, limitReached bool, completionReason string) string {
	parts := make([]string, 0, 3)
	if todosFailed > 0 {
		parts = append(parts, fmt.Sprintf("%d todo(s) failed", todosFailed))
	}
	if todosPending > 0 {
		parts = append(parts, fmt.Sprintf("%d todo(s) remain pending", todosPending))
	}
	if limitReached {
		completionReason = strings.TrimSpace(completionReason)
		if completionReason == "" {
			completionReason = "a configured investigation limit was reached"
		}
		parts = append(parts, completionReason)
	}
	if len(parts) == 0 {
		return "investigation work remains incomplete"
	}
	return strings.Join(parts, "; ")
}

func getPhaseIcon(phase string) string {
	switch phase {
	case "planning":
		return "📋"
	case "querying":
		return "🔍"
	case "analyzing":
		return "🧠"
	case "deciding":
		return "⚖️"
	case "acting":
		return "✅"
	case "checking":
		return "📊"
	case "skipping":
		return "⏭️"
	case "paused":
		return "⏸️"
	case "error":
		return "❌"
	case "complete":
		return "🎉"
	default:
		return "•"
	}
}
