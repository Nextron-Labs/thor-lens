package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/logging"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

const defaultCasesDir = "./cases"

// Exit codes of thorlens besides 0.
const (
	exitFailure = 1 // the command failed
	exitUsage   = 2 // the command line is wrong
)

var (
	debugMode bool
	logLevel  string
	logFormat string
)

// logLevels are the values of --log-level.
var logLevels = map[string]zerolog.Level{
	"debug": zerolog.DebugLevel,
	"info":  zerolog.InfoLevel,
	"warn":  zerolog.WarnLevel,
	"error": zerolog.ErrorLevel,
}

var rootCmd = &cobra.Command{
	Use:   "thorlens",
	Short: "THOR Lens - Forensic Timeline Viewer",
	Long: `THOR Lens is a local forensic timeline viewer for THOR v11 audit trails and
standard THOR JSON logs.

It provides:
  - Import: Transform THOR logs into normalized timeline events (Parquet)
  - Serve: Local web interface for importing, exploring and annotating events,
    MCP for AI clients, and an optional network receiver for THOR scans
  - Info: How to reach the service: its address, the THOR call that sends a
    scan to it and the commands that connect an AI client

It runs in two modes, which follow from the options of serve:
  - Workstation: on an analyst's system, reached on 127.0.0.1 without a
    login, to import and explore THOR logs
  - Service: in a container or on a server, with the network receiver for
    THOR scans, and MCP and the web interface behind an access token

Quick start, workstation mode:
  thorlens serve

This opens the browser-based case importer and case selection. The existing
command-line workflow remains available:
  1. thorlens import --log <audit.json> --case <name>
  2. thorlens serve --case ./cases/<name>

Service mode:
  thorlens serve --bind-address 0.0.0.0 --ingest-listen 0.0.0.0:9443

Exit status: 0 on success, 1 when the command fails, 2 when the command line
is wrong.`,
	// Execute prints an error itself: once, and the usage only after a flag
	// error.
	SilenceErrors: true,
	SilenceUsage:  true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// serve reads the flags the command line leaves out from the
		// environment, the log flags included, so before logging is set up.
		if cmd == serveCmd || cmd == infoCmd {
			if err := applyFlagEnvironment(cmd); err != nil {
				return err
			}
		}
		// export-logs finds the cases of a container's service the same way.
		if cmd == exportLogsCmd {
			if err := applyFlagEnvironmentTo(cmd, "data-dir", "cases-dir"); err != nil {
				return err
			}
		}
		if err := configureLogging(); err != nil {
			return err
		}
		// cobra checks the required flags only after this hook. Checking them
		// here reports a missing one as a flag error.
		if err := cmd.ValidateRequiredFlags(); err != nil {
			return flagError(err)
		}
		return nil
	},
}

// configureLogging sets the level and format of the process log on stderr
// from --log-level and --log-format. --debug is --log-level debug, and wins
// over a --log-level given with it.
func configureLogging() error {
	level, ok := logLevels[strings.ToLower(logLevel)]
	if !ok {
		return usageErrorf("invalid --log-level %q: use debug, info, warn or error", logLevel)
	}
	if debugMode {
		level = zerolog.DebugLevel
	}
	var json bool
	switch strings.ToLower(logFormat) {
	case "console":
	case "json":
		json = true
	default:
		return usageErrorf("invalid --log-format %q: use console or json", logFormat)
	}
	zerolog.SetGlobalLevel(level)
	log.Logger = logging.New(os.Stderr, json)
	log.Debug().Msg("Debug logging enabled")
	return nil
}

// Execute runs the command line of the process. It prints an error as one line
// on stderr, followed by the command's usage after a flag error, and returns
// the exit code: 0, exitFailure when the command failed, or exitUsage when the
// command line is wrong.
func Execute() int {
	cmd, err := rootCmd.ExecuteC()
	if err == nil {
		return 0
	}
	stderr := rootCmd.ErrOrStderr()
	fmt.Fprintf(stderr, "Error: %v\n", err)
	var usage *usageError
	switch {
	case errors.As(err, &usage):
	case cmd == rootCmd:
		// The root command only selects a subcommand, so its errors, such as
		// an unknown command, are flag errors.
		usage = &usageError{err: err, showUsage: true}
	default:
		return exitFailure
	}
	if usage.showUsage {
		fmt.Fprint(stderr, cmd.UsageString())
	}
	return exitUsage
}

// usageError is a mistake in the command line. Execute exits with exitUsage
// for it and, if showUsage is set, prints the command's usage after it.
type usageError struct {
	err       error
	showUsage bool
}

func (e *usageError) Error() string { return e.err.Error() }

func (e *usageError) Unwrap() error { return e.err }

// flagError reports an error in the flags or arguments that cobra parses. The
// usage printed after it lists the valid ones.
func flagError(err error) error {
	return &usageError{err: err, showUsage: true}
}

// usageErrorf reports an invalid flag value or combination of flags.
func usageErrorf(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

// noArguments rejects arguments, which import and serve do not take. Without
// it they would ignore them, such as every file but the first of an unquoted
// --log *.jsonl.
func noArguments(hint string) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 {
			return flagError(fmt.Errorf("unexpected argument %q: %s", args[0], hint))
		}
		return nil
	}
}

func init() {
	rootCmd.PersistentFlags().BoolVar(&debugMode, "debug", false, "Enable debug logging (same as --log-level debug, and wins over another --log-level)")
	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "Lowest level logged: debug, info, warn or error")
	rootCmd.PersistentFlags().StringVar(&logFormat, "log-format", "console", "Log line format: console (colored only on a terminal) or json (one object per line); times are UTC with milliseconds")
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return flagError(err)
	})
	rootCmd.AddCommand(importCmd)
	rootCmd.AddCommand(serveCmd)
	rootCmd.AddCommand(infoCmd)
	rootCmd.AddCommand(exportLogsCmd)
	rootCmd.Version = version.Version
}
