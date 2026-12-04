package keyring

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	securityPath = "/usr/bin/security"

	// Reading from a locked keychain brings up macOS's unlock dialog. When nobody
	// is there to answer it (qenv env at shell start), give up quickly: this is
	// the budget for everything a non-interactive Keyring does.
	quickTimeout = 3 * time.Second
	// Otherwise wait for you to type your password.
	slowTimeout = 5 * time.Minute

	maxDuplicates = 10
)

var errNotSaved = errors.New("the keychain didn't save the value (is it locked?)")

// Keyring keeps each variable as a generic password (account NAME, service
// "qenv" for global values and serviceName(folder) for a folder's) through
// Apple's security command. The Keychain then always sees the same Apple-signed
// program, so it doesn't ask again after every qenv update.
type Keyring struct {
	keychain    string
	interactive bool
	deadline    time.Time // non-interactive only
}

// Open uses your default keychain, or the one at $QENV_KEYCHAIN.
func Open(interactive bool) (*Keyring, error) {
	if _, err := os.Stat(securityPath); err != nil {
		return nil, ErrUnavailable
	}
	k := &Keyring{keychain: os.Getenv("QENV_KEYCHAIN"), interactive: interactive, deadline: time.Now().Add(quickTimeout)}
	if k.keychain == "" {
		out, err := k.security("", "default-keychain", "-d", "user")
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		k.keychain = parseKeychainPath(out)
	}
	if err := checkKeychain(k.keychain); err != nil {
		return nil, err
	}
	return k, nil
}

func (k *Keyring) Close() {}

func (k *Keyring) Set(e Entry, value string) error {
	if err := CheckFolder(e.Folder); err != nil {
		return err
	}
	line, err := addCommand(e, value, k.keychain)
	if err != nil {
		return err
	}
	// Fed through stdin, so the value never shows up in ps.
	if _, err := k.security(line, "-i"); err != nil {
		// Its message could quote the line, value included.
		return errNotSaved
	}
	// security -i reports success even when it fails, so check.
	got, err := k.Get(e)
	if errors.Is(err, ErrLocked) {
		return err
	}
	if err != nil || got != value {
		return errNotSaved
	}
	return nil
}

func (k *Keyring) Get(e Entry) (string, error) {
	if err := CheckFolder(e.Folder); err != nil {
		return "", err
	}
	out, err := k.security("", "find-generic-password", "-a", e.Name, "-s", serviceName(e.Folder), "-w", k.keychain)
	if err != nil {
		return "", err
	}
	return decodeValue(strings.TrimSuffix(out, "\n")), nil
}

// Entries lists every saved entry. Listing works even while the keychain is
// locked, and reads no values.
func (k *Keyring) Entries() ([]Entry, error) {
	out, err := k.security("", "dump-keychain", k.keychain)
	if err != nil {
		return nil, err
	}
	return unique(dumpEntries(out)), nil
}

// Read returns the values of those entries that are saved. Reading values from a
// locked keychain fails: then it stops and returns what it has with the error.
func (k *Keyring) Read(entries []Entry) (map[Entry]string, error) {
	values := map[Entry]string{}
	for _, e := range entries {
		if CheckFolder(e.Folder) != nil {
			continue // can't have been saved
		}
		value, err := k.Get(e)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return values, err
		}
		values[e] = value
	}
	return values, nil
}

// Delete removes the entry, and any duplicates of it.
func (k *Keyring) Delete(e Entry) error {
	if err := CheckFolder(e.Folder); err != nil {
		return err
	}
	// security deletes one match at a time; keep going so no duplicate survives.
	for i := 0; i < maxDuplicates; i++ {
		_, err := k.security("", "delete-generic-password", "-a", e.Name, "-s", serviceName(e.Folder), k.keychain)
		if errors.Is(err, ErrNotFound) {
			if i == 0 {
				return ErrNotFound
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (k *Keyring) security(stdin string, args ...string) (string, error) {
	deadline := k.deadline
	if k.interactive {
		deadline = time.Now().Add(slowTimeout)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, securityPath, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ErrLocked // most likely an unlock dialog nobody answered
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "", classify(exit.ExitCode(), stderr.String())
	}
	if err != nil {
		return "", err
	}
	return stdout.String(), nil
}
