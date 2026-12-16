package misc

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
)

const AppName = "amazingwhats"
const AppID = "net.lugvitc.amazingwhats"

// Config files and the session database hold long-lived credentials, so the
// config directory is owner-only and secret files are owner-read/write only.
const configDirPerm = 0700
const secretFilePerm = 0600

// PrivateDirMode and PrivateFileMode are the modes of the app's own
// directories and database files. On Windows os.Chmod only toggles the
// read-only attribute, so POSIX modes are advisory there: every use is
// best-effort and never blocks startup.
const (
	PrivateDirMode  os.FileMode = configDirPerm
	PrivateFileMode os.FileMode = secretFilePerm
)

var ConfigDir = defaultConfigDir()

func GetSQLiteAddress(dbName string) string {
	path := filepath.Join(ConfigDir, dbName)
	// Every SQLite database in the app is opened through this function, so
	// this is the one place that makes session.wa, messages.db, app.db and
	// their -wal/-shm/-journal companions private without each caller having
	// to remember. Best-effort: failures only log (see SecureDatabaseFile).
	//
	// This runs before SQLite opens the database, so only sidecars that
	// already exist are tightened here. -wal/-shm created after open rely on
	// the parent directory being 0700 and on SQLite giving them the database
	// file's mode; a broader leftover is re-tightened on the next start.
	SecureDatabaseFile(path)
	// Enforce the safety/performance pragmas through the DSN so the SQLite
	// driver applies them to EVERY pooled connection as it is opened. Executing
	// `PRAGMA ...` on *sql.DB only affects whichever connection happens to be
	// checked out at that moment, leaving later connections with foreign keys
	// disabled and busy_timeout/synchronous at their defaults. This is critical
	// because reads and some writes use connections directly rather than the
	// store's serialized writer. (journal_mode is database-level and is still
	// set once in openDB.)
	return fmt.Sprintf("file:%s?_foreign_keys=on&_busy_timeout=5000&_synchronous=NORMAL", path)
}

// RestrictFile best-effort tightens a file to owner-only permissions. It is
// safe to call on every start: existing files are migrated and platforms that
// do not implement POSIX mode bits (e.g. Windows) simply ignore the mode, so
// a failure here must never break startup.
func RestrictFile(path string) {
	if err := tighten(path, secretFilePerm); err != nil && !os.IsNotExist(err) {
		log.Printf("misc: could not restrict permissions for %s: %v", filepath.Base(path), err)
	}
}

func defaultConfigDir() string {
	cdr, err := os.UserConfigDir()
	if err != nil {
		panic(err)
	}
	cdr = filepath.Join(cdr, AppName)
	if !dirExists(cdr) {
		err = os.MkdirAll(cdr, configDirPerm)
		if err != nil {
			panic(err)
		}
	}
	// Migrate directories created by older versions with permissive modes.
	// Chmod is best-effort: no failure if the platform/filesystem does not
	// support it (notably Windows).
	if err := EnsurePrivateDir(cdr); err != nil {
		warnPermission(err)
	}
	// Migrate BEFORE any consumer package init reads ConfigDir (notably
	// internal/settings), so upgraded installs pick up old settings on first run.
	// Failure is logged and startup continues; migration is idempotent and safe
	// to retry.
	if err := migrateLegacyConfig(cdr); err != nil {
		log.Printf("misc: legacy config migration failed: %v", err)
	}
	return cdr
}

func dirExists(name string) bool {
	_, err := os.ReadDir(name)
	return !os.IsNotExist(err)
}

// EnsurePrivateDir creates dir (and missing parents) with PrivateDirMode and
// tightens an existing broader mode left by an older version. A narrower mode
// is left alone.
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, PrivateDirMode); err != nil {
		return err
	}
	return tighten(dir, PrivateDirMode)
}

// EnsurePrivateFile creates path (PrivateFileMode) when it does not exist,
// without truncating an existing file, and tightens path and its SQLite
// companions (-wal, -shm, -journal) to PrivateFileMode when they are broader.
// Symlinks and other non-regular files are left alone.
//
// The companions are only tightened when they already exist: this runs
// before SQLite opens the database. -wal/-shm files created after open
// inherit the database file's mode and live in the same 0700 directory; a
// broader leftover is re-tightened on the next start. On Windows os.Chmod
// does not enforce POSIX modes, so all of this is advisory there and a
// failure is never fatal.
func EnsurePrivateFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, PrivateFileMode)
	switch {
	case err == nil:
		if closeErr := f.Close(); closeErr != nil {
			return closeErr
		}
	case !errors.Is(err, fs.ErrExist):
		return err
	}
	for _, p := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
		if err := tighten(p, PrivateFileMode); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// SecureDatabaseFile best-effort makes a SQLite database private: its
// directory PrivateDirMode and the file with its -wal/-shm/-journal
// companions PrivateFileMode. It never returns an error and never stops
// startup: modes are hardening, and Windows does not enforce POSIX modes at
// all. The first failure is logged; later ones stay silent.
func SecureDatabaseFile(path string) {
	if err := EnsurePrivateDir(filepath.Dir(path)); err != nil {
		warnPermission(err)
		return
	}
	if err := EnsurePrivateFile(path); err != nil {
		warnPermission(err)
	}
}

// tighten chmods p to mode when p is a directory or regular file whose
// permission bits are not already a subset of mode. Other kinds of file
// (notably symlinks) are left untouched.
func tighten(p string, mode os.FileMode) error {
	fi, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !fi.IsDir() && !fi.Mode().IsRegular() {
		return nil
	}
	if fi.Mode().Perm()&^mode == 0 {
		return nil
	}
	return os.Chmod(p, mode)
}

var warnPermissionOnce sync.Once

// warnPermission logs the first permission failure only: repeating it for
// every database and companion file would drown the log on platforms where
// chmod cannot express POSIX modes.
func warnPermission(err error) {
	warnPermissionOnce.Do(func() {
		log.Printf("misc: could not restrict file permissions: %v", err)
	})
}
