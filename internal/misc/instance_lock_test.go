package misc

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestInstanceLockExcludesSecondHolder proves that a second process would be
// refused while the first holds the lock, and that releasing it lets the next
// one in. Both acquires happen inside this process: the OS lock conflicts
// between separate open handles even within one process, so no second binary
// and no window is needed.
func TestInstanceLockExcludesSecondHolder(t *testing.T) {
	dir := t.TempDir()
	first, err := AcquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}

	second, err := AcquireInstanceLock(dir)
	if err == nil {
		_ = second.Close()
		_ = first.Close()
		t.Fatal("second acquire succeeded while the lock was held")
	}
	if !errors.Is(err, ErrInstanceLocked) {
		_ = first.Close()
		t.Fatalf("second acquire error = %v, want ErrInstanceLocked", err)
	}
	if second != nil {
		_ = second.Close()
	}

	if err := first.Close(); err != nil {
		t.Fatalf("release: %v", err)
	}
	// Close is idempotent: a double release must not unlock a later holder.
	if err := first.Close(); err != nil {
		t.Fatalf("second release: %v", err)
	}

	next, err := AcquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatalf("release after reacquire: %v", err)
	}
}

// TestInstanceLockPerDirectory proves the lock is scoped to one account
// directory: a second account (a different ConfigDir) can run in parallel.
func TestInstanceLockPerDirectory(t *testing.T) {
	first, err := AcquireInstanceLock(t.TempDir())
	if err != nil {
		t.Fatalf("acquire first directory: %v", err)
	}
	defer func() { _ = first.Close() }()

	second, err := AcquireInstanceLock(t.TempDir())
	if err != nil {
		t.Fatalf("acquire second directory: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("release second directory: %v", err)
	}
}

// TestInstanceLockFileIsPrivate checks the lock file is owner-only where POSIX
// modes are enforced. On Windows os.Chmod only toggles the read-only
// attribute, so the assertion is skipped there: the file is protected by the
// per-user profile ACL, not by a mode.
func TestInstanceLockFileIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not enforce POSIX permission bits")
	}
	dir := t.TempDir()
	lock, err := AcquireInstanceLock(dir)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer func() { _ = lock.Close() }()

	fi, err := os.Stat(filepath.Join(dir, instanceLockName))
	if err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != PrivateFileMode {
		t.Errorf("lock file mode = %o, want %o", perm, PrivateFileMode)
	}
}
