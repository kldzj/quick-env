package folder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

func mustCanonical(t *testing.T, path string) string {
	t.Helper()
	got, err := Canonical(path)
	if err != nil {
		t.Fatalf("Canonical(%q): %v", path, err)
	}
	return got
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCanonicalResolvesSymlinks(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	mkdir(t, filepath.Join(T, "real"))
	if err := os.Symlink(filepath.Join(T, "real"), filepath.Join(T, "link")); err != nil {
		t.Fatal(err)
	}
	if got := mustCanonical(t, filepath.Join(T, "link")); got != filepath.Join(T, "real") {
		t.Errorf("got %q, want %q", got, filepath.Join(T, "real"))
	}
}

func TestCanonicalIgnoresPWD(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	mkdir(t, filepath.Join(T, "real"))
	if err := os.Symlink(filepath.Join(T, "real"), filepath.Join(T, "link")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(T, "link"))
	t.Setenv("PWD", filepath.Join(T, "link"))
	if got := mustCanonical(t, "."); got != filepath.Join(T, "real") {
		t.Errorf("got %q, want %q", got, filepath.Join(T, "real"))
	}
}

func TestCanonicalUnusualNames(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	for _, name := range []string{"a b", "Müller", "it's"} {
		mkdir(t, filepath.Join(T, name))
		if got := mustCanonical(t, filepath.Join(T, name)); got != T+"/"+name {
			t.Errorf("got %q, want %q", got, T+"/"+name)
		}
	}
}

func TestCanonicalRefusesFilesAndMissing(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	file := filepath.Join(T, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Canonical(file); err == nil {
		t.Error("a file was accepted as a folder")
	}
	_, err := Canonical(filepath.Join(T, "missing"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing path: got %v, want fs.ErrNotExist", err)
	}
}

// A folder you may enter but not list, as cd allows, has a canonical path too.
func TestCanonicalEnterOnlyFolder(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can list any folder")
	}
	T := mustCanonical(t, t.TempDir())
	dir := filepath.Join(T, "enter-only")
	mkdir(t, dir)
	if err := os.Chmod(dir, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) }) // so the temporary folder can be removed
	if got := mustCanonical(t, dir); got != dir {
		t.Errorf("got %q, want %q", got, dir)
	}
}

// Canonical gets paths a download controls, so a FIFO among them must be refused
// at once rather than waiting for a writer.
func TestCanonicalRefusesFIFO(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	fifo := filepath.Join(T, "fifo")
	if err := syscall.Mkfifo(fifo, 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Canonical(fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a FIFO was accepted as a folder")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Canonical on a FIFO did not return")
	}
}

// A shell can sit in a folder that has since been deleted. It has no path any
// more, so Canonical must fail rather than report the old one, even when a
// folder now sits where that old path points (Linux reports "gone (deleted)").
func TestCanonicalDeletedFolder(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	gone := filepath.Join(T, "gone")
	mkdir(t, gone)
	mkdir(t, gone+" (deleted)")
	t.Chdir(gone)
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if got, err := Canonical("."); err == nil {
		t.Errorf("Canonical in a deleted folder = %q, want an error", got)
	}
}

func TestHomeDisplayCanHold(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	home := filepath.Join(T, "home")
	mkdir(t, home)
	t.Setenv("HOME", home)

	if got := Home(); got != home {
		t.Errorf("Home() = %q, want %q", got, home)
	}
	cases := []struct{ in, want string }{
		{home, "~"},
		{home + "/a b", "~/a b"},
		{T + "/homex", T + "/homex"},
		{"/etc", "/etc"},
		{home + "/x\x1b[2J", strconv.Quote("~/x\x1b[2J")},
		{home + "/\xff\x1b", strconv.Quote("~/\xff\x1b")},
		{home + "/caf\xe9", strconv.Quote("~/caf\xe9")}, // Latin-1, which isn't UTF-8
	}
	for _, c := range cases {
		if got := Display(c.in); got != c.want {
			t.Errorf("Display(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	for path, want := range map[string]bool{home: false, "/": false, "": false, home + "/a": true} {
		if got := CanHold(path); got != want {
			t.Errorf("CanHold(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestWithoutHome(t *testing.T) {
	t.Setenv("HOME", "")
	if got := Home(); got != "" {
		t.Errorf("Home() = %q, want empty", got)
	}
	if got := Display("/a"); got != "/a" {
		t.Errorf("Display = %q", got)
	}
	if !CanHold("/a") {
		t.Error("CanHold(/a) = false")
	}
}
