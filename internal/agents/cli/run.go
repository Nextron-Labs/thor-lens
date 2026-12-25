package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/NextronSystems/thor-lens/internal/agents/engine"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	agentruntime "github.com/NextronSystems/thor-lens/internal/agents/runtime"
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
	runMaxActions int
)

func init() {
	runCmd.Flags().StringVar(&runServer, "server", "http://127.0.0.1:8080/mcp", "MCP server URL; a service that asks for an access token gets it from the environment variable "+mcpclient.AuthTokenEnv)
	runCmd.Flags().StringVar(&runConfig, "config", "", "Path to agent config YAML (default: ./config/agent_config.yaml)")
	runCmd.Flags().StringVar(&runScenario, "scenario", "", "Path to scenario YAML file (required)")
	runCmd.Flags().BoolVar(&runDryRun, "dry-run", false, "Run the investigation without applying annotations")
	runCmd.Flags().BoolVar(&runDebug, "debug", false, "Enable verbose debug output and write agent-debug-<time>.log to the working directory")
	runCmd.Flags().IntVar(&runMaxActions, "max-actions", 0, "Override max total actions limit (0 = use scenario default)")

	// --allow-cloud used to approve a transfer of evidence to a cloud provider.
	// Providers no longer need approval: the flag is accepted so existing
	// scripts keep working, is hidden from help, and has no effect.
	runCmd.Flags().Bool("allow-cloud", false, "Deprecated and ignored")
	_ = runCmd.Flags().MarkDeprecated("allow-cloud", "cloud providers no longer require explicit approval; the flag is ignored")

	runCmd.MarkFlagRequired("scenario")
}

// normalizeRunServer rejects a --server value that is not an http(s) URL and
// maps the legacy spellings (a bare host, /sse) to the /mcp endpoint, so the
// run header and the client agree on the URL that is really used.
func normalizeRunServer(cmd *cobra.Command, args []string) error {
	server, err := mcpclient.NormalizeURL(runServer)
	if err != nil {
		return usageErrorf("invalid --server: %w", err)
	}
	runServer = server
	return nil
}

func runExecute(cmd *cobra.Command, args []string) error {
	startTime := time.Now()

	// Load and check what the run needs before printing anything, so that a
	// mistake is reported on its own.
	cfg, err := loadRunConfig()
	if err != nil {
		return err
	}
	sc, err := loadRunScenario()
	if err != nil {
		return err
	}
	printRunHeader()
	warnAboutProviders(cfg)
	printRunScenario(sc)
	printRunTarget()

	ctx, interrupted, stopSignals := notifyInterrupt(cmd.ErrOrStderr())
	defer stopSignals()
	eng, run, err := newRunEngine(ctx, cfg, sc)
	if err != nil {
		if sig := interrupted(); sig != nil {
			return interruptedError(cmd, sig)
		}
		return err
	}
	err = runEngine(ctx, eng, sc, run.id)
	run.end()

	fmt.Println()

	sig := interrupted()
	if err != nil && sig == nil {
		// Cobra prints the returned error once, on stderr.
		return fmt.Errorf("investigation failed: %w", err)
	}

	report := reportRun(eng, run.id, sc.ID, time.Since(startTime))
	report.interrupted = sig != nil
	printRunSummary(report)
	if runDebug {
		// The run itself ended, so a log that cannot be written is only
		// reported.
		if logFile, err := writeDebugLog(report, eng.GetThinkingLog().GetAll()); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: debug log not written: %v\n", err)
		} else {
			fmt.Printf("📄 Debug log written to: %s\n", logFile)
		}
	}

	if sig != nil {
		return interruptedError(cmd, sig)
	}
	if report.partial {
		return fmt.Errorf("investigation completed partially: %s", report.partialMessage)
	}
	return nil
}

// notifyInterrupt returns a context that the first SIGINT or SIGTERM cancels,
// so the run stops and ends its registration; a second signal ends the
// process at once. interrupted returns the first signal, or nil; stop
// releases the signals.
func notifyInterrupt(stderr io.Writer) (ctx context.Context, interrupted func() os.Signal, stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	signals := make(chan os.Signal, 2)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	received := make(chan os.Signal, 1)
	done := make(chan struct{})
	go func() {
		select {
		case sig := <-signals:
			received <- sig
			fmt.Fprintf(stderr, "\nInterrupted (%v): stopping the run; send the signal again to exit at once\n", sig)
			cancel()
		case <-done:
			return
		}
		select {
		case sig := <-signals:
			os.Exit(signalExitCode(sig))
		case <-done:
		}
	}()
	var first os.Signal
	interrupted = func() os.Signal {
		if first == nil && ctx.Err() != nil {
			first = <-received
		}
		return first
	}
	stop = func() {
		signal.Stop(signals)
		close(done)
		cancel()
	}
	return ctx, interrupted, stop
}

// signalExitCode is the exit status of a process ended by sig: 128 plus the
// signal's number, as a shell reports it.
func signalExitCode(sig os.Signal) int {
	if number, ok := sig.(syscall.Signal); ok {
		return 128 + int(number)
	}
	return 130
}

// interruptedError ends the command with the exit status of sig.
func interruptedError(cmd *cobra.Command, sig os.Signal) error {
	err := fmt.Errorf("investigation interrupted (%v)", sig)
	fmt.Fprintf(cmd.ErrOrStderr(), "Error: %v\n", err)
	return exitWith(cmd, signalExitCode(sig), err)
}

// cliRun is the identity of a run. The server registers a run that changes
// annotations (begin_agent_run) and gives it its ID and the token that its
// MCP calls carry, so that its annotations are attributed to it; a dry run
// changes none and has a local ID.
type cliRun struct {
	id, token string
	client    *mcpclient.Client
}

func registerRun(ctx context.Context, scenarioID string) (cliRun, error) {
	if runDryRun {
		return cliRun{id: fmt.Sprintf("cli-run-%d", time.Now().UnixNano())}, nil
	}
	client := mcpclient.NewClient(runServer)
	client.SetAuthToken(os.Getenv(mcpclient.AuthTokenEnv))
	raw, err := client.CallTool(ctx, "begin_agent_run", map[string]interface{}{"scenario_id": scenarioID})
	if err != nil {
		return cliRun{}, fmt.Errorf("failed to register the run with the MCP server: %w", err)
	}
	var registration struct {
		RunID    string `json:"run_id"`
		RunToken string `json:"run_token"`
	}
	if err := json.Unmarshal(raw, &registration); err != nil || registration.RunID == "" || registration.RunToken == "" {
		return cliRun{}, fmt.Errorf("failed to register the run with the MCP server: begin_agent_run answered without a run ID and token")
	}
	client.SetRunToken(registration.RunToken)
	return cliRun{id: registration.RunID, token: registration.RunToken, client: client}, nil
}

// end ends the run's registration, so that nothing more can be attributed to
// it. A failure is only reported: the registration then expires 30 minutes
// after the run's last call.
func (r cliRun) end() {
	if r.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := r.client.CallTool(ctx, "end_agent_run", map[string]interface{}{"run_id": r.id}); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: the registration of run %s was not ended (%v); it expires 30 minutes after the run's last call\n", r.id, err)
	}
}

// debug prints a debug line to stdout when --debug is set.
func debug(format string, args ...interface{}) {
	if runDebug {
		fmt.Printf("[DEBUG %s] "+format+"\n", append([]interface{}{time.Now().Format("15:04:05")}, args...)...)
	}
}

func printRunHeader() {
	fmt.Println()
	fmt.Println("╔══════════════════════════════════════════════════════════════╗")
	fmt.Println("║  THOR Lens Agent - Scenario Execution                        ║")
	fmt.Println("╚══════════════════════════════════════════════════════════════╝")
	fmt.Println()

	debug("Server: %s", runServer)
	debug("Scenario: %s", runScenario)
	debug("Config: %s", runConfig)
	debug("Dry run: %v", runDryRun)
	debug("Max actions: %d", runMaxActions)
}

// loadRunConfig loads --config, or ./config/agent_config.yaml when it is not
// set; without that file the run uses the built-in defaults. A default file
// that exists but does not load stops the run, as --config does.
func loadRunConfig() (*agentconfig.Config, error) {
	var cfg *agentconfig.Config
	var err error
	if runConfig != "" {
		debug("Loading config from: %s", runConfig)
		cfg, err = agentconfig.LoadConfig(runConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to load config: %w", err)
		}
	} else {
		defaultConfigPath := filepath.Join("config", "agent_config.yaml")
		debug("Trying default config path: %s", defaultConfigPath)
		cfg, err = agentconfig.LoadConfig(defaultConfigPath)
		if errors.Is(err, fs.ErrNotExist) {
			debug("No config found, using defaults")
			cfg = &agentconfig.Config{}
			agentconfig.ApplyDefaults(cfg)
		} else if err != nil {
			return nil, fmt.Errorf("failed to load config: %s: %w", defaultConfigPath, err)
		}
	}

	debug("Config loaded - OpenAI enabled: %v, Model: %s", cfg.Providers.OpenAI.Enabled, cfg.Providers.OpenAI.Model)
	return cfg, nil
}

func warnAboutProviders(cfg *agentconfig.Config) {
	if !cfg.Providers.OpenAI.Enabled && !cfg.Providers.Anthropic.Enabled &&
		!cfg.Providers.OpenRouter.Enabled && !cfg.Providers.Ollama.Enabled &&
		!cfg.Providers.OpenAICompatible.Enabled {
		fmt.Println("⚠️  WARNING: No LLM provider enabled!")
		fmt.Println("   Configure an LLM in ./config/agent_config.yaml or pass --config")
		fmt.Println()
	}

	if cfg.Providers.OpenAI.Enabled && cfg.Providers.OpenAI.APIKey == "" {
		fmt.Println("⚠️  WARNING: OpenAI enabled but no API key configured!")
		fmt.Println()
	}
}

// loadRunScenario loads and validates --scenario. Only mission-based scenarios
// run.
func loadRunScenario() (*scenario.Scenario, error) {
	sc, err := scenario.LoadScenario(runScenario)
	if err != nil {
		return nil, fmt.Errorf("failed to load scenario: %w", err)
	}

	// Validate scenario
	if err := sc.Validate(); err != nil {
		return nil, fmt.Errorf("scenario validation failed: %w", err)
	}

	// Check scenario type
	hasMission := sc.Mission != ""
	hasSteps := len(sc.Steps) > 0

	debug("Scenario loaded - has_mission: %v, has_steps: %v", hasMission, hasSteps)

	if !hasMission && hasSteps {
		return nil, fmt.Errorf("step-based scenarios are not implemented; use a mission-based scenario")
	}
	// Such a scenario names no search of its own: THOR Lens derives them from
	// an event of the open case, which this command cannot read.
	if sc.EventInvestigation != nil {
		return nil, fmt.Errorf("scenario %q starts from an event: start it with Investigate in the details of an event in THOR Lens", sc.ID)
	}
	if err := agentruntime.ValidateLimits(sc, runMaxActions, "--max-actions"); err != nil {
		return nil, err
	}
	return sc, nil
}

// printRunScenario prints what the scenario is about.
func printRunScenario(sc *scenario.Scenario) {
	fmt.Printf("📋 Loading scenario: %s\n", runScenario)
	fmt.Printf("   ├─ ID: %s\n", sc.ID)
	fmt.Printf("   ├─ Name: %s\n", sc.Name)
	fmt.Printf("   ├─ Version: %s\n", sc.Version)
	if sc.Mission != "" {
		printMission(sc)
	}
	fmt.Printf("   └─ Description: %s\n", sc.Description)
	fmt.Println()
}

func printMission(sc *scenario.Scenario) {
	fmt.Printf("   ├─ Type: Mission-based (dynamic planning)\n")
	fmt.Printf("   ├─ Goals: %d\n", len(sc.Goals))
	for i, g := range sc.Goals {
		fmt.Printf("   │   [%d] %s\n", i+1, g.Description)
	}
	if sc.Limits != nil {
		fmt.Printf("   ├─ Limits:\n")
		var limits []string
		if sc.Limits.MaxRuntime != "" {
			limits = append(limits, "Max runtime: "+sc.Limits.MaxRuntime)
		}
		if sc.Limits.MaxLLMCalls > 0 {
			limits = append(limits, fmt.Sprintf("Max LLM calls: %d", sc.Limits.MaxLLMCalls))
		}
		if sc.Limits.MaxLLMTokens > 0 {
			limits = append(limits, fmt.Sprintf("Max LLM tokens: %d", sc.Limits.MaxLLMTokens))
		}
		for i, limit := range limits {
			branch := "├─"
			if i == len(limits)-1 {
				branch = "└─"
			}
			fmt.Printf("   │   %s %s\n", branch, limit)
		}
	}
	fmt.Println("   │")
	fmt.Println("   ├─ Mission:")
	for _, line := range strings.Split(strings.TrimSpace(sc.Mission), "\n") {
		fmt.Printf("   │   %s\n", line)
	}
}

func printRunTarget() {
	// Check MCP server connectivity
	fmt.Printf("🔌 MCP Server: %s\n", runServer)
	fmt.Println()

	// Dry-run still performs read-only investigation and LLM analysis.
	if runDryRun {
		fmt.Println("🔍 DRY RUN MODE - annotations will not be changed")
		fmt.Println()
		return
	}

	// The assessment store is deliberately not reachable over MCP, which is
	// all the CLI has (see docs/agents/scenarios.md).
	fmt.Println("ℹ️  CLI runs do not store structured AI assessments (the verdicts Case review")
	fmt.Println("   uses). Start the run from Agent Management to keep them.")
	fmt.Println()
}

// newRunEngine creates the engine for a run of sc with the shared run setup:
// the configured provider and the scenario's budget, --max-actions applied.
// Once those are settled it registers the run (registerRun); the run must end
// its registration.
func newRunEngine(ctx context.Context, cfg *agentconfig.Config, sc *scenario.Scenario) (*engine.Engine, cliRun, error) {
	// Create engine config
	debug("Creating engine configuration...")

	provider, err := agentruntime.ResolveProvider(cfg)
	if err != nil {
		return nil, cliRun{}, err
	}
	debug("Using %s provider, model: %s", provider.Name(), provider.Config.Model)

	limits := agentruntime.ResolveLimits(sc, runMaxActions)
	debug("Engine limits: maxRuntime=%v, maxLLMCalls=%d, maxLLMTokens=%d, maxActions=%d, maxTodos=%d, maxSteps=%d, maxDepth=%d, patternThreshold=%d",
		limits.MaxRuntime, limits.MaxLLMCalls, limits.MaxLLMTokens, limits.MaxActions, limits.MaxTodos, limits.MaxSteps, limits.MaxDepth, limits.PatternThreshold)

	run, err := registerRun(ctx, sc.ID)
	if err != nil {
		return nil, cliRun{}, err
	}

	// No AssessmentRecorder: the assessment store is not reachable over MCP.
	engineCfg := agentruntime.BuildEngineConfig(cfg, provider, limits, agentruntime.EngineOptions{
		MCPServerURL: runServer,
		MCPAuthToken: os.Getenv(mcpclient.AuthTokenEnv),
		RunToken:     run.token,
		DryRun:       runDryRun,
		Debug:        runDebug,
	})

	// Create engine
	fmt.Println("🚀 Starting investigation engine...")
	fmt.Println()

	eng, err := engine.NewEngine(engineCfg)
	if err != nil {
		run.end()
		return nil, cliRun{}, fmt.Errorf("failed to create engine: %w", err)
	}
	return eng, run, nil
}

// runEngine runs sc as run runID to its end, or until ctx is cancelled,
// printing the engine's thinking entries as they arrive.
func runEngine(ctx context.Context, eng *engine.Engine, sc *scenario.Scenario, runID string) error {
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

	stopThinking := printThinking(eng.GetThinkingLog())

	// Run the engine
	err := eng.Run(ctx, sc, runID)

	// Run has returned, so no entry is added any more.
	stopThinking()
	return err
}

// printThinking prints the entries added to thinking from now on, as they
// arrive. The returned function stops it after every entry added so far has
// been printed, so nothing printed afterwards can come before them and none
// is lost when the process exits.
func printThinking(thinking *engine.ThinkingLog) (stop func()) {
	id, entries := thinking.Subscribe()
	printed := make(chan struct{})
	go func() {
		defer close(printed)
		for entry := range entries {
			phaseIcon := getPhaseIcon(string(entry.Phase))
			fmt.Printf("%s [%s] %s\n", phaseIcon, entry.Phase, entry.Summary)
			if entry.Details != "" && runDebug {
				fmt.Printf("   └─ %s\n", entry.Details)
			}
		}
	}()
	return func() {
		// Unsubscribing closes entries; the printer still receives what is
		// buffered in it and then stops.
		thinking.Unsubscribe(id)
		<-printed
	}
}

// runReport is what the summary and the debug log show about a finished run.
type runReport struct {
	runID          string
	scenarioID     string
	stats          engine.ExecutionStats
	pending        int
	partial        bool
	partialMessage string
	// interrupted: a signal stopped the run.
	interrupted bool
	elapsed     time.Duration
}

func reportRun(eng *engine.Engine, runID, scenarioID string, elapsed time.Duration) runReport {
	stats := eng.GetState().GetStats()
	progress := eng.GetProgress()
	return runReport{
		runID:          runID,
		scenarioID:     scenarioID,
		stats:          stats,
		pending:        progress.Pending,
		partial:        eng.HasIncompleteWork() || eng.LimitReached(),
		partialMessage: partialOutcomeMessage(stats.TodosFailed, progress.Pending, eng.LimitReached(), eng.CompletionReason()),
		elapsed:        elapsed,
	}
}

func printRunSummary(report runReport) {
	stats := report.stats
	fmt.Println("╔══════════════════════════════════════════════════════════════╗")
	if report.interrupted {
		fmt.Println("║  Investigation Interrupted                                   ║")
	} else if report.partial {
		fmt.Println("║  Investigation Partial                                       ║")
	} else {
		fmt.Println("║  Investigation Complete                                      ║")
	}
	fmt.Println("╚══════════════════════════════════════════════════════════════╝")
	fmt.Println()
	if report.partial {
		fmt.Printf("⚠️  %s\n\n", report.partialMessage)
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
	fmt.Printf("   └─ Todos pending:    %d\n", report.pending)
	fmt.Println()
	fmt.Printf("⏱️  Duration: %v\n", report.elapsed.Round(time.Millisecond))
	fmt.Println()
}

// writeDebugLog writes the run's statistics and thinking log to
// agent-debug-<time>.log in the working directory and returns the file name.
func writeDebugLog(report runReport, thinking []engine.ThinkingEntry) (string, error) {
	stats := report.stats
	logFile := fmt.Sprintf("agent-debug-%s.log", time.Now().Format("20060102-150405"))
	f := &strings.Builder{}
	fmt.Fprintf(f, "THOR Lens Agent Debug Log\n")
	fmt.Fprintf(f, "========================\n")
	fmt.Fprintf(f, "Time: %s\n", time.Now().Format(time.RFC3339))
	fmt.Fprintf(f, "Run ID: %s\n", report.runID)
	fmt.Fprintf(f, "Server: %s\n", runServer)
	fmt.Fprintf(f, "Scenario: %s\n", runScenario)
	fmt.Fprintf(f, "Scenario ID: %s\n", report.scenarioID)
	fmt.Fprintf(f, "Duration: %v\n", report.elapsed)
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
	fmt.Fprintf(f, "  Todos pending: %d\n", report.pending)
	fmt.Fprintf(f, "\nThinking Log:\n")
	for _, entry := range thinking {
		fmt.Fprintf(f, "[%s] %s: %s\n", entry.Timestamp.Format("15:04:05"), entry.Phase, entry.Summary)
		if entry.Details != "" {
			fmt.Fprintf(f, "  Details: %s\n", entry.Details)
		}
	}
	// One write reports every failure, a full disk included. The log holds
	// evidence as the model saw it, so only the user may read it.
	if err := os.WriteFile(logFile, []byte(f.String()), 0o600); err != nil {
		return "", err
	}
	return logFile, nil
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
