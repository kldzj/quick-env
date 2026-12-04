package keyring

import (
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// These tests need a real keyring. test/run.sh sets one up that's thrown away
// afterwards (a private gnome-keyring on Linux, a temporary keychain file on
// macOS) and sets QENV_TEST_KEYRING=1; without that they skip, so they never
// touch your real keyring. Their folders start with /qenv-test/ and never exist
// on disk.
func openTest(t *testing.T) *Keyring {
	t.Helper()
	if os.Getenv("QENV_TEST_KEYRING") != "1" {
		t.Skip("needs the isolated keyring from test/run.sh")
	}
	k, err := Open(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(k.Close)
	clearTest(t, k)
	// The end-to-end tests use the same keyring next, so leave nothing behind.
	t.Cleanup(func() { clearTest(t, k) })
	return k
}

// clearTest deletes every entry in the test keyring.
func clearTest(t *testing.T, k *Keyring) {
	t.Helper()
	entries, err := k.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	for _, e := range entries {
		if err := k.Delete(e); err != nil {
			t.Fatalf("clearing %v: %v", e, err)
		}
	}
}

func mustSet(t *testing.T, k *Keyring, e Entry, value string) {
	t.Helper()
	if err := k.Set(e, value); err != nil {
		t.Fatalf("Set(%q): %v", e, err)
	}
}

func mustEntries(t *testing.T, k *Keyring) []Entry {
	t.Helper()
	entries, err := k.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	return entries
}

// saved reads back every entry the keyring holds.
func saved(t *testing.T, k *Keyring) map[Entry]string {
	t.Helper()
	values, err := k.Read(mustEntries(t, k))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	return values
}

func TestSetThenGet(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "HF_TOKEN"}, "hf_abc123")
	got, err := k.Get(Entry{Global, "HF_TOKEN"})
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != "hf_abc123" {
		t.Errorf("Get = %q, want %q", got, "hf_abc123")
	}
}

func TestSetReplacesExistingValue(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "HF_TOKEN"}, "old")
	mustSet(t, k, Entry{Global, "HF_TOKEN"}, "new")
	if got, want := saved(t, k), map[Entry]string{{Global, "HF_TOKEN"}: "new"}; !reflect.DeepEqual(got, want) {
		t.Errorf("saved = %v, want %v", got, want)
	}
}

func TestReadReturnsEverySavedVariable(t *testing.T) {
	k := openTest(t)
	want := map[Entry]string{{Global, "A"}: "1", {Global, "B"}: "two words", {Global, "C"}: "ünïcode"}
	for e, value := range want {
		mustSet(t, k, e, value)
	}
	if got := saved(t, k); !reflect.DeepEqual(got, want) {
		t.Errorf("saved = %v, want %v", got, want)
	}
}

func TestDeleteRemovesOnlyThatVariable(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "KEEP"}, "1")
	mustSet(t, k, Entry{Global, "DROP"}, "2")
	if err := k.Delete(Entry{Global, "DROP"}); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := k.Get(Entry{Global, "DROP"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete: err = %v, want ErrNotFound", err)
	}
	if v, err := k.Get(Entry{Global, "KEEP"}); err != nil || v != "1" {
		t.Errorf("Get KEEP = %q, %v; want \"1\", nil", v, err)
	}
}

func TestMissingVariableIsNotFound(t *testing.T) {
	k := openTest(t)
	for _, e := range []Entry{{Global, "NOPE"}, {"/qenv-test/a", "NOPE"}} {
		if _, err := k.Get(e); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q): err = %v, want ErrNotFound", e, err)
		}
		if err := k.Delete(e); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q): err = %v, want ErrNotFound", e, err)
		}
	}
}

func TestLockedKeyringIsSkippedWithoutAsking(t *testing.T) {
	k := openTest(t)
	global, here := Entry{Global, "HF_TOKEN"}, Entry{"/qenv-test/a", "HF_TOKEN"}
	mustSet(t, k, global, "hf_abc123")
	mustSet(t, k, here, "hf_folder456")
	lockForTest(t)

	nk, err := Open(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer nk.Close()
	start := time.Now()
	// Entries are listed while locked (the Secret Service says so too), so a
	// locked folder value still overrides the global one.
	entries, err := nk.Entries()
	if err != nil && !errors.Is(err, ErrLocked) {
		t.Errorf("Entries: err = %v, want nil or ErrLocked", err)
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Folder, b.Folder) })
	if want := []Entry{global, here}; !reflect.DeepEqual(entries, want) {
		t.Errorf("Entries = %q from a locked keyring, want %q", entries, want)
	}
	values, err := nk.Read([]Entry{global, here})
	if !errors.Is(err, ErrLocked) {
		t.Errorf("Read: err = %v, want ErrLocked", err)
	}
	if len(values) != 0 {
		t.Errorf("Read returned %v from a locked keyring", values)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("Entries and Read took %v on a locked keyring; they must not wait for anything", d)
	}
}

// Read may reuse what Entries found, but not once something's been saved or
// deleted since.
func TestReadSeesChangesSinceEntries(t *testing.T) {
	k := openTest(t)
	a, b := Entry{Global, "A"}, Entry{"/qenv-test/a", "B"}
	mustSet(t, k, a, "1")
	mustEntries(t, k)
	mustSet(t, k, b, "2")
	got, err := k.Read([]Entry{a, b})
	if want := map[Entry]string{a: "1", b: "2"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Read after Set = %v, %v; want %v, nil", got, err, want)
	}
	if err := k.Delete(a); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	got, err = k.Read([]Entry{a, b})
	if want := map[Entry]string{b: "2"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Read after Delete = %v, %v; want %v, nil", got, err, want)
	}
}

// Locked between Entries and Read, the keyring is said to be locked, rather
// than Read returning less without a word.
func TestReadAfterLockingSaysLocked(t *testing.T) {
	k := openTest(t)
	mustSet(t, k, Entry{Global, "A"}, "1")
	nk, err := Open(false)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer nk.Close()
	entries, err := nk.Entries()
	if err != nil {
		t.Fatalf("Entries: %v", err)
	}
	lockForTest(t)
	values, err := nk.Read(entries)
	if !errors.Is(err, ErrLocked) || len(values) != 0 {
		t.Errorf("Read = %v, %v; want nothing and ErrLocked", values, err)
	}
}

func TestFolderAndGlobalValuesStayApart(t *testing.T) {
	k := openTest(t)
	global, here := Entry{Global, "A"}, Entry{"/qenv-test/a", "A"}
	mustSet(t, k, global, "g")
	mustSet(t, k, here, "f")
	for e, want := range map[Entry]string{global: "g", here: "f"} {
		if got, err := k.Get(e); err != nil || got != want {
			t.Errorf("Get(%q) = %q, %v; want %q, nil", e, got, err, want)
		}
	}
	entries := mustEntries(t, k)
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Folder, b.Folder) })
	if want := []Entry{global, here}; !reflect.DeepEqual(entries, want) {
		t.Errorf("Entries = %q, want %q", entries, want)
	}
	if err := k.Delete(here); err != nil {
		t.Fatalf("Delete(%q): %v", here, err)
	}
	if got, err := k.Get(global); err != nil || got != "g" {
		t.Errorf("after deleting the folder's value, Get(%q) = %q, %v; want \"g\", nil", global, got, err)
	}
}

func TestSavingOneFolderLeavesTheOthers(t *testing.T) {
	k := openTest(t)
	global, a, b := Entry{Global, "A"}, Entry{"/qenv-test/a", "A"}, Entry{"/qenv-test/b", "A"}
	mustSet(t, k, global, "g")
	mustSet(t, k, a, "a1")
	mustSet(t, k, b, "b")
	mustSet(t, k, a, "a2")
	if got, want := saved(t, k), map[Entry]string{global: "g", a: "a2", b: "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("saved = %v, want %v", got, want)
	}
	if n := len(mustEntries(t, k)); n != 3 {
		t.Errorf("Entries has %d items, want 3", n)
	}
	// Deleting the global value leaves both folders' values.
	if err := k.Delete(global); err != nil {
		t.Fatalf("Delete(%q): %v", global, err)
	}
	if got, want := saved(t, k), map[Entry]string{a: "a2", b: "b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after deleting the global value, saved = %v, want %v", got, want)
	}
}

// Folders that differ only in case are two folders, even where the disk ignores
// case (macOS): a folder renamed in case only keeps its old entries apart, and
// moving them over must not delete the new copy along with the old.
func TestFoldersDifferingInCaseStayApart(t *testing.T) {
	k := openTest(t)
	upper, lower := Entry{"/qenv-test/Shop", "A"}, Entry{"/qenv-test/shop", "A"}
	mustSet(t, k, upper, "upper")
	mustSet(t, k, lower, "lower")
	if got, want := saved(t, k), map[Entry]string{upper: "upper", lower: "lower"}; !reflect.DeepEqual(got, want) {
		t.Errorf("saved = %v, want %v", got, want)
	}
	if err := k.Delete(upper); err != nil {
		t.Fatalf("Delete(%q): %v", upper, err)
	}
	if got, want := saved(t, k), map[Entry]string{lower: "lower"}; !reflect.DeepEqual(got, want) {
		t.Errorf("after deleting %q, saved = %v, want %v", upper.Folder, got, want)
	}
	if got, err := k.Get(lower); err != nil || got != "lower" {
		t.Errorf("Get(%q) = %q, %v; want lower", lower, got, err)
	}
}

func TestUnusualFolderPathsRoundTrip(t *testing.T) {
	k := openTest(t)
	deep := strings.TrimSuffix("/qenv-test/"+strings.Repeat("deep-folder/", 80), "/")
	for _, f := range []string{
		"/qenv-test/My Projects/shop",
		"/qenv-test/Müller/ß",
		`/qenv-test/it's "quoted" \back`,
		deep,
	} {
		e := Entry{f, "A"}
		value := "value for " + f
		if err := k.Set(e, value); err != nil {
			t.Errorf("Set(%q): %v", e, err)
			continue
		}
		if got, err := k.Get(e); err != nil || got != value {
			t.Errorf("Get(%q) = %q, %v; want %q, nil", e, got, err, value)
		}
		if entries := mustEntries(t, k); !slices.Contains(entries, e) {
			t.Errorf("Entries = %q, missing %q", entries, e)
		}
		if err := k.Delete(e); err != nil {
			t.Errorf("Delete(%q): %v", e, err)
		}
		if _, err := k.Get(e); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) after Delete: err = %v, want ErrNotFound", e, err)
		}
	}
}

func TestFolderPathMustBeValid(t *testing.T) {
	k := openTest(t)
	if err := k.Set(Entry{"relative/x", "A"}, "v"); err == nil {
		t.Error("Set with a relative folder: err = nil, want an error")
	}
	if err := k.Set(Entry{"/qenv-test/\xff", "A"}, "v"); !errors.Is(err, ErrBadFolder) {
		t.Errorf("Set with a folder that isn't UTF-8: err = %v, want ErrBadFolder", err)
	}
	if entries := mustEntries(t, k); len(entries) != 0 {
		t.Errorf("Entries = %q after refused saves, want none", entries)
	}
}

func TestReadReturnsOnlyWhatsAsked(t *testing.T) {
	k := openTest(t)
	global, a, c := Entry{Global, "A"}, Entry{"/qenv-test/a", "A"}, Entry{"/qenv-test/a", "C"}
	mustSet(t, k, global, "1")
	mustSet(t, k, a, "2")
	mustSet(t, k, c, "3")
	got, err := k.Read([]Entry{global, c, {"/qenv-test/missing", "A"}, {"relative", "A"}})
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if want := map[Entry]string{global: "1", c: "3"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Read = %v, want %v", got, want)
	}
}
