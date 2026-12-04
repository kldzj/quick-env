package folder

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// git runs git with no config but its own and no GIT_ variables from outside
// (a hook sets GIT_DIR), so neither your settings nor the repository the tests
// run in can change what they see.
func git(t *testing.T, args ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	cmd := exec.Command("git", args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=qenv test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=qenv test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// repo makes a repository with one commit, which worktree add needs.
func repo(t *testing.T, dir string) {
	t.Helper()
	git(t, "init", "-q", dir)
	git(t, "-C", dir, "commit", "-q", "--allow-empty", "-m", "init")
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gitFile fails the test unless dir/.git is a file, so a test about .git files
// can't pass because git laid things out differently.
func gitFile(t *testing.T, dir string) {
	t.Helper()
	info, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("%s/.git is not a file (%v)", dir, err)
	}
}

// ancestors returns p, its parent, and so on up to /.
func ancestors(p string) []string {
	out := []string{p}
	for p != "/" {
		p = filepath.Dir(p)
		out = append(out, p)
	}
	return out
}

// resolve fails the test if Resolve errs or doesn't return within a few
// seconds, so a walk that loops or blocks fails instead of hanging the suite.
func resolve(t *testing.T, from string) Place {
	t.Helper()
	type result struct {
		p   Place
		err error
	}
	done := make(chan result, 1)
	go func() {
		p, err := Resolve(from)
		done <- result{p, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("Resolve(%q): %v", from, r.err)
		}
		return r.p
	case <-time.After(10 * time.Second):
		t.Fatalf("Resolve(%q) did not return", from)
		return Place{}
	}
}

func check(t *testing.T, from string, want Place) Place {
	t.Helper()
	got := resolve(t, from)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Resolve(%q)\n got %+v\nwant %+v", from, got, want)
	}
	return got
}

func TestPlainFolder(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	dir := filepath.Join(T, "a", "b")
	mkdir(t, dir)
	check(t, dir, Place{Dir: dir, Layers: ancestors(dir), Repo: ""})
}

func TestRepoSubfolder(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop := filepath.Join(T, "shop")
	git(t, "init", "-q", shop)
	src := filepath.Join(shop, "src")
	mkdir(t, src)
	check(t, src, Place{Dir: src, Layers: ancestors(src), Repo: shop})
}

func TestLinkedWorktree(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt := filepath.Join(T, "shop"), filepath.Join(T, "wt")
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", wt)
	gitFile(t, wt)
	src := filepath.Join(wt, "src")
	mkdir(t, src)
	check(t, src, Place{Dir: src, Layers: append([]string{src}, ancestors(shop)...), Repo: shop})
}

func TestWorktreeInsideRepo(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop := filepath.Join(T, "shop")
	x := filepath.Join(shop, ".worktrees", "x")
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", x)
	gitFile(t, x)
	check(t, x, Place{Dir: x, Layers: ancestors(shop), Repo: shop})
}

func TestBareRepoWorktree(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	src, bare, bwt := filepath.Join(T, "src"), filepath.Join(T, "bare.git"), filepath.Join(T, "bwt")
	repo(t, src)
	git(t, "clone", "-q", "--bare", src, bare)
	git(t, "-C", bare, "worktree", "add", bwt)
	gitFile(t, bwt)
	check(t, bwt, Place{Dir: bwt, Layers: ancestors(bare), Repo: bare})
}

func TestSeparateGitDir(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	sep, work, wt := filepath.Join(T, "sep.git"), filepath.Join(T, "sepwork"), filepath.Join(T, "sepwt")
	git(t, "init", "-q", "--separate-git-dir", sep, work)
	git(t, "-C", work, "commit", "-q", "--allow-empty", "-m", "init")
	git(t, "-C", work, "worktree", "add", wt)
	for _, dir := range []string{work, wt} {
		gitFile(t, dir)
		check(t, dir, Place{Dir: dir, Layers: ancestors(dir), Repo: dir})
	}
}

func TestSubmodule(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	lib, app := filepath.Join(T, "lib"), filepath.Join(T, "app")
	repo(t, lib)
	repo(t, app)
	git(t, "-C", app, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	sub := filepath.Join(app, "lib")
	gitFile(t, sub)
	src := filepath.Join(sub, "src")
	mkdir(t, src)
	check(t, src, Place{Dir: src, Layers: ancestors(src), Repo: sub})
}

func TestPrunedWorktree(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt := filepath.Join(T, "shop"), filepath.Join(T, "wt")
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", wt)
	if err := os.RemoveAll(filepath.Join(shop, ".git", "worktrees", "wt")); err != nil {
		t.Fatal(err)
	}
	gitFile(t, wt)
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

func TestPlantedGitFile(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt, evil := filepath.Join(T, "shop"), filepath.Join(T, "wt"), filepath.Join(T, "evil")
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", wt)
	// The record is live: it vouches for the worktree it names.
	check(t, wt, Place{Dir: wt, Layers: ancestors(shop), Repo: shop})
	write(t, filepath.Join(evil, ".git"), "gitdir: "+filepath.Join(shop, ".git", "worktrees", "wt")+"\n")
	check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil})
}

// worktree makes a repository at shop with a linked worktree at wt, and returns
// the gitdir line of wt's .git file.
func worktree(t *testing.T, shop, wt string) string {
	t.Helper()
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", wt)
	gitFile(t, wt)
	data, err := os.ReadFile(filepath.Join(wt, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// A .git file saved with Windows line endings still vouches.
func TestGitFileWithCRLF(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt := filepath.Join(T, "shop"), filepath.Join(T, "wt")
	line := worktree(t, shop, wt)
	write(t, filepath.Join(wt, ".git"), line+"\r\n")
	check(t, wt, Place{Dir: wt, Layers: ancestors(shop), Repo: shop})
}

// Only the first 4 KiB of a .git file are read, which hold its gitdir line.
func TestLongGitFile(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt := filepath.Join(T, "shop"), filepath.Join(T, "wt")
	line := worktree(t, shop, wt)
	write(t, filepath.Join(wt, ".git"), line+"\n"+strings.Repeat("# padding\n", 1000))
	check(t, wt, Place{Dir: wt, Layers: ancestors(shop), Repo: shop})
}

// A download can itself be a folder named .git, laid out as a repository's
// records, with a .git file of its own that they vouch for. Its parent then
// counts as the main folder, which the walk reaches anyway: it's the folder
// above. So the download gets nothing it wouldn't get by its path; only values
// saved for the download itself stop applying in it, and set there saves for
// the parent, which its preview names.
func TestDownloadNamedGit(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	dl := filepath.Join(T, "dl")
	d := filepath.Join(dl, ".git")
	write(t, filepath.Join(d, ".git"), "gitdir: worktrees/x\n")
	write(t, filepath.Join(d, "worktrees", "x", "gitdir"), "../../.git\n")
	check(t, d, Place{Dir: d, Layers: ancestors(dl), Repo: dl})
}

func TestFakeWorktreeRecord(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, dl := filepath.Join(T, "shop"), filepath.Join(T, "dl")
	evil, fake := filepath.Join(dl, "evil"), filepath.Join(dl, "fake.git")
	repo(t, shop)
	write(t, filepath.Join(evil, ".git"), "gitdir: ../fake.git/worktrees/x\n")
	write(t, filepath.Join(fake, "worktrees", "x", "gitdir"), "../../../evil/.git\n")
	write(t, filepath.Join(fake, "worktrees", "x", "commondir"), filepath.Join(shop, ".git")+"\n")

	notShop := func(p Place) {
		t.Helper()
		if p.Repo == shop || slices.Contains(p.Layers, shop) {
			t.Errorf("a downloaded folder claimed %s: %+v", shop, p)
		}
	}
	notShop(check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil}))

	// A bare repository of its own vouches only for folders in the download.
	write(t, filepath.Join(fake, "config"), "[core]\n\tbare = true\n")
	notShop(check(t, evil, Place{Dir: evil, Layers: ancestors(fake), Repo: fake}))
}

func TestGitSymlink(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, evil := filepath.Join(T, "shop"), filepath.Join(T, "evil")
	repo(t, shop)
	mkdir(t, evil)
	if err := os.Symlink(filepath.Join(shop, ".git"), filepath.Join(evil, ".git")); err != nil {
		t.Fatal(err)
	}
	check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil})
}

func TestDotfilesAtHome(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	home := filepath.Join(T, "home")
	mkdir(t, home)
	t.Setenv("HOME", home)
	git(t, "init", "-q", home)
	notes := filepath.Join(home, "notes")
	mkdir(t, notes)
	check(t, notes, Place{Dir: notes, Layers: ancestors(notes), Repo: ""})
}

func TestRelativeWorktreeLinks(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	main, wt := filepath.Join(T, "main"), filepath.Join(T, "wt")
	write(t, filepath.Join(main, ".git", "worktrees", "wt", "gitdir"), "../../../../wt/.git\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: ../main/.git/worktrees/wt\n")
	check(t, wt, Place{Dir: wt, Layers: ancestors(main), Repo: main})
}

func TestUnusualPathThroughSymlink(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	projects := filepath.Join(T, "My Projects")
	proj := filepath.Join(projects, "Müller's")
	repo(t, proj)
	src := filepath.Join(proj, "src")
	mkdir(t, src)
	if err := os.Symlink(projects, filepath.Join(T, "link")); err != nil {
		t.Fatal(err)
	}
	check(t, filepath.Join(T, "link", "Müller's", "src"), Place{Dir: src, Layers: ancestors(src), Repo: proj})
}

func TestWorktreeRecordInsideItself(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	wt := filepath.Join(T, "wt")
	record := filepath.Join(wt, "inner", ".git", "worktrees", "w")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+record+"\n")
	write(t, filepath.Join(record, "gitdir"), filepath.Join(wt, ".git")+"\n")
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

func TestRoot(t *testing.T) {
	check(t, "/", Place{Dir: "/", Layers: []string{"/"}, Repo: ""})
}

// The rest go beyond the cases git makes: each covers a rule the ones above
// don't reach.

// bareWorktree makes main a bare repository by hand, with a worktree at wt.
func bareWorktree(t *testing.T, main, name, wt string) {
	t.Helper()
	write(t, filepath.Join(main, "config"), "[core]\n\tbare = true\n")
	write(t, filepath.Join(main, "worktrees", name, "gitdir"), filepath.Join(wt, ".git")+"\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+filepath.Join(main, "worktrees", name)+"\n")
}

func TestSubmoduleWorktree(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	lib, app, wt := filepath.Join(T, "lib"), filepath.Join(T, "app"), filepath.Join(T, "subwt")
	repo(t, lib)
	repo(t, app)
	git(t, "-C", app, "-c", "protocol.file.allow=always", "submodule", "add", "-q", lib, "lib")
	git(t, "-C", filepath.Join(app, "lib"), "worktree", "add", wt)
	gitFile(t, wt)
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

func TestBareRepoInsideGitFolder(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	wt := filepath.Join(T, "wt")
	bareWorktree(t, filepath.Join(T, "shop", ".git", "modules", "lib"), "w", wt)
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

func TestMainFolderIsHome(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	home, wt := filepath.Join(T, "home"), filepath.Join(T, "wt")
	t.Setenv("HOME", home)
	bareWorktree(t, home, "w", wt)
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

// Folders in one download can vouch for each other in a circle: T/a/b is a
// worktree of T/c/d, and T/c one of T/a/b/x, which leads back to T/a/b. The walk
// still ends at / with no folder twice.
func TestWorktreesInACircle(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	ab, abx := filepath.Join(T, "a", "b"), filepath.Join(T, "a", "b", "x")
	c, cd := filepath.Join(T, "c"), filepath.Join(T, "c", "d")
	bareWorktree(t, cd, "n", ab)
	bareWorktree(t, abx, "m", c)
	check(t, ab, Place{Dir: ab, Layers: append([]string{cd, abx}, ancestors(ab)...), Repo: cd})
}

// A download can put a FIFO where a file is expected. Reading it must not wait
// for a writer that never comes.
func TestFIFOInRecords(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	evil, fake := filepath.Join(T, "dl", "evil"), filepath.Join(T, "dl", "fake.git")
	record := filepath.Join(fake, "worktrees", "x")
	fifo := func(path string) {
		t.Helper()
		mkdir(t, filepath.Dir(path))
		if err := syscall.Mkfifo(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(evil, ".git"), "gitdir: ../fake.git/worktrees/x\n")
	fifo(filepath.Join(record, "gitdir"))
	check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil})

	if err := os.Remove(filepath.Join(record, "gitdir")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(record, "gitdir"), "../../../evil/.git\n")
	fifo(filepath.Join(fake, "config"))
	check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil})

	other := filepath.Join(T, "dl", "other")
	fifo(filepath.Join(other, ".git"))
	check(t, other, Place{Dir: other, Layers: ancestors(other), Repo: other})

	// The two paths that go to Canonical: the .git file's gitdir, and the folder
	// a record's gitdir names.
	pipe := filepath.Join(T, "dl", "pipe")
	fifo(pipe)
	viaGitdir := filepath.Join(T, "dl", "via-gitdir")
	write(t, filepath.Join(viaGitdir, ".git"), "gitdir: "+pipe+"\n")
	check(t, viaGitdir, Place{Dir: viaGitdir, Layers: ancestors(viaGitdir), Repo: viaGitdir})

	viaRecord := filepath.Join(T, "dl", "via-record")
	write(t, filepath.Join(viaRecord, ".git"), "gitdir: ../fake2.git/worktrees/y\n")
	write(t, filepath.Join(T, "dl", "fake2.git", "worktrees", "y", "gitdir"), filepath.Join(pipe, ".git")+"\n")
	check(t, viaRecord, Place{Dir: viaRecord, Layers: ancestors(viaRecord), Repo: viaRecord})
}

func TestBareConfig(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	for config, want := range map[string]bool{
		"[core]\n\tbare = true\n":                  true,
		"[Core]\n\tBare = TRUE\n":                  true,
		"[core]\nbare=yes":                         true,
		"[core]\n\tbare = on\n":                    true,
		"[core]\r\n\tbare = 1\r\n":                 true,
		"[core] bare = true\n":                     true,
		"[core]\n\tbare = false\n":                 false,
		"[core]\n\tbare = true\n\tbare = false\n":  false,
		"[core]\n\tbare = false\n[core]\nbare = 1": true,
		"[core]\n\tbare = true\n[user]\n\tx = 1\n": true,
		"[remote \"origin\"]\n\tbare = true\n":     false,
		"[core \"x\"]\n\tbare = true\n":            false,
		"bare = true\n":                            false,
		"[core]\n\t# bare = true\n":                false,
		"[core]\n\tbarely = true\n":                false,
		"[core\n\tbare = true\n":                   false,
		"":                                         false,
	} {
		write(t, filepath.Join(T, "config"), config)
		if got := isBare(T); got != want {
			t.Errorf("isBare with config %q = %v, want %v", config, got, want)
		}
	}
	if err := os.Remove(filepath.Join(T, "config")); err != nil {
		t.Fatal(err)
	}
	if isBare(T) {
		t.Error("isBare without a config = true")
	}
}

func TestHere(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	dir := filepath.Join(T, "a")
	mkdir(t, dir)
	t.Chdir(dir)
	got, err := Here()
	if want := (Place{Dir: dir, Layers: ancestors(dir)}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Here() = %+v, %v; want %+v", got, err, want)
	}
}

func TestResolveMissing(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	if _, err := Resolve(filepath.Join(T, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("got %v, want fs.ErrNotExist", err)
	}
}

// Only a record in a worktrees folder that names this very .git file vouches.
func TestRecordElsewhere(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	main, wt := filepath.Join(T, "main"), filepath.Join(T, "wt")
	record := filepath.Join(main, ".git", "records", "wt")
	write(t, filepath.Join(record, "gitdir"), filepath.Join(wt, ".git")+"\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+record+"\n")
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})

	record = filepath.Join(main, ".git", "worktrees", "wt")
	write(t, filepath.Join(record, "gitdir"), filepath.Join(wt, "notgit")+"\n")
	write(t, filepath.Join(wt, ".git"), "gitdir: "+record+"\n")
	check(t, wt, Place{Dir: wt, Layers: ancestors(wt), Repo: wt})
}

func TestUnreadableGitFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read any file")
	}
	T := mustCanonical(t, t.TempDir())
	shop := filepath.Join(T, "shop")
	sub := filepath.Join(shop, "sub")
	mkdir(t, filepath.Join(shop, ".git"))
	write(t, filepath.Join(sub, ".git"), "gitdir: /nowhere\n")
	if err := os.Chmod(filepath.Join(sub, ".git"), 0); err != nil {
		t.Fatal(err)
	}
	check(t, sub, Place{Dir: sub, Layers: ancestors(sub), Repo: shop})
}

// A download can plant hundreds of .git files that vouch for each other: each
// folder of the chain a/a/… is a worktree of a folder at the bottom of the chain
// b/b/…, and the other way round. Unbounded, the walk ping-pongs between the
// chains and reads every record again on each climb, which takes minutes. At
// most maxRecords records are read, so it's quick and its layers stay few.
func TestManyPlantedWorktrees(t *testing.T) {
	const depth = 150
	T := mustCanonical(t, t.TempDir())
	a, b := T, T
	var as, bs []string
	for range depth {
		a, b = filepath.Join(a, "a"), filepath.Join(b, "b")
		as, bs = append(as, a), append(bs, b)
	}
	worktree := func(main, wt string) {
		record := filepath.Join(main, ".git", "worktrees", "w")
		write(t, filepath.Join(record, "gitdir"), filepath.Join(wt, ".git")+"\n")
		write(t, filepath.Join(wt, ".git"), "gitdir: "+record+"\n")
	}
	for k := range depth {
		worktree(filepath.Join(b, "x"+strconv.Itoa(k)), as[k])
		worktree(filepath.Join(a, "y"+strconv.Itoa(k)), bs[k])
	}

	p := resolve(t, a)
	if want := filepath.Join(b, "x"+strconv.Itoa(depth-1)); p.Repo != want {
		t.Errorf("Repo = %q, want %q", p.Repo, want)
	}
	jumps := 0
	for _, l := range p.Layers {
		if base := filepath.Base(l); base[0] == 'x' || base[0] == 'y' {
			jumps++
		}
	}
	if jumps > maxRecords {
		t.Errorf("%d layers are main folders reached by a jump, want at most %d", jumps, maxRecords)
	}
	if most := 2*depth + maxRecords + len(ancestors(T)); len(p.Layers) > most {
		t.Errorf("%d layers, want at most %d", len(p.Layers), most)
	}
	if len(p.Layers) == 0 || p.Layers[len(p.Layers)-1] != "/" {
		t.Errorf("layers don't end with /: %q", p.Layers)
	}
}

// A planted .git file can lead to a network mount that never answers, such as
// /net/<host>, which macOS mounts when it's looked at. Resolve gives up on it
// within its budget, counts the .git file as its own repository, and reads no
// more records after: the worktree further up isn't vouched for.
func TestStalledRecordsDontStallResolve(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop, wt := filepath.Join(T, "shop"), filepath.Join(T, "wt")
	repo(t, shop)
	git(t, "-C", shop, "worktree", "add", wt)
	evil := filepath.Join(wt, "dl", "evil")
	// A path in T: the stalled check runs on after the test, and a path under /net
	// would make macOS look for a host called nowhere.
	write(t, filepath.Join(evil, ".git"), "gitdir: "+filepath.Join(T, "nowhere", ".git", "worktrees", "x")+"\n")
	real, stall := vouches, make(chan struct{})
	vouches = func(d, home string, gitFile []byte) (string, bool) {
		if d == evil {
			<-stall
		}
		return real(d, home, gitFile)
	}
	t.Cleanup(func() { vouches = real; close(stall) })

	start := time.Now()
	check(t, evil, Place{Dir: evil, Layers: ancestors(evil), Repo: evil})
	if d := time.Since(start); d > budget+time.Second/2 {
		t.Errorf("Resolve took %v with a stalled record, want about %v", d, budget)
	}
}

// A slow filesystem (sshfs, NFS, a machine that's swapping) can run the budget
// out on an ordinary .git lookup. The folder it was looking at then counts as a
// repository of its own, so set and rm act on it, the nearest folder, and never
// on a farther one that happens to have values.
func TestSlowLookupKeepsTheNearestFolder(t *testing.T) {
	T := mustCanonical(t, t.TempDir())
	shop := filepath.Join(T, "shop")
	git(t, "init", "-q", shop)
	src := filepath.Join(shop, "src")
	mkdir(t, src)
	real, stall := lstat, make(chan struct{})
	lstat = func(path string) (os.FileInfo, error) {
		if path == filepath.Join(src, ".git") {
			<-stall
		}
		return real(path)
	}
	t.Cleanup(func() { lstat = real; close(stall) })
	check(t, src, Place{Dir: src, Layers: ancestors(src), Repo: src})
}

// When the check's answer and the deadline are both there, select picks either;
// the answer must win, or a slow but finished lookup is thrown away.
func TestBoundedKeepsAReadyAnswer(t *testing.T) {
	for range 200 {
		done := make(chan checked[int], 1)
		done <- checked[int]{v: 1}
		expired := make(chan time.Time, 1)
		expired <- time.Now()
		if v, err := await(done, expired); v != 1 || err != nil {
			t.Fatalf("await with both ready = %v, %v; want 1, nil", v, err)
		}
	}
}
