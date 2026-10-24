package cli

import (
	"errors"
	"fmt"
	"os"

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

var debugMode bool

var rootCmd = &cobra.Command{
	Use:   "thorlens",
	Short: "THOR Lens - Forensic Timeline Viewer",
	Long: `THOR Lens is a local forensic timeline viewer for THOR v11 audit trails and
standard THOR JSON logs.

It provides:
  - Import: Transform THOR logs into normalized timeline events (Parquet)
  - Serve: Local web interface for importing, exploring and annotating events,
    MCP for AI clients, and an optional network receiver for THOR scans

Quick start:
  thorlens serve

This opens the browser-based case importer and case selection. The existing
command-line workflow remains available:
  1. thorlens import --log <audit.json> --case <name>
  2. thorlens serve --case ./cases/<name>

Exit status: 0 on success, 1 when the command fails, 2 when the command line
is wrong.`,
	// Execute prints an error itself: once, and the usage only after a flag
	// error.
	SilenceErrors: true,
	SilenceUsage:  true,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// Configure logging based on debug flag
		if debugMode {
			zerolog.SetGlobalLevel(zerolog.DebugLevel)
			log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr})
			log.Debug().Msg("Debug logging enabled")
		} else {
			zerolog.SetGlobalLevel(zerolog.InfoLevel)
			log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: "3:04PM"})
		}
		// cobra checks the required flags only after this hook. Checking them
		// here reports a missing one as a flag error.
		if err := cmd.ValidateRequiredFlags(); err != nil {
			return flagError(err)
		}
		return nil
	},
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
	rootCmd.PersistentFlags().BoolVar(&debugMode, "debug", false, "Enable debug logging")
	rootCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return flagError(err)
	})
	rootCmd.AddCommand(importCmd)
	rootCmd.AddCommand(serveCmd)
	rootCmd.Version = version.Version
}
