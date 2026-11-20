package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/NextronSystems/thor-lens/internal/ingest"
	"github.com/NextronSystems/thor-lens/internal/server"
	"github.com/spf13/cobra"
)

var infoCmd = &cobra.Command{
	Use:   "info",
	Short: "Show how to reach the service: addresses, THOR and MCP commands",
	Long: `Info prints the start output of serve again: the address of the web
interface, how a THOR log gets in, and the commands that connect an AI client.
It takes the options of serve, from the command line and from THORLENS_<OPTION>
in the environment, and describes the service that these options start. Give
it the options the service was started with; in a container they are in the
environment already.

Info starts nothing and writes nothing. It asks the service on this system
whether it runs, whether a case is open and whether the receiver listens, and
says so. Like serve, it shows the access token only on a terminal; elsewhere
it names the file that keeps it.`,
	Example: `  thorlens info
  thorlens info --port 9090 --data-dir /srv/thorlens
  docker exec thor-lens thorlens info
  docker exec -t thor-lens thorlens info`,
	Args: noArguments("info takes the options of serve"),
	RunE: runInfo,
}

func init() {
	addServeFlags(infoCmd)
}

// infoProbeTimeout bounds the question to the service on this system.
const infoProbeTimeout = 2 * time.Second

func runInfo(cmd *cobra.Command, args []string) error {
	cfg, err := server.ResolveRuntimePaths(buildServerConfig())
	if err != nil {
		return err
	}
	cfg, err = server.ApplyReceiverDefaults(cfg)
	if err != nil {
		return err
	}
	if err := validateServeConfig(cfg); err != nil {
		return err
	}
	if cfg, err = server.InspectAccess(cfg); err != nil {
		return &usageError{err: err}
	}

	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	state := serviceState{described: true}
	if !cfg.MCPStdio {
		parent := cmd.Context()
		if parent == nil {
			parent = context.Background()
		}
		ctx, cancel := context.WithTimeout(parent, infoProbeTimeout)
		defer cancel()
		state = describedServiceState(server.ReadHealth(ctx, cfg))
	}
	printServiceOutput(stdout, stderr, cfg, state, detectStartEnvironment(stdout))
	return nil
}

// describedServiceState is the serviceState that info shows for the answer of
// the service on this system, or for none.
func describedServiceState(health server.Health, err error) serviceState {
	state := serviceState{described: true}
	if err != nil {
		return state
	}
	state.running, state.caseOpen, state.version = true, health.CaseActive, health.Version
	if receiver := health.Receiver; receiver != nil {
		listening := receiver.Lifecycle == string(ingest.LifecycleOpen) && receiver.Transport != string(ingest.TransportClosed)
		state.receiver = &server.ReceiverStart{Listening: listening}
		if !listening {
			state.receiver.Reason = fmt.Sprintf("its session is %s; see Operations in the web interface", receiver.Lifecycle)
		}
	}
	return state
}
