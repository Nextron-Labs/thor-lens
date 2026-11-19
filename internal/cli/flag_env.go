package cli

import (
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// flagEnvPrefix starts the name of the environment variable of a serve flag.
const flagEnvPrefix = "THORLENS_"

// flagEnvName returns the environment variable that sets the flag name:
// THORLENS_INGEST_LISTEN for --ingest-listen.
func flagEnvName(name string) string {
	return flagEnvPrefix + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// applyFlagEnvironment gives every flag of cmd that the command line does not
// set the value of its environment variable, when that is set and not empty.
// A container is configured this way without repeating the image's command.
// The command line wins, and a value a flag refuses is a usage error that
// names the variable. A repeatable flag takes a comma-separated list.
func applyFlagEnvironment(cmd *cobra.Command) error {
	var err error
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		if err != nil || flag.Changed {
			return
		}
		name := flagEnvName(flag.Name)
		value, set := os.LookupEnv(name)
		if !set || strings.TrimSpace(value) == "" {
			return
		}
		if setErr := cmd.Flags().Set(flag.Name, strings.TrimSpace(value)); setErr != nil {
			err = usageErrorf("invalid %s for --%s: %w", name, flag.Name, setErr)
		}
	})
	return err
}
