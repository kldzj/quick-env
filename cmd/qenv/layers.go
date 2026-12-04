package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kldzj/quick-env/internal/environ"
	"github.com/kldzj/quick-env/internal/folder"
	"github.com/kldzj/quick-env/internal/keyring"
	"github.com/kldzj/quick-env/internal/prompt"
)

// index records which names are saved where: folder ("" for global) -> names.
type index map[string]map[string]bool

// newIndex indexes entries, dropping names that aren't plain variable names.
// They come from the keyring, and qenv env's output gets eval'd.
func newIndex(entries []keyring.Entry) index {
	ix := index{}
	for _, e := range entries {
		ix.add(e)
	}
	return ix
}

func (ix index) has(folder, name string) bool { return ix[folder][name] }

func (ix index) add(e keyring.Entry) {
	if !environ.ValidName(e.Name) {
		return
	}
	if ix[e.Folder] == nil {
		ix[e.Folder] = map[string]bool{}
	}
	ix[e.Folder][e.Name] = true
}

func (ix index) remove(e keyring.Entry) {
	delete(ix[e.Folder], e.Name)
	if len(ix[e.Folder]) == 0 {
		delete(ix, e.Folder)
	}
}

// names lists what's saved in folder, sorted.
func (ix index) names(folder string) []string {
	names := make([]string, 0, len(ix[folder]))
	for name := range ix[folder] {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// folders lists the folders that have values, sorted, without Global.
func (ix index) folders() []string {
	var folders []string
	for f := range ix {
		if f != keyring.Global {
			folders = append(folders, f)
		}
	}
	slices.Sort(folders)
	return folders
}

// providers lists where name is saved among layers, nearest first, then Global
// if it's saved globally too. The first one is what commands there get.
func providers(layers []string, ix index, name string) []string {
	var found []string
	for _, l := range layers {
		if folder.CanHold(l) && ix.has(l, name) {
			found = append(found, l)
		}
	}
	if ix.has(keyring.Global, name) {
		found = append(found, keyring.Global)
	}
	return found
}

// applied maps each name that applies to the layers to where it comes from.
func applied(layers []string, ix index) map[string]string {
	from := map[string]string{}
	for _, name := range ix.names(keyring.Global) {
		from[name] = keyring.Global
	}
	for _, l := range slices.Backward(layers) {
		if !folder.CanHold(l) {
			continue
		}
		for _, name := range ix.names(l) {
			from[name] = l
		}
	}
	return from
}

// appliedValues reads what commands get with these layers, by name, in one call
// to read (the keyring's Read) for just the entries that apply. Names come from
// ix alone, so nothing read hands back can add one. Along with an error, such as
// some entries being locked, it returns whatever was read.
func appliedValues(layers []string, ix index, read func([]keyring.Entry) (map[keyring.Entry]string, error)) (map[string]string, error) {
	from := applied(layers, ix)
	entries := make([]keyring.Entry, 0, len(from))
	for _, name := range sortedNames(from) {
		entries = append(entries, keyring.Entry{Folder: from[name], Name: name})
	}
	got, err := read(entries)
	vars := make(map[string]string, len(entries))
	for _, e := range entries {
		if value, ok := got[e]; ok {
			vars[e.Name] = value
		}
	}
	return vars, err
}

// thisProject is the folder a command here saves to and removes from: the
// repository, else the nearest folder that already has values, else Global.
func thisProject(p folder.Place, ix index) string {
	if p.Repo != "" {
		return p.Repo
	}
	for _, l := range p.Layers {
		if len(ix[l]) > 0 && folder.CanHold(l) {
			return l
		}
	}
	return keyring.Global
}

// rank orders folders by nearness: layers in order, Global last. A folder that
// isn't among the layers counts as Global's neighbour: nothing there is nearer.
func rank(layers []string, f string) int {
	if i := slices.Index(layers, f); i >= 0 && f != keyring.Global {
		return i
	}
	return len(layers)
}

// shadowed returns the nearest provider farther than target: the value a value
// saved at target overrides. target needn't be saved yet (the set preview).
func shadowed(target string, layers []string, ix index, name string) (string, bool) {
	if target == keyring.Global {
		return "", false
	}
	for _, f := range providers(layers, ix, name) {
		if rank(layers, f) > rank(layers, target) {
			return f, true
		}
	}
	return "", false
}

// where names the target in prose.
func where(target string) string {
	if target == keyring.Global {
		return "every folder"
	}
	return folder.Display(target)
}

// whyCantHold says why folder f can't have values of its own, or "" when it can.
// Global isn't a folder, so nothing stops it.
func whyCantHold(f string) string {
	switch {
	case f == keyring.Global:
		return ""
	case f == "/":
		return "/ can't have values of its own"
	case f == folder.Home():
		return "your home folder can't have values of its own"
	case errors.Is(keyring.CheckFolder(f), keyring.ErrBadFolder):
		return "this folder's path isn't valid UTF-8, so it can't have values of its own"
	}
	return ""
}

// saveAction is what Enter does in set's preview: it names the target, and the
// way to save for every folder instead.
func saveAction(target string) string {
	if target == keyring.Global {
		return "save for every folder"
	}
	return "save for " + where(target) + " (-g: for every folder)"
}

// whose is where a value comes from, in prose: "the global" or "<folder>'s own".
func whose(from string) string {
	if from == keyring.Global {
		return "the global"
	}
	return folder.Display(from) + "'s own"
}

// commandArg renders a folder as one shell word for a suggested command. A
// leading "~/" stays outside the quotes, so the shell still expands it.
func commandArg(path string) string {
	s := folder.Display(path)
	if s == "~" {
		return s
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		return "~/" + shellWord(rest)
	}
	return shellWord(s)
}

func shellWord(s string) string {
	safe := s != ""
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			strings.IndexByte("/._~+@%,=:-", c) >= 0) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func replacesNote(old string) string { return "replaces " + prompt.Mask(old) }

func overridesNote(from, value string) string {
	if from == keyring.Global {
		return "overrides the global " + prompt.Mask(value)
	}
	return "overrides " + folder.Display(from) + "'s " + prompt.Mask(value)
}

// afterSave says what commands here get for name once it's saved at target. ix
// already has the new entry.
func afterSave(target string, layers []string, ix index, name string) string {
	msg := "saved " + name + " for " + where(target)
	found := providers(layers, ix, name)
	if len(found) == 0 || found[0] == target {
		return msg + " · use it with: qenv run -- COMMAND"
	}
	msg += " · here " + whose(found[0]) + " value still wins"
	// A global save is usually overridden on purpose; a folder's own value is
	// out of rm's reach, so name the way to clear it.
	if target != keyring.Global && found[0] != keyring.Global {
		msg += " (qenv forget " + commandArg(found[0]) + " " + name + ")"
	}
	return msg
}

// afterRemove says what commands here get for name once it's gone from target.
// ix no longer has it.
func afterRemove(target string, layers []string, ix index, name string) string {
	msg := "removed " + name + " for " + where(target)
	if target == keyring.Global {
		msg = "removed the global " + name
	}
	found := providers(layers, ix, name)
	if len(found) == 0 {
		return msg
	}
	next := found[0]
	// A value nearer than target already won before; only a farther one is news.
	switch {
	case rank(layers, next) < rank(layers, target):
		return msg + " · commands here still get " + whose(next) + " value"
	case next == keyring.Global:
		return msg + " · commands here now get the global value"
	}
	return msg + " · commands here now get " + folder.Display(next) + "'s value"
}

// notOwn explains an rm of a name that target has no value of its own for.
func notOwn(target string, layers []string, ix index, name string) string {
	found := providers(layers, ix, name)
	if len(found) == 0 {
		return "no saved variable " + name
	}
	if target == keyring.Global {
		return "no global " + name + " · commands here get " + whose(found[0]) + " value"
	}
	msg := folder.Display(target) + " has no " + name + " of its own · "
	if found[0] == keyring.Global {
		return msg + "to remove the global one: qenv rm -g " + name
	}
	return msg + "it comes from " + folder.Display(found[0]) +
		" (qenv forget " + commandArg(found[0]) + " " + name + ")"
}

// pad appends spaces to s up to width runes. Masks hold multi-byte runes, so
// fmt's byte-based padding would misalign them.
func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-utf8.RuneCountInString(s)))
}

// projectListing shows what applies to a project and where each value comes
// from: nearest source first, global last, then by name. values holds the
// applied values by name.
func projectListing(project string, layers []string, ix index, values map[string]string) string {
	from := applied(layers, ix)
	type row struct{ name, source, mask, note string }
	var rows []row
	nameW, sourceW, maskW := 0, 0, 0
	for _, source := range append(slices.Clone(layers), keyring.Global) {
		for _, name := range ix.names(source) {
			if from[name] != source {
				continue
			}
			r := row{name: name, source: "global", mask: prompt.Mask(values[name])}
			if source != keyring.Global {
				r.source = folder.Display(source)
			}
			if below, ok := shadowed(source, layers, ix, name); ok {
				r.note = "overrides global"
				if below != keyring.Global {
					r.note = "overrides " + folder.Display(below)
				}
			}
			rows = append(rows, r)
			nameW = max(nameW, utf8.RuneCountInString(r.name))
			sourceW = max(sourceW, utf8.RuneCountInString(r.source))
			if r.note != "" {
				maskW = max(maskW, utf8.RuneCountInString(r.mask))
			}
		}
	}
	var b strings.Builder
	if project != keyring.Global {
		b.WriteString(folder.Display(project))
		if len(ix[project]) == 0 {
			b.WriteString(" · no values of its own yet (qenv set NAME)")
		}
		b.WriteString("\n")
	}
	for _, r := range rows {
		line := "  " + pad(r.name, nameW) + "  " + pad(r.source, sourceW) + "  "
		if r.note == "" {
			line += r.mask
		} else {
			line += pad(r.mask, maskW) + "  " + r.note
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// allListing shows every saved value, global first, then each folder, flagging
// folders that no longer exist.
func allListing(ix index, values map[keyring.Entry]string, exists func(string) bool) string {
	nameW := 0
	for _, names := range ix {
		for name := range names {
			nameW = max(nameW, utf8.RuneCountInString(name))
		}
	}
	var b strings.Builder
	section := func(f, header string) {
		b.WriteString(header + "\n")
		for _, name := range ix.names(f) {
			fmt.Fprintf(&b, "  %s  %s\n", pad(name, nameW), prompt.Mask(values[keyring.Entry{Folder: f, Name: name}]))
		}
	}
	if len(ix[keyring.Global]) > 0 {
		section(keyring.Global, "global")
	}
	for _, f := range ix.folders() {
		header := folder.Display(f)
		if !exists(f) {
			arg := commandArg(f)
			header += "  (folder no longer exists · qenv mv " + arg + " NEW_FOLDER, or qenv forget " + arg + ")"
		}
		section(f, header)
	}
	return b.String()
}
