package keyring

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kldzj/quick-env/internal/folder"
)

// Recorded from `security default-keychain -d user` on macOS 27.
func TestParseKeychainPath(t *testing.T) {
	got := parseKeychainPath("    \"/Users/me/Library/Keychains/login.keychain-db\"\n")
	if want := "/Users/me/Library/Keychains/login.keychain-db"; got != want {
		t.Errorf("parseKeychainPath = %q, want %q", got, want)
	}
}

// The first two records are recorded from `security dump-keychain` on macOS 27;
// the others are other apps' entries in the same format.
const dumpFixture = `keychain: "/private/tmp/qenv-probe-98278.keychain-db"
version: 256
class: "genp"
attributes:
    0x00000007 <blob>="qenv: QUOTED"
    0x00000008 <blob>=<NULL>
    "acct"<blob>="QUOTED"
    "cdat"<timedate>=0x32303236313033303132303234365A00  "20261030120246Z\000"
    "crtr"<uint32>=<NULL>
    "svce"<blob>="qenv"
    "type"<uint32>=<NULL>
keychain: "/private/tmp/qenv-probe-98278.keychain-db"
version: 256
class: "genp"
attributes:
    0x00000007 <blob>="qenv:NAME"
    0x00000008 <blob>=<NULL>
    "acct"<blob>="NAME"
    "svce"<blob>="qenv"
    "type"<uint32>=<NULL>
keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 256
class: "genp"
attributes:
    0x00000007 <blob>="gh:github.com"
    "acct"<blob>="octocat"
    "svce"<blob>="gh:github.com"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 256
class: "genp"
attributes:
    "acct"<blob>="DATABASE_URL"
    "svce"<blob>="qenv:/Users/x/shop"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 256
class: "genp"
attributes:
    "acct"<blob>="API_KEY"
    "svce"<blob>="qenv:b64:L1VzZXJzL3gvTXkgUHJvamVjdHM"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 256
class: "genp"
attributes:
    "acct"<blob>="HEX"
    "svce"<blob>=0x71656E763A  "qenv:"
keychain: "/Users/x/Library/Keychains/login.keychain-db"
version: 256
class: "inet"
attributes:
    "acct"<blob>="IMPOSTOR"
    "srvr"<blob>="qenv"
    "svce"<blob>="qenv"
`

func TestDumpEntries(t *testing.T) {
	got := dumpEntries(dumpFixture)
	want := []Entry{{"", "QUOTED"}, {"", "NAME"}, {"/Users/x/shop", "DATABASE_URL"}, {"/Users/x/My Projects", "API_KEY"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("dumpEntries = %q, want %q", got, want)
	}
}

func b64Service(path string) string {
	return "qenv:b64:" + base64.RawURLEncoding.EncodeToString([]byte(path))
}

func TestServiceName(t *testing.T) {
	for folder, want := range map[string]string{
		"":                        "qenv",
		"/Users/me/projects/shop": "qenv:/Users/me/projects/shop",
		"/Users/me/My Projects":   b64Service("/Users/me/My Projects"),
		"/Users/me/Müller":        b64Service("/Users/me/Müller"),
		"/a/it's":                 b64Service("/a/it's"),
		"/a/b(c)":                 b64Service("/a/b(c)"),
		"/a/b\\c":                 b64Service("/a/b\\c"),
	} {
		if got := serviceName(folder); got != want {
			t.Errorf("serviceName(%q) = %q, want %q", folder, got, want)
		}
		if !safeToken(serviceName(folder)) {
			t.Errorf("serviceName(%q) isn't one word for `security -i`", folder)
		}
	}
}

func TestFolderFromService(t *testing.T) {
	for _, folder := range []string{"", "/Users/me/projects/shop", "/Users/me/My Projects", "/Users/me/Müller", "/a/it's", "/a/b(c)"} {
		got, ok := folderFromService(serviceName(folder))
		if !ok || got != folder {
			t.Errorf("folderFromService(serviceName(%q)) = %q, %v", folder, got, ok)
		}
	}
	for _, svce := range []string{
		"qenv:relative", "qenv:b64:!!", b64Service("relative"), "gh:github.com", "qenvx",
		"qenv:", "qenv:b64:", "qenv:/a/../b", "qenv:/a/", "qenv:/a/b c",
		b64Service("/a/b"),    // qenv:/a/b is the one spelling qenv writes
		b64Service("/a/\xff"), // not UTF-8
		b64Service("/a\x00b"), // NUL
		"qenv:b64:" + base64.RawStdEncoding.EncodeToString([]byte("/a b?>")), // not URL-safe base64
		"qenv:b64:" + base64.URLEncoding.EncodeToString([]byte("/a b")),      // padded
	} {
		if got, ok := folderFromService(svce); ok {
			t.Errorf("folderFromService(%q) = %q, true, want false", svce, got)
		}
	}
}

func TestKeychainLabel(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	if got, want := keychainLabel(Entry{"", "HF_TOKEN"}), "qenv: HF_TOKEN"; got != want {
		t.Errorf("keychainLabel(global) = %q, want %q", got, want)
	}
	e := Entry{home + "/My Projects/Müller's", "API_KEY"}
	if got, want := keychainLabel(e), "qenv: API_KEY (~/My Projects/M_ller_s)"; got != want {
		t.Errorf("keychainLabel = %q, want %q", got, want)
	}
	if got, want := label(e), "qenv: API_KEY (~/My Projects/Müller's)"; got != want {
		t.Errorf("label = %q, want %q", got, want)
	}
	// The folder is in the security -i line twice, in the service and the
	// label, so the label shows only the end of a long one.
	deep := home + "/" + strings.Repeat("deep folder/", 20) + "end"
	shown := folder.Display(deep)
	if got, want := keychainLabel(Entry{deep, "A"}), "qenv: A (..."+shown[len(shown)-97:]+")"; got != want {
		t.Errorf("keychainLabel with a long folder = %q, want %q", got, want)
	}
	if got, want := label(Entry{deep, "A"}), "qenv: A ("+shown+")"; got != want {
		t.Errorf("label with a long folder = %q, want %q", got, want)
	}
	exactly := home + "/" + strings.Repeat("x", 98) // ~/ and 98 more: 100 runes, shown whole
	if got, want := keychainLabel(Entry{exactly, "A"}), "qenv: A (~/"+strings.Repeat("x", 98)+")"; got != want {
		t.Errorf("keychainLabel with a 100-rune folder = %q, want %q", got, want)
	}
	// An unprintable path is shown quoted; the label must still be plain ASCII
	// without quotes or backslashes.
	for _, r := range keychainLabel(Entry{"/a/\n\"\\\x01é", "N"}) {
		if r < ' ' || r > '~' || r == '\'' || r == '"' || r == '\\' {
			t.Errorf("keychainLabel contains %q", r)
		}
	}
}

func TestEncodedValuesRoundTrip(t *testing.T) {
	for _, value := range []string{"hf_abc123", "two words", `it's "quoted" \ back`, "ünïcode €", "a+b/c=d"} {
		encoded := encodeValue(value)
		if !safeToken(encoded) {
			t.Errorf("encodeValue(%q) = %q, which `security -i` can't take as one word", value, encoded)
		}
		if got := decodeValue(encoded); got != value {
			t.Errorf("decodeValue(encodeValue(%q)) = %q", value, got)
		}
	}
}

func TestDecodeLeavesValuesItDidntEncodeAlone(t *testing.T) {
	for _, raw := range []string{"plain", "qenv-base64url:not base64!"} {
		if got := decodeValue(raw); got != raw {
			t.Errorf("decodeValue(%q) = %q, want it unchanged", raw, got)
		}
	}
}

func TestSafeToken(t *testing.T) {
	for _, s := range []string{"HF_TOKEN", "/Users/x/Library/Keychains/login.keychain-db", "/tmp/a-b.keychain-db"} {
		if !safeToken(s) {
			t.Errorf("safeToken(%q) = false, want true", s)
		}
	}
	// `security -i` ends a word at any C whitespace, and a line at a NUL.
	for _, s := range []string{"", "has space", "it's", `say "hi"`, `back\slash`, "new\nline", "tab\t", "v\vtab", "form\ffeed", "nul\x00"} {
		if safeToken(s) {
			t.Errorf("safeToken(%q) = true, want false", s)
		}
	}
}

// Exit codes and messages recorded from security on macOS 27.
func TestClassifySecurityErrors(t *testing.T) {
	tests := []struct {
		name   string
		code   int
		stderr string
		want   error
	}{
		{"missing item", 44, "security: SecKeychainSearchCopyNext: The specified item could not be found in the keychain.\n", ErrNotFound},
		{"unlock dialog cancelled", 128, "", ErrLocked},
		{"wrong passphrase", 51, "security: SecKeychainUnlock /tmp/k: The user name or passphrase you entered is not correct.\n", ErrLocked},
		// Not recorded (needs a session without a desktop); matched by message, the code is a guess.
		{"no way to ask (e.g. over SSH)", 1, "security: SecKeychainItemCopyContent: User interaction is not allowed.\n", ErrLocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classify(tt.code, tt.stderr); !errors.Is(got, tt.want) {
				t.Errorf("classify = %v, want %v", got, tt.want)
			}
		})
	}
	other := classify(1, "security: something else broke\n")
	if errors.Is(other, ErrNotFound) || errors.Is(other, ErrLocked) || other == nil {
		t.Errorf("classify(other) = %v, want a plain error", other)
	}
}

// security silently falls back to your default keychain when given a path that
// doesn't exist (seen on macOS 27), so a wrong QENV_KEYCHAIN must be refused.
func TestCheckKeychain(t *testing.T) {
	dir := t.TempDir()
	existing := dir + "/test.keychain-db"
	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkKeychain(existing); err != nil {
		t.Errorf("checkKeychain(existing) = %v, want nil", err)
	}
	if err := checkKeychain(dir + "/missing.keychain-db"); err == nil {
		t.Error("checkKeychain(missing) = nil, want an error")
	}
	spaced := dir + "/with space.keychain-db"
	os.WriteFile(spaced, nil, 0o600)
	if err := checkKeychain(spaced); err == nil {
		t.Error("checkKeychain(path with a space) = nil, want an error")
	}
}

// splitLine splits a line into words the way `security -i` does (split_line in
// Apple's SecurityTool/macOS/security.c): words end at C whitespace, ' and "
// quote, a backslash takes the next byte as it is, and a NUL ends the line.
func splitLine(line string) []string {
	const (
		skipSpace = iota
		word
		quoted
	)
	var args []string
	var cur []byte
	state, quote, escaped := skipSpace, byte(0), false
	for i := 0; i < len(line) && line[i] != 0; i++ {
		c := line[i]
		if escaped {
			cur, escaped = append(cur, c), false
			continue
		}
		if state == skipSpace {
			if strings.IndexByte(" \t\n\v\f\r", c) >= 0 {
				continue
			}
			cur = []byte{}
			if c == '"' || c == '\'' {
				state, quote = quoted, c
				continue
			}
			state = word
		}
		switch {
		case c == '\\':
			escaped = true
		case state == word && strings.IndexByte(" \t\n\v\f\r", c) >= 0,
			state == quoted && c == quote:
			args, state = append(args, string(cur)), skipSpace
		default:
			cur = append(cur, c)
		}
	}
	if state != skipSpace {
		args = append(args, string(cur))
	}
	return args
}

func TestSplitLine(t *testing.T) {
	got := splitLine(`a  'b c' "d'e" f\ g\'h 'i\'j'` + "\vk\x00l")
	if want := []string{"a", "b c", "d'e", "f g'h", "i'j", "k"}; !reflect.DeepEqual(got, want) {
		t.Errorf("splitLine = %q, want %q", got, want)
	}
}

func TestAddCommand(t *testing.T) {
	const keychain = "/Users/x/Library/Keychains/login.keychain-db"
	value := `it's "a" \value ü`
	for _, f := range []string{
		Global,
		"/qenv-test/shop",
		"/qenv-test/My Projects/shop",
		"/qenv-test/Müller/ß",
		`/qenv-test/it's "quoted" \back`,
		"/qenv-test/tab\there\vand\fmore",
	} {
		e := Entry{f, "API_KEY"}
		line, err := addCommand(e, value, keychain)
		if err != nil {
			t.Errorf("addCommand(%q): %v", e, err)
			continue
		}
		body, ok := strings.CutSuffix(line, "\n")
		if !ok || strings.ContainsAny(body, "\n\x00") {
			t.Errorf("addCommand(%q) = %q, want one line ending in a newline", e, line)
		}
		want := []string{"add-generic-password", "-U", "-a", "API_KEY", "-s", serviceName(f),
			"-l", keychainLabel(e), "-w", encodeValue(value), keychain}
		if got := splitLine(body); !reflect.DeepEqual(got, want) {
			t.Errorf("security -i reads addCommand(%q) as\n%q\nwant\n%q", e, got, want)
		}
	}
	for _, name := range []string{"", "two words", "v\vtab", "nul\x00"} {
		if _, err := addCommand(Entry{Global, name}, "v", keychain); err == nil {
			t.Errorf("addCommand with name %q: err = nil, want an error", name)
		}
	}
}

// A longer line than security reads at once would run partly as a command of
// its own, saving without naming the keychain. The longest line it takes whole
// must still go through.
func TestAddCommandRefusesLinesTooLongForSecurity(t *testing.T) {
	const keychain = "/Users/x/Library/Keychains/login.keychain-db"
	deep := strings.TrimSuffix("/qenv-test/My Projects/"+strings.Repeat("deep folder/", 80), "/")
	for _, e := range []Entry{{Global, "A"}, {deep, "A"}} {
		n := 0
		for ; n < 4096; n++ {
			if _, err := addCommand(e, strings.Repeat("x", n), keychain); err != nil {
				break
			}
		}
		if n == 4096 {
			t.Errorf("with a %d-byte folder, addCommand took a %d-byte value", len(e.Folder), n)
			continue
		}
		line, err := addCommand(e, strings.Repeat("x", n-1), keychain)
		if err != nil {
			t.Fatalf("with a %d-byte folder and a %d-byte value: %v", len(e.Folder), n-1, err)
		}
		// security reads at most 4095 bytes into its 4096-byte buffer, and must
		// also reach the newline: 4094 bytes and the newline.
		if len(line) > 4095 || len(line) < 4093 {
			t.Errorf("with a %d-byte folder, the longest line accepted is %d bytes, want 4095 (or just under: base64 grows in steps)", len(e.Folder), len(line))
		}
	}
}
