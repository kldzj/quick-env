package keyring

import (
	"encoding/base64"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// lockForTest locks the test keychain and unlocks it again when the test ends.
func lockForTest(t *testing.T) {
	t.Helper()
	// In a desktop session, reading from a locked keychain brings up macOS's unlock
	// dialog, and nobody is there to answer it.
	if out, _ := exec.Command("launchctl", "managername").Output(); strings.TrimSpace(string(out)) == "Aqua" {
		t.Skip("in a desktop session a locked keychain shows a dialog")
	}
	keychain := os.Getenv("QENV_KEYCHAIN")
	if out, err := exec.Command(securityPath, "lock-keychain", keychain).CombinedOutput(); err != nil {
		t.Fatalf("locking test keychain: %v: %s", err, out)
	}
	t.Cleanup(func() {
		out, err := exec.Command(securityPath, "unlock-keychain", "-p", os.Getenv("QENV_TEST_KEYRING_PASSWORD"), keychain).CombinedOutput()
		if err != nil {
			t.Fatalf("unlocking test keychain: %v: %s", err, out)
		}
	})
}

func TestDumpShowsBothServiceForms(t *testing.T) {
	k := openTest(t)
	plain, unusual := "/qenv-test/shop", "/qenv-test/My Projects"
	mustSet(t, k, Entry{plain, "A"}, "1")
	mustSet(t, k, Entry{unusual, "A"}, "2")
	out, err := exec.Command(securityPath, "dump-keychain", os.Getenv("QENV_KEYCHAIN")).Output()
	if err != nil {
		t.Fatalf("dump-keychain: %v", err)
	}
	for _, want := range []string{
		`"svce"<blob>="qenv:` + plain + `"`,
		`"svce"<blob>="qenv:b64:` + base64.RawURLEncoding.EncodeToString([]byte(unusual)) + `"`,
	} {
		if !strings.Contains(string(out), want) {
			t.Errorf("dump-keychain output lacks %s:\n%s", want, out)
		}
	}
}

// The longest line addCommand accepts must be one security reads whole. Had
// security split it, the first part would save into another keychain or nowhere,
// so the whole value couldn't be read back from this one.
func TestLongestAcceptedValueIsSaved(t *testing.T) {
	k := openTest(t)
	deep := strings.TrimSuffix("/qenv-test/My Projects/"+strings.Repeat("deep folder/", 80), "/")
	for _, f := range []string{Global, deep} {
		e := Entry{f, "A"}
		n := 0
		for n < maxSecurityLine {
			if _, err := addCommand(e, strings.Repeat("x", n+1), k.keychain); err != nil {
				break
			}
			n++
		}
		if line, _ := addCommand(e, strings.Repeat("x", n), k.keychain); len(line) < maxSecurityLine-2 {
			t.Fatalf("with a %d-byte folder, the longest line accepted is only %d bytes", len(f), len(line))
		}
		value := strings.Repeat("x", n)
		if err := k.Set(e, value); err != nil {
			t.Errorf("Set with a %d-byte folder and a %d-byte value: %v", len(f), n, err)
			continue
		}
		if got, err := k.Get(e); err != nil || got != value {
			t.Errorf("Get with a %d-byte folder: got %d bytes, %v; want %d bytes", len(f), len(got), err, n)
		}
	}
}
