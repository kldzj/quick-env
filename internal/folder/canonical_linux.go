package folder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// canonical asks the kernel to resolve dir, and /proc for the path it found.
// The kernel follows at most 40 symlinks and walks each component once, where
// filepath.EvalSymlinks follows 255 and walks the whole path again after each:
// a downloaded folder can ship a symlink maze that stalls that for seconds.
// O_PATH opens nothing, so FIFOs can't block, and O_DIRECTORY refuses files.
func canonical(dir string) (string, error) {
	fd, err := openPath(dir)
	if err != nil {
		return "", &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	f := os.NewFile(uintptr(fd), dir)
	defer f.Close()
	path, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if errors.Is(err, fs.ErrNotExist) {
		return canonicalWithoutProc(dir) // no /proc, as in some containers
	}
	// Any other failure is the folder's own, such as a path past PATH_MAX that
	// a download can lead to; EvalSymlinks would only fail there too, slowly.
	if err != nil {
		return "", &fs.PathError{Op: "readlink", Path: dir, Err: errors.Unwrap(err)}
	}
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if err := stillThere(dir, path, info); err != nil {
		return "", err
	}
	return path, nil
}

// openPath opens dir with O_PATH, retrying when a signal interrupts a slow
// filesystem (FUSE, NFS), as os.OpenFile does.
func openPath(dir string) (int, error) {
	for {
		fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

// canonicalWithoutProc resolves dir in Go, for when /proc is missing.
func canonicalWithoutProc(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New(real + " is not a folder")
	}
	return real, nil
}
