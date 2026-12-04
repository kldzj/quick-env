package folder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// canonicalWithin returns Canonical's error for path, failing the test if it
// takes longer than limit.
func canonicalWithin(t *testing.T, path string, limit time.Duration) error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := Canonical(path)
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("Canonical(%q) took over %v", path, limit)
		return nil
	}
}

func needProc(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("no /proc, so Canonical resolves paths itself")
	}
}

// A downloaded folder can ship a symlink maze: a deep folder chain and a chain
// of links, each naming the next by its full path. filepath.EvalSymlinks
// follows 255 links and walks the whole path again after each, which took
// seconds; the kernel gives up after 40. Only Linux allows paths long enough to
// build it, and only Linux ever resolved paths with EvalSymlinks.
func TestCanonicalSymlinkMaze(t *testing.T) {
	needProc(t)
	T := mustCanonical(t, t.TempDir())
	deep := T + strings.Repeat("/x", 1500)
	mkdir(t, deep)
	const links = 255
	for i := range links {
		target := filepath.Join(deep, "l"+strconv.Itoa(i+1))
		if i == links-1 {
			target = deep
		}
		if err := os.Symlink(target, filepath.Join(deep, "l"+strconv.Itoa(i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := canonicalWithin(t, filepath.Join(deep, "l0"), 2*time.Second); !errors.Is(err, syscall.ELOOP) {
		t.Errorf("got %v, want too many links (ELOOP)", err)
	}
}

// A download can also lead, through relative links, to a folder whose path is
// longer than PATH_MAX. The kernel opens it, but /proc can't name it. That must
// fail at once rather than fall back to EvalSymlinks, which a maze on the way
// stalls for seconds.
func TestCanonicalBeyondPathMax(t *testing.T) {
	needProc(t)
	const (
		depth = 2100 // two bytes a level, so the bottom's path passes 4096
		maze  = 1950 // the level the maze sits at, where paths are long
		links = 37   // with the way in and the way out, 39 of the kernel's 40
		span  = 800  // how far each maze link climbs and comes back down
	)
	T := mustCanonical(t, t.TempDir())
	const flags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	fd, err := unix.Open(T, flags, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Symlinkat(strings.Repeat("x/", maze)+"l0", fd, "in"); err != nil {
		t.Fatal(err)
	}
	// Each folder is made and opened through its parent's descriptor, since
	// most of their paths are too long to use.
	for level := 1; level <= depth; level++ {
		if err := unix.Mkdirat(fd, "x", 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := unix.Openat(fd, "x", flags, 0)
		unix.Close(fd)
		if err != nil {
			t.Fatal(err)
		}
		fd = next
		if level != maze {
			continue
		}
		for i := range links {
			next := "out"
			if i+1 < links {
				next = "l" + strconv.Itoa(i+1)
			}
			target := strings.Repeat("../", span) + strings.Repeat("x/", span) + next
			if err := unix.Symlinkat(target, fd, "l"+strconv.Itoa(i)); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Symlinkat(strings.Repeat("x/", depth-maze), fd, "out"); err != nil {
			t.Fatal(err)
		}
	}
	// Remove the chain bottom up, through descriptors, before t.TempDir's
	// cleanup gets to it.
	t.Cleanup(func() {
		defer unix.Close(fd)
		for level := depth; level >= 1; level-- {
			if level == maze {
				for i := range links {
					unix.Unlinkat(fd, "l"+strconv.Itoa(i), 0)
				}
				unix.Unlinkat(fd, "out", 0)
			}
			parent, err := unix.Openat(fd, "..", flags, 0)
			if err != nil {
				t.Error(err)
				return
			}
			unix.Close(fd)
			fd = parent
			if err := unix.Unlinkat(fd, "x", unix.AT_REMOVEDIR); err != nil {
				t.Error(err)
				return
			}
		}
	})

	if err := canonicalWithin(t, filepath.Join(T, "in"), time.Second); !errors.Is(err, syscall.ENAMETOOLONG) {
		t.Errorf("got %v, want a name too long (ENAMETOOLONG)", err)
	}
}

// Without /proc, Canonical falls back to resolving paths itself.
func TestCanonicalWithoutProc(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	mkdir(t, filepath.Join(T, "real"))
	if err := os.Symlink(filepath.Join(T, "real"), filepath.Join(T, "link")); err != nil {
		t.Fatal(err)
	}
	if got, err := canonicalWithoutProc(filepath.Join(T, "link")); err != nil || got != filepath.Join(T, "real") {
		t.Errorf("got %q, %v; want %q", got, err, filepath.Join(T, "real"))
	}
	write(t, filepath.Join(T, "file"), "")
	if _, err := canonicalWithoutProc(filepath.Join(T, "file")); err == nil {
		t.Error("a file was accepted as a folder")
	}
	if _, err := canonicalWithoutProc(filepath.Join(T, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing path: got %v, want fs.ErrNotExist", err)
	}
}
