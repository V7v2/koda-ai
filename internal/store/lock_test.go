package store

import (
	"errors"
	"testing"
)

func TestDirectoryLockingPreventsConcurrentInstances(t *testing.T) {
	dataDir := t.TempDir()

	// 1. Instance 1 acquires the lock
	st1, err := Open(dataDir)
	if err != nil {
		t.Fatalf("instance 1 open failed: %v", err)
	}

	// 2. Instance 2 attempts to open the same data directory while Instance 1 is active
	_, err = Open(dataDir)
	if err == nil {
		_ = st1.Close()
		t.Fatalf("expected error when opening already-locked dataDir, got nil")
	}
	if !errors.Is(err, ErrDataDirLocked) {
		_ = st1.Close()
		t.Fatalf("expected ErrDataDirLocked, got: %v", err)
	}

	// 3. Instance 1 closes cleanly, releasing the exclusive lock
	if err := st1.Close(); err != nil {
		t.Fatalf("instance 1 close failed: %v", err)
	}

	// 4. Instance 2 can now successfully acquire the lock
	st2, err := Open(dataDir)
	if err != nil {
		t.Fatalf("instance 2 open after release failed: %v", err)
	}
	if err := st2.Close(); err != nil {
		t.Fatalf("instance 2 close failed: %v", err)
	}
}
