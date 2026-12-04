package folder

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// canonical asks the kernel for the path of the open folder, which gives the
// spelling stored on disk (case and Unicode form) rather than the one typed.
func canonical(dir string) (string, error) {
	// Callers pass paths a downloaded folder controls (a .git file's gitdir), and
	// opening a FIFO for reading waits for a writer: O_DIRECTORY refuses anything
	// but a folder at open time, and O_NONBLOCK means nothing else can wait either.
	// O_SEARCH (O_EXEC|O_DIRECTORY) opens a folder for looking things up in it,
	// which needs the permission cd needs; the read-only open needs the folder to
	// be listable instead. Trying one and then the other, as on a kernel that
	// doesn't know O_SEARCH, opens a folder with either permission, as Linux's
	// O_PATH does.
	f, err := os.OpenFile(dir, unix.O_SEARCH|unix.O_NONBLOCK, 0)
	if errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EACCES) {
		f, err = os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK, 0)
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New(dir + " is not a folder")
	}
	buf := make([]byte, unix.PathMax)
	// x/sys has no F_GETPATH wrapper; FcntlFstore is the exported fcntl that passes a
	// pointer, and the kernel only writes the path into buf.
	if err := unix.FcntlFstore(f.Fd(), unix.F_GETPATH, (*unix.Fstore_t)(unsafe.Pointer(&buf[0]))); err != nil {
		return "", err
	}
	path := unix.ByteSliceToString(buf)
	if err := stillThere(dir, path, info); err != nil {
		return "", err
	}
	return path, nil
}
