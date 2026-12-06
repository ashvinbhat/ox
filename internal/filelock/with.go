package filelock

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// With runs fn holding an exclusive lock on the file at path, across
// processes: ox serve, the hooks and the CLI read, change and write the
// same store one at a time. The lock file is made if it isn't there; the
// lock goes when fn returns or the process dies.
func With(path string, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return fmt.Errorf("open lock: %w", err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}
