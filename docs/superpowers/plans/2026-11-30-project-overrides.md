# Project overrides Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let a folder (usually a git repository) have its own values for specific
variables, layered over the global ones, with `qenv set`/`rm` acting on the
project you're in and `-g` on global values.

**Architecture:** A new `internal/folder` package turns the current folder into a
`Place` (canonical path, the folders whose values apply nearest first, and the
repository you're in) by reading `.git` files, never running git. The keyring
grows an `Entry{Folder, Name}` API, with `Folder == ""` for global entries,
stored so v0.1 can't see folder entries. `cmd/qenv` layers the values in pure,
unit-tested functions (`layers.go`) and wires them into the commands.

**Tech Stack:** Go 1.26 (go.mod), godbus/dbus v5 (Secret Service),
`/usr/bin/security` (macOS), Python 3 e2e through a pty (`test/e2e.py`).

**Spec:** `docs/superpowers/specs/2026-11-29-project-overrides-design.md`.
Read it first. This plan settles what the spec leaves to the builder and doesn't
repeat its reasoning.

## Global Constraints

- **Dependencies:** none new. Keep exactly `godbus/dbus/v5 v5.2.4`,
  `golang.org/x/sys v0.49.0` and `golang.org/x/term v0.47.0`.
- **No git at runtime:** qenv never runs `git`, or any program except
  `/usr/bin/security` on macOS. Tests may run git.
- **Never the real keyring:** built binaries and keyring tests run only through
  `test/run.sh`, which uses a throwaway keyring. No manual `qenv` runs, not even
  `qenv ls`. Never run `qenv get`, `qenv env` or `qenv run --no-mask` outside
  `test/run.sh`.
- **The stash is read-only:** `stash@{0}` holds attempt 1. Read it with
  `git show 'stash@{0}^3:<path>'` (untracked files) or `git show 'stash@{0}:<path>'`.
  Never pop, apply or drop it.
- **Git:** no push without asking the user. Commit steps apply only if the user
  agreed to commits, on branch `project-overrides`.
- **Linux storage:**
  - Global entries keep attributes `{application: "qenv", name: NAME}`, label
    `qenv: NAME`.
  - Folder entries use `{application: "qenv-folder", folder: PATH, name: NAME}`,
    label `qenv: NAME (DISPLAY)`.
- **macOS storage:**
  - Global entries keep service `qenv`, account NAME.
  - Folder entries use service `qenv:` + PATH when every byte of PATH is in
    `[A-Za-z0-9/._+@~,=:%-]`, otherwise `qenv:b64:` +
    `base64.RawURLEncoding(PATH)`. Account NAME.
  - Label is `qenv: NAME (DISPLAY)`, with every rune outside printable ASCII, and
    every `'`, `"` and `\`, replaced by `_`.
- **Folder identity:** a folder is known by `folder.Canonical`, never by `$PWD`.
  Your home folder and `/` never hold values.
- **Display:** folders on screen go through `folder.Display` (home as `~`).
  Folders inside suggested commands go through `commandArg`.
- **Masking:** unchanged. Every value passed to a command that is at least 8
  runes long becomes `[qenv:NAME]`.
- **`qenv env`:** never prompts, never writes to stderr, always exits 0.
- **Exit codes:**
  - 2 for usage errors, including `-g` combined with `-p`.
  - 1 for refusals and all other errors.
  - `run` keeps passing through the command's own exit code.
- **Darwin compile check:** run
  `GOOS=darwin GOARCH=arm64 go vet ./... && GOOS=darwin GOARCH=amd64 go vet ./...`
  in every task that touches `internal/folder`, `internal/keyring` or `cmd/qenv`.
  It's the only macOS signal before CI.
- **Full check:** `test/run.sh` must pass at the end of every task.
- **Style:** match the existing code. Short doc comments that say why, plain
  user-facing words, and messages to stderr prefixed `qenv: ` for errors.

## Review Focus

These are the cases the spec implies and people will hit, but no single feature
test exercises. Each one's test lives in the task named.

1. **Folder paths with a space, a quote or an umlaut** (`~/My Projects/it's`):
   saving works, and every suggested command can be pasted back into a shell.
   Tests: `commandArg` (Task 5), keyring round-trips (Task 4), and the e2e
   "unusual path" case (Task 7).
2. **A shell that reached the folder through a symlink** (`$PWD` isn't the real
   path): it's the same folder as the real path, with the same values.
   Tests: `TestCanonicalIgnoresPWD` (Task 1) and the e2e "symlinked cwd" case
   (Task 6).
3. **Keyring entries qenv didn't write in the shape it expects:**
   - attempt 1's `scope` entries
   - KeePassXC's extra attributes
   - a relative `folder` attribute
   - a name that isn't a variable name

   None of these is applied, overwritten or `eval`'d. Tests: the Linux keyring
   tests (Task 4) and `TestNewIndexDropsInvalidNames` (Task 5).
4. **The current folder was deleted under the shell:** every command but `env` fails
   with a clear message, and `env` silently prints the global values. Test: the
   e2e "deleted cwd" case (Task 6).
5. **`mv` interrupted halfway, then run again:** names already at NEW with the
   same value aren't conflicts, so the second run finishes the move. Test: the
   e2e "mv resumes" case (Task 7).

---

### Task 1: Folder identity (`internal/folder`)

**Files:**
- Create: `internal/folder/folder.go`, `internal/folder/canonical_linux.go`, `internal/folder/canonical_darwin.go`
- Test: `internal/folder/folder_test.go`, `internal/folder/folder_darwin_test.go`

**Interfaces:**
- Produces:
  - `func Canonical(path string) (string, error)`: absolute, symlinks
    resolved, on macOS the spelling stored on disk. Fails if the path is
    missing (wrapping `fs.ErrNotExist`) or not a folder.
  - `func Home() string`: `Canonical(os.UserHomeDir())`, or `""` if unknown.
  - `func Display(path string) string`
  - `func CanHold(path string) bool`: false for `""`, `/` and `Home()`.

- [ ] **Step 1: Write the failing tests** in `folder_test.go`. Make every temp path canonical first: `T := mustCanonical(t, t.TempDir())`.

```go
func TestCanonicalResolvesSymlinks(t *testing.T)   // T/real, T/link -> T/real: Canonical(T/link) == T/real
func TestCanonicalIgnoresPWD(t *testing.T)         // t.Chdir(T/link); t.Setenv("PWD", T/link): Canonical(".") == T/real
func TestCanonicalUnusualNames(t *testing.T)       // dirs "a b", "Müller", "it's": Canonical(T/name) == T+"/"+name
func TestCanonicalRefusesFilesAndMissing(t *testing.T) // file -> err; T/missing -> errors.Is(err, fs.ErrNotExist)
func TestHomeDisplayCanHold(t *testing.T) {
	home := filepath.Join(T, "home") // mkdir; t.Setenv("HOME", home)
	// Home() == home
	// Display(home) == "~"; Display(home+"/a b") == "~/a b"
	// Display(T+"/homex") == T+"/homex"         (a sibling sharing the prefix isn't under home)
	// Display("/etc") == "/etc"
	// Display(home+"/x\x1b[2J") == strconv.Quote("~/x\x1b[2J")   (control characters can't reach the terminal)
	// CanHold(home) == false; CanHold("/") == false; CanHold("") == false; CanHold(home+"/a") == true
}
func TestWithoutHome(t *testing.T) // t.Setenv("HOME", ""): Home() == ""; Display("/a") == "/a"; CanHold("/a") == true
```

`folder_darwin_test.go` (`//go:build darwin`):

```go
// mkdir T/Shop; skip if os.Stat(T+"/shop") fails (case-sensitive volume).
// Canonical(T+"/shop") == Canonical(T+"/SHOP") == T+"/Shop"
func TestCanonicalUsesOnDiskCase(t *testing.T)
// mkdir T+"/Müller" (composed); skip if os.Stat(T+"/Müller") fails.
// Canonical(T+"/Müller") == T+"/Müller"
func TestCanonicalUsesOnDiskNormalization(t *testing.T)
```

- [ ] **Step 2: Run** `go test ./internal/folder/`. Expected: FAIL (package doesn't compile).

- [ ] **Step 3: Implement.**
  - **Linux:** `canonical` does `filepath.Abs`, then `filepath.EvalSymlinks`, then
    `os.Stat`, and must find a folder.
  - **Darwin:** `canonical` uses `os.Open` and `f.Stat` (must be a folder), then
    `unix.F_GETPATH`. x/sys v0.49.0 has no wrapper for that call. Its only
    exported pointer-passing fcntl is `FcntlFstore`, so call:

    ```go
    buf := make([]byte, unix.PathMax)
    // x/sys has no F_GETPATH wrapper; FcntlFstore is the exported fcntl that passes a
    // pointer, and the kernel only writes the path into buf.
    err := unix.FcntlFstore(f.Fd(), unix.F_GETPATH, (*unix.Fstore_t)(unsafe.Pointer(&buf[0])))
    path := unix.ByteSliceToString(buf)
    ```

    Don't use `FcntlInt` with a pointer cast to an int: the buffer could move
    before the call.
  - **`Display`:**
    - `home` → `~`; `home+"/…"` → `~/…`.
    - If any rune fails `unicode.IsPrint` (a space is allowed), return
      `strconv.Quote` of the result.
    - Never shorten when `Home()` is `""` or `/`.

- [ ] **Step 4: Run** `go test ./internal/folder/` and the darwin compile check. Expected: PASS. The darwin tests only compile here; Task 9 runs them.

- [ ] **Step 5: Commit** (if agreed): `git add internal/folder && git commit -m "folder: identify folders by their canonical path"`

---

### Task 2: Where a command runs (`folder.Resolve`)

**Files:**
- Create: `internal/folder/resolve.go`
- Test: `internal/folder/resolve_test.go`

**Interfaces:**
- Consumes: `Canonical`, `Home` (Task 1).
- Produces:

```go
// Place is where a command runs, worked out from .git files without running git.
type Place struct {
	Dir    string   // the folder itself, canonical
	Layers []string // folders whose values apply here, nearest first, ending with "/"
	Repo   string   // the repository it's in; for a vouched worktree, the main folder; "" outside git
}
func Resolve(dir string) (Place, error) // canonicalises dir itself
func Here() (Place, error)              // Resolve(".")
```

**Rules**, from the spec's "Which values apply here" and "This project":

1. **Walk.** Start at `d := Dir` and step to `filepath.Dir(layer)` until `/`.
   - Each step appends a layer: `d`, or the main folder M when `d` is a vouched
     worktree's top folder. The walk then continues above M.
   - Keep a visited set, so no folder is appended twice and the walk can't loop.
2. **`.git` at `d`**, checked with `os.Lstat`:
   - missing, or `d` is `Home()`: ignore it and keep walking.
   - a directory, a symlink, or anything other than a regular file: `d` is a
     repository of its own.
   - a regular file: vouch for it (rule 3). Vouched means `d` is a worktree of
     main folder M. Otherwise `d` is a repository of its own.
3. **Vouching for a `.git` file:**
   - Read at most 4 KiB. The first line must be `gitdir: X`. Resolve a relative X
     against `d`.
   - `G := Canonical(X)`. `filepath.Base(filepath.Dir(G))` must be `worktrees`.
     Then `R := filepath.Dir(filepath.Dir(G))`.
   - Read `G/gitdir` (at most 4 KiB, trimmed) as B. Resolve a relative B against
     G. Then `filepath.Base(B)` must be `.git`, and `Canonical(filepath.Dir(B))`
     must equal `d`.
   - Never read `G/commondir`.
4. **The main folder M:**
   - If `filepath.Base(R) == ".git"`, M is `filepath.Dir(R)`.
   - Otherwise R must be a bare repository: its `config` has, in section
     `[core]`, `bare = true`. Match the section and key case-insensitively; also
     accept `yes`, `on` and `1`. M is then R.
   - In both cases, no path component of M may be `.git`.
   - M must not be `Home()` or `/`, and must not be `d` or inside `d`.
   - If any check fails, `d` is not vouched.
5. **`Repo`:** the first repository found on the walk. For a vouched worktree,
   that's M. A repository at `Home()` or `/` never counts.

- [ ] **Step 1: Write the failing tests.**
  - **Setup:**
    - Run git through a helper with a hermetic environment:
      `GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, and author and
      committer name and email set.
    - Skip if git isn't installed.
    - Make every repository's first commit with `commit -q --allow-empty -m init`
      before running `worktree add`.
    - Make `T` canonical with `Canonical(t.TempDir())`.
    - `ancestors(p)` returns p, its parent, and so on up to `/`.
  - **Assertions:** assert the whole `Place` with `reflect.DeepEqual`.

| Test | Setup | Resolve from | Repo | Layers |
|---|---|---|---|---|
| `TestPlainFolder` | `T/a/b` | `T/a/b` | `""` | `ancestors(T/a/b)` |
| `TestRepoSubfolder` | `git init T/shop`, `T/shop/src` | `T/shop/src` | `T/shop` | `ancestors(T/shop/src)` |
| `TestLinkedWorktree` | `git -C T/shop worktree add T/wt`, `T/wt/src` | `T/wt/src` | `T/shop` | `[T/wt/src] + ancestors(T/shop)` |
| `TestWorktreeInsideRepo` | `worktree add T/shop/.worktrees/x` | `T/shop/.worktrees/x` | `T/shop` | `ancestors(T/shop)` |
| `TestBareRepoWorktree` | `git clone -q --bare T/src T/bare.git`, then `git -C T/bare.git worktree add T/bwt` | `T/bwt` | `T/bare.git` | `ancestors(T/bare.git)` |
| `TestSeparateGitDir` | `git init --separate-git-dir T/sep.git T/sepwork`, then `worktree add T/sepwt` | `T/sepwork`, then `T/sepwt` | the folder itself | its own `ancestors` |
| `TestSubmodule` | `T/lib` and `T/app` repos, then `git -C T/app -c protocol.file.allow=always submodule add -q T/lib lib` | `T/app/lib/src` | `T/app/lib` | `ancestors(T/app/lib/src)` |
| `TestPrunedWorktree` | worktree `T/wt`, then `os.RemoveAll(T/shop/.git/worktrees/wt)` | `T/wt` | `T/wt` | `ancestors(T/wt)` |
| `TestPlantedGitFile` | worktree `T/wt` exists; `T/evil/.git` = `gitdir: T/shop/.git/worktrees/wt` | `T/evil` | `T/evil` | `ancestors(T/evil)` |
| `TestFakeWorktreeRecord` | `T/dl/evil/.git` = `gitdir: ../fake.git/worktrees/x`; `T/dl/fake.git/worktrees/x/gitdir` = `../../../evil/.git`; `…/commondir` = `T/shop/.git` | `T/dl/evil` | `T/dl/evil`; after also writing `T/dl/fake.git/config` with `[core]\n\tbare = true`, it's `T/dl/fake.git` | must never contain `T/shop` |
| `TestGitSymlink` | `T/evil/.git` symlink to `T/shop/.git` | `T/evil` | `T/evil` | `ancestors(T/evil)` |
| `TestDotfilesAtHome` | `t.Setenv("HOME", T/home)`, `git init T/home`, `T/home/notes` | `T/home/notes` | `""` | `ancestors(T/home/notes)` |
| `TestRelativeWorktreeLinks` | by hand: `T/main/.git/worktrees/wt/gitdir` = `../../../../wt/.git`, `T/wt/.git` = `gitdir: ../main/.git/worktrees/wt` | `T/wt` | `T/main` | `ancestors(T/main)` |
| `TestUnusualPathThroughSymlink` | repo `T/My Projects/Müller's`; `T/link` → `T/My Projects` | `T/link/Müller's/src` | `T/My Projects/Müller's` | `ancestors(T/My Projects/Müller's/src)` |
| `TestWorktreeRecordInsideItself` | `T/wt/.git` = `gitdir: T/wt/inner/.git/worktrees/w`; that record's `gitdir` → `T/wt/.git` | `T/wt` | `T/wt` | `ancestors(T/wt)` (terminates) |
| `TestRoot` | none | `/` | `""` | `["/"]` |

- [ ] **Step 2: Run** `go test ./internal/folder/`. Expected: FAIL (undefined: Resolve).

- [ ] **Step 3: Implement** `Resolve` and `Here` in `resolve.go` following the rules above.
  - Recovering attempt 1's `readGitFile`/`linksBack` helpers via `git show` is
    fine.
  - `commonDir` and the "return the starting folder" fallbacks must not come
    along.
  - An unreadable `.git` (permission error) counts as missing.

- [ ] **Step 4: Run** `go test ./internal/folder/` and the darwin compile check. Expected: PASS.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "folder: work out a folder's repository and layers from git's own records"`

---

### Task 3: Entry type and macOS service names (`internal/keyring`, pure)

**Files:**
- Modify: `internal/keyring/keyring.go`, `internal/keyring/security.go`, `internal/keyring/keyring_darwin.go` (only `All`, which switches to `dumpEntries`)
- Test: `internal/keyring/security_test.go`, new `internal/keyring/entry_test.go`

**Interfaces:**
- Consumes: `folder.Display` (Task 1).
- Produces (in `keyring.go`):

```go
// Entry identifies one saved value: a variable name, and the folder it's saved for.
type Entry struct{ Folder, Name string }
const Global = ""                           // the Folder of global entries
var ErrBadFolder = errors.New("folder path isn't valid UTF-8")
func CheckFolder(f string) error            // "" ok; else absolute, == filepath.Clean(f), no NUL; invalid UTF-8 -> ErrBadFolder
func label(e Entry) string                  // "qenv: NAME" | "qenv: NAME (" + folder.Display(f) + ")"
```

In `security.go` (built everywhere):

```go
func serviceName(folder string) string                    // see Global Constraints
func folderFromService(svce string) (folder string, ok bool) // "qenv" -> ("", true); raw and b64 forms decoded; result must pass CheckFolder and be non-empty
func dumpEntries(out string) []Entry                       // replaces parseDump; class "genp" only, in dump order
func keychainLabel(e Entry) string                         // label(e), sanitised as in Global Constraints
```

- [ ] **Step 1: Write the failing tests.**
  - **`TestServiceName`:**
    - `""` → `qenv`
    - `/Users/me/projects/shop` → `qenv:/Users/me/projects/shop`
    - `/Users/me/My Projects`, `/Users/me/Müller`, `/a/it's` and `/a/b(c)` →
      `qenv:b64:` + `base64.RawURLEncoding.EncodeToString([]byte(path))`
  - **`TestFolderFromService`:**
    - Each of those services round-trips.
    - These return `ok == false`: `qenv:relative`, `qenv:b64:!!`,
      `qenv:b64:` + encoded `relative`, `gh:github.com`, and `qenvx`.
  - **`TestDumpEntries`:**
    - Extend `dumpFixture` with a genp record whose svce is
      `qenv:/Users/x/shop` (acct `DATABASE_URL`).
    - Add one whose svce is the `qenv:b64:` form of `/Users/x/My Projects`
      (acct `API_KEY`).
    - Add one whose svce is printed as hex:
      `"svce"<blob>=0x71656E763A  "qenv:"`, which must be ignored.
    - Expected result:
      `[]Entry{{"", "QUOTED"}, {"", "NAME"}, {"/Users/x/shop", "DATABASE_URL"}, {"/Users/x/My Projects", "API_KEY"}}`.
      The `inet` IMPOSTOR record stays ignored.
  - **`TestKeychainLabel`:** `folder.Home` only counts a home folder that exists,
    so use `home := <canonical t.TempDir()>` and `t.Setenv("HOME", home)`. The
    labelled folder itself needn't exist.
    - `{"", "HF_TOKEN"}` → `qenv: HF_TOKEN`
    - `{home + "/My Projects/Müller's", "API_KEY"}` →
      `qenv: API_KEY (~/My Projects/M_ller_s)`
    - `label` of the same entry (Linux keeps it unsanitised) →
      `qenv: API_KEY (~/My Projects/Müller's)`
  - **`TestCheckFolder`:**
    - `""` → ok
    - `/a/b` → ok
    - `a/b` → error
    - `/a/../b` → error
    - `"/a\x00b"` → error
    - `"/a/\xff"` → `errors.Is(err, ErrBadFolder)`

- [ ] **Step 2: Run** `go test ./internal/keyring/`. Expected: FAIL.

- [ ] **Step 3: Implement.** Switch `keyring_darwin.go`'s `All` from `parseDump` to the global entries of `dumpEntries`; otherwise leave the backends alone.

- [ ] **Step 4: Run** `go test ./internal/keyring/`, the darwin compile check, and `test/run.sh`. Expected: PASS, with v0.1 behaviour unchanged.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "keyring: entry type and Keychain service names for folder values"`

---

### Task 4: Keyring stores folder values (both backends)

This changes the API on both platforms and its callers together, so the tree
always builds.

**Files:**
- Modify: `internal/keyring/keyring.go` (package doc), `keyring_linux.go`, `keyring_darwin.go`, `cmd/qenv/main.go` (mechanical caller updates)
- Test: `internal/keyring/keyring_test.go`, `keyring_linux_test.go`, `keyring_darwin_test.go`

**Interfaces:**
- Consumes: `Entry`, `Global`, `CheckFolder`, `label`, `serviceName`, `dumpEntries`, `keychainLabel` (Task 3).
- Produces. `All()` is removed. On both platforms:

```go
func (k *Keyring) Entries() ([]Entry, error)                     // every entry it can see; reads no secrets
func (k *Keyring) Read(entries []Entry) (map[Entry]string, error) // values of those that exist; missing ones left out
func (k *Keyring) Get(e Entry) (string, error)                   // ErrNotFound if missing
func (k *Keyring) Set(e Entry, value string) error               // CheckFolder first
func (k *Keyring) Delete(e Entry) error                          // ErrNotFound if missing; removes duplicates
```

**Locked-keyring rules:**
- **Interactive:** `Entries` and `Read` unlock, which shows the dialog.
- **Non-interactive, Linux:** they skip locked items and return what they have
  with `ErrLocked`.
- **Non-interactive, macOS:** `Read` stops at the first failure and returns what
  it has with that error. `dump-keychain` works while the keychain is locked.

**Linux details:**
- A private `scan()` runs `SearchItems` for `{application: qenv}` and
  `{application: qenv-folder}`, reads each item's `Attributes`, and maps item
  paths to entries.
- A global entry needs a non-empty `name`, and its item must have no `scope` and
  no `folder` attribute. Other attributes don't matter (KeePassXC).
- A folder entry needs a non-empty `name` and a `folder` that passes
  `CheckFolder`.
- `Read` makes one `GetSecrets` call for all wanted items.
- `Set` unlocks the default collection as today. It then updates the first item
  `scan` maps to `e` with `Item.SetSecret`, deletes any further ones
  (duplicates), and otherwise calls `CreateItem` with `replace=false` and the
  label from `label(e)`. This applies to global entries too. `replace=true`
  matches a subset of attributes, which is attempt 1's bug.
- Recovering attempt 1's `SetSecret`/`deleteItem` code via `git show` is fine.

**macOS details:**
- `Entries` runs one `dump-keychain` and returns `dumpEntries`.
- `Get` and `Delete` pass `-s serviceName(e.Folder)` as an argument.
- `Set`'s `-i` line uses `serviceName` and `-l '<keychainLabel>'`, and keeps the
  read-back check.

- [ ] **Step 1: Write the failing tests.**
  - **Shared changes:**
    - Port the existing `keyring_test.go` tests to the Entry API: global entries,
      with `Read` replacing `All`.
    - `openTest` deletes every entry `Entries()` returns, both at the start and
      in `t.Cleanup`, so Go tests never leave folder entries for e2e.
    - Folder paths in tests start with `/qenv-test/` and never exist on disk.
  - **New tests in `keyring_test.go`:**
    - `TestFolderAndGlobalValuesStayApart`:
      - `Set({"", "A"}, "g")` and `Set({"/qenv-test/a", "A"}, "f")`.
      - Each `Get` returns its own value.
      - `Entries` holds exactly those two.
      - Deleting the folder entry leaves the global one.
    - `TestSavingOneFolderLeavesTheOthers`:
      - Save the same name globally, at `/qenv-test/a` and at `/qenv-test/b`.
      - Set `/qenv-test/a` twice.
      - The other two keep their values, and `Entries` has 3 items.
    - `TestUnusualFolderPathsRoundTrip`: for each of these, Set, Get, check it
      appears in Entries, then Delete:
      - `/qenv-test/My Projects/shop`
      - `/qenv-test/Müller/ß`
      - `` /qenv-test/it's "quoted" \back ``
      - `"/qenv-test/" + strings.Repeat("deep-folder/", 80)` (trimmed of its
        trailing slash, about 970 bytes)
    - `TestFolderPathMustBeValid`:
      - `Set({"relative/x", "A"}, …)` errors.
      - `Set({"/qenv-test/\xff", "A"}, …)` errors with
        `errors.Is(err, ErrBadFolder)`.
    - `TestReadReturnsOnlyWhatsAsked`: of three saved entries, `Read` of two
      returns exactly those two.
  - **`keyring_linux_test.go`:** add a `createRaw(t, attrs, value) dbus.ObjectPath`
    helper using `CreateItem` with `replace=false`.
    - `TestV01SearchSeesNoFolderValues`:
      - Save `{"", "A"}` and `{"/qenv-test/a", "A"}`.
      - A raw `SearchItems{application: qenv, name: A}` returns exactly one item.
    - `TestGlobalWithExtraAttributesCounts`:
      - `createRaw({application: qenv, name: KPX, Title: KPX, UserName: ""}, "v")`.
      - `Entries` contains `{"", "KPX"}`, and `Get` returns `v`.
    - `TestAttempt1ScopeEntriesAreIgnored`:
      - `createRaw({application: qenv, name: OLD, scope: shop}, "s")`.
      - It's not in `Entries`, and `Get({"", "OLD"})` returns `ErrNotFound`.
      - After `Set({"", "OLD"}, "new")`, the raw item still holds `s` (check with
        `GetSecrets`).
      - `Delete({"", "OLD"})` leaves the raw item.
    - `TestMalformedFolderEntriesAreIgnored`:
      `createRaw({application: qenv-folder, folder: "relative", name: X}, "v")`
      isn't in `Entries`.
  - **`keyring_darwin_test.go`:** `TestDumpShowsBothServiceForms`.
    - Save `/qenv-test/shop` and `/qenv-test/My Projects`.
    - `security dump-keychain $QENV_KEYCHAIN` output contains
      `"svce"<blob>="qenv:/qenv-test/shop"` and `"svce"<blob>="qenv:b64:<encoded>"`.

- [ ] **Step 2: Run** `test/run.sh`. Expected: FAIL to compile (the Entry API doesn't exist yet).

- [ ] **Step 3: Implement** both backends.
  - Update `cmd/qenv/main.go` mechanically: `keyring.Entry{Name: name}` for
    `set`, `rm` and `get`.
  - `loadAll` and `cmdEnv` call `Entries()`, keep the `Global` ones, and `Read`
    them.
  - Behaviour must stay identical to v0.1.

- [ ] **Step 4: Run** `test/run.sh` and the darwin compile check. Expected: PASS. Existing e2e is unchanged and still passes.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "keyring: store values per folder, apart from global ones"`

---

### Task 5: Layering and messages (pure, `cmd/qenv/layers.go`)

**Files:**
- Create: `cmd/qenv/layers.go`
- Modify: `cmd/qenv/vars.go`: `setPreview`; add `parseFlags`; remove `onlyValidNames`, whose job moves to `newIndex`.
- Test: `cmd/qenv/layers_test.go`, `cmd/qenv/vars_test.go`

**Interfaces:**
- Consumes: `keyring.Entry`, `keyring.Global` (Task 3); `folder.Place`, `folder.Display`, `folder.CanHold` (Tasks 1–2).
- Produces:

```go
type index map[string]map[string]bool       // folder ("" = global) -> names saved there
func newIndex(entries []keyring.Entry) index // drops names failing environ.ValidName
func (ix index) has(folder, name string) bool
func (ix index) add(e keyring.Entry)
func (ix index) remove(e keyring.Entry)
func (ix index) names(folder string) []string // sorted
func (ix index) folders() []string            // sorted, without Global

func providers(layers []string, ix index, name string) []string // where name is saved among layers, nearest first, then Global if global
func applied(layers []string, ix index) map[string]string       // name -> providers(...)[0]
func thisProject(p folder.Place, ix index) string               // p.Repo, else first layer with values that CanHold, else Global
func shadowed(target string, layers []string, ix index, name string) (string, bool) // nearest provider farther than target; false for target Global

func where(target string) string          // "every folder" | folder.Display(target)
func commandArg(path string) string       // Display(path), single-quoted ('\'' for ') unless every byte is in [A-Za-z0-9/._~+@%,=:-]
func replacesNote(old string) string      // "replaces " + prompt.Mask(old)
func overridesNote(from, value string) string // "overrides <Display>'s <mask>" | "overrides the global <mask>"
func afterSave(target string, layers []string, ix index, name string) string   // ix already has the new entry
func afterRemove(target string, layers []string, ix index, name string) string // ix no longer has it
func notOwn(target string, layers []string, ix index, name string) string      // rm when target has no own value; no "qenv: " prefix
func projectListing(project string, layers []string, ix index, values map[string]string) string
func allListing(ix index, values map[keyring.Entry]string, exists func(string) bool) string

// in vars.go
func setPreview(name, value, note string) string // "NAME=<mask>" + "  (" + note + ")" if note != ""
func parseFlags(args []string, known ...string) (map[string]bool, []string, error) // "--global" or "-g" (first letter) anywhere; unknown "-x" -> error "unknown option -x"
```

- [ ] **Step 1: Write the failing tests.**
  - **Fixture:**
    - Set `HOME` to a temp folder so `/w` paths display as they are.
    - `L := []string{"/w/clients/acme/api/src", "/w/clients/acme/api", "/w/clients/acme", "/w/clients", "/w", "/"}`.
    - `ix` has `""`: {OPENROUTER_API_KEY, DATABASE_URL}, `/w/clients/acme`:
      {ACME_API_KEY}, `/w/clients/acme/api`: {DATABASE_URL}, and
      `/w/clients/acme/api/src/deeper`: {ACME_API_KEY}, which is below and so
      never applies.
  - **Layering:**
    - `TestProviders`:
      - `providers(L, ix, "DATABASE_URL") == ["/w/clients/acme/api", ""]`
      - `providers(L, ix, "ACME_API_KEY") == ["/w/clients/acme"]`
      - `providers(L, ix, "NOPE") == nil`
    - `TestApplied`: `{DATABASE_URL: "/w/clients/acme/api", ACME_API_KEY: "/w/clients/acme", OPENROUTER_API_KEY: ""}`.
    - `TestNewIndexDropsInvalidNames`: entries named `API_TOKEN`,
      `x; touch /tmp/pwnd`, `$(id)` and `1BAD` give an index with only
      API_TOKEN. This replaces `TestOnlyValidNamesDropsAnythingElse`.
    - `TestThisProject`:
      - `Place{Repo: "/w/clients/acme/api", Layers: L}` → `/w/clients/acme/api`.
      - Repo `""` with layers of `/w/clients/acme/notes` → `/w/clients/acme`.
      - Without values → `""`.
      - When the only layer with values is the temp HOME → `""`.
    - `TestShadowed`:
      - (api, DATABASE_URL) → ("", true)
      - (api, ACME_API_KEY) → ("/w/clients/acme", true)
      - (acme, ACME_API_KEY) → false
      - ("", anything) → false
  - **Messages:** exact strings.
    - `TestAfterSave`:
      - api, DATABASE_URL: `saved DATABASE_URL for /w/clients/acme/api · use it with: qenv run -- COMMAND`
      - "", OPENROUTER_API_KEY: `saved OPENROUTER_API_KEY for every folder · use it with: qenv run -- COMMAND`
      - "", ACME_API_KEY (global added): `saved ACME_API_KEY for every folder · here /w/clients/acme's own value still wins`
      - target `/x`, layers `[/x/src, /x, /]`, `/x/src` and `/x` both have
        DATABASE_URL: `saved DATABASE_URL for /x · here /x/src's own value still wins (qenv forget /x/src DATABASE_URL)`
    - `TestAfterRemove`:
      - api DATABASE_URL removed, global remains: `removed DATABASE_URL for /w/clients/acme/api · commands here now get the global value`
      - api ACME_API_KEY removed, acme remains: `removed ACME_API_KEY for /w/clients/acme/api · commands here now get /w/clients/acme's value`
      - nothing remains: `removed DATABASE_URL for /w/clients/acme/api`
      - global removed, nothing remains: `removed the global OPENROUTER_API_KEY`
      - global removed, acme remains: `removed the global ACME_API_KEY · commands here still get /w/clients/acme's own value`
    - `TestNotOwn`:
      - shop project (layers of `/w/projects/shop`), global DATABASE_URL: `/w/projects/shop has no DATABASE_URL of its own · to remove the global one: qenv rm -g DATABASE_URL`
      - api, ACME_API_KEY: `/w/clients/acme/api has no ACME_API_KEY of its own · it comes from /w/clients/acme (qenv forget /w/clients/acme ACME_API_KEY)`
      - NOPE: `no saved variable NOPE`
      - target "", ACME_API_KEY: `no global ACME_API_KEY · commands here get /w/clients/acme's own value`
    - `TestCommandArg`:
      - `/w/a` → `/w/a`
      - `/w/My Projects` → `'/w/My Projects'`
      - `/w/it's` → `'/w/it'\''s'`
      - under HOME: `~/x`
  - **Previews:** `TestSetPreview`:
    - `setPreview("HF_TOKEN", "hf_secretvalue1234", "") == "HF_TOKEN=••••••••1234"`
    - `setPreview(..., replacesNote("hf_oldvalue99abcd")) == "HF_TOKEN=••••••••1234  (replaces ••••••••abcd)"`
    - `overridesNote("/w/clients/acme", "acme-secret-3f9a") == "overrides /w/clients/acme's ••••••••3f9a"`
    - `overridesNote("", "sk-or-global-77dc") == "overrides the global ••••••••77dc"`
  - **Listings:**
    - `TestProjectListing`: values are DATABASE_URL `postgres://api-a91f`,
      ACME_API_KEY `acme-secret-3f9a` and OPENROUTER_API_KEY `sk-or-global-77dc`.
      Rows are ordered by source, nearest first and global last, then by name.
      Columns are separated by two spaces and padded by runes. Rows without a
      note have no trailing spaces.

      ```
      /w/clients/acme/api
        DATABASE_URL        /w/clients/acme/api  ••••••••a91f  overrides global
        ACME_API_KEY        /w/clients/acme      ••••••••3f9a
        OPENROUTER_API_KEY  global               ••••••••77dc
      ```

      Notes: when the next provider is a folder, the note reads
      `overrides <Display>`.
    - `TestProjectListingWithoutOwnValues`: the header is
      `/w/projects/shop · no values of its own yet (qenv set NAME)`.
    - `TestProjectListingWithoutProject`: with project Global, there's no
      header line, only the rows.
    - `TestAllListing`: `exists` reports false for `/w/old/thing`. Expected:

      ```
      global
        OPENROUTER_API_KEY  ••••••••77dc
      /w/clients/acme
        ACME_API_KEY        ••••••••3f9a
      /w/old/thing  (folder no longer exists · qenv mv /w/old/thing NEW_FOLDER, or qenv forget /w/old/thing)
        API_KEY             ••••••••1d2e
      ```

      The name width is shared by all sections. Folders are sorted. The global
      section is left out when there are no global values.
  - **Flags:** `TestParseFlags`:
    - `["-g", "NAME"]` and `["NAME", "--global"]` → `{global}`, `[NAME]`
    - `["-x", "N"]` → error `unknown option -x`
    - `["--all"]` with known `all` → `{all}`, `[]`

- [ ] **Step 2: Run** `go test ./cmd/qenv/`. Expected: FAIL.

- [ ] **Step 3: Implement** the functions above.
  - Update `cmdSet`'s call to `setPreview` so it still compiles:
    `replacesNote(old)` when there's an old value, else `""`.
  - Replace `onlyValidNames` at its call sites with `newIndex` or an equivalent
    filter.
  - Behaviour still matches v0.1.

- [ ] **Step 4: Run** `go test ./cmd/qenv/`, the darwin compile check, and `test/run.sh`. Expected: PASS.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "qenv: layer folder values over global ones"`

---

### Task 6: Commands use the layered values; `set`/`rm` act on the project

**Files:**
- Modify: `cmd/qenv/main.go`
- Modify: `test/e2e.py`
  - `run()` and `qenv()` gain `cwd`, which defaults to `PLAIN`, a fresh temp
    folder outside git.
  - Add the folder scenario.
- Test: `test/e2e.py`

**Interfaces:**
- Consumes:
  - `folder.Here`, `folder.Resolve`, `folder.Place`, `folder.CanHold`, `folder.Display` (Tasks 1–2)
  - the keyring Entry API (Task 4)
  - everything in Task 5
- Produces (in `main.go`):

```go
// here is what a command knows about where it runs.
type here struct {
	k     *keyring.Keyring
	place folder.Place
	ix    index
}
func openHere(interactive bool, place folder.Place) (*here, error) // Open + Entries; non-interactive keeps a partial ix on ErrLocked
func (h *here) project() string                                    // thisProject(h.place, h.ix)
func (h *here) values() (map[string]string, error)                 // applied values, one Read
```

**Behaviour:**
- **Every command except `env`** starts with `folder.Here()`. If that fails
  (say the folder was deleted), it prints
  `qenv: can't tell which folder this is: <err>` and exits 1.
- **`run` and `get`:**
  - Both pass or print `h.values()`, never announcing which folders applied.
  - `get` reads `providers(...)[0]`. If there are none, print
    `qenv: no saved variable NAME` and exit 1.
- **`env`:**
  - If `folder.Here()` fails, use `folder.Place{}`, which gives global values only.
  - Non-interactive throughout. Print whatever was readable, never anything on
    stderr, and exit 0.
- **`ls`:**
  - Parse flags with `parseFlags(args, "all")`. Task 7 handles `--all`; until then,
    `--all` is an unknown option.
  - Print `projectListing` when `h.project() != ""` or any applied source is a
    folder.
  - Otherwise print v0.1's `listing` exactly, including its empty message.
- **`set [-g|-p] NAME`:**
  - Parse flags with `parseFlags(args, "global", "project")`. Both flags together
    is a usage error: `qenv: -g and -p can't be combined`.
  - Validate the name, then `folder.Here()`, then `openHere(true, place)`. Open
    the keyring before asking for the value, as v0.1 does.
  - Work out the target:
    - `-g`: Global.
    - `-p`: `place.Repo`, or `place.Dir` when that is `""`.
    - otherwise: `h.project()`.
  - If `-p` gives a folder that fails `CanHold`, refuse before asking, exit 1:
    - home folder: `qenv: your home folder can't have values of its own · save globally with: qenv set -g NAME`
    - `/`: `qenv: / can't have values of its own · save globally with: qenv set -g NAME`
  - If a folder target fails `CheckFolder` (`errors.Is(err, keyring.ErrBadFolder)`),
    refuse before asking: `qenv: this folder's path isn't valid UTF-8, so it can't have values of its own · save globally with: qenv set -g NAME`.
  - The preview note is `replacesNote(old)` when the target has its own value,
    else `overridesNote(shadowed…)` with that value read, else empty.
  - The confirm action is `"save for " + where(target)`, plus
    `" (-g: for every folder)"` when the target isn't Global. The prompt renders
    it as `enter to <action> · esc to cancel`.
  - After saving, print `afterSave` to stderr.
- **`rm [-g] NAME ...`:**
  - The target is Global with `-g`, else `h.project()`.
  - For each name: if the target doesn't have it, print `qenv: ` + `notOwn(...)`
    and set exit code 1.
  - Otherwise `Delete`, `ix.remove`, and print `afterRemove`.
- **Usage text:** replace `usage` with:

```
qenv keeps secrets in your keyring as environment variables.

usage:
  qenv set [-g|-p] NAME    ask for a value and save it for this project
                           (-g: for every folder; -p: make this folder a project)
  qenv ls [--all]          list what commands here get, masked (--all: everything saved)
  qenv rm [-g] NAME ...    delete this project's values (-g: global ones)
  qenv mv OLD [NEW]        move a folder's values after moving or re-cloning it
  qenv forget FOLDER [NAME ...]
                           delete a folder's values (all of them, or just these)
  qenv get NAME            print a value, e.g. "$(qenv get API_TOKEN)"
  qenv run [--no-mask] [--] COMMAND ...
                           run a command with the values for this folder set
  qenv env                 print export lines: eval "$(qenv env)"

A project is the git repository you're in (with all its worktrees), or a folder
you gave values with qenv set -p. Its values apply in every folder inside it and
win over global ones; the nearest folder wins. Outside any project, set and rm
act on global values.

qenv run replaces saved values with [qenv:NAME] in output that isn't going to
a terminal (a pipe, a file, a coding agent). --no-mask turns that off.
```

- [ ] **Step 1: Write the failing e2e cases** in `test/e2e.py`.
  - **Setup:**
    - `PLAIN = os.path.realpath(tempfile.mkdtemp())` is the default cwd, so every
      existing qenv case keeps its v0.1 meaning.
    - Run git with a hermetic env (`GIT_CONFIG_GLOBAL=os.devnull`,
      `GIT_CONFIG_NOSYSTEM=1`, author and committer set). Make each repository's
      first commit with `--allow-empty`.
    - `disp(p)` mirrors `folder.Display`, and `carg(p)` mirrors `commandArg`.
    - Calls that must be refused before any prompt (cases 14 and 19) go through
      `qenv()` without a terminal. A prompt there would fail, which shows the
      refusal came first.
    - `save(name, value, cwd, *flags, env=None)` drives the pty `set`.
    - `vals(cwd)` runs
      `run --no-mask -- sh -c 'printf "%s|%s|%s" "$DATABASE_URL" "$ACME_API_KEY" "$OPENROUTER_API_KEY"'`.
    - The layout is `T = realpath(mkdtemp())` holding:
      - `T/clients/acme`, a plain folder
      - `T/clients/acme/api`, a repo, with `src/` inside
      - `T/clients/acme/web`, a plain folder
      - `T/elsewhere`
      - the worktree `T/api-fix`, from `git -C api worktree add T/api-fix`
  - **Cases:**

| # | Action | Expected |
|---|---|---|
| 1 | `save OPENROUTER_API_KEY sk-or-global-77dc` in `T/elsewhere` | preview has `enter to save for every folder`; exit 0 |
| 2 | `save -p ACME_API_KEY acme-secret-3f9a` in `T/clients/acme` | preview `enter to save for {disp(acme)} (-g: for every folder)` |
| 3 | `save DATABASE_URL postgres://api-a91f` in `api/src` | preview `enter to save for {disp(api)} (-g: for every folder)` |
| 4 | `vals` in `api/src`, `T/api-fix`, `web`, `T/elsewhere` | `postgres://api-a91f\|acme-secret-3f9a\|sk-or-global-77dc` (both of the first two), `\|acme-secret-3f9a\|sk-or-global-77dc`, `\|\|sk-or-global-77dc` |
| 5 | `ls` in `api/src` | exactly the Task 5 `projectListing` text for these paths and values |
| 6 | `run -- sh -c 'echo $DATABASE_URL'` in `api` (captured) | stdout `[qenv:DATABASE_URL]\n`, stderr empty (run stays quiet) |
| 7 | `get DATABASE_URL` in `api/src`; `env` in `api` | `postgres://api-a91f`; output contains `export DATABASE_URL='postgres://api-a91f'` and `export ACME_API_KEY='acme-secret-3f9a'` |
| 8 | `save ACME_API_KEY other-acme-0099` in `api/src`, then esc | preview has `(overrides {disp(acme)}'s ••••••••3f9a)`; nothing saved |
| 9 | `save -g ACME_API_KEY acme-global-0042` in `api` | stderr has `here {disp(acme)}'s own value still wins` |
| 10 | `rm ACME_API_KEY` in `api` | exit 1; `it comes from {disp(acme)} (qenv forget {carg(acme)} ACME_API_KEY)` |
| 11 | `rm OPENROUTER_API_KEY` in `api` | exit 1; `to remove the global one: qenv rm -g OPENROUTER_API_KEY`; global still there (`vals` in `T/elsewhere` unchanged) |
| 12 | `save -g DATABASE_URL postgres://global-0000` in `T/elsewhere`; `rm DATABASE_URL` in `api` | `removed DATABASE_URL for {disp(api)} · commands here now get the global value`; `vals(api)` starts with `postgres://global-0000` |
| 13 | `rm -g ACME_API_KEY` in `api` | `removed the global ACME_API_KEY · commands here still get {disp(acme)}'s own value` |
| 14 | `HOME=T/home`: `set -p X` in `T/home`; `set -p X` in `/` | exit 1 before any prompt; `save globally with: qenv set -g X` |
| 15 | `HOME=T/home`, `git init T/home`: `save X` in `T/home/notes`, then esc | preview has `enter to save for every folder` |
| 16 | planted `T/evil/.git` = `gitdir: {api}/.git/worktrees/api-fix`; `vals(T/evil)` | `\|\|sk-or-global-77dc` |
| 17 | symlinked cwd (run right after case 3): `T/link` → `T/clients/acme/api`; `vals` with cwd `T/link/src` and `PWD={T}/link/src` | first field `postgres://api-a91f` |
| 18 | deleted cwd: from `T`, `sh -c 'mkdir d && cd d && rmdir ../d && "$1" run -- true; echo "run=$?"; "$1" env 2>&1; echo "env=$?"' sh {QENV}` | `can't tell which folder this is` and `run=1`; `env=0`, the global export lines printed, and nothing else from env |
| 19 | `set -g -p X` | exit 2, `can't be combined` |

  - Also add one case to the final locked-keyring block: `env` with cwd `api` on
    the locked keyring must be silent, exit 0 and take under 1 s.
  - Order the rest as numbered.

- [ ] **Step 2: Run** `test/run.sh`. Expected: the new cases FAIL; the existing ones still pass (they now run in `PLAIN`).

- [ ] **Step 3: Implement** the behaviour above in `main.go`.

- [ ] **Step 4: Run** `test/run.sh` and the darwin compile check. Expected: ALL PASSED.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "qenv: commands get the values for their folder; set and rm act on the project"`

---

### Task 7: `mv`, `forget` and `ls --all`

**Files:**
- Modify: `cmd/qenv/main.go` (dispatch); create `cmd/qenv/folders.go` (`cmdMove`, `cmdForget`, `folderArg`)
- Test: `cmd/qenv/layers_test.go` (`folderArg`), `test/e2e.py`

**Interfaces:**
- Consumes: Tasks 1–6.
- Produces: `func folderArg(arg string) string`.
  - A leading `~` or `~/` expands to `folder.Home()`.
  - Returns `folder.Canonical(arg)` if that succeeds, else the result of
    `filepath.Abs(arg)`, which is already cleaned. A gone folder is matched
    literally.

**Behaviour:**
- **`ls --all`:**
  - `Entries()`, then `Read` all of them, then `allListing`. `exists` means
    `os.Stat` works and is a folder.
  - With no entries, print v0.1's `no saved variables · add one with: qenv set NAME`
    to stderr.
- **`mv OLD [NEW]`** (one or two arguments, else a usage error):
  - `old := folderArg(OLD)`.
  - **NEW:**
    - When given, it must canonicalise: `qenv: NEW: no such folder`, exit 1.
    - Otherwise it's `h.project()`, or when that's Global, `place.Dir`.
    - It must pass `CanHold` (same messages as `set -p`, without the
      `set -g` hint) and `CheckFolder`.
  - **Refusals:**
    - `old == new`: `qenv: that's the same folder`, exit 1.
    - OLD has no names: `qenv: {disp(old)} has no values · qenv ls --all lists the folders that do`,
      exit 1.
  - **Reading:** read OLD's values, and NEW's values for the names in both.
  - **Conflicts:** a name at NEW whose value differs from OLD's.
    - If any exist: `qenv: {disp(new)} already has its own NAME1, NAME2 · to replace them, first run: qenv forget {commandArg(new)} NAME1 NAME2`,
      exit 1, nothing changed.
    - A name at NEW with the same value isn't a conflict: only the delete from
      OLD remains.
  - **Moving each name:**
    - If NEW doesn't have it: `Set` NEW, then `Get` NEW; if the result differs,
      print `qenv: couldn't save NAME for {disp(new)}; nothing was deleted from {disp(old)}`
      and exit 1.
    - Then `Delete` OLD.
  - **Finally:** print `moved NAME1, NAME2 from {disp(old)} to {disp(new)}`.
- **`forget FOLDER [NAME ...]`:**
  - `f := folderArg(FOLDER)`. If it has no names:
    `qenv: {disp(f)} has no values · qenv ls --all lists the folders that do`, exit 1.
  - Names given but missing: `qenv: {disp(f)} has no NAME`, exit code 1, and keep
    going with the others.
  - Delete the rest and print `deleted NAME1, NAME2 for {disp(f)}`.

- [ ] **Step 1: Write the failing tests.**
  - **Unit:** `TestFolderArg`.
    - `~/x`, with HOME set to a temp folder containing `x`, → that folder,
      canonical.
    - A missing `/w/gone/../old` → `/w/old`.
    - A symlink to an existing folder → its target.
  - **e2e:** separate repos `T/shop` and `T/shop2`, the gone folder created by
    `os.rename`, and an unusual repo `T/My Projects/it's`.

| # | Action | Expected |
|---|---|---|
| 1 | `save DATABASE_URL postgres://shop-1111` in `T/shop`; `os.rename(T/shop, T/shop-moved)`; `ls --all` | contains `{disp(T/shop)}  (folder no longer exists · qenv mv {carg(T/shop)} NEW_FOLDER, or qenv forget {carg(T/shop)})` |
| 2 | `mv {T}/shop` in `T/shop-moved` | `moved DATABASE_URL from … to {disp(T/shop-moved)}`; `vals(T/shop-moved)` first field `postgres://shop-1111`; `ls --all` no longer lists `T/shop` |
| 3 | `save DATABASE_URL postgres://shop2-2222` in `T/shop2`; `mv {T}/shop-moved {T}/shop2` | exit 1; `already has its own DATABASE_URL`; `qenv forget {carg(T/shop2)} DATABASE_URL`; both values unchanged |
| 4 | mv resumes: `save DATABASE_URL postgres://shop-1111` in a new repo `T/shop3`; `mv {T}/shop-moved {T}/shop3` | exit 0; `T/shop-moved` no longer listed in `ls --all`; `vals(T/shop3)` first field `postgres://shop-1111` |
| 5 | `forget {T}/shop2 DATABASE_URL NOPE` | exit 1; `deleted DATABASE_URL for {disp(T/shop2)}` and `has no NOPE` |
| 6 | `forget {T}/nowhere` | exit 1; `has no values` |
| 7 | unusual path: `save API_KEY unusual-key-5e5e` in `T/My Projects/it's`; `rm API_KEY` in `T/My Projects/it's/sub` after `save -g API_KEY g-key-7a7a` | the `rm` output's command hint and `ls --all`'s hint quote the folder (`'…/My Projects/it'\''s'`); running `sh -c` with that hinted `qenv forget …` command line succeeds |
| 8 | `ls --all` at the end | exact text for the remaining folders and globals |

  On macOS only, add:

| # | Action | Expected |
|---|---|---|
| 9 | repo `T/Case/Shop`; `save DATABASE_URL postgres://case-3333` with cwd `T/Case/Shop`; `vals` with cwd `T/case/shop` | first field `postgres://case-3333` |
| 10 | repo `T/Müller`; save with that cwd; `vals` with cwd `T/Müller` | the same value |

- [ ] **Step 2: Run** `go test ./cmd/qenv/` and `test/run.sh`. Expected: the new cases FAIL.

- [ ] **Step 3: Implement** `folders.go` and the `ls --all` branch.

- [ ] **Step 4: Run** `test/run.sh` and the darwin compile check. Expected: ALL PASSED.

- [ ] **Step 5: Commit** (if agreed): `git commit -m "qenv: mv, forget and ls --all for folder values"`

---

### Task 8: README and the spec's status

**Files:**
- Modify: `README.md`, `docs/superpowers/specs/2026-11-29-project-overrides-design.md` (status line only, if it doesn't already say approved)

- [ ] **Step 1: Update the README.** Keep its voice: second person, short paragraphs, sketches in fenced blocks.
  - **The `qenv` intro bullet:** values can differ per project.
  - **The usage block:** `set -g/-p`, `ls --all`, `rm -g`, `mv`, `forget`, with
    comments in the existing style.
  - **New `### Projects` section**, after the usage block:
    - What a project is: a git repository, including its worktrees and
      subfolders, or a folder given values with `qenv set -p`.
    - Layering and nearest-wins, with the client-folder example and the spec's
      `ls` sketch.
    - `set` and `rm` act on the project, `-g` on globals, and outside any project
      they act on globals.
    - The "still wins" notices.
    - Moving or re-cloning a repository (`qenv mv`), and cleaning up (`qenv forget`,
      `qenv ls --all`).
    - Nothing in a repository decides anything: qenv checks `.git` files against
      git's own records and never runs git.
  - **"Loading into a shell":** `qenv env` loads the values for the folder it runs
    in and doesn't follow `cd`. direnv does that.
  - **"Where secrets are stored":**
    - Linux labels `qenv: NAME (~/path)`.
    - Keychain "Where" shows `qenv:/path` or `qenv:b64:…`.
    - v0.1 sees only global values.
  - **"What this protects against":**
    - Add a row: *A cloned or downloaded folder getting another project's
      values* | ✓ only the folders on its own path apply, and `.git` files count
      only when git's records vouch for them.
    - Change the `qenv run` misuse row to "every command gets every global
      variable and its folders' values".
  - **"Why not just… direnv?":** qenv now keeps per-project values in the keyring,
    but loads them per command rather than on `cd`.
  - **The agent snippet:**
    - `qenv ls` lists the values commands in the current folder get.
    - If a secret is missing, ask the user to run `qenv set NAME` in the
      project, or `qenv set -g NAME` for one every project uses.
    - Drop nothing else.

- [ ] **Step 2: Verify.** Every command and flag the README mentions exists in `qenv --help`. Check by reading `usage`, not by running qenv. Every sketch matches the strings pinned in Tasks 5–7.

- [ ] **Step 3: Commit** (if agreed): `git commit -m "README: projects and folder values"`

---

### Task 9: macOS verification on CI

**Files:** whatever the findings require: `internal/folder/canonical_darwin.go`, `internal/keyring/security.go`, `keyring_darwin.go`, tests.

- [ ] **Step 1: Ask the user** for permission to push branch `project-overrides` so `ci.yml` runs on `macos-latest`. Don't push without a yes.

- [ ] **Step 2: Push and watch.** `git push -u origin project-overrides`, then `gh run watch` and `gh run view --log-failed` on failure. Expected: both jobs pass.

- [ ] **Step 3: Apply the pinned fallback** for whatever fails, add a test that reproduces the finding, and push again.
  - **`TestCanonicalUsesOnDiskCase` or `…Normalization` fails** (F_GETPATH keeps
    the typed spelling): replace the F_GETPATH call with a walk over the path's
    components.
    - For each component c, `os.ReadDir(parent)`.
    - Pick the entry e for which `os.SameFile(os.Lstat(parent/e), os.Lstat(parent/c))`.
      Check entries whose name `strings.EqualFold`s c first.
    - Continue with `parent/e.Name()`.
  - **`TestUnusualFolderPathsRoundTrip` fails on the long path with a
    length-related error:**
    - Measure the limit and record it in a comment.
    - Services that would be longer become `qenv:sha256:` + hex(sha256(path)),
      with the path stored in the comment (`-j`, attribute `icmt`).
    - Extend `dumpEntries` to read `icmt` for those, and its fixture to match.
  - **`TestDumpShowsBothServiceForms` shows a different format:** fix
    `dumpEntries` and add the real output as a fixture.
  - **Something else fails:** stop and report it to the user; don't guess.

- [ ] **Step 4: Commit** (if agreed) each fix with a message naming the finding.
