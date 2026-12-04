// qenv keeps secrets in your keyring as environment variables and hands them to
// the commands you choose.
package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"

	"golang.org/x/term"

	"github.com/kldzj/quick-env/internal/environ"
	"github.com/kldzj/quick-env/internal/folder"
	"github.com/kldzj/quick-env/internal/keyring"
	"github.com/kldzj/quick-env/internal/prompt"
	"github.com/kldzj/quick-env/internal/redact"
)

const usage = `qenv keeps secrets in your keyring as environment variables.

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

qenv run replaces the values it passes with [qenv:NAME] in output that isn't
going to a terminal (a pipe, a file, a coding agent). --no-mask turns that off.
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	case "set":
		return cmdSet(rest)
	case "ls":
		return cmdList(rest)
	case "rm":
		return cmdRemove(rest)
	case "mv":
		return cmdMove(rest)
	case "forget":
		return cmdForget(rest)
	case "get":
		return cmdGet(rest)
	case "env":
		return cmdEnv()
	case "run":
		return cmdRun(rest)
	}
	fmt.Fprintf(os.Stderr, "qenv: unknown command %q\n\n%s", sub, usage)
	return 2
}

func usageError(msg string) int {
	fmt.Fprintf(os.Stderr, "qenv: %s\n", msg)
	return 2
}

func fail(err error) int {
	return refuse(errText(err))
}

// errText words an error for the screen.
func errText(err error) string {
	msg := err.Error()
	switch {
	case errors.Is(err, keyring.ErrUnavailable):
		if runtime.GOOS == "linux" {
			msg += " (is gnome-keyring, KWallet or KeePassXC running?)"
		}
	case errors.Is(err, keyring.ErrLocked):
		msg = "the keyring is locked"
	}
	return msg
}

// refuse fails a command with msg.
func refuse(msg string) int {
	fmt.Fprintf(os.Stderr, "qenv: %s\n", msg)
	return 1
}

func notSaved(name string) int {
	fmt.Fprintf(os.Stderr, "qenv: no saved variable %s\n", name)
	return 1
}

// cantTell fails a command that needs to know which folder it runs in, say
// because the folder was deleted under the shell.
func cantTell(err error) int {
	return refuse(cantTellText(err))
}

func cantTellText(err error) string {
	why := err.Error()
	if errors.Is(err, fs.ErrNotExist) {
		why = "it no longer exists"
	}
	return "can't tell which folder this is: " + why
}

// here is what a command knows about where it runs.
type here struct {
	k     *keyring.Keyring
	place folder.Place
	ix    index
}

// openHere opens the keyring and indexes what's saved, without reading any
// values. Not interactive, a locked keyring still gives whatever isn't locked.
// The caller closes h.k.
func openHere(interactive bool, place folder.Place) (*here, error) {
	k, err := keyring.Open(interactive)
	if err != nil {
		return nil, err
	}
	entries, err := k.Entries()
	if err != nil && (interactive || !errors.Is(err, keyring.ErrLocked)) {
		k.Close()
		return nil, err
	}
	return &here{k: k, place: place, ix: newIndex(entries)}, nil
}

// openCurrent is openHere for the folder the command runs in, unlocking the
// keyring if need be. It returns h and exit code 0, or, having said what went
// wrong, nil and the exit code. The caller closes h.k.
func openCurrent() (*here, int) {
	place, err := folder.Here()
	if err != nil {
		return nil, cantTell(err)
	}
	h, err := openHere(true, place)
	if err != nil {
		return nil, fail(err)
	}
	return h, 0
}

// project is where set and rm act unless told otherwise.
func (h *here) project() string { return thisProject(h.place, h.ix) }

// values reads what commands here get. Along with an error, it returns whatever
// it could read.
func (h *here) values() (map[string]string, error) {
	return appliedValues(h.place.Layers, h.ix, h.k.Read)
}

// load reads what commands in place get.
func load(interactive bool, place folder.Place) (map[string]string, error) {
	h, err := openHere(interactive, place)
	if err != nil {
		return nil, err
	}
	defer h.k.Close()
	return h.values()
}

func cmdSet(args []string) int {
	const use = "usage: qenv set [-g|-p] NAME"
	flags, rest, err := parseFlags(args, "global", "project")
	switch {
	case err != nil:
		return usageError(err.Error() + "\n" + use)
	case flags["global"] && flags["project"]:
		return usageError("-g and -p can't be combined")
	case len(rest) != 1:
		return usageError(use)
	}
	name := rest[0]
	if !environ.ValidName(name) {
		return usageError(fmt.Sprintf("%q is not a valid variable name", name))
	}
	place, err := folder.Here()
	if err != nil {
		return cantTell(err)
	}
	// Only -p can name your home folder or /: refuse before the keyring opens,
	// so no unlock dialog comes up just for that.
	if flags["project"] {
		if why := whyCantHold(cmp.Or(place.Repo, place.Dir)); why != "" {
			return cantSave(why, name)
		}
	}
	// Open the keyring before asking, so a problem there doesn't cost you a paste.
	h, err := openHere(true, place)
	if err != nil {
		return fail(err)
	}
	defer h.k.Close()
	target := h.project()
	switch {
	case flags["global"]:
		target = keyring.Global
	case flags["project"]:
		target = cmp.Or(place.Repo, place.Dir)
	}
	if why := whyCantHold(target); why != "" {
		return cantSave(why, name)
	}
	note, err := h.setNote(target, name)
	if err != nil {
		return fail(err)
	}

	value, err := askValue(name, note, saveAction(target))
	if errors.Is(err, prompt.ErrCancelled) {
		return 130
	}
	if err != nil {
		return fail(err)
	}
	e := keyring.Entry{Folder: target, Name: name}
	if err := h.k.Set(e, value); err != nil {
		return fail(err)
	}
	h.ix.add(e)
	fmt.Fprintln(os.Stderr, afterSave(target, h.place.Layers, h.ix, name))
	return 0
}

// cantSave refuses saving name where it can't be saved, for the reason why.
func cantSave(why, name string) int {
	return refuse(why + " · save globally with: qenv set -g " + name)
}

// setNote is the preview's note on saving name at target: the value it
// replaces, or else the one it overrides here.
func (h *here) setNote(target, name string) (string, error) {
	from, ok := target, h.ix.has(target, name)
	if !ok {
		from, ok = shadowed(target, h.place.Layers, h.ix, name)
	}
	if !ok {
		return "", nil
	}
	value, err := h.k.Get(keyring.Entry{Folder: from, Name: name})
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return "", nil // deleted meanwhile
	case err != nil:
		return "", err
	case from == target:
		return replacesNote(value), nil
	}
	return overridesNote(from, value), nil
}

func askValue(name, note, action string) (string, error) {
	s, err := prompt.Open()
	if err != nil {
		return "", err
	}
	defer s.Close()
	values, err := s.Ask([]string{name})
	if err == nil && !s.Confirm(setPreview(name, values[0], note), action) {
		err = prompt.ErrCancelled
	}
	if err != nil {
		s.Note("cancelled, nothing was saved")
		return "", err
	}
	return values[0], nil
}

func cmdList(args []string) int {
	const use = "usage: qenv ls [--all]"
	flags, rest, err := parseFlags(args, "all")
	switch {
	case err != nil:
		return usageError(err.Error() + "\n" + use)
	case len(rest) != 0:
		return usageError(use)
	case flags["all"]:
		return listAll()
	}
	h, code := openCurrent()
	if h == nil {
		return code
	}
	defer h.k.Close()
	vars, err := h.values()
	if err != nil {
		return fail(err)
	}
	// Outside any project no folder applies either (the nearest one with values
	// would be the project), so the listing is v0.1's.
	if project := h.project(); project != keyring.Global {
		fmt.Print(projectListing(project, h.place.Layers, h.ix, vars))
		return 0
	}
	if len(vars) == 0 {
		fmt.Fprintln(os.Stderr, "no saved variables · add one with: qenv set NAME")
		return 0
	}
	fmt.Print(listing(vars))
	return 0
}

func cmdRemove(args []string) int {
	const use = "usage: qenv rm [-g] NAME ..."
	flags, names, err := parseFlags(args, "global")
	switch {
	case err != nil:
		return usageError(err.Error() + "\n" + use)
	case len(names) == 0:
		return usageError(use)
	}
	h, code := openCurrent()
	if h == nil {
		return code
	}
	defer h.k.Close()
	target := h.project()
	if flags["global"] {
		target = keyring.Global
	}
	for _, name := range names {
		if !h.ix.has(target, name) {
			fmt.Fprintf(os.Stderr, "qenv: %s\n", notOwn(target, h.place.Layers, h.ix, name))
			code = 1
			continue
		}
		e := keyring.Entry{Folder: target, Name: name}
		// Gone already (removed meanwhile) is as good as removed.
		if err := h.k.Delete(e); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return fail(err)
		}
		h.ix.remove(e)
		fmt.Fprintln(os.Stderr, afterRemove(target, h.place.Layers, h.ix, name))
	}
	return code
}

func cmdGet(args []string) int {
	if len(args) != 1 {
		return usageError("usage: qenv get NAME")
	}
	name := args[0]
	h, code := openCurrent()
	if h == nil {
		return code
	}
	defer h.k.Close()
	found := providers(h.place.Layers, h.ix, name)
	if len(found) == 0 {
		return notSaved(name)
	}
	value, err := h.k.Get(keyring.Entry{Folder: found[0], Name: name})
	if errors.Is(err, keyring.ErrNotFound) {
		return notSaved(name)
	}
	if err != nil {
		return fail(err)
	}
	// No trailing newline: piped somewhere, it would become part of the secret.
	fmt.Print(value)
	return 0
}

// cmdEnv is meant to run at shell start, so it never asks for anything and never
// complains: whatever it can't read just isn't loaded.
func cmdEnv() int {
	place, err := folder.Here()
	if err != nil {
		place = folder.Place{} // say the folder was deleted: no layers, so global values only
	}
	vars, _ := load(false, place)
	fmt.Print(exportScript(vars))
	// $(qenv env) waits for stdout to close, and a look at a .git file stuck in
	// the kernel (see folder's budget) can keep qenv from exiting a while longer.
	os.Stdout.Close()
	return 0
}

func cmdRun(args []string) int {
	noMask, command, err := parseRun(args)
	if err != nil {
		return usageError(err.Error() + "\nusage: qenv run [--no-mask] [--] COMMAND ...")
	}
	place, err := folder.Here()
	if err != nil {
		return cantTell(err)
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "qenv: command not found: %s\n", command[0])
		return 127
	}
	vars, err := load(true, place)
	if err != nil {
		return fail(err)
	}
	var pairs []string
	for _, name := range sortedNames(vars) {
		pairs = append(pairs, name+"="+vars[name])
	}
	env := environ.Set(os.Environ(), pairs...)

	// Your terminal is left alone; output that's captured somewhere gets masked.
	targets := maskTargets(vars)
	maskOut := !noMask && len(targets) > 0 && !term.IsTerminal(int(os.Stdout.Fd()))
	maskErr := !noMask && len(targets) > 0 && !term.IsTerminal(int(os.Stderr.Fd()))
	if !maskOut && !maskErr {
		err = syscall.Exec(path, command, env)
		fmt.Fprintf(os.Stderr, "qenv: %v\n", err)
		return 126
	}
	return runMasked(path, command, env, targets, maskOut, maskErr)
}

func runMasked(path string, command, env []string, targets map[string]string, maskOut, maskErr bool) int {
	cmd := exec.Command(path)
	cmd.Args = command
	cmd.Env = env
	cmd.Stdin = os.Stdin
	var writers []*redact.Writer
	wrap := func(f *os.File, mask bool) io.Writer {
		if !mask {
			return f // the command writes to it directly
		}
		w := redact.New(f, targets)
		writers = append(writers, w)
		return w
	}
	cmd.Stdout = wrap(os.Stdout, maskOut)
	cmd.Stderr = wrap(os.Stderr, maskErr)

	// qenv has to outlive the command to flush its output, so it catches these
	// and passes on the ones the command doesn't get by itself.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	foreground := inForeground()

	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "qenv: %v\n", err)
		return 126
	}
	go func() {
		for sig := range signals {
			if forwardSignal(sig, foreground) {
				cmd.Process.Signal(sig)
			}
		}
	}()
	cmd.Wait()
	signal.Stop(signals)
	for _, w := range writers {
		if err := w.Flush(); err != nil {
			fmt.Fprintf(os.Stderr, "qenv: couldn't write the command's output: %v\n", err)
		}
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}
