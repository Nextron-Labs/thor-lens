package server

import (
	"fmt"
	"path/filepath"
	"strings"
)

// ResolveRuntimePaths makes the directories of cfg absolute, so that what the
// service reads and writes does not depend on its working directory once it
// runs, and fills the ones that are not set from the data directory: cases in
// DataDir/cases and scenarios in DataDir/scenarios. An empty DataDir is the
// working directory, the layout of a service started in a repository
// checkout. Paths that are set resolve against the working directory, as any
// path on the command line does. Resolving a resolved configuration changes
// nothing.
func ResolveRuntimePaths(cfg Config) (Config, error) {
	var err error
	if cfg.DataDir, err = absolutePath("--data-dir", cfg.DataDir, "."); err != nil {
		return cfg, err
	}
	if cfg.CasesDir, err = absolutePath("--cases-dir", cfg.CasesDir, filepath.Join(cfg.DataDir, "cases")); err != nil {
		return cfg, err
	}
	if cfg.ScenarioDir, err = absolutePath("--scenario-dir", cfg.ScenarioDir, filepath.Join(cfg.DataDir, "scenarios")); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// absolutePath returns path, or fallback when path is blank, as an absolute
// path.
func absolutePath(flag, path, fallback string) (string, error) {
	if strings.TrimSpace(path) == "" {
		path = fallback
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", flag, err)
	}
	return absolute, nil
}

// AgentConfigPath returns the agent configuration file of the service:
// config/agent_config.yaml in the data directory, or in the working directory
// when cfg has none.
func (cfg Config) AgentConfigPath() string {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return getConfigPath()
	}
	return filepath.Join(cfg.DataDir, getConfigPath())
}
