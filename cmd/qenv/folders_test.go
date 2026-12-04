package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kldzj/quick-env/internal/folder"
	"github.com/kldzj/quick-env/internal/keyring"
)

// saved indexes one value for each folder.
func saved(folders ...string) index {
	var entries []keyring.Entry
	for _, f := range folders {
		entries = append(entries, keyring.Entry{Folder: f, Name: "K"})
	}
	return newIndex(entries)
}

func mustCanonical(t *testing.T, dir string) string {
	t.Helper()
	c, err := folder.Canonical(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func must(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestFolderArg(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := folder.Home()
	x := filepath.Join(home, "x")
	target := filepath.Join(t.TempDir(), "target")
	link := filepath.Join(t.TempDir(), "link")
	must(t, os.Mkdir(x, 0o755), os.Mkdir(target, 0o755), os.Symlink(target, link))
	x, target = mustCanonical(t, x), mustCanonical(t, target)
	// Relative folders start from the current one, gone or not.
	t.Chdir(x)
	nothing := newIndex(nil)
	tests := []struct {
		arg  string
		ix   index
		want string
	}{
		{"~/x", nothing, x},
		{"~/x", saved(x), x},
		{"~", nothing, home},
		{"~/gone", nothing, home + "/gone"},
		{"/w/gone/../old", nothing, "/w/old"}, // gone, so as given, made absolute and clean
		{link, nothing, target},
		{link + "/", nothing, target},
		{".", nothing, x},
		{"..", nothing, home},
		{"gone/", nothing, x + "/gone"},
		{"~x", nothing, x + "/~x"}, // someone's home, which qenv doesn't look up
		// Gone under a symlink: saved under the path as given, or through the
		// symlink; the path as given wins.
		{link + "/gone", nothing, link + "/gone"},
		{link + "/gone", saved(target + "/gone"), target + "/gone"},
		{link + "/gone", saved(link+"/gone", target+"/gone"), link + "/gone"},
	}
	for _, tt := range tests {
		if got := folderArg(tt.arg, tt.ix); got != tt.want {
			t.Errorf("folderArg(%q, %v) = %q, want %q", tt.arg, tt.ix, got, tt.want)
		}
	}
}

// A parent folder moved elsewhere with a symlink left in its place: values saved
// for code/app before the move apply nowhere, as commands there run in
// disk/app. The path saved, as ls --all shows it, still names those values.
func TestFolderArgParentSymlinkedBack(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := mustCanonical(t, t.TempDir())
	app := filepath.Join(base, "code", "app")
	must(t, os.MkdirAll(app, 0o755))
	must(t, os.Rename(filepath.Join(base, "code"), filepath.Join(base, "disk")),
		os.Symlink(filepath.Join(base, "disk"), filepath.Join(base, "code")))
	live := filepath.Join(base, "disk", "app")
	tests := []struct {
		name string
		arg  string
		ix   index
		want string
	}{
		{"the path saved", app, saved(app), app},
		{"the path saved, though the folder has values too", app, saved(app, live), app},
		{"the folder, through the symlink", app, saved(live), live},
		{"the folder, by its own path", live, saved(app, live), live},
		{"nothing saved: the folder it leads to", app, newIndex(nil), live},
		{"a gone folder under the moved parent", filepath.Join(base, "code", "gone"), saved(filepath.Join(base, "disk", "gone")), filepath.Join(base, "disk", "gone")},
	}
	for _, tt := range tests {
		if got := folderArg(tt.arg, tt.ix); got != tt.want {
			t.Errorf("%s: folderArg(%q) = %q, want %q", tt.name, tt.arg, got, tt.want)
		}
	}
	// A shell that went through the symlink has $PWD on it; "." is still the
	// folder the kernel says, as for any folder.
	t.Chdir(app)
	if got := folderArg(".", saved(app, live)); got != live {
		t.Errorf("folderArg(.) in %s = %q, want %q", app, got, live)
	}
	if got := folderArg("../gone", newIndex(nil)); got != filepath.Join(base, "disk", "gone") {
		t.Errorf("folderArg(../gone) = %q, want it under disk", got)
	}
}

// With $HOME a symlink to the real home folder, the shell expands a suggested
// ~/proj to the link, while values are saved under the real path.
func TestFolderArgSymlinkedHome(t *testing.T) {
	real := mustCanonical(t, t.TempDir())
	link := filepath.Join(mustCanonical(t, t.TempDir()), "home")
	must(t, os.Symlink(real, link), os.Mkdir(filepath.Join(real, "x"), 0o755))
	t.Setenv("HOME", link)
	if folder.Home() != real {
		t.Fatalf("Home() = %q, want %q", folder.Home(), real)
	}
	gone := filepath.Join(real, "proj")
	tests := []struct {
		arg  string
		ix   index
		want string
	}{
		{link + "/proj", saved(gone), gone},
		{"~/proj", saved(gone), gone},
		{link + "/x", saved(real + "/x"), real + "/x"},
		{link + "/proj", newIndex(nil), link + "/proj"}, // gone, nothing saved: as given
	}
	for _, tt := range tests {
		if got := folderArg(tt.arg, tt.ix); got != tt.want {
			t.Errorf("folderArg(%q, %v) = %q, want %q", tt.arg, tt.ix, got, tt.want)
		}
	}
}

func TestWhyCantReceive(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tests := []struct{ to, want string }{
		{"/w/new", ""},
		{folder.Home(), "your home folder can't have values of its own"},
		{"/", "/ can't have values of its own"},
		{"/w/\xff", "this folder's path isn't valid UTF-8, so it can't have values of its own"},
		{"w/new", "folder path isn't absolute and clean"},
	}
	for _, tt := range tests {
		if got := whyCantReceive(tt.to); got != tt.want {
			t.Errorf("whyCantReceive(%q) = %q, want %q", tt.to, got, tt.want)
		}
	}
}

// fakeKeyring keeps values in memory. With fold, folders that differ only in
// case are one entry, as in a keyring that ignored case. Set calls numbered in
// failSets fail, as does deleting the name failDelete, and getting the name
// garble reads back something else. Read leaves out the entries in omit, as the
// keyring does with locked ones. Deleting the name lockAt locks it: that and
// everything after fails.
type fakeKeyring struct {
	values     map[keyring.Entry]string
	fold       bool
	sets       int
	gets       int
	failSets   map[int]bool
	failDelete string
	garble     string
	omit       map[keyring.Entry]bool
	lockAt     string
	locked     bool
}

func (f *fakeKeyring) Read(entries []keyring.Entry) (map[keyring.Entry]string, error) {
	out := map[keyring.Entry]string{}
	for _, e := range entries {
		if v, ok := f.values[f.key(e)]; ok && !f.omit[e] {
			out[e] = v
		}
	}
	return out, nil
}

func (f *fakeKeyring) key(e keyring.Entry) keyring.Entry {
	if f.fold {
		e.Folder = strings.ToLower(e.Folder)
	}
	return e
}

func (f *fakeKeyring) Set(e keyring.Entry, value string) error {
	f.sets++
	if f.failSets[f.sets] || f.locked {
		return keyring.ErrLocked
	}
	f.values[f.key(e)] = value
	return nil
}

func (f *fakeKeyring) Get(e keyring.Entry) (string, error) {
	f.gets++
	v, ok := f.values[f.key(e)]
	switch {
	case f.locked:
		return "", keyring.ErrLocked
	case !ok:
		return "", keyring.ErrNotFound
	case e.Name == f.garble:
		return v + "?", nil
	}
	return v, nil
}

func (f *fakeKeyring) Delete(e keyring.Entry) error {
	if e.Name == f.lockAt {
		f.locked = true
	}
	if f.locked {
		return keyring.ErrLocked
	}
	if e.Name == f.failDelete {
		return os.ErrPermission
	}
	if _, ok := f.values[f.key(e)]; !ok {
		return keyring.ErrNotFound
	}
	delete(f.values, f.key(e))
	return nil
}

func TestTransfer(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const old, to = "/w/old", "/w/new"
	o := func(name string) keyring.Entry { return keyring.Entry{Folder: old, Name: name} }
	n := func(name string) keyring.Entry { return keyring.Entry{Folder: to, Name: name} }
	from := map[string]string{"A": "a", "B": "b"}
	tests := []struct {
		name  string
		k     *fakeKeyring
		write []string
		stop  string
		after map[keyring.Entry]string
	}{
		{"writes what's missing, then deletes all", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("B"): "b"}},
			[]string{"A"}, "", map[keyring.Entry]string{n("A"): "a", n("B"): "b"}},
		{"a failed save deletes nothing", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b"}, failSets: map[int]bool{2: true}},
			[]string{"A", "B"}, "couldn't save B for /w/new (the keyring is locked); nothing was deleted from /w/old",
			map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("A"): "a"}},
		{"a value read back different deletes nothing", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b"}, garble: "A"},
			[]string{"A", "B"}, "couldn't save A for /w/new; nothing was deleted from /w/old",
			map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("A"): "a"}},
		{"a failed delete says how to finish", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b"}, failDelete: "A"},
			[]string{"A", "B"}, "couldn't delete A from /w/old (permission denied); its value is saved for /w/new too, so running this again finishes the move",
			map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("A"): "a", n("B"): "b"}},
	}
	for _, tt := range tests {
		notes, stop := transfer(tt.k, old, to, from, tt.write)
		if stop != tt.stop || notes != nil || !reflect.DeepEqual(tt.k.values, tt.after) {
			t.Errorf("%s: transfer = %q, %q; keyring %v\nwant %q, keyring %v", tt.name, notes, stop, tt.k.values, tt.stop, tt.after)
		}
	}

	// Locked partway through deleting: what was deleted can't be checked, but it
	// was saved and read back, so the move isn't said to have lost it. Once one
	// check fails, the rest aren't tried: each would ask to unlock again, as the
	// dismissed dialog did.
	k := &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b"}, lockAt: "B"}
	notes, stop := transfer(k, old, to, from, []string{"A", "B"})
	wantNotes := []string{"couldn't check that /w/new still has A, B (the keyring is locked)"}
	wantStop := "couldn't delete B from /w/old (the keyring is locked); its value is saved for /w/new too, so running this again finishes the move"
	after := map[keyring.Entry]string{o("B"): "b", n("A"): "a", n("B"): "b"}
	if !reflect.DeepEqual(notes, wantNotes) || stop != wantStop || !reflect.DeepEqual(k.values, after) {
		t.Errorf("locked partway: transfer = %q, %q; keyring %v\nwant %q, %q; keyring %v", notes, stop, k.values, wantNotes, wantStop, after)
	}
	if want := 3; k.gets != want { // A and B read back after saving, then A checked
		t.Errorf("locked partway: %d reads, want %d", k.gets, want)
	}
}

// If a keyring took two folders that differ only in case for one (say, a
// case-insensitive match), deleting the old folder's value would delete the
// only copy: the move saves it again, and says so.
func TestTransferResavesWhatDeletingOldTook(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const old, to = "/w/Shop", "/w/shop"
	k := &fakeKeyring{values: map[keyring.Entry]string{}, fold: true}
	must(t, k.Set(keyring.Entry{Folder: old, Name: "A"}, "a"))
	notes, stop := transfer(k, old, to, map[string]string{"A": "a"}, []string{"A"})
	got, err := k.Get(keyring.Entry{Folder: to, Name: "A"})
	want := []string{"after deleting A from /w/Shop, /w/shop no longer had it, so it was saved again"}
	if stop != "" || !reflect.DeepEqual(notes, want) || err != nil || got != "a" {
		t.Errorf("transfer = %q, %q; then Get = %q, %v", notes, stop, got, err)
	}

	// A delete that fails partway still checks what the deletes before it took.
	k = &fakeKeyring{values: map[keyring.Entry]string{}, fold: true, failDelete: "B"}
	must(t, k.Set(keyring.Entry{Folder: old, Name: "A"}, "a"), k.Set(keyring.Entry{Folder: old, Name: "B"}, "b"))
	notes, stop = transfer(k, old, to, map[string]string{"A": "a", "B": "b"}, []string{"A", "B"})
	want = []string{"after deleting A from /w/Shop, /w/shop no longer had it, so it was saved again"}
	wantStop := "couldn't delete B from /w/Shop (permission denied); its value is saved for /w/shop too, so running this again finishes the move"
	after := map[keyring.Entry]string{{Folder: to, Name: "A"}: "a", {Folder: to, Name: "B"}: "b"}
	if stop != wantStop || !reflect.DeepEqual(notes, want) || !reflect.DeepEqual(k.values, after) {
		t.Errorf("with a failed delete: transfer = %q, %q; keyring %v\nwant %q, %q; keyring %v", notes, stop, k.values, want, wantStop, after)
	}

	// And when saving it again fails too, it says the value may be lost.
	k = &fakeKeyring{values: map[keyring.Entry]string{}, fold: true, failSets: map[int]bool{3: true}}
	must(t, k.Set(keyring.Entry{Folder: old, Name: "A"}, "a"))
	notes, stop = transfer(k, old, to, map[string]string{"A": "a"}, []string{"A"})
	if want := "after deleting A from /w/Shop, /w/shop no longer had it, and saving it again failed (the keyring is locked); its value may be lost"; stop != want || notes != nil {
		t.Errorf("transfer = %q, %q; want stop %q", notes, stop, want)
	}

	// The names after it go unchecked then, and the move says so.
	k = &fakeKeyring{values: map[keyring.Entry]string{}, fold: true, failSets: map[int]bool{5: true}}
	must(t, k.Set(keyring.Entry{Folder: old, Name: "A"}, "a"), k.Set(keyring.Entry{Folder: old, Name: "B"}, "b"))
	notes, stop = transfer(k, old, to, map[string]string{"A": "a", "B": "b"}, []string{"A", "B"})
	want = []string{"couldn't check that /w/shop still has B (the keyring is locked)"}
	wantStop = "after deleting A from /w/Shop, /w/shop no longer had it, and saving it again failed (the keyring is locked); its value may be lost"
	if stop != wantStop || !reflect.DeepEqual(notes, want) || k.gets != 3 {
		t.Errorf("with a failed save again: transfer = %q, %q after %d reads\nwant %q, %q after 3", notes, stop, k.gets, want, wantStop)
	}

	// With a failed delete too, everything is said, what may be lost last.
	k = &fakeKeyring{values: map[keyring.Entry]string{}, fold: true, failSets: map[int]bool{5: true}, failDelete: "B"}
	must(t, k.Set(keyring.Entry{Folder: old, Name: "A"}, "a"), k.Set(keyring.Entry{Folder: old, Name: "B"}, "b"))
	notes, stop = transfer(k, old, to, map[string]string{"A": "a", "B": "b"}, []string{"A", "B"})
	want = []string{
		"couldn't check that /w/shop still has B (the keyring is locked)",
		"couldn't delete B from /w/Shop (permission denied); its value is saved for /w/shop too, so running this again finishes the move",
	}
	if stop != wantStop || !reflect.DeepEqual(notes, want) {
		t.Errorf("with a failed save again and a failed delete: transfer = %q, %q\nwant %q, %q", notes, stop, want, wantStop)
	}
}

func TestPlanMove(t *testing.T) {
	tests := []struct {
		name         string
		from, at     map[string]string
		write, clash []string
	}{
		{"nothing there yet", map[string]string{"B": "b", "A": "a"}, nil, []string{"A", "B"}, nil},
		// A name already there with the same value is left from an interrupted mv.
		{"some already moved", map[string]string{"A": "a", "B": "b", "C": "c"}, map[string]string{"B": "b"}, []string{"A", "C"}, nil},
		{"all already moved", map[string]string{"A": "a"}, map[string]string{"A": "a"}, nil, nil},
		{"other values there", map[string]string{"A": "a", "B": "b", "C": "c", "D": "d"}, map[string]string{"C": "x", "A": "a2", "B": "b"}, []string{"D"}, []string{"A", "C"}},
	}
	for _, tt := range tests {
		write, clash := planMove(tt.from, tt.at)
		if !reflect.DeepEqual(write, tt.write) || !reflect.DeepEqual(clash, tt.clash) {
			t.Errorf("%s: planMove = %q, %q; want %q, %q", tt.name, write, clash, tt.write, tt.clash)
		}
	}
}

func TestMoveMessages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tests := []struct{ got, want string }{
		{clashMessage("/w/shop2", []string{"DATABASE_URL"}),
			"/w/shop2 already has its own DATABASE_URL · to replace it, first run: qenv forget /w/shop2 DATABASE_URL"},
		{clashMessage("/w/My Projects/it's", []string{"A", "B"}),
			`/w/My Projects/it's already has its own A, B · to replace them, first run: qenv forget '/w/My Projects/it'\''s' A B`},
		{noValues("/w/nowhere"), "/w/nowhere has no values · qenv ls --all lists the folders that do"},
		{couldntSave("/w/old", "/w/new", "API_KEY", nil),
			"couldn't save API_KEY for /w/new; nothing was deleted from /w/old"},
		{couldntSave("/w/old", "/w/new", "API_KEY", os.ErrPermission),
			"couldn't save API_KEY for /w/new (permission denied); nothing was deleted from /w/old"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("got  %q\nwant %q", tt.got, tt.want)
		}
	}
}

func TestMoveValues(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const old, to = "/w/old", "/w/new"
	o := func(name string) keyring.Entry { return keyring.Entry{Folder: old, Name: name} }
	n := func(name string) keyring.Entry { return keyring.Entry{Folder: to, Name: name} }
	tests := []struct {
		name  string
		k     *fakeKeyring
		from  string
		moved []string
		stop  string
		after map[keyring.Entry]string
	}{
		{"moves every value", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("B"): "b"}},
			old, []string{"A", "B"}, "", map[keyring.Entry]string{n("A"): "a", n("B"): "b"}},
		{"the same folder", &fakeKeyring{values: map[keyring.Entry]string{n("A"): "a"}},
			to, nil, "that's the same folder", map[keyring.Entry]string{n("A"): "a"}},
		{"nothing to move", &fakeKeyring{values: map[keyring.Entry]string{n("A"): "a"}},
			"/w/empty", nil, "/w/empty has no values · qenv ls --all lists the folders that do", map[keyring.Entry]string{n("A"): "a"}},
		{"another value there", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", n("A"): "x"}},
			old, nil, "/w/new already has its own A · to replace it, first run: qenv forget /w/new A",
			map[keyring.Entry]string{o("A"): "a", n("A"): "x"}},
		// The keyring says the new folder has A, but its value didn't come back
		// (locked, say): it may differ, so it mustn't be replaced unseen.
		{"a value there that can't be read", &fakeKeyring{values: map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("A"): "x"},
			omit: map[keyring.Entry]bool{n("A"): true}},
			old, nil, "couldn't read A for /w/new; nothing was changed",
			map[keyring.Entry]string{o("A"): "a", o("B"): "b", n("A"): "x"}},
	}
	for _, tt := range tests {
		var entries []keyring.Entry
		for e := range tt.k.values {
			entries = append(entries, e)
		}
		moved, notes, stop := moveValues(tt.k, newIndex(entries), tt.from, to)
		if !reflect.DeepEqual(moved, tt.moved) || notes != nil || stop != tt.stop || !reflect.DeepEqual(tt.k.values, tt.after) {
			t.Errorf("%s: moveValues = %q, %q, %q; keyring %v\nwant %q, nil, %q; keyring %v",
				tt.name, moved, notes, stop, tt.k.values, tt.moved, tt.stop, tt.after)
		}
	}
}

func TestWorktreeOf(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := folder.Home()
	t.Chdir(home)
	got := worktreeOf(home+"/shop-fix", home+"/My Projects/shop", "old/shop")
	want := "~/shop-fix is a worktree of ~/My Projects/shop, which holds its values · " +
		"move them there with: qenv mv ~/old/shop ~/'My Projects/shop'"
	if got != want {
		t.Errorf("worktreeOf =\n%q\nwant\n%q", got, want)
	}
}
