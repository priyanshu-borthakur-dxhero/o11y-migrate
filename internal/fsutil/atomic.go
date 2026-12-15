// Package fsutil has small filesystem helpers.
package fsutil

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// WriteFileAtomic writes data to path by creating a temp file in the same
// directory and renaming it over the target. Readers never see a partial file.
// os.Rename replaces an existing file on Windows (MoveFileEx with
// MOVEFILE_REPLACE_EXISTING), but can fail transiently when antivirus or
// OneDrive holds the target open, so the rename is retried briefly.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) (err error) {
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("atomic write: mkdir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("atomic write: create temp: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(data); err != nil {
		return fmt.Errorf("atomic write: write: %w", err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("atomic write: sync: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("atomic write: close: %w", err)
	}
	if err = os.Chmod(tmpName, perm); err != nil {
		return fmt.Errorf("atomic write: chmod: %w", err)
	}
	for i := 0; i < 10; i++ {
		if err = os.Rename(tmpName, path); err == nil {
			return nil
		}
		time.Sleep(time.Duration(i+1) * 20 * time.Millisecond)
	}
	return fmt.Errorf("atomic write: rename to %s: %w", path, err)
}
