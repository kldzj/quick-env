# Project overrides for qenv: design

Status: approved by the user · 2026-11-30

## Intent

Different projects need different values under the same variable name: two
projects each need their own `DATABASE_URL`. Today `qenv` has one flat set of
global variables, and every `qenv run` gets all of them.

This adds **folder values**: a folder (usually a git repository) can have its own
value for specific variables. Everything else stays global, and a variable you use
everywhere is still saved once.

### Why the first attempt was dropped

A first attempt (kept in `stash@{0}`) put a committed `.qenv` file in each
project, holding a `scope = NAME` line and the list of variables the project uses.
The user was unhappy with the file and especially the scope key: a scope names
something in *this machine's* keyring, so a value committed to the repo can be
wrong on another machine or for another person. Because a repository file could
choose which secrets a folder gets, the attempt also needed an ownership registry
and a `qenv allow` confirmation, which made it heavy.

## Goals

- Override specific variables per project; everything not overridden comes from
  the global set, as today.
- Recognise projects automatically, the way Claude Code and direnv do: a git
  repository counts as one project, shared by all its worktrees and subfolders;
  any other folder can have values too, and they apply to its subfolders.
- Nested folders layer: a client folder's values reach every repository inside
  it, and a repository can override them.
- Nothing in the repository. Which folder has which values is known only to this
  machine, and nothing in a repository's contents can make it get another
  folder's values.
- You can always see where a value comes from (`qenv ls`), and qenv says so
  whenever a value you just saved or removed isn't what commands here will get.
- Global variables saved by v0.1 keep working unchanged, and a leftover v0.1
  binary can't see, overwrite or delete folder values.

## Non-goals

- Limiting which global variables a folder gets. Every command gets all of them,
  as every `qenv run` does today.
- Shared or committed configuration, or syncing between machines.
- Running a command with another folder's values from outside it: `cd` there.
- Re-resolving as your shell changes directory. `qenv env` loads the values for
  the folder you run it in. direnv does directory tracking.
- Attempt 1's `init`, `import`, `allow`, `--scope` and `QENV_SCOPE`. Importing a
  `.env` file can come back later as its own change.

## Anti-goals

These would make it a failure even if it works:

- Any file in the repository that decides anything.
- A cloned or downloaded folder joining another repository and getting its
  values, for example through a planted `.git` file or fake worktree records.
- Silent surprises: a value in effect that `qenv ls` doesn't show, or a save or
  removal that doesn't change what commands here get, with no message saying why.
- `qenv env` prompting or complaining at shell start.

## Decided with the user

- No file in the repository; no scope name that can differ between systems.
- Identify projects like Claude Code and direnv: git repository, else folder.
- Storage: keyring only (approach A below).
- Nesting: layered (below), chosen over "one project only".
- Project by default, like `git config` and npm: `qenv set` and `qenv rm` act on
  the project you're in, and `-g` acts on global values. Outside any project they
  act on global values, as today. Chosen over "global by default, `-p` for the
  project", mainly so a secret saved while working on a project doesn't reach
  every command everywhere.
- Work mode: self-perfecting.

## Approaches considered

### Storage (user picked A)

- **A. Keyring only (picked).** Each value carries its folder's path. One source
  of truth, nothing else on disk to drift or lose. After you move a repository,
  its values have to be pointed at the new path (`qenv mv`, below).
- **B. Keyring plus a folder index** in `~/.config/qenv`, like Claude Code's
  `~/.claude.json`. Easier listing and moved-folder detection, but two stores that
  can drift apart (an entry deleted in Keychain Access leaves an index line
  behind).
- **C. Keyring entries tagged with a random ID, plus an index mapping folders to
  IDs.** A move edits one index line, but entries no longer say which folder they
  belong to, and losing the index orphans the values.

### Nesting (user picked layered)

- **Layered (picked).** A command gets the globals, then the values of every folder
  above it, with the nearest folder winning per variable. Nothing silently stops
  applying: a later `git init` above a folder, a submodule, or a client folder of
  repositories all keep working. The cost: a repository you clone into a folder
  that has values gets those values. It already gets every global.
- **One project only.** Inside a repository, only its values; outside, the nearest
  folder with values. Easier to predict, but a folder's values never reach the
  repositories inside it, and a later `git init` or a submodule hides values.

Prior art, checked against the docs and the code:

- **Claude Code** keys auto memory by git repository: "all worktrees and
  subdirectories within the same repo share one auto memory directory. Outside a
  git repo, the project root is used instead." It also reads `CLAUDE.md` from
  every parent folder.
- **direnv** finds `.envrc` in the current folder or a parent and keys trust by the
  file's absolute path, plus its content.

## Behaviour

### Paths

Every folder is identified by its canonical path: the real path the operating
system reports for the opened folder, never `$PWD`, with symlinks resolved. On
macOS, use the spelling stored on disk (`fcntl F_GETPATH`), so `~/Projects/Shop`
and `~/projects/shop`, or composed and decomposed umlauts, are one folder on a
case-insensitive, normalisation-insensitive volume. On screen, your home folder
is shown as `~`.

### Which values apply here

Walk up from the current folder to `/`. Each folder on the way contributes the
values saved for it. Nearer folders win over farther ones, and any folder wins
over global.

One exception makes worktrees work: **the top folder of a git linked worktree
counts as its repository's main folder**. The walk then continues above the main
folder, not above the worktree. A worktree anywhere on disk therefore gets
exactly what the main checkout gets.

A worktree is only recognised when git's own records vouch for it. Read
`gitdir: <G>` from the folder's `.git` file and resolve it against the folder.
Then all of these must hold:

1. With symlinks resolved, `G` is `<R>/worktrees/<name>`. `R` is the repository.
   Ignore `G/commondir`: a downloaded archive can ship its own worktree record
   whose `commondir` points into your real repository.
2. `G/gitdir` points back at this `.git` file, after both are canonicalised. A
   relative path in it is resolved against `G`.
3. `R` is either a `.git` folder, in which case the main folder is its parent, or
   a bare repository not inside any `.git` folder, in which case the main folder
   is `R` itself.

Anything else counts as just its own folder: a submodule (its records live under
the parent's `.git/modules`), a worktree of a submodule, a checkout made with
`--separate-git-dir`, a pruned worktree, a `.git` symlink, or an unvouched `.git`
file. Never run `git` for this, since a cloned repository's config can make git
run code. Attempt 1's `internal/binding.Identify` is a starting point (recover it
with `git show 'stash@{0}^3:internal/binding/binding.go'`), but it trusts
`commondir` and falls back to the starting folder. Both must change to the rules
above.

Example. `~/clients/acme` is a plain folder with `ACME_API_KEY`; its git
repository `api` has `DATABASE_URL`; a worktree of `api` lives at `/tmp/api-fix`:

| Current folder | DATABASE_URL | ACME_API_KEY | OPENROUTER_API_KEY |
|---|---|---|---|
| `~/clients/acme/api/src` | `~/clients/acme/api` | `~/clients/acme` | global |
| `/tmp/api-fix` (worktree) | `~/clients/acme/api` | `~/clients/acme` | global |
| `~/clients/acme/web` | global, if saved | `~/clients/acme` | global |
| `~/elsewhere` | global, if saved | global, if saved | global |

### This project: where `set` and `rm` act

"This project" is:

1. **Inside a git repository, the repository.** That's the nearest folder upward
   with a `.git`. For a vouched worktree, it's the repository's main folder. A
   `.git` in your home folder (a dotfiles repository) is ignored, or everything
   you own would become one project.
2. **Outside git, the nearest folder that has values,** the current one or above.
   That's a plain folder someone gave values with `set -p`, such as
   `~/clients/acme`.
3. **Otherwise, none.** `set` and `rm` then act on global values, as today.

`qenv set -p NAME` is how a plain folder becomes a project. Inside a repository it
behaves like plain `set`. Outside git it saves for the current folder, even below
another plain folder that has values. Your home folder and `/` can't hold values;
`set -p` there says to save globally with `qenv set -g NAME` instead.

### What commands get

`qenv run`, `qenv env` and `qenv get` pass the layered values described above.
Masking covers every value passed. When no folder applies, nothing changes from
today. These three stay as quiet as today and don't announce which folders
applied: `qenv ls` shows that, and a `run` in every repository shouldn't add a
line to every log and agent transcript.

### Commands

New and changed:

```
qenv set [-g|-p] NAME       save a value for this project (-g: globally; -p: make this folder a project)
qenv rm [-g] NAME ...       delete this project's values (-g: global ones)
qenv ls --all               list global values and every folder's
qenv mv OLD [NEW]           move a folder's values, after moving or re-cloning it
qenv forget FOLDER [NAME ...]   delete a folder's values (all, or just these)
```

`-g` is short for `--global` and `-p` for `--project`. Outside any project, `set`
and `rm` work on global values exactly as in v0.1. Inside one, their default
changes from global to the project, which is the one behaviour change for
existing users.

**`qenv set NAME`** shows where it will save in the preview, before you press
Enter, along with what it overrides and how to save globally instead:

```
$ cd ~/clients/acme/api/src && qenv set ACME_API_KEY
  secret 1/1 (ACME_API_KEY): ••••••••••••••••
  ACME_API_KEY=••••••••a91f  (overrides ~/clients/acme's ••••••••3f9a)
  enter to save for ~/clients/acme/api (-g: for every folder) · esc to cancel
```

Outside any project, the preview says `enter to save for every folder`, as global
saves always do.

**After every save or removal, qenv checks what commands in the current folder get
for that name**, and says so when it isn't what you just saved:

```
$ cd ~/clients/acme/api && qenv set -g ACME_API_KEY
saved ACME_API_KEY for every folder · here ~/clients/acme's own value still wins

$ cd ~/x/src && qenv set DATABASE_URL        # ~/x became a repository after values were saved in ~/x/src
saved DATABASE_URL for ~/x · here ~/x/src's own value still wins (qenv forget ~/x/src DATABASE_URL)
```

**`qenv rm NAME`** removes this project's own value, or outside any project the
global one. It then says what commands here get now: another folder's value, the
global one, or nothing. When this project has no value of its own for NAME, it
changes nothing and points at what does provide it:

```
qenv: ~/projects/shop has no DATABASE_URL of its own · to remove the global one: qenv rm -g DATABASE_URL
qenv: ~/clients/acme/api has no ACME_API_KEY of its own · it comes from ~/clients/acme (qenv forget ~/clients/acme ACME_API_KEY)
```

**`qenv rm -g NAME`** removes the global value. Because that affects every folder,
removing a global value always needs `-g` once you're inside a project.

**`qenv ls`** in a repository, or anywhere a folder applies, starts with this
project's folder and shows where each value comes from:

```
$ cd ~/clients/acme/api/src && qenv ls
~/clients/acme/api
  DATABASE_URL        ~/clients/acme/api  ••••••••a91f  overrides global
  ACME_API_KEY        ~/clients/acme      ••••••••3f9a
  OPENROUTER_API_KEY  global              ••••••••77dc
```

When this project has no values of its own, the header says so and how to add one
(`~/projects/shop · no values of its own yet (qenv set NAME)`). Outside any
project, with no folder applying, the output is exactly today's.

**`qenv ls --all`** shows the global values, then every folder that has values, and
flags folders that no longer exist:

```
$ qenv ls --all
global
  OPENROUTER_API_KEY  ••••••••77dc
~/clients/acme
  ACME_API_KEY        ••••••••3f9a
~/clients/acme/api
  DATABASE_URL        ••••••••a91f
~/old/thing  (folder no longer exists · qenv mv ~/old/thing NEW_FOLDER, or qenv forget ~/old/thing)
  API_KEY             ••••••••1d2e
```

**`qenv mv OLD [NEW]`** moves every value saved for folder OLD to folder NEW. NEW
defaults to this project, so after moving a repository you run
`qenv mv ~/old/path` from inside it. An explicit NEW must exist.
- **Matching:** OLD is matched exactly against the folders that have values,
  after canonicalising it if it still exists, and literally otherwise.
- **Conflicts:** if NEW already has values for any of the same names, it lists
  them, changes nothing, and suggests `qenv forget NEW NAME ...` first.
- **Safety:** each value is written to NEW and read back before it's deleted from
  OLD, so an interruption leaves a copy rather than losing it.

**`qenv forget FOLDER [NAME ...]`** deletes the values saved for exactly that folder:
all of them, or just the names given. It lists what it deleted. Like `rm`, it
doesn't ask for confirmation. It reaches what `rm` can't: gone folders, and a
folder that's now inside a repository.

**`qenv get NAME`** prints what `qenv run` would pass, as today.

**`qenv env`** prints what `qenv run` would pass in the folder it runs in. It still
never prompts and never complains.

### Storage

Global entries stay exactly as v0.1 stores them. Every command reads the list of
folders that have values once (one search on Linux, the `dump-keychain` that
listing already does on macOS), then reads only the values on the current
folder's path.

**Linux (Secret Service)**

- Global: attributes `{application: qenv, name: NAME}`, unchanged. When reading
  globals, skip entries that carry attempt 1's `scope` attribute or the folder
  attribute below. Don't require *exactly* these attributes: KeePassXC adds
  `Title`, `UserName`, `URL`, `Notes`, `Uuid` and `Path` to every item it
  reports.
- Folder values: a distinct `application` value (e.g. `qenv-folder`) plus
  `folder: /abs/path` and `name: NAME`. v0.1 searches `application=qenv`, and
  Secret Service matches any entry that has at least the searched attributes, so
  with the same application value v0.1 would list, replace or delete folder
  values as if they were global.
- Label: readable, e.g. `qenv: DATABASE_URL (~/clients/acme/api)`.
- Saving: find this exact entry and update its secret; otherwise create it with
  `replace=false`. `CreateItem`'s replace matches on a subset of attributes, which
  is the bug attempt 1 hit. Carry over its find-then-`SetSecret` approach.
- A path that isn't valid UTF-8 can't be a D-Bus string. Folder commands refuse it
  with a clear message; globals still work.

**macOS (Keychain via `security`)**

- Global: service `qenv`, account NAME, unchanged. v0.1 only reads service `qenv`,
  so folder values are invisible to it.
- Folder values: service `qenv:` + the path, account NAME. `security -i` splits on
  spaces, and `dump-keychain` prints non-plain attribute bytes as hex. So a path
  is used as is only when it's plain printable ASCII without spaces, quotes or
  backslashes (`qenv:/Users/you/projects/shop`, readable in Keychain Access's
  "Where"). Anything else is stored as `qenv:b64:` + base64url(path). Raw paths
  always start with `/`, so the two forms can't be confused.
- **This refines what the user approved** ("service `qenv:/path`"): paths like
  `~/My Projects/shop` show encoded. The label stays readable either way
  (`qenv: shop/DATABASE_URL`), sanitised for `security -i` quoting.
- Verify on `macos-latest` rather than trusting recall: the real `dump-keychain`
  output for both forms, and whether long paths hit a length limit on service
  names. If there is one, encode long paths, e.g. as a hash, with the full path
  kept in the entry's comment.

### Edge cases

- **Moved or re-cloned repository:** its values stay with the old path until
  `qenv mv`; `qenv ls --all` flags the gone folder.
- **A different folder created at a path that used to have values** gets them.
  This is the same path-based identity direnv and Claude Code use, and `qenv ls`
  shows it.
- **Values saved in a folder that later ends up inside a repository**
  (`git init` above it): they still apply in that folder and below, as a layer.
  `set` there now saves to the repository, and qenv says when the nearer folder's
  value still wins.
- **A key meant for every folder saved inside a repository by habit:** it stays
  with that repository. The preview's `-g` hint is the guard; fixing it means
  `qenv set -g NAME` and `qenv rm NAME`.
- **Locked keyring:** same as today. `run`, `set` and `ls` bring up the unlock
  dialog; `env` loads only what's already unlocked.
- **An override equal to the global value:** allowed and listed.
- **Bare repository with worktrees:** the main folder is the bare repository.

## Verification

- **Unit tests, path resolution** in temp directories:
  - plain repository, a subfolder, a linked worktree (real `git worktree add`), a
    worktree of a bare repository;
  - a submodule and its subfolder, `--separate-git-dir`, a pruned worktree;
  - a planted `.git` file pointing into a real repository's worktree records;
  - a planted fake worktree record whose `commondir` points into a real
    repository;
  - a `.git` symlink, a dotfiles repository at a fake home, home and `/` refused;
  - a path through a symlink, and paths with a space and an umlaut.
- **Unit tests, the rest:** layering order and the "still wins" notices; macOS
  service encoding round-trips, and dump parsing covers both forms.
- **Keyring tests on the throwaway keyring:**
  - global and folder values stay apart;
  - a v0.1-shaped global search returns no folder values;
  - a global entry with extra attributes (KeePassXC-style `Title`) still counts
    as global;
  - saving one folder's value never touches another's or the global one;
  - unusual and long paths round-trip.
- **End-to-end (`test/e2e.py`):**
  - `set` in a repository, then `run` from a subfolder and from a worktree gets
    the value, while another folder gets the global one;
  - `set` and `rm` outside any project behave exactly like v0.1;
  - `set -p` makes a plain folder a project, and is refused in home and `/`;
  - the client-folder example layers as in the table above;
  - `rm` falls back, and `rm -g` is needed for a global value inside a project;
  - `mv`, `forget`, `ls` and `ls --all` output;
  - a planted `.git` gets nothing extra;
  - masking covers folder values;
  - `env` never prompts.
- **macOS** can't run on this Linux machine. CI runs `test/run.sh` on
  `macos-latest`, which needs a pushed branch (ask before pushing). Add macOS cases
  for a differently-cased path and a decomposed umlaut resolving to one folder.

## Left to the builder

- Exact wording of messages and help text, within the sketches above.
- The Linux `application` value and attribute name for folder values, and the
  label format.
- How the keyring API grows (e.g. a folder parameter, or separate functions).
- Whether to recover attempt 1's `Identify` code and tests or rewrite them to the
  rules above.
- README: a "Projects" section (layering, worktrees, moving a repository), the
  usage text, the "What this protects against" table, and the coding-agent
  snippet (mention `qenv set -g NAME` for a key every project uses).

## Calls made without asking

These were made during the design; the user can overturn any of them:

- Outside git, "this project" is the nearest folder that already has values, so
  `qenv set` in `~/clients/acme/notes` saves for `~/clients/acme`. `-p` gives the
  current folder its own values instead.
- `run`, `get` and `env` stay as quiet as today; `ls` is where to look.
- `forget` and `mv` work on exact folders and don't ask for confirmation, like
  `rm`.
- Rare git layouts count as their own folder: a worktree of a submodule,
  `--separate-git-dir`, a pruned worktree.
- macOS service names are readable when the path is plain, encoded otherwise.
