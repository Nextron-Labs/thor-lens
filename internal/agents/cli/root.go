package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/NextronSystems/thor-lens/internal/logging"
	"github.com/NextronSystems/thor-lens/internal/version"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "thorlens-agents",
	Short: "THOR Lens Agents - Execute investigation scenarios",
	Long: `THOR Lens Agents executes investigation scenarios defined in YAML against a running THOR Lens MCP server.

Scenarios can query events, analyze them with LLMs, and apply tags/comments/bookmarks to aid analysts.

Workflow:
  1. Start THOR Lens server: thorlens serve --case ./cases/<name> --port 8080
  2. Run scenario: thorlens-agents run --server http://127.0.0.1:8080/mcp --scenario ./scenarios/built-in/top-score-neighborhood.yaml
  3. View results in web UI

Exit status, as for thorlens: 0 on success, 1 when the command fails (a
scenario does not validate, a run fails), 2 when the command line is wrong. An
interrupted run exits with 130 (Ctrl-C) or 143 (SIGTERM).`,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		// run defines its own --debug (verbose output plus a debug log file).
		// Honor it, or the --debug of any command added later, for the log
		// level too; commands without the flag log warnings and errors only.
		debug, _ := cmd.Flags().GetBool("debug")
		configureLogging(cmd.ErrOrStderr(), debug)
		return silenceUsageOnceFlagsAreValid(cmd)
	},
}

// Exit codes of thorlens-agents besides 0, the same as thorlens's.
const (
	exitFailure = 1 // the command failed
	exitUsage   = 2 // the command line is wrong
)

// Execute runs the command line. The root command only selects a subcommand,
// so its errors, such as an unknown command, are mistakes in the command line.
func Execute() error {
	cmd, err := rootCmd.ExecuteC()
	var exit *exitError
	if err != nil && cmd == rootCmd && !errors.As(err, &exit) {
		var usage *usageError
		if !errors.As(err, &usage) {
			return &usageError{err: err}
		}
	}
	return err
}

// usageError is a mistake in the command line: an unknown command or flag, a
// missing flag or an invalid flag value. Cobra prints it like any error.
type usageError struct {
	err error
}

func (e *usageError) Error() string { return e.err.Error() }
func (e *usageError) Unwrap() error { return e.err }

// usageErrorf reports an invalid flag value or combination of flags.
func usageErrorf(format string, args ...any) error {
	return &usageError{err: fmt.Errorf(format, args...)}
}

// exitError is a command error with its own exit status. The command has
// already reported it, so cobra does not print it again.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// exitWith ends cmd with exit status code for err, which the command has
// already reported in its own words.
func exitWith(cmd *cobra.Command, code int, err error) error {
	cmd.SilenceErrors = true
	return &exitError{code: code, err: err}
}

// ExitCode returns the process exit status for an error Execute returned: 0
// for none, the command's own status (run: 130 or 143 when interrupted),
// exitUsage for a mistake in the command line, and exitFailure for any other
// error.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var exit *exitError
	if errors.As(err, &exit) {
		return exit.code
	}
	var usage *usageError
	if errors.As(err, &usage) {
		return exitUsage
	}
	return exitFailure
}

// silenceUsageOnceFlagsAreValid keeps cobra's usage text for command-line
// mistakes (unknown flag, missing required flag) but drops it for errors the
// command itself returns: after "failed to load scenario: ..." the flag list
// only buries the message. Cobra checks required flags after the persistent
// pre-run hook, so those checks run here first.
func silenceUsageOnceFlagsAreValid(cmd *cobra.Command) error {
	if err := cmd.ValidateRequiredFlags(); err != nil {
		return &usageError{err: err}
	}
	if err := cmd.ValidateFlagGroups(); err != nil {
		return &usageError{err: err}
	}
	cmd.SilenceUsage = true
	return nil
}

// configureLogging sets zerolog's process-wide level and output. Left alone,
// zerolog logs everything down to trace level as JSON, which put the request
// and response of every MCP tool call on the terminal.
func configureLogging(out io.Writer, debug bool) {
	level := zerolog.WarnLevel
	if debug {
		level = zerolog.DebugLevel
	}
	zerolog.SetGlobalLevel(level)
	log.Logger = logging.New(out, false)
	log.Debug().Msg("Debug logging enabled")
}

func init() {
	// An unknown flag or a flag value of the wrong type.
	rootCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return &usageError{err: err}
	})
	rootCmd.AddCommand(validateCmd)
	rootCmd.AddCommand(listCmd)
	rootCmd.AddCommand(runCmd)
	rootCmd.Version = version.Version
}
