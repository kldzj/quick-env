package keyring

// Helpers for the macOS backend, which drives /usr/bin/security. They don't need
// a Mac, so they're built (and tested) everywhere.

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/kldzj/quick-env/internal/folder"
)

// encodedPrefix marks values qenv stored. Encoding keeps every value a single
// plain word for `security -i`, and `security -w` prints it back verbatim.
const encodedPrefix = "qenv-base64url:"

func encodeValue(value string) string {
	return encodedPrefix + base64.RawURLEncoding.EncodeToString([]byte(value))
}

// decodeValue undoes encodeValue, and leaves values it didn't produce as they are.
func decodeValue(stored string) string {
	encoded, ok := strings.CutPrefix(stored, encodedPrefix)
	if !ok {
		return stored
	}
	value, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return stored
	}
	return string(value)
}

// safeToken reports whether s can be passed to `security -i` as one word: it
// ends words at C whitespace, reads quotes and backslashes, and stops at a NUL.
func safeToken(s string) bool {
	return s != "" && !strings.ContainsAny(s, " \t\r\n\v\f'\"\\\x00")
}

// maxSecurityLine is the longest line, newline included, that `security -i`
// reads whole: its buffer is 4096 bytes. It runs the rest of a longer line as a
// command of its own, so the first part would save a cut-off value without
// naming the keychain, into your default one.
const maxSecurityLine = 4095

// addCommand is the `security -i` line that saves value for e. Every word is
// plain (the service and value are encoded where needed), and the quotes keep
// the label's spaces.
func addCommand(e Entry, value, keychain string) (string, error) {
	if !safeToken(e.Name) {
		return "", fmt.Errorf("%q can't be used as a name", e.Name)
	}
	line := fmt.Sprintf("add-generic-password -U -a %s -s %s -l '%s' -w %s %s\n",
		e.Name, serviceName(e.Folder), keychainLabel(e), encodeValue(value), keychain)
	if len(line) > maxSecurityLine {
		if e.Folder == Global {
			return "", errors.New("the value is too long for the Keychain")
		}
		return "", errors.New("the value and folder path are too long for the Keychain")
	}
	return line, nil
}

// parseKeychainPath reads `security default-keychain` output: an indented, quoted path.
func parseKeychainPath(out string) string {
	return strings.Trim(strings.TrimSpace(out), `"`)
}

// serviceName is the Keychain service of a folder's entries ("qenv" for Global).
// Plain paths stay readable in Keychain Access; anything else is base64, so the
// name is one word for `security -i` whatever the folder is called.
func serviceName(f string) string {
	if f == Global {
		return application
	}
	for i := 0; i < len(f); i++ {
		if !strings.ContainsRune(plainServiceBytes, rune(f[i])) {
			return application + ":b64:" + base64.RawURLEncoding.EncodeToString([]byte(f))
		}
	}
	return application + ":" + f
}

const plainServiceBytes = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789/._+@~,=:%-"

// folderFromService undoes serviceName. Anything qenv wouldn't have written
// (another app's service, a relative or unclean path, a second spelling of a
// folder) is not ours, and is ignored.
func folderFromService(svce string) (string, bool) {
	if svce == application {
		return Global, true
	}
	rest, ok := strings.CutPrefix(svce, application+":")
	if !ok {
		return "", false
	}
	f := rest
	if enc, ok := strings.CutPrefix(rest, "b64:"); ok {
		raw, err := base64.RawURLEncoding.Strict().DecodeString(enc)
		if err != nil {
			return "", false
		}
		f = string(raw)
	}
	if f == Global || CheckFolder(f) != nil || serviceName(f) != svce {
		return "", false
	}
	return f, true
}

var dumpAttribute = regexp.MustCompile(`^\s*"(\w{4})"<blob>="(.*)"$`)

// dumpEntries returns qenv's entries in `security dump-keychain` output, in order.
// Attributes the dump prints in hex (the service of a name with unusual
// characters) don't match, so those records aren't ours and are skipped.
func dumpEntries(out string) []Entry {
	var entries []Entry
	class, service, account := "", "", ""
	flush := func() {
		if class == "genp" && account != "" {
			if f, ok := folderFromService(service); ok {
				entries = append(entries, Entry{f, account})
			}
		}
		class, service, account = "", "", ""
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "keychain: ") {
			flush()
			continue
		}
		if c, ok := strings.CutPrefix(line, "class: "); ok {
			class = strings.Trim(c, `"`)
			continue
		}
		if m := dumpAttribute.FindStringSubmatch(line); m != nil {
			switch m[1] {
			case "svce":
				service = m[2]
			case "acct":
				account = m[2]
			}
		}
	}
	flush()
	return entries
}

// maxLabelFolder is how many characters of a folder a Keychain label shows.
// The folder is in a `security -i` line twice, in the service and the label,
// and the line holds 4095 bytes, so a long one would leave little for the value.
const maxLabelFolder = 100

// keychainLabel is label, cut down to what fits inside the single quotes of a
// `security -i` line: printable ASCII without quotes or backslashes, and only
// the end of a long folder, after "...". It's only for show in Keychain Access.
func keychainLabel(e Entry) string {
	l := label(e)
	if e.Folder != Global {
		shown := []rune(folder.Display(e.Folder))
		if len(shown) > maxLabelFolder {
			shown = append([]rune("..."), shown[len(shown)-(maxLabelFolder-3):]...)
		}
		l = application + ": " + e.Name + " (" + string(shown) + ")"
	}
	return strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' || r == '\'' || r == '"' || r == '\\' {
			return '_'
		}
		return r
	}, l)
}

// classify turns a failed `security` run into ErrNotFound, ErrLocked or a plain error.
func classify(code int, stderr string) error {
	msg := strings.TrimSpace(stderr)
	switch {
	case code == 44 || strings.Contains(msg, "could not be found"):
		return ErrNotFound
	// 128: the unlock dialog was cancelled. 51: wrong passphrase.
	case code == 128 || code == 51 || strings.Contains(msg, "User interaction is not allowed"):
		return ErrLocked
	}
	return fmt.Errorf("security exited with %d: %s", code, msg)
}

// checkKeychain makes sure security will use exactly this keychain: given a path
// that doesn't exist, it silently falls back to your default keychain instead.
func checkKeychain(path string) error {
	if !safeToken(path) {
		return fmt.Errorf("keychain path %q can't contain spaces, quotes or backslashes", path)
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("keychain %s not found", path)
	}
	return nil
}
