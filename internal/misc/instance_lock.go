package misc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mattn/go-sqlite3"
)

// instanceLockName is the file inside the account directory that every
// process contends on. It is never deleted: a lock is only meaningful while
// all instances open the same inode, and the OS releases the lock itself.
const instanceLockName = "instance.lock"

// ErrInstanceLocked reports that another process already holds the per-user
// account lock, so the account storage is in use.
var ErrInstanceLocked = errors.New("another " + AppName + " instance is already running for this user")

// InstanceLock is an exclusive, OS-owned lock on the per-user account
// directory. It is held for the lifetime of the process and keeps a second
// process that slipped past the window-manager single-instance mechanism
// (another login session, a desktop port without a session bus, or two
// sessions sharing one home directory) from opening the same WhatsApp
// session, message store and settings.
//
// The lock is owned by the OS, not by the contents of the file: on POSIX it is
// the advisory lock SQLite's unix VFS takes with fcntl, on Windows the
// exclusive byte-range lock SQLite's win VFS takes with LockFileEx. The kernel
// drops it when the process exits or crashes, so instance.lock is never
// deleted and a leftover file can never block the next start.
//
// SQLite is the locking primitive because this package owns a single
// cross-platform file: syscall.Flock does not exist on Windows, and an
// exclusive Windows open needs platform-specific APIs, so direct flock /
// CreateFile code would require one build-tagged file per platform. SQLite's
// VFS takes exactly those OS locks on the lock file, adds no dependency, and
// is already the storage engine of the account directory it protects.
type InstanceLock struct {
	conn *sql.Conn
	db   *sql.DB
}

// AcquireInstanceLock takes the exclusive instance lock for the account
// directory dir, creating the directory and the lock file when needed. It
// does not wait: when another process holds the lock it returns an error
// wrapping ErrInstanceLocked.
func AcquireInstanceLock(dir string) (*InstanceLock, error) {
	if dir == "" {
		return nil, errors.New("acquire instance lock: empty account directory")
	}
	if err := EnsurePrivateDir(dir); err != nil {
		return nil, fmt.Errorf("prepare account directory: %w", err)
	}
	path := filepath.Join(dir, instanceLockName)
	// Create the lock file with owner-only permissions (SQLite would use the
	// process umask instead) and never follow a symlink planted at the lock
	// path: the lock would otherwise apply to whatever it points at, such as
	// the session database.
	if err := EnsurePrivateFile(path); err != nil {
		return nil, fmt.Errorf("prepare instance lock file: %w", err)
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("instance lock file %s is a symlink", path)
	}

	// The file is only a lock target; no schema or data is ever written to it.
	// _busy_timeout=0 makes a held lock fail immediately instead of waiting.
	db, err := sql.Open("sqlite3", "file:"+path+"?_busy_timeout=0")
	if err != nil {
		return nil, fmt.Errorf("open instance lock: %w", err)
	}
	// The lock is the transaction below on one connection; the pool must
	// never open a second one.
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(context.Background())
	if err != nil {
		_ = db.Close()
		if isLockHeld(err) {
			return nil, fmt.Errorf("%w (lock file: %s)", ErrInstanceLocked, path)
		}
		return nil, fmt.Errorf("open instance lock: %w", err)
	}
	if _, err := conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
		_ = conn.Close()
		_ = db.Close()
		if isLockHeld(err) {
			return nil, fmt.Errorf("%w (lock file: %s)", ErrInstanceLocked, path)
		}
		return nil, fmt.Errorf("lock account directory: %w", err)
	}
	return &InstanceLock{conn: conn, db: db}, nil
}

// isLockHeld reports whether err is SQLite refusing a lock because another
// connection already holds it.
func isLockHeld(err error) bool {
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	return sqliteErr.Code == sqlite3.ErrBusy || sqliteErr.Code == sqlite3.ErrLocked
}

// Close releases the lock and closes the lock file. It is idempotent. The OS
// also releases the lock when the process exits without calling Close, so a
// crash never leaves a stale lock behind.
func (l *InstanceLock) Close() error {
	if l == nil || l.conn == nil {
		return nil
	}
	conn, db := l.conn, l.db
	l.conn, l.db = nil, nil
	_, rollbackErr := conn.ExecContext(context.Background(), "ROLLBACK")
	return errors.Join(rollbackErr, conn.Close(), db.Close())
}
