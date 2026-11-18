package cli

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/NextronSystems/thor-lens/internal/server"
)

// newFlagEnvCommand is a command with one flag of each kind serve has.
func newFlagEnvCommand(args ...string) (*cobra.Command, error) {
	cmd := &cobra.Command{Use: "serve"}
	cmd.Flags().String("bind-address", "127.0.0.1", "")
	cmd.Flags().Int("port", 8080, "")
	cmd.Flags().Bool("no-auth", false, "")
	cmd.Flags().StringSlice("ingest-allow-cidr", nil, "")
	return cmd, cmd.ParseFlags(args)
}

func TestApplyFlagEnvironmentSetsTheFlagsTheCommandLineLeavesOut(t *testing.T) {
	t.Setenv("THORLENS_BIND_ADDRESS", " 0.0.0.0 ")
	t.Setenv("THORLENS_PORT", "9090")
	t.Setenv("THORLENS_NO_AUTH", "true")
	t.Setenv("THORLENS_INGEST_ALLOW_CIDR", "10.0.0.0/8,192.168.0.0/16")

	cmd, err := newFlagEnvCommand("--port", "7070")
	if err != nil {
		t.Fatal(err)
	}
	if err := applyFlagEnvironment(cmd); err != nil {
		t.Fatalf("applyFlagEnvironment() error = %v", err)
	}
	bind, _ := cmd.Flags().GetString("bind-address")
	port, _ := cmd.Flags().GetInt("port")
	noAuth, _ := cmd.Flags().GetBool("no-auth")
	cidrs, _ := cmd.Flags().GetStringSlice("ingest-allow-cidr")
	if bind != "0.0.0.0" || !noAuth || !reflect.DeepEqual(cidrs, []string{"10.0.0.0/8", "192.168.0.0/16"}) {
		t.Errorf("flags from the environment = %q %v %v", bind, noAuth, cidrs)
	}
	if port != 7070 {
		t.Errorf("--port = %d, want the command line's 7070 over the environment's 9090", port)
	}
}

func TestApplyFlagEnvironmentIgnoresEmptyVariablesAndRefusesBadValues(t *testing.T) {
	t.Setenv("THORLENS_BIND_ADDRESS", "  ")
	cmd, _ := newFlagEnvCommand()
	if err := applyFlagEnvironment(cmd); err != nil {
		t.Fatalf("applyFlagEnvironment() error = %v", err)
	}
	if bind, _ := cmd.Flags().GetString("bind-address"); bind != "127.0.0.1" {
		t.Errorf("--bind-address with an empty variable = %q, want the default", bind)
	}

	t.Setenv("THORLENS_PORT", "eighty")
	cmd, _ = newFlagEnvCommand()
	err := applyFlagEnvironment(cmd)
	var usage *usageError
	if !errors.As(err, &usage) || !strings.Contains(err.Error(), "THORLENS_PORT") || !strings.Contains(err.Error(), "--port") {
		t.Fatalf("applyFlagEnvironment() error = %v, want a usage error that names THORLENS_PORT and --port", err)
	}
}

// The access token and the build version have variables of their own, which
// no serve flag may take over.
func TestServeFlagEnvironmentNamesAreFree(t *testing.T) {
	names := map[string]string{}
	for _, name := range []string{"bind-address", "data-dir", "ingest-listen", "ingest-sender-address", "auth-token-file", "port"} {
		if serveCmd.Flags().Lookup(name) == nil {
			t.Errorf("serve has no --%s flag", name)
		}
	}
	serveCmd.Flags().VisitAll(func(flag *pflag.Flag) {
		env := flagEnvName(flag.Name)
		if env == server.AccessTokenEnv || env == "THORLENS_VERSION" {
			t.Errorf("--%s would be set by %s, which has another meaning", flag.Name, env)
		}
		if other, taken := names[env]; taken {
			t.Errorf("--%s and --%s share %s", flag.Name, other, env)
		}
		names[env] = flag.Name
	})
	if got := flagEnvName("ingest-sender-address"); got != "THORLENS_INGEST_SENDER_ADDRESS" {
		t.Errorf("flagEnvName() = %q", got)
	}
}
