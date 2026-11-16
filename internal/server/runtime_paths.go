package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NextronSystems/thor-lens/internal/storage"
)

// ResolveRuntimePaths makes the directories of cfg absolute, so that what the
// service reads and writes does not depend on its working directory once it
// runs, and fills the ones that are not set from the data directory: cases in
// DataDir/cases and scenarios in DataDir/scenarios. An empty DataDir is the
// working directory, the layout of a service started in a repository
// checkout. The query engines spill below the operating system's temporary
// directory unless QueryTempDir names another. Paths that are set resolve
// against the working directory, as any path on the command line does.
// Resolving a resolved configuration changes nothing.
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
	if cfg.QueryTempDir, err = absolutePath("--query-temp-dir", cfg.QueryTempDir, os.TempDir()); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// QueryOptions returns the resources each query engine of the service may use.
func (cfg Config) QueryOptions() storage.DuckDBOptions {
	return storage.DuckDBOptions{MemoryLimitMiB: cfg.QueryMemoryMiB, TempDir: cfg.QueryTempDir}
}

// queryOptions returns the query resources of the service of s; a receiver
// without one uses the defaults.
func (s *ingestionService) queryOptions() storage.DuckDBOptions {
	if s.host == nil {
		return storage.DuckDBOptions{}
	}
	return s.host.cfg.QueryOptions()
}

// QueryMemoryLimitMiB returns the memory limit of each query engine in MiB,
// or 0 when DuckDB's own default applies.
func (cfg Config) QueryMemoryLimitMiB() int64 {
	if cfg.QueryMemoryMiB > 0 {
		return cfg.QueryMemoryMiB
	}
	return storage.DefaultQueryMemoryMiB()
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
