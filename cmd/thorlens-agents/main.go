package main

import (
	"os"

	"github.com/NextronSystems/thor-lens/internal/agents/cli"
)

func main() {
	os.Exit(cli.ExitCode(cli.Execute()))
}
