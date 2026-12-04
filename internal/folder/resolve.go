package folder

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Place is where a command runs, worked out from .git files without running git:
// a cloned repository's config can make git run code.
type Place struct {
	Dir    string   // the folder itself, canonical
	Layers []string // folders whose values apply here, nearest first, ending with "/"
	Repo   string   // the repository it's in; for a vouched worktree, the main folder; "" outside git
}

// Here resolves the current folder.
func Here() (Place, error) {
	return Resolve(".")
}

// maxRecords caps how many .git files' records one Resolve reads. A real walk
// reads one for each submodule or worktree it climbs out of, rarely more than
// three. A download can plant hundreds that vouch for each other, and the walk
// would read them over and over, for minutes. Past the cap a .git file counts as
// its own repository: that can leave values out, never bring another project's in.
const maxRecords = 8

// budget is how long one Resolve may spend looking at .git files and the
// records they lead to. A download controls those paths, and one can lead to a
// network mount that never answers (macOS mounts /net/<host> when it's looked
// at), while qenv env may run at every prompt. Past it, the walk looks at
// nothing more, and a folder it couldn't finish looking at counts as a
// repository of its own, as a .git file does past maxRecords. Set and rm then
// act on that folder, the nearest one, never on a farther one that has values.
const budget = time.Second

// vouches is worktreeMain and lstat is os.Lstat; tests swap in ones that stall,
// as a dead mount would.
var (
	vouches = worktreeMain
	lstat   = os.Lstat
)

// Resolve walks up from dir to /. Every folder on the way is a layer, except
// that a linked worktree's top folder counts as its repository's main folder,
// and the walk continues above that, so a worktree anywhere on disk gets what
// the main checkout gets.
func Resolve(dir string) (Place, error) {
	dir, err := Canonical(dir)
	if err != nil {
		return Place{}, err
	}
	p := Place{Dir: dir}
	w := walk{home: Home(), seen: map[string]bool{}, records: maxRecords, deadline: time.Now().Add(budget)}
	for d := dir; ; {
		layer, repo := d, false
		// A repository at home (dotfiles) or / would make one project of everything.
		if d != w.home && d != "/" {
			layer, repo = w.gitAt(d)
		}
		if repo && p.Repo == "" {
			p.Repo = layer
		}
		if !w.seen[layer] {
			w.seen[layer] = true
			p.Layers = append(p.Layers, layer)
		}
		if layer == "/" {
			return p, nil
		}
		d = filepath.Dir(layer)
	}
}

// walk is what one Resolve keeps track of on its way up.
type walk struct {
	home string
	// Folders in a download can vouch for each other in a circle; seen, the
	// layers so far, keeps the walk from going round it.
	seen     map[string]bool
	records  int       // how many more .git files' records may be read
	deadline time.Time // when the budget is spent
}

// gitAt returns the folder d counts as, which is d unless it's a vouched
// worktree's top folder, and whether that's a repository.
func (w *walk) gitAt(d string) (layer string, repo bool) {
	gitPath := filepath.Join(d, ".git")
	look := lstat
	info, err := bounded(w.deadline, func() (os.FileInfo, error) { return look(gitPath) })
	switch {
	case errors.Is(err, errOutOfTime):
		return d, true // see budget
	case err != nil:
		return d, false // missing or unreadable, which count the same
	}
	if !info.Mode().IsRegular() {
		return d, true // a .git folder, or a symlink or other thing git never makes
	}
	if w.records == 0 {
		return d, true // see maxRecords
	}
	w.records--
	data, err := bounded(w.deadline, func() ([]byte, error) { return readSmall(gitPath, 4<<10) })
	switch {
	case errors.Is(err, errOutOfTime):
		return d, true // see budget
	case err != nil:
		return d, false // unreadable, so as if missing
	}
	home, vouch := w.home, vouches
	m, err := bounded(w.deadline, func() (string, error) {
		if m, ok := vouch(d, home, data); ok {
			return m, nil
		}
		return "", errNotVouched
	})
	// Going back to a folder already on the walk would go round in a circle.
	if err == nil && !w.seen[m] {
		return m, true
	}
	return d, true
}

var (
	errOutOfTime  = errors.New("out of time")
	errNotVouched = errors.New("not vouched for")
)

// bounded runs check, which looks at paths a download controls, and gives up
// on it at deadline. A call blocked in the kernel, say on a mount that doesn't
// answer, can't be cancelled, so it's left running: qenv is done soon after,
// and exiting ends it.
func bounded[T any](deadline time.Time, check func() (T, error)) (T, error) {
	var zero T
	left := time.Until(deadline)
	if left <= 0 {
		return zero, errOutOfTime
	}
	done := make(chan checked[T], 1) // buffered, so a check that finishes late doesn't block
	go func() {
		v, err := check()
		done <- checked[T]{v, err}
	}()
	timer := time.NewTimer(left)
	defer timer.Stop()
	return await(done, timer.C)
}

// checked is what a check found.
type checked[T any] struct {
	v   T
	err error
}

// await returns what the check found, or errOutOfTime once expired fires. An
// answer that's already there wins: when both are ready, select picks either.
func await[T any](done <-chan checked[T], expired <-chan time.Time) (T, error) {
	select {
	case r := <-done:
		return r.v, r.err
	case <-expired:
		select {
		case r := <-done:
			return r.v, r.err
		default:
			var zero T
			return zero, errOutOfTime
		}
	}
}

// worktreeMain returns the main folder of the worktree whose top folder is d and
// whose .git file holds gitFile. Anyone who ships a folder can plant a .git
// file, so only the record git keeps in the repository vouches for it, and that
// record must name this very .git file. Its commondir is never read: a download
// can ship a record of its own whose commondir points into your repository.
func worktreeMain(d, home string, gitFile []byte) (string, bool) {
	line, _, _ := strings.Cut(string(gitFile), "\n")
	x, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "gitdir: ")
	if !ok || x == "" {
		return "", false
	}
	if !filepath.IsAbs(x) {
		x = filepath.Join(d, x)
	}
	g, err := Canonical(x)
	if err != nil || filepath.Base(filepath.Dir(g)) != "worktrees" {
		return "", false
	}
	r := filepath.Dir(filepath.Dir(g))

	data, err := readSmall(filepath.Join(g, "gitdir"), 4<<10)
	if err != nil {
		return "", false
	}
	// g is canonical, so ".." in a relative link means its real parent.
	back := strings.TrimSpace(string(data))
	if !filepath.IsAbs(back) {
		back = filepath.Join(g, back)
	}
	if filepath.Base(back) != ".git" {
		return "", false
	}
	// A record left behind by a worktree deleted without git worktree prune
	// vouches for any new folder made at that path. That's accepted: it's the
	// same identity by path that folder values have, and git itself takes that
	// folder for the worktree.
	if top, err := Canonical(filepath.Dir(back)); err != nil || top != d {
		return "", false
	}

	// Only a .git folder's parent or a bare repository is a main folder. A
	// --separate-git-dir checkout can't be found from its records, and a
	// submodule's live inside its parent's .git.
	m := r
	if filepath.Base(r) == ".git" {
		m = filepath.Dir(r)
	} else if !isBare(r) {
		return "", false
	}
	// Home and / never hold values, and a main folder inside the worktree would
	// bring the walk back to it.
	if slices.Contains(strings.Split(m, "/"), ".git") || m == home || m == "/" ||
		m == d || strings.HasPrefix(m, d+"/") {
		return "", false
	}
	return m, true
}

// isBare reports whether the repository r says core.bare is true in its config.
// The last setting wins, as in git.
func isBare(r string) bool {
	data, err := readSmall(filepath.Join(r, "config"), 64<<10)
	if err != nil {
		return false
	}
	bare, core := false, false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "["); ok {
			section, after, ok := strings.Cut(rest, "]")
			core = ok && strings.EqualFold(strings.TrimSpace(section), "core")
			line = strings.TrimSpace(after) // git allows a setting after the section
		}
		key, value, ok := strings.Cut(line, "=")
		if core && ok && strings.EqualFold(strings.TrimSpace(key), "bare") {
			value = strings.TrimSpace(value)
			bare = value == "1" || strings.EqualFold(value, "true") ||
				strings.EqualFold(value, "yes") || strings.EqualFold(value, "on")
		}
	}
	return bare
}

// readSmall reads up to limit bytes of a regular file. A download can put a
// FIFO or a link to a device where a file is expected; those are never opened,
// and O_NONBLOCK means a FIFO with no writer, swapped in after the check, can't
// make the open or the read wait.
func readSmall(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New(path + " is not a file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}
