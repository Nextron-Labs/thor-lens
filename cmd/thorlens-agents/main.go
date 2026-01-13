package main

import (
	"os"

	"github.com/NextronSystems/thor-lens/internal/agents/cli"
)

func main() {
	if err := cli.Execute(); err != nil {
		os.Exit(1)
	}
}
