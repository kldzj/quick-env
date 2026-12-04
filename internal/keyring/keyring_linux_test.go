package keyring

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestBusAddress(t *testing.T) {
	runDir := t.TempDir()
	withBus := t.TempDir()
	if err := os.WriteFile(filepath.Join(withBus, "bus"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, envAddr, runtimeDir, want string
	}{
		{"explicit address wins", "unix:path=/x/bus", withBus, "unix:path=/x/bus"},
		{"falls back to the user bus socket", "", withBus, "unix:path=" + filepath.Join(withBus, "bus")},
		{"no bus known", "", runDir, ""},
		{"no runtime dir either", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", tt.envAddr)
			t.Setenv("XDG_RUNTIME_DIR", tt.runtimeDir)
			if got := busAddress(); got != tt.want {
				t.Errorf("busAddress() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Without a known session bus, Open must give up instead of launching one:
// it runs on every shell start, including SSH logins.
func TestOpenWithoutBusIsUnavailable(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	_, err := Open(false)
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
}

// lockForTest locks the test keyring and unlocks it again when the test ends.
func lockForTest(t *testing.T) {
	t.Helper()
	conn, err := dbus.Connect(os.Getenv("DBUS_SESSION_BUS_ADDRESS"))
	if err != nil {
		t.Fatal(err)
	}
	svc := conn.Object(dest, servicePath)
	var coll dbus.ObjectPath
	if err := svc.Call(ifService+".ReadAlias", 0, "default").Store(&coll); err != nil {
		t.Fatal(err)
	}
	var locked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := svc.Call(ifService+".Lock", 0, []dbus.ObjectPath{coll}).Store(&locked, &prompt); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer conn.Close()
		// Unlocking normally shows a password dialog; gnome-keyring also takes the
		// password directly, which is what scripts like this test use.
		var output dbus.Variant
		var session dbus.ObjectPath
		if err := svc.Call(ifService+".OpenSession", 0, "plain", dbus.MakeVariant("")).Store(&output, &session); err != nil {
			t.Fatal(err)
		}
		password := secret{Session: session, Parameters: []byte{}, Value: []byte(os.Getenv("QENV_TEST_KEYRING_PASSWORD")), ContentType: "text/plain"}
		if err := svc.Call("org.gnome.keyring.InternalUnsupportedGuiltRiddenInterface.UnlockWithMasterPassword", 0, coll, password).Err; err != nil {
			t.Fatalf("unlocking test keyring: %v", err)
		}
		v, err := conn.Object(dest, coll).GetProperty("org.freedesktop.Secret.Collection.Locked")
		if err != nil || v.Value() != false {
			t.Fatalf("test keyring still locked after unlocking (%v, %v)", v, err)
		}
	})
}

// openRaw opens a second connection, for looking at the keyring behind the
// back of the Keyring under test.
func openRaw(t *testing.T) *Keyring {
	t.Helper()
	k, err := Open(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(k.Close)
	return k
}

// createRaw saves an item with exactly these attributes, the way another program
// or an older qenv might have, and deletes it when the test ends.
func createRaw(t *testing.T, attrs map[string]string, value string) dbus.ObjectPath {
	t.Helper()
	return createIn(t, collection(t, "default"), attrs, value)
}

// collection returns the collection the alias names, skipping the test if
// there's none.
func collection(t *testing.T, alias string) dbus.ObjectPath {
	t.Helper()
	var coll dbus.ObjectPath
	if err := openRaw(t).call(servicePath, ifService+".ReadAlias", alias).Store(&coll); err != nil {
		t.Fatal(err)
	}
	if coll == noPrompt {
		t.Skipf("the keyring has no %s collection", alias)
	}
	return coll
}

// createIn is createRaw for the collection coll.
func createIn(t *testing.T, coll dbus.ObjectPath, attrs map[string]string, value string) dbus.ObjectPath {
	t.Helper()
	k := openRaw(t)
	props := map[string]dbus.Variant{
		ifItem + ".Label":      dbus.MakeVariant("qenv test item"),
		ifItem + ".Attributes": dbus.MakeVariant(attrs),
	}
	s := secret{Session: k.session, Parameters: []byte{}, Value: []byte(value), ContentType: "text/plain"}
	var item, prompt dbus.ObjectPath
	if err := k.call(coll, ifCollection+".CreateItem", props, s, false).Store(&item, &prompt); err != nil {
		t.Fatalf("creating %v: %v", attrs, err)
	}
	if prompt != noPrompt {
		t.Fatalf("creating %v asked for a prompt", attrs)
	}
	t.Cleanup(func() { k.deleteItem(item) }) // fails only if the test already deleted it
	return item
}

// rawSearch returns every item that has at least these attributes, the way v0.1
// looked its variables up.
func rawSearch(t *testing.T, attrs map[string]string) []dbus.ObjectPath {
	t.Helper()
	unlocked, locked, err := openRaw(t).search(attrs)
	if err != nil {
		t.Fatalf("searching %v: %v", attrs, err)
	}
	return append(unlocked, locked...)
}

// rawSecret reads an item's value directly.
func rawSecret(t *testing.T, item dbus.ObjectPath) string {
	t.Helper()
	secrets, err := openRaw(t).secrets([]dbus.ObjectPath{item})
	if err != nil {
		t.Fatalf("reading %s: %v", item, err)
	}
	s, ok := secrets[item]
	if !ok {
		t.Fatalf("item %s is gone", item)
	}
	return string(s.Value)
}

func TestEntryOf(t *testing.T) {
	tests := []struct {
		name  string
		attrs map[string]string
		want  Entry
		ok    bool
	}{
		{"global", map[string]string{"application": "qenv", "name": "A"}, Entry{Global, "A"}, true},
		{"global with KeePassXC's attributes",
			map[string]string{"application": "qenv", "name": "A", "Title": "A", "UserName": "", "Path": "/qenv/A"}, Entry{Global, "A"}, true},
		{"folder", map[string]string{"application": "qenv-folder", "folder": "/qenv-test/a", "name": "A"}, Entry{"/qenv-test/a", "A"}, true},
		{"folder with extra attributes",
			map[string]string{"application": "qenv-folder", "folder": "/qenv-test/a", "name": "A", "Title": "x"}, Entry{"/qenv-test/a", "A"}, true},
		{"attempt 1's scope", map[string]string{"application": "qenv", "name": "A", "scope": "shop"}, Entry{}, false},
		{"empty scope", map[string]string{"application": "qenv", "name": "A", "scope": ""}, Entry{}, false},
		{"global with a folder", map[string]string{"application": "qenv", "name": "A", "folder": "/qenv-test/a"}, Entry{}, false},
		{"global without a name", map[string]string{"application": "qenv"}, Entry{}, false},
		{"global with an empty name", map[string]string{"application": "qenv", "name": ""}, Entry{}, false},
		{"folder without a name", map[string]string{"application": "qenv-folder", "folder": "/qenv-test/a"}, Entry{}, false},
		{"folder without a folder", map[string]string{"application": "qenv-folder", "name": "A"}, Entry{}, false},
		{"empty folder", map[string]string{"application": "qenv-folder", "folder": "", "name": "A"}, Entry{}, false},
		{"relative folder", map[string]string{"application": "qenv-folder", "folder": "relative", "name": "A"}, Entry{}, false},
		{"unclean folder", map[string]string{"application": "qenv-folder", "folder": "/qenv-test/a/../b", "name": "A"}, Entry{}, false},
		{"another application", map[string]string{"application": "other", "name": "A"}, Entry{}, false},
		{"no application", map[string]string{"name": "A"}, Entry{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := entryOf(tt.attrs)
			if got != tt.want || ok != tt.ok {
				t.Errorf("entryOf(%v) = %q, %v; want %q, %v", tt.attrs, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestV01SearchSeesNoFolderValues(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "A"}, "g")
	mustSet(t, k, Entry{"/qenv-test/a", "A"}, "f")
	// v0.1 finds, replaces and deletes a variable with this search.
	if items := rawSearch(t, map[string]string{"application": "qenv", "name": "A"}); len(items) != 1 {
		t.Errorf("v0.1's search finds %d items, want 1 (the global one)", len(items))
	}
}

func TestSavingAgainUpdatesInPlace(t *testing.T) {
	k := openTest(t)
	for _, e := range []Entry{{Global, "A"}, {"/qenv-test/a", "A"}} {
		mustSet(t, k, e, "1")
		mustSet(t, k, e, "2")
		if items := rawSearch(t, attributes(e)); len(items) != 1 {
			t.Errorf("%q is saved in %d items, want 1", e, len(items))
		}
	}
}

func TestDuplicatesAreCleanedUp(t *testing.T) {
	k := openTest(t)
	e := Entry{"/qenv-test/a", "DUP"}
	createRaw(t, attributes(e), "1")
	createRaw(t, attributes(e), "2")
	if entries := mustEntries(t, k); !reflect.DeepEqual(entries, []Entry{e}) {
		t.Errorf("Entries = %q, want %q once", entries, e)
	}
	mustSet(t, k, e, "3")
	items := rawSearch(t, attributes(e))
	if len(items) != 1 {
		t.Fatalf("after Set, %q is saved in %d items, want 1", e, len(items))
	}
	if got := rawSecret(t, items[0]); got != "3" {
		t.Errorf("after Set, the item holds %q, want \"3\"", got)
	}
	createRaw(t, attributes(e), "4")
	if err := k.Delete(e); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if items := rawSearch(t, attributes(e)); len(items) != 0 {
		t.Errorf("after Delete, %q is still saved in %d items", e, len(items))
	}
}

func TestGlobalWithExtraAttributesCounts(t *testing.T) {
	k := openTest(t)
	raw := createRaw(t, map[string]string{"application": "qenv", "name": "KPX", "Title": "KPX", "UserName": ""}, "v")
	e := Entry{Global, "KPX"}
	if entries := mustEntries(t, k); !slices.Contains(entries, e) {
		t.Errorf("Entries = %q, missing %q", entries, e)
	}
	if got, err := k.Get(e); err != nil || got != "v" {
		t.Errorf("Get = %q, %v; want \"v\", nil", got, err)
	}
	// Saving updates that item rather than adding a second one beside it.
	mustSet(t, k, e, "w")
	if got := rawSecret(t, raw); got != "w" {
		t.Errorf("after Set, the item holds %q, want \"w\"", got)
	}
	if items := rawSearch(t, attributes(e)); len(items) != 1 {
		t.Errorf("after Set, %q is saved in %d items, want 1", e, len(items))
	}
}

func TestAttempt1ScopeEntriesAreIgnored(t *testing.T) {
	k := openTest(t)
	raw := createRaw(t, map[string]string{"application": "qenv", "name": "OLD", "scope": "shop"}, "s")
	e := Entry{Global, "OLD"}
	if entries := mustEntries(t, k); len(entries) != 0 {
		t.Errorf("Entries = %q, want none", entries)
	}
	if _, err := k.Get(e); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get: err = %v, want ErrNotFound", err)
	}
	mustSet(t, k, e, "new")
	if got := rawSecret(t, raw); got != "s" {
		t.Errorf("after Set, attempt 1's item holds %q, want \"s\"", got)
	}
	if got, err := k.Get(e); err != nil || got != "new" {
		t.Errorf("Get = %q, %v; want \"new\", nil", got, err)
	}
	if err := k.Delete(e); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := rawSecret(t, raw); got != "s" {
		t.Errorf("after Delete, attempt 1's item holds %q, want \"s\"", got)
	}
}

func TestMalformedFolderEntriesAreIgnored(t *testing.T) {
	k := openTest(t)
	for _, attrs := range []map[string]string{
		{"application": "qenv-folder", "folder": "relative", "name": "X"},
		{"application": "qenv-folder", "folder": "", "name": "X"},
		{"application": "qenv-folder", "folder": "/qenv-test/a/../b", "name": "X"},
		{"application": "qenv-folder", "name": "X"},
		{"application": "qenv", "folder": "/qenv-test/a", "name": "X"},
	} {
		createRaw(t, attrs, "v")
	}
	if entries := mustEntries(t, k); len(entries) != 0 {
		t.Errorf("Entries = %q, want none", entries)
	}
	if _, err := k.Get(Entry{Global, "X"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(global X): err = %v, want ErrNotFound", err)
	}
}

// A locked entry is still listed: it may override a farther value, which must
// not stand in for it.
func TestLockedEntriesAreListedWithoutAsking(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "A"}, "g")
	lockForTest(t)
	nk := openRaw(t)
	start := time.Now()
	entries, err := nk.Entries()
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Entries: err = %v, want ErrLocked", err)
	}
	if want := []Entry{{Global, "A"}}; !reflect.DeepEqual(entries, want) {
		t.Errorf("Entries = %q from a locked keyring, want %q", entries, want)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Entries took %v on a locked keyring; it must not wait for anything", d)
	}
}

// A folder's value that's locked while the global one isn't (they're in two
// collections): it's listed, so the global value isn't taken for what applies,
// and Read leaves it out rather than asking.
func TestLockedOverrideIsListedButNotRead(t *testing.T) {
	k := openTest(t)
	global, here := Entry{Global, "A"}, Entry{"/qenv-test/a", "A"}
	mustSet(t, k, here, "f") // in the default collection, which gets locked
	createIn(t, collection(t, "session"), attributes(global), "g")
	lockForTest(t)
	nk := openRaw(t)
	entries, err := nk.Entries()
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Entries: err = %v, want ErrLocked", err)
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Folder, b.Folder) })
	if want := []Entry{global, here}; !reflect.DeepEqual(entries, want) {
		t.Errorf("Entries = %q, want %q", entries, want)
	}
	values, err := nk.Read([]Entry{global, here})
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Read: err = %v, want ErrLocked", err)
	}
	if want := map[Entry]string{global: "g"}; !reflect.DeepEqual(values, want) {
		t.Errorf("Read = %v, want %v", values, want)
	}
}

// qenv env lists every entry, then reads those that apply, maybe at every
// prompt. A scan of the keyring costs a call per item, so that's one scan.
func TestEntriesThenReadScansOnce(t *testing.T) {
	k := openTest(t)
	const n = 50
	for i := range n {
		mustSet(t, k, Entry{Global, "V" + strconv.Itoa(i)}, "v")
	}
	env := openRaw(t)
	start, before := time.Now(), env.calls
	entries, err := env.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	values, err := env.Read(entries)
	if err != nil || len(values) != n {
		t.Fatalf("Read: %d values, %v; want %d, nil", len(values), err, n)
	}
	// Two searches, one call per item for its attributes, and one for the values.
	if calls, most := env.calls-before, n+3; calls > most {
		t.Errorf("Entries and Read made %d D-Bus calls for %d entries in %v, want at most %d", calls, n, time.Since(start), most)
	}
}

// An item deleted between the search and reading its attributes is skipped;
// one vanishing must not cost every other value.
func TestVanishedItemIsSkipped(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "A"}, "a")
	live := rawSearch(t, attributes(Entry{Global, "A"}))
	gone := createRaw(t, attributes(Entry{Global, "GONE"}), "g")
	if err := openRaw(t).deleteItem(gone); err != nil {
		t.Fatal(err)
	}
	found, err := k.identify(append([]dbus.ObjectPath{gone}, live...))
	if err != nil || len(found) != 1 || found[0].entry != (Entry{Global, "A"}) {
		t.Errorf("identify = %v, %v; want just the global A", found, err)
	}
}

// The keyring leaves an item out of what it returns when it's gone or locked;
// that's not an empty value.
func TestSecretSaysWhyItsMissing(t *testing.T) {
	k := openTest(t)
	held := createRaw(t, attributes(Entry{"/qenv-test/a", "A"}), "a")
	gone := createRaw(t, attributes(Entry{Global, "GONE"}), "g")
	if err := openRaw(t).deleteItem(gone); err != nil {
		t.Fatal(err)
	}
	if v, err := k.secret(gone); !errors.Is(err, ErrNotFound) {
		t.Errorf("secret of a deleted item = %q, %v; want ErrNotFound", v, err)
	}
	lockForTest(t)
	if v, err := k.secret(held); !errors.Is(err, ErrLocked) {
		t.Errorf("secret of a locked item = %q, %v; want ErrLocked", v, err)
	}
}
