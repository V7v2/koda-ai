//go:build windows

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const (
	errSharingViolation syscall.Errno = 32 // ERROR_SHARING_VIOLATION
	errLockViolation    syscall.Errno = 33 // ERROR_LOCK_VIOLATION
)

// ErrDataDirLocked indicates another process currently holds the exclusive lock on the workspace data directory.
var ErrDataDirLocked = errors.New("data directory is locked by another Koda process")

// DirLock manages an exclusive OS-level kernel file lock on a data directory.
type DirLock struct {
	path   string
	handle syscall.Handle
}

// AcquireDirLock attempts to acquire an exclusive lock on dataDir via Windows CreateFile with zero shareMode.
func AcquireDirLock(dataDir string) (*DirLock, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	lockPath := filepath.Join(dataDir, "koda.lock")
	pathPtr, err := syscall.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}

	// Mode 0 = exclusive: no FILE_SHARE_READ, FILE_SHARE_WRITE, or FILE_SHARE_DELETE allowed.
	h, err := syscall.CreateFile(
		pathPtr,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_ALWAYS,
		syscall.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if errors.Is(err, errSharingViolation) || errors.Is(err, errLockViolation) {
			return nil, fmt.Errorf("%w at %s", ErrDataDirLocked, lockPath)
		}
		return nil, fmt.Errorf("acquire directory lock: %w", err)
	}

	return &DirLock{
		path:   lockPath,
		handle: h,
	}, nil
}

// Release closes the file handle and releases the exclusive kernel lock.
func (l *DirLock) Release() error {
	if l == nil || l.handle == syscall.InvalidHandle {
		return nil
	}
	err := syscall.CloseHandle(l.handle)
	l.handle = syscall.InvalidHandle
	return err
}
