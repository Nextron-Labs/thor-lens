package server

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/scenarios"
	"github.com/rs/zerolog/log"
)

// seedBuiltInScenarios writes each built-in scenario of this build that is
// missing from scenarioDir, at the path it has below it (built-in/<name>.yaml),
// and returns how many it wrote. It never replaces a file that is there, since
// an analyst may have edited it; one whose content differs from this build's
// is kept and logged. The first file that cannot be written ends the seeding
// with its error: the service then lists the scenarios that are there.
func seedBuiltInScenarios(scenarioDir string) (int, error) {
	written := 0
	err := fs.WalkDir(scenarios.BuiltIn, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := scenarios.BuiltIn.ReadFile(name)
		if err != nil {
			return err
		}
		path := filepath.Join(scenarioDir, filepath.FromSlash(name))
		existing, err := os.ReadFile(path)
		switch {
		case err == nil:
			if !bytes.Equal(existing, content) {
				log.Info().Str("path", path).
					Msg("Kept a built-in scenario that differs from this build's: it was edited or comes from another version")
			}
			return nil
		case !errors.Is(err, fs.ErrNotExist):
			log.Warn().Err(err).Str("path", path).Msg("Could not read a built-in scenario; it is left as it is")
			return nil
		}
		if err := createNewFile(path, content); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return nil // a dangling link, or a file written meanwhile
			}
			return fmt.Errorf("write built-in scenario %s: %w", path, err)
		}
		written++
		return nil
	})
	return written, err
}

// createNewFile writes data to path, which must not exist, with the
// directories above it. A file that cannot be written completely is removed,
// so that the next start writes it again.
func createNewFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}
