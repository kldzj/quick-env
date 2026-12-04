// Package folder identifies the folder a command runs in. A folder is known by
// its canonical path, never by $PWD, which a shell may have reached through a
// symlink.
package folder

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Canonical returns the absolute path of dir with symlinks resolved and, on
// macOS, spelled the way the disk stores it. It fails if dir is missing
// (wrapping fs.ErrNotExist) or isn't a folder.
func Canonical(dir string) (string, error) {
	return canonical(dir)
}

// stillThere checks that path, which the kernel gave for the open folder dir,
// still names it. A deleted folder's path is stale (Linux adds " (deleted)"),
// and a rename can race the call.
func stillThere(dir, path string, open os.FileInfo) error {
	now, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !os.SameFile(open, now) {
		return &fs.PathError{Op: "open", Path: dir, Err: fs.ErrNotExist}
	}
	return nil
}

// Home returns the canonical home folder, or "" if it can't be determined.
func Home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	c, err := Canonical(h)
	if err != nil {
		return ""
	}
	return c
}

// Display formats a folder for the screen: home shortens to "~", and a path
// with control characters, or that isn't UTF-8, is quoted so it can't drive the
// terminal.
func Display(path string) string {
	if h := Home(); h != "" && h != "/" {
		if path == h {
			path = "~"
		} else if strings.HasPrefix(path, h+"/") {
			path = "~" + path[len(h):]
		}
	}
	// Ranging over invalid UTF-8 yields U+FFFD, which is printable.
	if !utf8.ValidString(path) {
		return strconv.Quote(path)
	}
	for _, r := range path {
		if r != ' ' && !unicode.IsPrint(r) {
			return strconv.Quote(path)
		}
	}
	return path
}

// CanHold reports whether a folder may have values of its own. Your home folder
// and / would apply to nearly everything, so they never do.
func CanHold(path string) bool {
	return path != "" && path != "/" && path != Home()
}
