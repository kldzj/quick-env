package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/kldzj/quick-env/internal/prompt"
)

// minMaskLen is the shortest value qenv run masks: shorter ones would also match
// ordinary text and garble the output.
const minMaskLen = 8

func sortedNames(vars map[string]string) []string {
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// exportScript renders vars for `eval "$(qenv env)"`.
func exportScript(vars map[string]string) string {
	var b strings.Builder
	for _, name := range sortedNames(vars) {
		fmt.Fprintf(&b, "export %s='%s'\n", name, strings.ReplaceAll(vars[name], "'", `'\''`))
	}
	return b.String()
}

// maskTargets maps each value long enough to mask to the text that replaces it.
func maskTargets(vars map[string]string) map[string]string {
	targets := map[string]string{}
	for name, value := range vars {
		if utf8.RuneCountInString(value) >= minMaskLen {
			targets[value] = "[qenv:" + name + "]"
		}
	}
	return targets
}

// setPreview shows what will be saved, with a note on what it replaces or overrides.
func setPreview(name, value, note string) string {
	preview := name + "=" + prompt.Mask(value)
	if note != "" {
		preview += "  (" + note + ")"
	}
	return preview
}

func listing(vars map[string]string) string {
	width := 0
	for name := range vars {
		width = max(width, len(name))
	}
	var b strings.Builder
	for _, name := range sortedNames(vars) {
		fmt.Fprintf(&b, "%-*s  %s\n", width, name, prompt.Mask(vars[name]))
	}
	return b.String()
}

func parseRun(args []string) (noMask bool, command []string, err error) {
	i := 0
	for ; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		if arg == "--no-mask" {
			noMask = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return false, nil, fmt.Errorf("unknown option %s", arg)
		}
		break
	}
	if i >= len(args) {
		return false, nil, errors.New("no command given")
	}
	return noMask, args[i:], nil
}

// parseFlags splits args into the flags in known (by name, "--name", or "-" and
// its first letter) and everything else, wherever the flags sit. After "--",
// everything is left over.
func parseFlags(args []string, known ...string) (map[string]bool, []string, error) {
	flags := map[string]bool{}
	rest := []string{}
	for i, arg := range args {
		if arg == "--" {
			rest = append(rest, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			rest = append(rest, arg)
			continue
		}
		matched := false
		for _, name := range known {
			if arg == "--"+name || arg == "-"+name[:1] {
				flags[name] = true
				matched = true
				break
			}
		}
		if !matched {
			return nil, nil, fmt.Errorf("unknown option %s", arg)
		}
	}
	return flags, rest, nil
}

// forwardSignal decides whether qenv run passes sig on to the command. In a
// terminal's foreground, Ctrl-C and Ctrl-\ reach the command along with qenv, so
// passing them on again would deliver them twice.
func forwardSignal(sig os.Signal, foreground bool) bool {
	if sig == syscall.SIGINT || sig == syscall.SIGQUIT {
		return !foreground
	}
	return true
}

// inForeground reports whether qenv runs in the foreground of its terminal.
func inForeground() bool {
	tty, err := os.Open("/dev/tty")
	if err != nil {
		return false
	}
	defer tty.Close()
	pgrp, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)
	return err == nil && pgrp == unix.Getpgrp()
}
