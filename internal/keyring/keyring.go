// Package keyring keeps qenv's variables in the system keyring: the freedesktop
// Secret Service on Linux (gnome-keyring, KWallet, KeePassXC), the Keychain on macOS.
//
// A value is saved either globally or for one folder: an Entry. Global values are
// stored exactly as qenv v0.1 stored them, and a folder's values in a form v0.1
// never finds, so it can't list, replace or delete them as if they were global.
//
// Each platform provides the same API: Open, Close, Entries, Read, Get, Set and
// Delete.
package keyring

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/kldzj/quick-env/internal/folder"
)

var (
	ErrUnavailable = errors.New("no keyring available")
	ErrLocked      = errors.New("keyring is locked")
	ErrNotFound    = errors.New("not found")
)

// application tags qenv's entries so they can be told apart from everything else.
const application = "qenv"

// Entry identifies one saved value: a variable name, and the folder it's saved for.
type Entry struct{ Folder, Name string }

// Global is the Folder of entries that apply everywhere.
const Global = ""

var ErrBadFolder = errors.New("folder path isn't valid UTF-8")

// CheckFolder accepts Global or a folder in the form folder.Canonical returns.
// Entries are looked up by exact folder text, so anything else could never match.
func CheckFolder(f string) error {
	switch {
	case f == Global:
		return nil
	case !utf8.ValidString(f):
		return ErrBadFolder
	case strings.ContainsRune(f, 0):
		return errors.New("folder path contains a NUL byte")
	case !filepath.IsAbs(f) || f != filepath.Clean(f):
		return errors.New("folder path isn't absolute and clean")
	}
	return nil
}

// label is the entry's human-readable title in keyring apps.
func label(e Entry) string {
	if e.Folder == Global {
		return application + ": " + e.Name
	}
	return application + ": " + e.Name + " (" + folder.Display(e.Folder) + ")"
}

// unique keeps the first of each entry. The same entry can be saved more than
// once (in two keyring collections, say), but it's still one entry.
func unique(entries []Entry) []Entry {
	seen := make(map[Entry]bool, len(entries))
	var out []Entry
	for _, e := range entries {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}
