package main

import (
	"errors"
	"io/fs"
	"reflect"
	"testing"

	"github.com/kldzj/quick-env/internal/folder"
	"github.com/kldzj/quick-env/internal/keyring"
)

const (
	acme = "/w/clients/acme"
	api  = "/w/clients/acme/api"
)

var layers = []string{api + "/src", api, acme, "/w/clients", "/w", "/"}

// fixture points HOME somewhere else, so /w paths display as they are.
func fixture(t *testing.T) index {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	return newIndex([]keyring.Entry{
		{Name: "OPENROUTER_API_KEY"}, {Name: "DATABASE_URL"},
		{Folder: acme, Name: "ACME_API_KEY"},
		{Folder: api, Name: "DATABASE_URL"},
		{Folder: api + "/src/deeper", Name: "ACME_API_KEY"}, // below the layers: never applies
	})
}

func TestProviders(t *testing.T) {
	ix := fixture(t)
	if got, want := providers(layers, ix, "DATABASE_URL"), []string{api, ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("DATABASE_URL: %q, want %q", got, want)
	}
	if got, want := providers(layers, ix, "ACME_API_KEY"), []string{acme}; !reflect.DeepEqual(got, want) {
		t.Errorf("ACME_API_KEY: %q, want %q", got, want)
	}
	if got := providers(layers, ix, "NOPE"); got != nil {
		t.Errorf("NOPE: %q, want nil", got)
	}
}

func TestApplied(t *testing.T) {
	ix := fixture(t)
	want := map[string]string{"DATABASE_URL": api, "ACME_API_KEY": acme, "OPENROUTER_API_KEY": ""}
	if got := applied(layers, ix); !reflect.DeepEqual(got, want) {
		t.Errorf("applied = %v, want %v", got, want)
	}
}

// Names come back from the keyring, where anything that can write it could plant
// one; `eval "$(qenv env)"` must never run a name as shell code.
func TestNewIndexDropsInvalidNames(t *testing.T) {
	ix := newIndex([]keyring.Entry{
		{Name: "API_TOKEN"}, {Name: "x; touch /tmp/pwnd"}, {Name: "$(id)"}, {Name: "1BAD"},
		{Folder: "/w/a", Name: "$(id)"},
	})
	if want := (index{"": {"API_TOKEN": true}}); !reflect.DeepEqual(ix, want) {
		t.Errorf("newIndex = %v, want %v", ix, want)
	}
}

// openHere indexes the keyring's entries with newIndex and values() reads them
// with appliedValues, so this is what qenv env and run pass on: only names that
// are plain variable names, whatever the keyring hands back, and only the
// values that apply, in one read.
func TestAppliedValuesOnlyValidNamesThatApply(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	saved := []keyring.Entry{
		{Name: "OPENROUTER_API_KEY"}, {Name: "DATABASE_URL"}, {Name: "x; touch /tmp/pwnd"}, {Name: "$(id)"},
		{Folder: acme, Name: "ACME_API_KEY"}, {Folder: api, Name: "DATABASE_URL"}, {Folder: api, Name: "$(id)"},
		{Folder: api + "/src/deeper", Name: "ACME_API_KEY"},
	}
	var asked [][]keyring.Entry
	read := func(entries []keyring.Entry) (map[keyring.Entry]string, error) {
		asked = append(asked, entries)
		values := map[keyring.Entry]string{}
		for _, e := range saved { // everything, asked for or not
			values[e] = e.Folder + ":" + e.Name
		}
		return values, nil
	}
	got, err := appliedValues(layers, newIndex(saved), read)
	want := map[string]string{
		"DATABASE_URL": api + ":DATABASE_URL", "ACME_API_KEY": acme + ":ACME_API_KEY", "OPENROUTER_API_KEY": ":OPENROUTER_API_KEY",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("appliedValues = %v, %v; want %v", got, err, want)
	}
	wantAsked := [][]keyring.Entry{{{Folder: acme, Name: "ACME_API_KEY"}, {Folder: api, Name: "DATABASE_URL"}, {Name: "OPENROUTER_API_KEY"}}}
	if !reflect.DeepEqual(asked, wantAsked) {
		t.Errorf("read %v, want %v", asked, wantAsked)
	}

	// Without layers (qenv env in a deleted folder), only global values apply.
	got, _ = appliedValues(nil, newIndex(saved), read)
	if want := (map[string]string{"DATABASE_URL": ":DATABASE_URL", "OPENROUTER_API_KEY": ":OPENROUTER_API_KEY"}); !reflect.DeepEqual(got, want) {
		t.Errorf("without layers = %v, want %v", got, want)
	}
}

func TestAppliedValuesKeepsWhatWasReadable(t *testing.T) {
	ix := newIndex([]keyring.Entry{{Name: "A"}, {Name: "B"}})
	got, err := appliedValues(nil, ix, func([]keyring.Entry) (map[keyring.Entry]string, error) {
		return map[keyring.Entry]string{{Name: "A"}: "a"}, keyring.ErrLocked
	})
	if !errors.Is(err, keyring.ErrLocked) || !reflect.DeepEqual(got, map[string]string{"A": "a"}) {
		t.Errorf("appliedValues = %v, %v; want A only, with ErrLocked", got, err)
	}
}

func TestWhyCantHold(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tests := []struct{ folder, want string }{
		{"/w/a", ""},
		{keyring.Global, ""},
		{folder.Home(), "your home folder can't have values of its own"},
		{"/", "/ can't have values of its own"},
		{"/w/\xff", "this folder's path isn't valid UTF-8, so it can't have values of its own"},
	}
	for _, tt := range tests {
		if got := whyCantHold(tt.folder); got != tt.want {
			t.Errorf("whyCantHold(%q) = %q, want %q", tt.folder, got, tt.want)
		}
	}
}

func TestSaveAction(t *testing.T) {
	fixture(t)
	if got, want := saveAction(keyring.Global), "save for every folder"; got != want {
		t.Errorf("global: %q, want %q", got, want)
	}
	if got, want := saveAction(api), "save for /w/clients/acme/api (-g: for every folder)"; got != want {
		t.Errorf("folder: %q, want %q", got, want)
	}
}

func TestIndexAddRemoveNamesFolders(t *testing.T) {
	ix := fixture(t)
	if got, want := ix.names(""), []string{"DATABASE_URL", "OPENROUTER_API_KEY"}; !reflect.DeepEqual(got, want) {
		t.Errorf("names = %q, want %q", got, want)
	}
	if got, want := ix.folders(), []string{acme, api, api + "/src/deeper"}; !reflect.DeepEqual(got, want) {
		t.Errorf("folders = %q, want %q", got, want)
	}
	ix.remove(keyring.Entry{Folder: acme, Name: "ACME_API_KEY"})
	if ix.has(acme, "ACME_API_KEY") || len(ix.folders()) != 2 {
		t.Errorf("remove left %v", ix)
	}
	ix.add(keyring.Entry{Folder: "/w/new", Name: "X"})
	if !ix.has("/w/new", "X") {
		t.Error("add didn't add")
	}
}

func TestThisProject(t *testing.T) {
	ix := fixture(t)
	notes := []string{acme + "/notes", acme, "/w/clients", "/w", "/"}
	tests := []struct {
		name  string
		place folder.Place
		ix    index
		want  string
	}{
		{"the repository", folder.Place{Repo: api, Layers: layers}, ix, api},
		{"nearest folder with values", folder.Place{Layers: notes}, ix, acme},
		{"no values", folder.Place{Layers: []string{"/w/projects/shop", "/w", "/"}}, ix, ""},
		{"only home has values", folder.Place{Layers: []string{folder.Home(), "/"}}, newIndex([]keyring.Entry{{Folder: folder.Home(), Name: "A"}}), ""},
	}
	for _, tt := range tests {
		if got := thisProject(tt.place, tt.ix); got != tt.want {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestShadowed(t *testing.T) {
	ix := fixture(t)
	tests := []struct {
		target, name, want string
		ok                 bool
	}{
		{api, "DATABASE_URL", "", true},
		{api, "ACME_API_KEY", acme, true},
		{acme, "ACME_API_KEY", "", false},
		{"", "DATABASE_URL", "", false},
		{"", "ACME_API_KEY", "", false},
	}
	for _, tt := range tests {
		got, ok := shadowed(tt.target, layers, ix, tt.name)
		if got != tt.want || ok != tt.ok {
			t.Errorf("shadowed(%q, %s) = %q, %v; want %q, %v", tt.target, tt.name, got, ok, tt.want, tt.ok)
		}
	}
}

func TestAfterSave(t *testing.T) {
	ix := fixture(t)
	ix.add(keyring.Entry{Name: "ACME_API_KEY"})
	x := newIndex([]keyring.Entry{{Folder: "/x/src", Name: "DATABASE_URL"}, {Folder: "/x", Name: "DATABASE_URL"}})
	tests := []struct {
		target string
		layers []string
		ix     index
		name   string
		want   string
	}{
		{api, layers, ix, "DATABASE_URL", "saved DATABASE_URL for /w/clients/acme/api · use it with: qenv run -- COMMAND"},
		{"", layers, ix, "OPENROUTER_API_KEY", "saved OPENROUTER_API_KEY for every folder · use it with: qenv run -- COMMAND"},
		{"", layers, ix, "ACME_API_KEY", "saved ACME_API_KEY for every folder · here /w/clients/acme's own value still wins"},
		{"/x", []string{"/x/src", "/x", "/"}, x, "DATABASE_URL", "saved DATABASE_URL for /x · here /x/src's own value still wins (qenv forget /x/src DATABASE_URL)"},
		{"/x", []string{"/x/my src", "/x", "/"}, newIndex([]keyring.Entry{{Folder: "/x/my src", Name: "A"}, {Folder: "/x", Name: "A"}}), "A", "saved A for /x · here /x/my src's own value still wins (qenv forget '/x/my src' A)"},
	}
	for _, tt := range tests {
		if got := afterSave(tt.target, tt.layers, tt.ix, tt.name); got != tt.want {
			t.Errorf("afterSave(%q, %s):\n got %q\nwant %q", tt.target, tt.name, got, tt.want)
		}
	}
}

func TestAfterRemove(t *testing.T) {
	ix := fixture(t)
	del := func(f, name string, also ...string) index {
		c := newIndex(nil)
		for folder, names := range ix {
			for n := range names {
				c.add(keyring.Entry{Folder: folder, Name: n})
			}
		}
		c.remove(keyring.Entry{Folder: f, Name: name})
		for _, g := range also {
			c.remove(keyring.Entry{Folder: g, Name: name})
		}
		return c
	}
	tests := []struct {
		target, name, want string
		ix                 index
	}{
		{api, "DATABASE_URL", "removed DATABASE_URL for /w/clients/acme/api · commands here now get the global value", del(api, "DATABASE_URL")},
		{api, "ACME_API_KEY", "removed ACME_API_KEY for /w/clients/acme/api · commands here now get /w/clients/acme's value", ix},
		{api, "DATABASE_URL", "removed DATABASE_URL for /w/clients/acme/api", del(api, "DATABASE_URL", "")},
		{"", "OPENROUTER_API_KEY", "removed the global OPENROUTER_API_KEY", del("", "OPENROUTER_API_KEY")},
		{"", "ACME_API_KEY", "removed the global ACME_API_KEY · commands here still get /w/clients/acme's own value", ix},
		{acme, "DATABASE_URL", "removed DATABASE_URL for /w/clients/acme · commands here still get /w/clients/acme/api's own value", ix},
	}
	for _, tt := range tests {
		if got := afterRemove(tt.target, layers, tt.ix, tt.name); got != tt.want {
			t.Errorf("afterRemove(%q, %s):\n got %q\nwant %q", tt.target, tt.name, got, tt.want)
		}
	}
}

func TestNotOwn(t *testing.T) {
	ix := fixture(t)
	shop := []string{"/w/projects/shop", "/w", "/"}
	tests := []struct {
		target string
		layers []string
		name   string
		want   string
	}{
		{"/w/projects/shop", shop, "DATABASE_URL", "/w/projects/shop has no DATABASE_URL of its own · to remove the global one: qenv rm -g DATABASE_URL"},
		{api, layers, "ACME_API_KEY", "/w/clients/acme/api has no ACME_API_KEY of its own · it comes from /w/clients/acme (qenv forget /w/clients/acme ACME_API_KEY)"},
		{api, layers, "NOPE", "no saved variable NOPE"},
		{"", layers, "ACME_API_KEY", "no global ACME_API_KEY · commands here get /w/clients/acme's own value"},
	}
	for _, tt := range tests {
		if got := notOwn(tt.target, tt.layers, ix, tt.name); got != tt.want {
			t.Errorf("notOwn(%q, %s):\n got %q\nwant %q", tt.target, tt.name, got, tt.want)
		}
	}
}

func TestCommandArg(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	home = folder.Home() // canonical, as Display compares it
	tests := []struct{ path, want string }{
		{"/w/a", "/w/a"},
		{"/w/My Projects", "'/w/My Projects'"},
		{"/w/it's", `'/w/it'\''s'`},
		{home + "/x", "~/x"},
		{home + "/My Projects/it's", `~/'My Projects/it'\''s'`},
		{home, "~"},
		{"/w/a\nb", `'"/w/a\nb"'`},
		{"/w/$(id)", "'/w/$(id)'"},
		{"/w/ü", "'/w/ü'"},
	}
	for _, tt := range tests {
		if got := commandArg(tt.path); got != tt.want {
			t.Errorf("commandArg(%q) = %q, want %q", tt.path, got, tt.want)
		}
	}
}

func TestNotes(t *testing.T) {
	fixture(t)
	if got, want := overridesNote(acme, "acme-secret-3f9a"), "overrides /w/clients/acme's ••••••••3f9a"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := overridesNote("", "sk-or-global-77dc"), "overrides the global ••••••••77dc"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

var listed = map[string]string{
	"DATABASE_URL": "postgres://api-a91f", "ACME_API_KEY": "acme-secret-3f9a", "OPENROUTER_API_KEY": "sk-or-global-77dc",
}

func TestProjectListing(t *testing.T) {
	ix := fixture(t)
	want := `/w/clients/acme/api
  DATABASE_URL        /w/clients/acme/api  ••••••••a91f  overrides global
  ACME_API_KEY        /w/clients/acme      ••••••••3f9a
  OPENROUTER_API_KEY  global               ••••••••77dc
`
	if got := projectListing(api, layers, ix, listed); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestProjectListingNotesFolderBelow(t *testing.T) {
	ix := newIndex([]keyring.Entry{{Folder: api, Name: "K"}, {Folder: acme, Name: "K"}})
	t.Setenv("HOME", t.TempDir())
	got := projectListing(api, layers, ix, map[string]string{"K": "v"})
	// Only the applied value is listed: the one below is shadowed.
	if want := "/w/clients/acme/api\n  K  /w/clients/acme/api  ••••••••  overrides /w/clients/acme\n"; got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestProjectListingWithoutOwnValues(t *testing.T) {
	ix := fixture(t)
	shop := []string{"/w/projects/shop", "/w", "/"}
	got := projectListing("/w/projects/shop", shop, ix, listed)
	want := "/w/projects/shop · no values of its own yet (qenv set NAME)\n" +
		"  DATABASE_URL        global  ••••••••a91f\n  OPENROUTER_API_KEY  global  ••••••••77dc\n"
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestProjectListingWithoutProject(t *testing.T) {
	ix := fixture(t)
	got := projectListing("", []string{"/w/projects/shop", "/"}, ix, listed)
	want := "  DATABASE_URL        global  ••••••••a91f\n  OPENROUTER_API_KEY  global  ••••••••77dc\n"
	if got != want {
		t.Errorf("want only rows:\n%q\ngot:\n%q", want, got)
	}
}

func TestAllListing(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ix := newIndex([]keyring.Entry{
		{Name: "OPENROUTER_API_KEY"}, {Folder: acme, Name: "ACME_API_KEY"}, {Folder: "/w/old/thing", Name: "API_KEY"},
	})
	values := map[keyring.Entry]string{
		{Name: "OPENROUTER_API_KEY"}:              "sk-or-global-77dc",
		{Folder: acme, Name: "ACME_API_KEY"}:      "acme-secret-3f9a",
		{Folder: "/w/old/thing", Name: "API_KEY"}: "old-secret-value-1d2e",
	}
	want := `global
  OPENROUTER_API_KEY  ••••••••77dc
/w/clients/acme
  ACME_API_KEY        ••••••••3f9a
/w/old/thing  (folder no longer exists · qenv mv /w/old/thing NEW_FOLDER, or qenv forget /w/old/thing)
  API_KEY             ••••••••1d2e
`
	if got := allListing(ix, values, func(f string) bool { return f != "/w/old/thing" }); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// Without global values the section is left out.
	ix.remove(keyring.Entry{Name: "OPENROUTER_API_KEY"})
	want = "/w/clients/acme\n  ACME_API_KEY  ••••••••3f9a\n/w/old/thing\n  API_KEY       ••••••••1d2e\n"
	if got := allListing(ix, values, func(string) bool { return true }); got != want {
		t.Errorf("without global:\n%q\nwant:\n%q", got, want)
	}
}

// Values that sit at the home folder or / (written by something other than
// qenv) never apply.
func TestProvidersIgnoreHomeAndRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	home := folder.Home()
	ix := newIndex([]keyring.Entry{{Folder: home, Name: "K"}, {Folder: "/", Name: "K"}, {Name: "K"}})
	l := []string{home + "/p", home, "/"}
	if got, want := providers(l, ix, "K"), []string{""}; !reflect.DeepEqual(got, want) {
		t.Errorf("providers = %q, want %q", got, want)
	}
	if got, want := applied(l, ix), map[string]string{"K": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("applied = %v, want %v", got, want)
	}
}

func TestProjectListingAlignsNotes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ix := newIndex([]keyring.Entry{{Folder: "/w/x", Name: "DEBUG"}, {Folder: "/w/x", Name: "DATABASE_URL"}, {Name: "DEBUG"}, {Name: "DATABASE_URL"}, {Name: "G"}})
	got := projectListing("/w/x", []string{"/w/x", "/w", "/"}, ix, map[string]string{"DEBUG": "on", "DATABASE_URL": "postgres://api-a91f", "G": "g"})
	want := "/w/x\n" +
		"  DATABASE_URL  /w/x    ••••••••a91f  overrides global\n" +
		"  DEBUG         /w/x    ••••••••      overrides global\n" +
		"  G             global  ••••••••\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestCantTellText(t *testing.T) {
	gone := &fs.PathError{Op: "open", Path: ".", Err: fs.ErrNotExist}
	if got, want := cantTellText(gone), "can't tell which folder this is: it no longer exists"; got != want {
		t.Errorf("cantTellText(%v) = %q, want %q", gone, got, want)
	}
	other := &fs.PathError{Op: "open", Path: ".", Err: fs.ErrPermission}
	if got, want := cantTellText(other), "can't tell which folder this is: open .: permission denied"; got != want {
		t.Errorf("cantTellText(%v) = %q, want %q", other, got, want)
	}
}
