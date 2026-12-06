package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kldzj/quick-env/internal/folder"
	"github.com/kldzj/quick-env/internal/keyring"
)

// folderArg is the saved folder a command-line argument names. Values are saved
// under the canonical path a folder had then, so it tries, in this order:
//   - the path as given, made absolute: a path ls --all shows names that very
//     folder, even one that's gone or that a symlink now leads away from;
//   - the canonical path of the folder it leads to;
//   - for a path that's gone, its nearest parent that's still there, resolved,
//     with the rest as given: the shell expands a suggested ~/ to $HOME, which
//     may lead through a symlink to the real home folder.
//
// The first one that has values wins. When none has, it's the folder the
// argument most likely means: the one it leads to, or else the path as given.
func folderArg(arg string, ix index) string {
	arg = expandHome(arg)
	literal, ok := absolute(arg)
	canonical, err := folder.Canonical(arg)
	var tries []string
	if ok {
		tries = append(tries, literal)
	}
	if err == nil {
		tries = append(tries, canonical)
	} else if ok {
		if p, ok := throughParent(literal); ok {
			tries = append(tries, p)
		}
	}
	for _, f := range tries {
		if len(ix[f]) > 0 {
			return f
		}
	}
	switch {
	case err == nil:
		return canonical
	case ok:
		return literal
	}
	return filepath.Clean(arg) // no current folder to start from: matches nothing
}

// absolute makes path absolute and clean. A relative one starts from the current
// folder's canonical path, as the kernel resolves it; $PWD may be on a symlink.
func absolute(path string) (string, bool) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	cwd, err := folder.Canonical(".")
	if err != nil {
		return "", false
	}
	return filepath.Join(cwd, path), true
}

// throughParent resolves the nearest parent of the absolute path p that's still
// there, and keeps the rest of p as given.
func throughParent(p string) (string, bool) {
	for dir := filepath.Dir(p); ; dir = filepath.Dir(dir) {
		if c, err := folder.Canonical(dir); err == nil {
			return filepath.Join(c, p[len(dir):]), true
		}
		if dir == "/" {
			return "", false
		}
	}
}

// expandHome expands a leading ~ that the shell left alone (say, quoted) to the
// home folder Display shows as ~.
func expandHome(arg string) string {
	home := folder.Home()
	switch {
	case home == "":
		return arg
	case arg == "~":
		return home
	case strings.HasPrefix(arg, "~/"):
		return home + arg[1:]
	}
	return arg
}

// listAll is qenv ls --all. It doesn't depend on the current folder, so it
// works in one that was deleted.
func listAll() int {
	h, err := openHere(true, folder.Place{})
	if err != nil {
		return fail(err)
	}
	defer h.k.Close()
	if len(h.ix) == 0 {
		fmt.Fprintln(os.Stderr, "no saved variables · add one with: qenv set NAME")
		return 0
	}
	var entries []keyring.Entry
	for f, names := range h.ix {
		for name := range names {
			entries = append(entries, keyring.Entry{Folder: f, Name: name})
		}
	}
	values, err := h.k.Read(entries)
	if err != nil {
		return fail(err)
	}
	fmt.Print(allListing(h.ix, values, stillAt))
	return 0
}

// stillAt reports whether folder f is still there at that very path. Values saved
// for a path that a symlink now leads elsewhere apply nowhere: commands run in
// the folder it leads to.
func stillAt(f string) bool {
	c, err := folder.Canonical(f)
	return err == nil && c == f
}

func cmdMove(args []string) int {
	const use = "usage: qenv mv OLD [NEW]"
	_, rest, err := parseFlags(args)
	switch {
	case err != nil:
		return usageError(err.Error() + "\n" + use)
	case len(rest) != 1 && len(rest) != 2:
		return usageError(use)
	case slices.Contains(rest, ""):
		return usageError(emptyArg + "\n" + use)
	}
	var h *here
	var to string
	if len(rest) == 2 {
		p, err := folder.Resolve(expandHome(rest[1]))
		if err != nil {
			return refuse(folder.Display(rest[1]) + ": no such folder")
		}
		to = p.Dir
		// Before the keyring opens: no unlock dialog just to refuse.
		if why := whyCantReceive(to); why != "" {
			return refuse(why)
		}
		// Commands in a linked worktree's top folder get its main folder's
		// values, so values moved there would apply nowhere.
		if p.Layers[0] != to {
			return refuse(worktreeOf(to, p.Layers[0], rest[0]))
		}
		if h, err = openHere(true, folder.Place{}); err != nil {
			return fail(err)
		}
		defer h.k.Close()
	} else {
		var code int
		if h, code = openCurrent(); h == nil {
			return code
		}
		defer h.k.Close()
		// The repository mv runs in, or else the folder itself. Never a folder
		// further up that has values: the values being moved aren't its, and
		// every folder in it would get them.
		to = cmp.Or(h.place.Repo, h.place.Dir)
		if why := whyCantReceive(to); why != "" {
			return refuse(why)
		}
	}
	return h.move(folderArg(rest[0], h.ix), to)
}

// worktreeOf refuses moving values to the folder to, the top folder of a linked
// worktree of main, and suggests moving them to main. oldArg is OLD as given.
func worktreeOf(to, main, oldArg string) string {
	old := oldArg
	if abs, ok := absolute(expandHome(oldArg)); ok {
		old = abs
	}
	return folder.Display(to) + " is a worktree of " + folder.Display(main) + ", which holds its values · " +
		"move them there with: qenv mv " + commandArg(old) + " " + commandArg(main)
}

// emptyArg refuses an empty folder argument, as a script passes for a variable
// that isn't set: made absolute, it would name the current folder.
const emptyArg = "an empty argument isn't a folder"

// whyCantReceive says why values can't move to folder to, or "" when they can.
func whyCantReceive(to string) string {
	if why := whyCantHold(to); why != "" {
		return why
	}
	if err := keyring.CheckFolder(to); err != nil {
		return err.Error()
	}
	return ""
}

// move moves every value saved for old to the folder to, and says how it went.
func (h *here) move(old, to string) int {
	moved, notes, stop := moveValues(h.k, h.ix, old, to)
	for _, note := range notes {
		fmt.Fprintf(os.Stderr, "qenv: %s\n", note)
	}
	if stop != "" {
		return refuse(stop)
	}
	fmt.Fprintf(os.Stderr, "moved %s from %s to %s\n", strings.Join(moved, ", "), folder.Display(old), folder.Display(to))
	return 0
}

// moveValues moves every value ix has for old to the folder to. It writes each
// value there and reads it back before deleting anything from old, so an
// interruption leaves copies, never a loss. Running it again then finishes the
// move: a name the new folder already has with the same value isn't a conflict.
// It returns the names moved, notes for the user, and what stopped it, or "".
func moveValues(k keystore, ix index, old, to string) (moved, notes []string, stop string) {
	if old == to {
		return nil, nil, "that's the same folder"
	}
	names := ix.names(old)
	if len(names) == 0 {
		return nil, nil, noValues(old)
	}
	entries := make([]keyring.Entry, 0, 2*len(names))
	for _, name := range names {
		entries = append(entries, keyring.Entry{Folder: old, Name: name})
		if ix.has(to, name) {
			entries = append(entries, keyring.Entry{Folder: to, Name: name})
		}
	}
	values, err := k.Read(entries)
	if err != nil {
		return nil, nil, errText(err)
	}
	// A value that's gone by now (deleted meanwhile) has nothing to move.
	from, at := map[string]string{}, map[string]string{}
	for _, name := range names {
		if v, ok := values[keyring.Entry{Folder: old, Name: name}]; ok {
			from[name] = v
		}
		if v, ok := values[keyring.Entry{Folder: to, Name: name}]; ok {
			at[name] = v
		}
	}
	if len(from) == 0 {
		return nil, nil, noValues(old)
	}
	// The new folder has a value for this name that didn't come back (locked,
	// say): it may differ, and must not be replaced unseen.
	for _, name := range sortedNames(from) {
		if _, ok := at[name]; !ok && ix.has(to, name) {
			return nil, nil, "couldn't read " + name + " for " + folder.Display(to) + "; nothing was changed"
		}
	}
	write, clash := planMove(from, at)
	if len(clash) > 0 {
		return nil, nil, clashMessage(to, clash)
	}
	notes, stop = transfer(k, old, to, from, write)
	if stop != "" {
		return nil, notes, stop
	}
	return sortedNames(from), notes, ""
}

// keystore is what moving values needs of the keyring.
type keystore interface {
	Read(entries []keyring.Entry) (map[keyring.Entry]string, error)
	Set(e keyring.Entry, value string) error
	Get(e keyring.Entry) (string, error)
	Delete(e keyring.Entry) error
}

// transfer moves the values in from (by name) from folder old to folder to. It
// saves those named in write there and reads each one back, then deletes them
// all from old, then checks that to still has each one it deleted from old. It
// returns notes for the user, and what stopped it, or "".
func transfer(k keystore, old, to string, from map[string]string, write []string) (notes []string, stop string) {
	for _, name := range write {
		e := keyring.Entry{Folder: to, Name: name}
		err := k.Set(e, from[name])
		saved := ""
		if err == nil {
			saved, err = k.Get(e)
		}
		if err != nil || saved != from[name] {
			return nil, couldntSave(old, to, name, err)
		}
	}
	moved := sortedNames(from)
	deleted := moved
	for i, name := range moved {
		// Gone already (deleted meanwhile) is as good as deleted.
		err := k.Delete(keyring.Entry{Folder: old, Name: name})
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			stop = fmt.Sprintf("couldn't delete %s from %s (%s); its value is saved for %s too, "+
				"so running this again finishes the move", name, folder.Display(old), errText(err), folder.Display(to))
			deleted = moved[:i+1] // that one may be gone even so
			break
		}
	}
	// A keyring that took the two folders' entries for one (say, by ignoring
	// case) has just deleted the only copy, so save it again. That's checked
	// before a failed delete is reported, or what the deletes before it took
	// would stay lost.
	var unchecked []string
	var why error // why the keyring failed, after which the rest go unchecked
	lost := ""
	for _, name := range deleted {
		if why != nil {
			// Each look would most likely fail the same way, and a locked keyring
			// would ask to be unlocked again for every one.
			unchecked = append(unchecked, name)
			continue
		}
		e := keyring.Entry{Folder: to, Name: name}
		v, err := k.Get(e)
		switch {
		case err == nil && v == from[name]:
			continue
		case err != nil && !errors.Is(err, keyring.ErrNotFound):
			// Most likely locked meanwhile, as when a delete failed: it was saved
			// and read back above, so it's very likely still there.
			unchecked, why = append(unchecked, name), err
			continue
		}
		gone := fmt.Sprintf("after deleting %s from %s, %s no longer had it", name, folder.Display(old), folder.Display(to))
		if err := k.Set(e, from[name]); err != nil {
			lost, why = gone+", and saving it again failed ("+errText(err)+"); its value may be lost", err
			continue
		}
		notes = append(notes, gone+", so it was saved again")
	}
	if len(unchecked) > 0 {
		notes = append(notes, fmt.Sprintf("couldn't check that %s still has %s (%s)",
			folder.Display(to), strings.Join(unchecked, ", "), errText(why)))
	}
	if lost != "" { // the worst news comes last
		if stop != "" {
			notes = append(notes, stop)
		}
		return notes, lost
	}
	return notes, stop
}

// planMove compares the values to move (from, by name) with those the new
// folder already has for the same names (at). It returns the names to write
// there, and the names it has with other values, which stop the move. Both are
// sorted.
func planMove(from, at map[string]string) (write, clash []string) {
	for _, name := range sortedNames(from) {
		v, ok := at[name]
		switch {
		case !ok:
			write = append(write, name)
		case v != from[name]:
			clash = append(clash, name)
		}
	}
	return write, clash
}

func clashMessage(to string, names []string) string {
	them := "them"
	if len(names) == 1 {
		them = "it"
	}
	return folder.Display(to) + " already has its own " + strings.Join(names, ", ") +
		" · to replace " + them + ", first run: qenv forget " + commandArg(to) + " " + strings.Join(names, " ")
}

func noValues(f string) string {
	return folder.Display(f) + " has no values · qenv ls --all lists the folders that do"
}

// couldntSave stops a move whose value for name didn't save, or didn't read
// back the same, before anything is deleted from old.
func couldntSave(old, to, name string, err error) string {
	why := ""
	if err != nil {
		why = " (" + errText(err) + ")"
	}
	return "couldn't save " + name + " for " + folder.Display(to) + why +
		"; nothing was deleted from " + folder.Display(old)
}

func cmdForget(args []string) int {
	const use = "usage: qenv forget FOLDER [NAME ...]"
	_, rest, err := parseFlags(args)
	switch {
	case err != nil:
		return usageError(err.Error() + "\n" + use)
	case len(rest) == 0:
		return usageError(use)
	case rest[0] == "":
		return usageError(emptyArg + "\n" + use)
	}
	h, err := openHere(true, folder.Place{})
	if err != nil {
		return fail(err)
	}
	defer h.k.Close()
	f, names := folderArg(rest[0], h.ix), rest[1:]
	if len(h.ix[f]) == 0 {
		return refuse(noValues(f))
	}
	if len(names) == 0 {
		names = h.ix.names(f)
	}
	code := 0
	var deleted []string
	for _, name := range names {
		if !h.ix.has(f, name) {
			code = refuse(folder.Display(f) + " has no " + name)
			continue
		}
		e := keyring.Entry{Folder: f, Name: name}
		// Gone already (deleted meanwhile) is as good as deleted.
		if err := h.k.Delete(e); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			code = fail(err)
			break
		}
		h.ix.remove(e)
		deleted = append(deleted, name)
	}
	if len(deleted) > 0 {
		fmt.Fprintf(os.Stderr, "deleted %s for %s\n", strings.Join(deleted, ", "), folder.Display(f))
	}
	return code
}
