package misc

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestConstants(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		got  any
		want any
	}{
		{"AppName", AppName, "amazingwhats"},
		{"AppID", AppID, "net.lugvitc.amazingwhats"},
		{"configDirPerm", configDirPerm, 0700},
		{"secretFilePerm", secretFilePerm, 0600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if tt.got != tt.want {
				t.Errorf("got %v, want %v", tt.got, tt.want)
			}
		})
	}
}

func TestGetSQLiteAddress(t *testing.T) {
	// GetSQLiteAddress reads the package-level ConfigDir, so this test must not
	// run in parallel with other code that mutates it.
	original := ConfigDir
	dir := t.TempDir()
	ConfigDir = dir
	t.Cleanup(func() { ConfigDir = original })

	tests := []struct {
		name   string
		dbName string
	}{
		{"simple database name", "session.db"},
		{"nested database name", filepath.Join("sub", "session.db")},
		{"name with spaces", "my session.db"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := "file:" + filepath.Join(dir, tt.dbName) +
				"?_foreign_keys=on&_busy_timeout=5000&_synchronous=NORMAL"
			if got := GetSQLiteAddress(tt.dbName); got != want {
				t.Errorf("GetSQLiteAddress(%q) = %q, want %q", tt.dbName, got, want)
			}
		})
	}
}

func TestRestrictFile(t *testing.T) {
	t.Run("existing file mode is tightened", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "secret")
		if err := os.WriteFile(path, []byte("secret"), 0o644); err != nil {
			t.Fatal(err)
		}

		RestrictFile(path) // must not panic

		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GOOS == "windows" {
			// Windows does not implement POSIX mode bits; Chmod is best-effort,
			// so only assert that the call did not break the file.
			return
		}
		if got := info.Mode().Perm(); got != secretFilePerm {
			t.Errorf("mode = %04o, want %04o", got, secretFilePerm)
		}
	})

	t.Run("missing path is a no-op", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "does-not-exist")

		RestrictFile(missing) // must not panic and must not create the file

		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Errorf("RestrictFile created a file at %q: %v", missing, err)
		}
	})
}

func TestDirExists(t *testing.T) {
	base := t.TempDir()
	existing := filepath.Join(base, "dir")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want bool
	}{
		{"existing directory", existing, true},
		{"missing path", filepath.Join(base, "missing"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := dirExists(tt.path); got != tt.want {
				t.Errorf("dirExists(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

// posixModes reports whether the platform enforces POSIX permission bits.
// Windows only tracks a read-only attribute, so mode assertions are skipped
// there while the rest of the behavior is still tested.
func posixModes() bool { return runtime.GOOS != "windows" }

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestEnsurePrivateDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b") // missing parents must be created
	if err := EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("directory not created: %v", err)
	}
	if posixModes() {
		if got := perm(t, dir); got != PrivateDirMode {
			t.Errorf("new dir mode = %04o, want %04o", got, PrivateDirMode)
		}

		// A broader mode left by an older version is tightened.
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := EnsurePrivateDir(dir); err != nil {
			t.Fatal(err)
		}
		if got := perm(t, dir); got != PrivateDirMode {
			t.Errorf("legacy dir mode = %04o, want %04o", got, PrivateDirMode)
		}

		// A narrower mode is left alone.
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		if err := EnsurePrivateDir(dir); err != nil {
			t.Fatal(err)
		}
		if got := perm(t, dir); got != 0o500 {
			t.Errorf("narrow dir mode = %04o, want 0500", got)
		}
	}

	// A regular file in the way is an error on every platform.
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsurePrivateDir(filepath.Join(file, "sub")); err == nil {
		t.Error("EnsurePrivateDir accepted a path under a regular file")
	}
}

func TestEnsurePrivateFile(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "legacy.db")

	// A database and its sidecars written world-readable by an older version.
	for _, p := range []string{db, db + "-wal", db + "-shm", db + "-journal"} {
		if err := os.WriteFile(p, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}
		if posixModes() {
			if err := os.Chmod(p, 0o664); err != nil {
				t.Fatal(err)
			}
		}
	}

	if err := EnsurePrivateFile(db); err != nil {
		t.Fatal(err)
	}
	// Existing content is never truncated by tightening.
	if got, err := os.ReadFile(db); err != nil || string(got) != "keep" {
		t.Fatalf("database content = %q, err = %v", got, err)
	}
	if posixModes() {
		for _, p := range []string{db, db + "-wal", db + "-shm", db + "-journal"} {
			if got := perm(t, p); got != PrivateFileMode {
				t.Errorf("%s mode = %04o, want %04o", filepath.Base(p), got, PrivateFileMode)
			}
		}
	}

	// A missing file is created private.
	fresh := filepath.Join(root, "fresh.db")
	if err := EnsurePrivateFile(fresh); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("missing file not created: %v", err)
	}
	if posixModes() {
		if got := perm(t, fresh); got != PrivateFileMode {
			t.Errorf("new file mode = %04o, want %04o", got, PrivateFileMode)
		}
	}

	// A missing parent is an error, not silently created here.
	if err := EnsurePrivateFile(filepath.Join(root, "missing", "x.db")); err == nil {
		t.Error("EnsurePrivateFile accepted a database in a missing directory")
	}

	// Symlinks are not followed: the target keeps its mode.
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if posixModes() {
		if err := os.Chmod(target, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "link.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := EnsurePrivateFile(link); err != nil {
		t.Fatal(err)
	}
	if posixModes() {
		if got := perm(t, target); got != 0o644 {
			t.Errorf("symlink target mode = %04o, want 0644 (link must not be followed)", got)
		}
	}
}

func TestSecureDatabaseFile(t *testing.T) {
	root := t.TempDir()
	db := filepath.Join(root, "a", "b", "idxdb") // parent does not exist yet
	SecureDatabaseFile(db)
	if _, err := os.Stat(db); err != nil {
		t.Fatalf("database not created: %v", err)
	}
	if posixModes() {
		if got := perm(t, filepath.Dir(db)); got != PrivateDirMode {
			t.Errorf("parent dir mode = %04o, want %04o", got, PrivateDirMode)
		}
		if got := perm(t, db); got != PrivateFileMode {
			t.Errorf("database mode = %04o, want %04o", got, PrivateFileMode)
		}
	}
}

func TestTighten(t *testing.T) {
	root := t.TempDir()

	// A missing path is reported as ErrNotExist so callers can ignore it.
	if err := tighten(filepath.Join(root, "missing"), 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("tighten(missing) error = %v, want fs.ErrNotExist", err)
	}

	if !posixModes() {
		return // Windows does not enforce POSIX permission bits.
	}

	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := tighten(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, file); got != 0o600 {
		t.Errorf("broad file mode = %04o, want 0600", got)
	}

	// A mode already inside the target is left untouched, never widened.
	if err := os.Chmod(file, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := tighten(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, file); got != 0o400 {
		t.Errorf("narrow file mode = %04o, want 0400", got)
	}

	// Symlinks are skipped, not followed.
	target := filepath.Join(root, "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := tighten(link, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := perm(t, target); got != 0o644 {
		t.Errorf("symlink target mode = %04o, want 0644", got)
	}
}
