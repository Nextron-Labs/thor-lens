package main

import (
	"os"

	"github.com/NextronSystems/thor-lens/internal/cli"
	"github.com/NextronSystems/thor-lens/internal/logging"
	"github.com/rs/zerolog/log"
)

func main() {
	// The log until the command line has been read; see --log-format.
	log.Logger = logging.New(os.Stderr, false)

	os.Exit(cli.Execute())
}
