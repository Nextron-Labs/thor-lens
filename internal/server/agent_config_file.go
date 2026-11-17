package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/NextronSystems/thor-lens/internal/agents/config"
	"github.com/rs/zerolog/log"
)

// writeFileAtomic replaces path with data so that a crash or a failed write
// never leaves a truncated file: the data goes to a temporary file in the same
// directory, is flushed to disk, and is then renamed over path. A new file gets
// perm; an existing file keeps its permission bits. A symbolic link at path is
// written through, as an in-place write would, instead of being replaced.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}

	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	tempPath := temp.Name()
	renamed := false
	defer func() {
		_ = temp.Close()
		if !renamed {
			_ = os.Remove(tempPath)
		}
	}()

	if err := temp.Chmod(perm); err != nil {
		return fmt.Errorf("set permissions: %w", err)
	}
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("write temporary file: %w", err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("flush temporary file: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary file: %w", err)
	}
	if err := os.Rename(tempPath, path); err != nil {
		return fmt.Errorf("replace file: %w", err)
	}
	renamed = true
	return nil
}

// restrictExistingFile sets the permission bits of the file at path, or of the
// file a symbolic link at path names, to perm. A missing file is left missing.
// On Windows only the owner's write bit counts: it clears the read-only
// attribute, and who may read the file is up to its folder's access list.
func restrictExistingFile(path string, perm os.FileMode) error {
	err := os.Chmod(path, perm)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// storedConfigLoadError reports why the configuration file at path, which
// exists, cannot be loaded. It is nil for a file that loads and for a missing
// file. The settings API shows the fallback for such a file, and saving
// replaces it.
func storedConfigLoadError(path string) error {
	_, err := config.LoadConfigRaw(path)
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// backupUnreadableConfig copies an existing configuration file that fails to
// load to path+".bak" before a save replaces it, because the settings shown for
// such a file are built from defaults. The first backup is kept: an existing
// .bak is never overwritten.
func backupUnreadableConfig(path string) error {
	loadErr := storedConfigLoadError(path)
	if loadErr == nil {
		return nil
	}

	backupPath := path + ".bak"
	if _, err := os.Lstat(backupPath); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check for an existing backup: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read the unreadable config: %w", err)
	}
	if err := writeFileAtomic(backupPath, data, 0o600); err != nil {
		return fmt.Errorf("write the backup: %w", err)
	}

	log.Warn().Err(loadErr).Str("path", path).Str("backup", backupPath).
		Msg("Agent configuration could not be loaded; copied it to the backup file before replacing it")
	return nil
}
