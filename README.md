# quick-env

Two small command-line tools, for Linux and macOS, that hand secrets (API keys,
tokens, passwords) to commands.

If you type a token into a command, as in `mycli login --token 8f2c1e9d…`, it ends
up in your shell history. Keeping it in a `.env` file leaves a plain-text copy on
disk, and pasting it into a coding agent's chat sends it to the agent.

- **`qe`** is for a secret you need once. Put `@` where the secret goes, and `qe`
  asks for it in a hidden prompt, then runs the command with the secret filled
  in. Nothing is stored.
- **`qenv`** is for secrets you reuse. It saves them in your system keyring and
  gives them to a command as environment variables when you start it with
  `qenv run`. A coding agent can use them the same way, and `qenv run` masks
  them in the output the agent sees. Values can differ per project, so each
  repository can have its own `DATABASE_URL`.

The two are independent: `qe` doesn't read what `qenv` saves.

## Install

Requirements: Linux or macOS, on x86-64 or arm64.

- **Linux:** `qenv` needs a keyring that implements the Secret Service API, such
  as gnome-keyring (tested), KeePassXC with Secret Service integration enabled,
  or a recent KWallet, running in your desktop session. Over plain SSH or on a
  headless server it reports `no keyring available`.
- **macOS:** `qenv` uses the built-in Keychain (tested on macOS 27).

```
curl -fsSL https://raw.githubusercontent.com/kldzj/quick-env/main/install.sh | sh
```

This downloads the release archive for your system, checks its SHA-256 against
the release's `checksums.txt`, and puts `qe` and `qenv` in `~/.local/bin` (no
sudo). If that directory isn't on your `PATH`, the script tells you how to add
it. To choose the directory or pin a version, set `INSTALL_DIR` or `VERSION` for
`sh`:

```
curl -fsSL https://raw.githubusercontent.com/kldzj/quick-env/main/install.sh | INSTALL_DIR=~/bin sh
curl -fsSL https://raw.githubusercontent.com/kldzj/quick-env/main/install.sh | VERSION=v0.1.0 sh
```

You can also download an archive from
[Releases](https://github.com/kldzj/quick-env/releases) and put `qe` and `qenv`
on your `PATH` yourself, or install with Go 1.26 or newer:

```
go install github.com/kldzj/quick-env/cmd/...@latest
```

The macOS binaries aren't notarized by Apple. If you download an archive in a
browser, macOS blocks them until you remove the quarantine flag:

```
xattr -d com.apple.quarantine qe qenv
```

Installing with the script, `curl` or `go install` avoids this.

## qe

Write the command as usual, with `qe` in front and `@` where the secret goes:

```
qe mycli login --token @
```

`qe` asks for the secret, then shows the command with the secret masked so you
can check it before it runs:

```
$ qe mycli login --token @
  secret 1/1 (token): ••••••••••••••••••••••••••••••••   ← paste it; it shows as dots

  mycli login --token ••••••••3f9a                       ← only the last 4 characters
  enter to run · esc to cancel
```

Enter runs `mycli login --token <your secret>`; Esc cancels and nothing runs.
Your shell history only ever contains `qe mycli login --token @`.

- `@` must be its own argument (`--token @`) or follow `=` (`--token=@`).
  An `@` inside other text, like `user@host`, is left alone.
- Each `@` gets its own prompt, labelled with the argument in front of it
  without its dashes (`token` for both `--token @` and `--token=@`).
- `qe -e NAME COMMAND ...` passes the secret as environment variable `NAME`
  instead. `-e` can be repeated and combined with `@`.
- The preview shows the last 4 characters of secrets that are 12 characters or
  longer; shorter ones are shown as dots only.
- Leading and trailing whitespace from a paste is trimmed. Only the first line of
  a paste is used. Anything typed before a prompt or preview appears is ignored,
  so a stray newline in a paste can't confirm the command for you.
- Esc, Ctrl-C or Ctrl-D cancels and nothing runs. Arrow keys send Esc too, so they
  also cancel. Backspace and Ctrl-U edit as usual.
- The command then replaces `qe`: it runs in your terminal and its exit code is
  yours.
- `qe` and `qenv set` need an interactive terminal, so scripts and coding agents
  can't use them.

## qenv

Save a secret once, then start the commands that need it with `qenv run`. Inside
the command it's an ordinary environment variable (`$API_TOKEN`).

```
qenv set API_TOKEN       # hidden prompt, masked preview, enter saves
qenv set -g API_TOKEN    # save for every folder, even inside a project
qenv set -p API_TOKEN    # make this folder a project, saving for it
qenv ls                  # API_TOKEN  ••••••••x9Qk
qenv ls --all            # everything saved: global, then each folder's
qenv rm API_TOKEN
qenv rm -g API_TOKEN     # delete the global value, even inside a project
qenv mv ~/old/shop       # in a moved or re-cloned repository: move its values here
qenv forget ~/old/shop   # delete every value saved for that folder
qenv get API_TOKEN       # raw value, no trailing newline
qenv run -- ./deploy.sh  # run one command with the values for this folder set
qenv env                 # export lines, for eval "$(qenv env)"
```

`qenv set` asks with the same prompt as `qe`. Every command started with
`qenv run` gets every global variable, plus the values of every project it runs
in (below), and they override variables of the same name already in your
environment.

### Projects

Different projects often need different values under the same name, such as
their own `DATABASE_URL`. A **project** is the git repository you're in, with all
its subfolders and worktrees, or a plain folder you gave values with
`qenv set -p`. Its values apply in every folder inside it and win over the
global ones, which every folder gets.

Say `~/clients/acme` is a plain folder holding a client's repositories. The
client's key goes in that folder, and the `api` repository inside it gets its own
database:

```
cd ~/clients/acme && qenv set -p ACME_API_KEY    # -p makes the plain folder a project
cd ~/clients/acme/api && qenv set DATABASE_URL   # saves for the repository
```

A command gets the values of the folder it runs in and of every folder above
it, on top of the global values; for each name, the nearest folder wins.
`qenv ls` shows the project's folder, then what commands in the current folder
get and where each value comes from:

```
$ cd ~/clients/acme/api/src && qenv ls
~/clients/acme/api
  DATABASE_URL        ~/clients/acme/api  ••••••••a91f  overrides global
  ACME_API_KEY        ~/clients/acme      ••••••••3f9a
  OPENROUTER_API_KEY  global              ••••••••77dc
```

A worktree of `api` gets exactly the same, wherever it is on disk. Commands in
`~/clients/acme/web` get the client's key and the global `DATABASE_URL`, and
commands outside `~/clients/acme` get only the global values. Anything you clone
or download into `~/clients/acme` gets the client's key too, the way every folder
gets the global values.

Inside a project, `qenv set NAME` saves for the project, wherever in it you are,
and `qenv rm NAME` deletes the project's own value. `-g` makes either act on the
global value instead, which is how you save a key every project uses. Outside
any project, both act on global values, as they did before `qenv` had projects.
Before you press Enter, the preview says where the value goes and what it
overrides:

```
$ cd ~/clients/acme/api/src && qenv set ACME_API_KEY
  secret 1/1 (ACME_API_KEY): ••••••••••••••••

  ACME_API_KEY=••••••••7b21  (overrides ~/clients/acme's ••••••••3f9a)
  enter to save for ~/clients/acme/api (-g: for every folder) · esc to cancel
```

Afterwards, `set` says when another value still wins here, and `rm` says what
commands here get now. In `~/clients/acme/web`, a repository with no
`ACME_API_KEY` of its own:

```
$ qenv set -g ACME_API_KEY       # after the prompt
saved ACME_API_KEY for every folder · here ~/clients/acme's own value still wins
$ qenv rm ACME_API_KEY
qenv: ~/clients/acme/web has no ACME_API_KEY of its own · it comes from ~/clients/acme (qenv forget ~/clients/acme ACME_API_KEY)
$ qenv rm -g ACME_API_KEY
removed the global ACME_API_KEY · commands here still get ~/clients/acme's own value
```

A global value reaches every folder, so inside a project plain `rm` won't remove
one and points you to `-g` instead. A value from a folder above, like the
client's key here, is for `qenv forget` (below).

Outside a git repository, the project is the nearest folder that has values,
the current one or one above it, so `qenv set` in `~/clients/acme/notes` saves
for `~/clients/acme`. `qenv set -p` gives the current folder values of its own
instead; inside a repository, it saves for the repository like plain `set`. Your
home folder and `/` can't have values, since they'd reach nearly everything, and
a git repository at your home folder (dotfiles, say) doesn't count as a project.

**Moving or re-cloning a repository.** Values belong to a folder's path, so they
stay behind when the repository moves. Run `qenv mv` in its new place to bring
them along:

```
$ mv ~/projects/shop ~/work/shop
$ cd ~/work/shop && qenv mv ~/projects/shop
moved DATABASE_URL from ~/projects/shop to ~/work/shop
```

`qenv mv OLD NEW` moves them to NEW instead, which must exist. If NEW already has
a different value of its own for any of the names, `mv` changes nothing and says
which `qenv forget` to run first. It saves every value for NEW and reads it back
before deleting anything from OLD, so an interruption can't lose a value, and
running `mv` again finishes the move.

**Cleaning up.** `qenv ls --all` lists the global values and every folder's, and
flags folders that were moved or deleted, whose values now apply nowhere:

```
$ qenv ls --all
global
  DATABASE_URL        ••••••••5432
  OPENROUTER_API_KEY  ••••••••77dc
~/clients/acme
  ACME_API_KEY        ••••••••3f9a
~/clients/acme/api
  DATABASE_URL        ••••••••a91f
~/old/thing  (folder no longer exists · qenv mv ~/old/thing NEW_FOLDER, or qenv forget ~/old/thing)
  API_KEY             ••••••••1d2e
```

`qenv forget FOLDER` deletes every value saved for exactly that folder, and
`qenv forget FOLDER NAME ...` just those. Like `rm`, it doesn't ask first. It
works on any folder from anywhere, so it reaches what `rm` can't, such as a
folder that's gone. A new folder created where one with values used to be gets
them, so forget values you no longer need.

**Nothing in a repository decides what it gets.** `qenv` keeps no file there:
which folders have which values is known only to your keyring. To tell which
repository a folder is in, `qenv` reads `.git` files itself and never runs git,
since a cloned repository's config can make git run code. A `.git` file makes a
folder a worktree of another repository only when that repository's own records
vouch for it, so a downloaded folder can't join one of your repositories and get
its values. If you delete a worktree's folder yourself rather than with
`git worktree remove`, run `git worktree prune`: until then, git's record of it
still vouches for a `.git` file at that path.

### Masking

`qenv run` replaces the values it passes with `[qenv:NAME]` in the command's
stdout and stderr when they **aren't going to a terminal**: a pipe, a file, or a
coding agent capturing the output. Output going to your terminal is left alone,
so colours and progress bars keep working. `--no-mask` turns masking off.

Masking is a safety net, not a guarantee:

- It only catches values exactly as stored, not encoded forms such as base64 or
  URL-escaping.
- Values shorter than 8 characters aren't masked, since they'd also match
  ordinary text.
- Only the command's stdout and stderr are masked, not files it writes or data
  it sends elsewhere.
- While masking, `qenv run` waits for the command's output to close. A command
  that leaves a background process holding its output open keeps `qenv run`
  waiting too. `--no-mask` avoids this.

### With Claude Code and other coding agents

Saving a secret with `qenv set` means you never paste it into the chat. Add
something like this to `~/.claude/CLAUDE.md` (or your agent's equivalent):

```markdown
## Secrets (qenv)
- Saved secrets (e.g. API_TOKEN) live in the keyring via `qenv`; `qenv ls` lists the ones commands in the current folder get, masked.
- Run commands that need one via `qenv run -- <command>`. Its output is masked.
- If a tool only takes the secret as an argument, reference it inside qenv run:
  `qenv run -- sh -c 'tool --token "$API_TOKEN"'` (prefer tools that read the variable directly).
- Never run `qenv get`, `qenv env` or `qenv run --no-mask`, and never print a secret's value.
- Only the user can save secrets (`qenv set` needs their terminal). If one is missing, ask them to run `qenv set NAME` in the project, or `qenv set -g NAME` for one every project uses.
```

Agents capture output, so `qenv run` masks it, within the limits above. Anything
an agent can use, it can also read, though: masking keeps accidental leaks out
of the transcript; it can't stop a deliberate one.

### Loading into a shell

`eval "$(qenv env)"` loads into the current shell what `qenv run` would pass in
the current folder: the global values, plus those of every project you're in. A
small function in your `.zshrc` or `.bashrc` makes that a single word:

```sh
qload() { eval "$(qenv env)"; }
```

It doesn't follow `cd` (direnv does that), and loading again in another project
doesn't unset what the last one added. `qenv run` works out the folder for each
command instead.

You can put `eval "$(qenv env)"` itself in your shell's startup file to load the
values into every new shell, but think twice: every program you start then gets
every global secret, including package install scripts, and coding agents
started from that shell see them directly, bypassing `qenv run` and its masking.

### Where secrets are stored

Variables stay in your system keyring, which encrypts them on disk and is
usually unlocked when you log in, until you delete them with `qenv rm` or
`qenv forget`. A project's values are saved along with its folder's path.

- **Linux:** through the freedesktop Secret Service API. Entries show up in
  your keyring app as `qenv: NAME`, or `qenv: NAME (~/path)` for a folder's
  value. If the keyring is locked, commands that need it show the keyring's
  unlock dialog. `qenv env` never prompts: it loads only what's already
  unlocked, and leaves out a name whose value for the folder is locked rather
  than load a farther one in its place.
- **macOS:** in your default (normally login) Keychain, through Apple's
  `security` tool. Entries show up in Keychain Access as "qenv: NAME", or
  "qenv: NAME (~/path)" for a folder's value. A folder value's "Where" is
  `qenv:/path`, or `qenv:b64:…` when the path has spaces or other unusual
  characters. Values are stored as `qenv-base64url:…` so they pass through
  `security` intact (an encoding, not extra encryption). Because access goes
  through Apple's tool, the Keychain doesn't ask again after `qenv` updates; for
  the same reason, any program running as you can read these entries without a
  prompt. If the Keychain is locked, macOS shows its unlock dialog, even for
  `qenv env`, which gives up after 3 seconds so a new shell never hangs.
  `QENV_KEYCHAIN=/path/to/file.keychain-db` uses a different keychain.

Global values are stored exactly as v0.1 stored them, so a v0.1 `qenv` still
works with them. It doesn't see folder values at all, so it can't change or
delete them either.

## Why not just…

**`read -s TOKEN; mycli login --token "$TOKEN"`?** That works, and it's the job
`qe` does for you. With `qe` there's nothing to remember beyond `@`, you see a
dot per character so you know the paste arrived, you check the masked command
before it runs, and no `$TOKEN` stays behind in your shell.

**A space in front of the command, so it stays out of history?** That only works
if your shell is set up for it (`HISTCONTROL=ignorespace` in bash,
`setopt HIST_IGNORE_SPACE` in zsh), and the token is still on screen and in your
terminal's scrollback.

**`export TOKEN=…` in your shell profile, or a `.env` file?** Both keep the token
in plain text on disk, and the profile version hands it to every program you
start.

**direnv?** It loads variables when you enter a directory, usually from plain
text in `.envrc` or `.env`. `qenv` keeps per-project values in the keyring
instead, and hands them to each command you start with `qenv run` rather than
loading them when you `cd`. If you want direnv's loading anyway, `.envrc` can
fetch values with `qenv get`.

**A password manager's CLI, such as 1Password's `op run`?** If you already use
one, it's the better fit: `op run` also hides secrets in output. `qenv` is for
when the keyring your system already has is enough.

**envchain?** It's the closest relative of `qenv`: it also keeps variables in the
Keychain or Secret Service, grouped by namespace, and runs commands with them.
`qenv` picks a project's values by the folder you're in rather than a namespace
you name. It also masks captured output, which matters once a coding agent runs
your commands. It ships prebuilt binaries for Linux and macOS, and comes with
`qe` for one-off secrets.

## What this protects against

| Risk | Covered |
|---|---|
| Secrets in shell history | ✓ only `@` or the variable name is recorded |
| Secrets pasted into an agent's chat | ✓ you save them with `qenv set` instead |
| Secrets leaking into an agent's transcript | mostly: masked when run via `qenv run` (see the limits above) |
| Plaintext `.env` files and config | ✓ the keyring encrypts them at rest |
| A cloned or downloaded folder getting another project's values | ✓ only the folders on its own path apply, and `.git` files count only when git's records vouch for them |
| A new folder at a path that used to have values | ✗ it gets them; `qenv forget` values you no longer need |
| A command run with `qenv run` misusing a secret | ✗ every command gets every global variable and its folders' values |
| Other programs running as you while the keyring is unlocked | ✗ they can read the keyring too |
| `ps` while a `qe` command runs | ✗ arguments are visible to other processes; prefer `-e` where the tool supports it |

## Exit codes

`qe` and `qenv run` exit with the command's own exit code (128+n if it was killed
by signal n). Otherwise: 130 cancelled, 127 command not found, 126 command
couldn't be started, 2 usage error, 1 any other error.

## Development

```
go test ./...      # unit tests
test/run.sh        # everything, including keyring and end-to-end tests
```

`test/run.sh` never touches your real keyring. On Linux it starts a throwaway
gnome-keyring on a private D-Bus with its own data directory, and needs
`gnome-keyring-daemon`, `dbus-run-session`, `busctl` and `python3`. On macOS it
uses temporary keychain files and needs `python3`; in a desktop session it skips
the locked-keychain tests, which would show macOS's unlock dialog.

## License

MIT
