//go:build !windows

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrDataDirLocked indicates another process currently holds the exclusive lock on the workspace data directory.
var ErrDataDirLocked = errors.New("data directory is locked by another Koda process")

// DirLock manages an exclusive OS-level kernel file lock on a data directory.
type DirLock struct {
	path string
	file *os.File
}

// AcquireDirLock attempts to acquire an exclusive non-blocking lock on dataDir via flock.
func AcquireDirLock(dataDir string) (*DirLock, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	lockPath := filepath.Join(dataDir, "koda.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}

	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, fmt.Errorf("%w at %s", ErrDataDirLocked, lockPath)
		}
		return nil, fmt.Errorf("acquire directory lock: %w", err)
	}

	return &DirLock{
		path: lockPath,
		file: f,
	}, nil
}

// Release releases the flock lock and closes the file.
func (l *DirLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
