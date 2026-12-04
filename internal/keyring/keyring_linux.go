package keyring

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	dest         = "org.freedesktop.secrets"
	servicePath  = dbus.ObjectPath("/org/freedesktop/secrets")
	ifService    = "org.freedesktop.Secret.Service"
	ifCollection = "org.freedesktop.Secret.Collection"
	ifItem       = "org.freedesktop.Secret.Item"
	ifPrompt     = "org.freedesktop.Secret.Prompt"
	noPrompt     = dbus.ObjectPath("/")

	// folderApplication tags a folder's values. v0.1 looks its variables up by
	// {application: qenv, name: NAME}, and a search matches every item that has at
	// least those attributes, so with the same tag v0.1 would list, replace or
	// delete folder values as if they were global.
	folderApplication = "qenv-folder"

	// Every call is bounded so a wedged keyring can't hang a new shell.
	callTimeout = 2 * time.Second
	// Unlocking waits for you to type your password into the keyring's dialog.
	promptTimeout = 5 * time.Minute
)

type secret struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

type Keyring struct {
	conn        *dbus.Conn
	session     dbus.ObjectPath
	interactive bool
	// last is the last scan for every entry, which Read reuses: qenv env lists the
	// entries, then reads those that apply, maybe at every prompt, and a scan
	// costs a call per item. Set and Delete drop it.
	last  *scanned
	calls int // D-Bus calls made, which tests count
}

// scanned is what a scan for every entry found, and ErrLocked if some of it is
// locked.
type scanned struct {
	found []found
	err   error
}

// busAddress finds the session bus without ever launching one: a new bus at every
// SSH login would be far worse than no variables.
func busAddress() string {
	if addr := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); addr != "" {
		return addr
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		bus := filepath.Join(dir, "bus")
		if _, err := os.Stat(bus); err == nil {
			return "unix:path=" + bus
		}
	}
	return ""
}

// Open connects to the keyring. When interactive, a locked keyring is unlocked by
// its own password dialog; otherwise locked variables are skipped.
func Open(interactive bool) (*Keyring, error) {
	addr := busAddress()
	if addr == "" {
		return nil, ErrUnavailable
	}
	// The context lives as long as the connection, so only cancel it if connecting stalls.
	ctx, cancel := context.WithCancel(context.Background())
	stall := time.AfterFunc(callTimeout, cancel)
	conn, err := dbus.Connect(addr, dbus.WithContext(ctx))
	stall.Stop()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	k := &Keyring{conn: conn, interactive: interactive}
	var output dbus.Variant
	if err := k.call(servicePath, ifService+".OpenSession", "plain", dbus.MakeVariant("")).Store(&output, &k.session); err != nil {
		conn.Close()
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return k, nil
}

func (k *Keyring) Close() {
	k.conn.Close()
}

func (k *Keyring) Set(e Entry, value string) error {
	k.last = nil
	if err := CheckFolder(e.Folder); err != nil {
		return err
	}
	if e.Name == "" {
		return errors.New("a saved variable needs a name")
	}
	var coll dbus.ObjectPath
	if err := k.call(servicePath, ifService+".ReadAlias", "default").Store(&coll); err != nil {
		return err
	}
	if coll == noPrompt {
		return errors.New("no default keyring to save into")
	}
	if err := k.unlock([]dbus.ObjectPath{coll}); err != nil {
		return err
	}
	s := secret{Session: k.session, Parameters: []byte{}, Value: []byte(value), ContentType: "text/plain"}
	// CreateItem's replace matches every item that has at least the given
	// attributes, so it would also overwrite items that aren't this entry (attempt
	// 1's bug). Update this entry's own item instead, and never replace on create.
	items, err := k.find(e)
	if err != nil {
		return err
	}
	if len(items) > 0 {
		if err := k.call(items[0], ifItem+".SetSecret", s).Err; err != nil {
			return err
		}
		for _, duplicate := range items[1:] {
			if err := k.deleteItem(duplicate); err != nil {
				return err
			}
		}
		return nil
	}
	props := map[string]dbus.Variant{
		ifItem + ".Label":      dbus.MakeVariant(label(e)),
		ifItem + ".Attributes": dbus.MakeVariant(attributes(e)),
	}
	var item, prompt dbus.ObjectPath
	if err := k.call(coll, ifCollection+".CreateItem", props, s, false).Store(&item, &prompt); err != nil {
		return err
	}
	return k.prompt(prompt)
}

func (k *Keyring) Get(e Entry) (string, error) {
	if err := CheckFolder(e.Folder); err != nil {
		return "", err
	}
	items, err := k.find(e)
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "", ErrNotFound
	}
	return k.secret(items[0])
}

// secret reads one item's value. The keyring leaves out an item that's gone or
// locked, so then it asks which.
func (k *Keyring) secret(item dbus.ObjectPath) (string, error) {
	secrets, err := k.secrets([]dbus.ObjectPath{item})
	if err != nil {
		return "", err
	}
	if s, ok := secrets[item]; ok {
		return string(s.Value), nil
	}
	var locked bool
	err = k.call(item, "org.freedesktop.DBus.Properties.Get", ifItem, "Locked").Store(&locked)
	switch {
	case gone(err):
		return "", ErrNotFound
	case err != nil:
		return "", err
	case locked:
		return "", ErrLocked
	}
	return "", ErrNotFound
}

// Entries lists every saved entry without reading any values. When not
// interactive and some are locked, it lists those too, along with ErrLocked: a
// locked value still overrides farther ones, which mustn't stand in for it.
func (k *Keyring) Entries() ([]Entry, error) {
	s, err := k.scanAll()
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(s.found))
	for _, f := range s.found {
		entries = append(entries, f.entry)
	}
	return unique(entries), s.err
}

// Read returns the values of those entries that are saved. When not interactive
// and some are locked, it leaves their values out and returns the others along
// with ErrLocked.
func (k *Keyring) Read(entries []Entry) (map[Entry]string, error) {
	if len(entries) == 0 {
		return map[Entry]string{}, nil
	}
	s, reused := k.last, k.last != nil
	if !reused {
		var err error
		if s, err = k.scanAll(); err != nil {
			return nil, err
		}
	}
	values, complete, err := k.read(s.found, entries)
	// A value the last scan found has been deleted or locked since: scan again,
	// so it's unlocked, or said to be locked.
	if err == nil && !complete && reused {
		if s, err = k.scanAll(); err != nil {
			return nil, err
		}
		values, _, err = k.read(s.found, entries)
	}
	if err != nil {
		return nil, err
	}
	return values, s.err
}

// scanAll scans for every entry, and keeps what it found for Read.
func (k *Keyring) scanAll() (*scanned, error) {
	found, err := k.scan(everything...)
	if err != nil && !errors.Is(err, ErrLocked) {
		return nil, err
	}
	k.last = &scanned{found, err}
	return k.last, nil
}

// read gets the values of those entries that found has an unlocked item for. It
// also says whether the keyring returned every value it was asked for.
func (k *Keyring) read(found []found, entries []Entry) (values map[Entry]string, complete bool, err error) {
	wanted := make(map[Entry]bool, len(entries))
	for _, e := range entries {
		wanted[e] = true
	}
	holds := map[dbus.ObjectPath]Entry{}
	var items []dbus.ObjectPath
	for _, f := range found {
		if wanted[f.entry] && !f.locked {
			wanted[f.entry] = false // of duplicates, the first one counts
			holds[f.path] = f.entry
			items = append(items, f.path)
		}
	}
	secrets, err := k.secrets(items)
	if err != nil {
		return nil, false, err
	}
	values = make(map[Entry]string, len(holds))
	for item, e := range holds {
		if s, ok := secrets[item]; ok {
			values[e] = string(s.Value)
		}
	}
	return values, len(values) == len(holds), nil
}

// Delete removes the entry, and any duplicates of it.
func (k *Keyring) Delete(e Entry) error {
	k.last = nil
	if err := CheckFolder(e.Folder); err != nil {
		return err
	}
	items, err := k.find(e)
	if err != nil {
		return err
	}
	if len(items) == 0 {
		return ErrNotFound
	}
	for _, item := range items {
		if err := k.deleteItem(item); err != nil {
			return err
		}
	}
	return nil
}

func (k *Keyring) deleteItem(item dbus.ObjectPath) error {
	var prompt dbus.ObjectPath
	if err := k.call(item, ifItem+".Delete").Store(&prompt); err != nil {
		return err
	}
	return k.prompt(prompt)
}

// attributes are what qenv stores on an entry's item, and searches it by.
func attributes(e Entry) map[string]string {
	if e.Folder == Global {
		return map[string]string{"application": application, "name": e.Name}
	}
	return map[string]string{"application": folderApplication, "folder": e.Folder, "name": e.Name}
}

// everything finds every item qenv may have saved.
var everything = []map[string]string{{"application": application}, {"application": folderApplication}}

// entryOf works out which entry an item holds. Searches match items that have at
// least the searched attributes, so they also find items qenv didn't save in
// this shape: attempt 1's "scope" items and anything without a usable name or
// folder are not entries. Other attributes don't matter: KeePassXC adds Title,
// UserName and more to every item it reports.
func entryOf(attrs map[string]string) (Entry, bool) {
	name := attrs["name"]
	if name == "" {
		return Entry{}, false
	}
	_, hasScope := attrs["scope"]
	f, hasFolder := attrs["folder"]
	switch attrs["application"] {
	case application:
		if hasScope || hasFolder {
			return Entry{}, false
		}
		return Entry{Global, name}, true
	case folderApplication:
		if f == Global || CheckFolder(f) != nil {
			return Entry{}, false
		}
		return Entry{f, name}, true
	}
	return Entry{}, false
}

// found is an item, the entry it holds, and whether it's locked.
type found struct {
	path   dbus.ObjectPath
	entry  Entry
	locked bool
}

// scan runs the searches and works out which entry each item holds, keeping the
// keyring's order with unlocked items first. Locked items are unlocked when
// interactive, which shows the keyring's password dialog; otherwise they come
// back marked locked, along with ErrLocked. An item's attributes can be read
// while it's locked, so it's still known which entry it holds.
func (k *Keyring) scan(searches ...map[string]string) ([]found, error) {
	var unlocked, locked []dbus.ObjectPath
	for _, attrs := range searches {
		u, l, err := k.search(attrs)
		if err != nil {
			return nil, err
		}
		unlocked = append(unlocked, u...)
		locked = append(locked, l...)
	}
	var lockErr error
	if len(locked) > 0 {
		if !k.interactive {
			lockErr = ErrLocked
		} else if err := k.unlock(locked); err != nil {
			return nil, err
		} else {
			unlocked, locked = append(unlocked, locked...), nil
		}
	}
	out, err := k.identify(unlocked)
	if err != nil {
		return nil, err
	}
	lockedOut, err := k.identify(locked)
	if err != nil {
		return nil, err
	}
	for _, f := range lockedOut {
		f.locked = true
		out = append(out, f)
	}
	return out, lockErr
}

// identify works out which entry each item holds. An item deleted since the
// search is skipped: one value vanishing mustn't cost all the others.
func (k *Keyring) identify(items []dbus.ObjectPath) ([]found, error) {
	var out []found
	for _, item := range items {
		var attrs map[string]string
		err := k.call(item, "org.freedesktop.DBus.Properties.Get", ifItem, "Attributes").Store(&attrs)
		if gone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if e, ok := entryOf(attrs); ok {
			out = append(out, found{path: item, entry: e})
		}
	}
	return out, nil
}

// gone reports whether err says the object called no longer exists. The
// standard answer is UnknownObject; gnome-keyring answers UnknownMethod, with a
// translated message, for an object path it doesn't have.
func gone(err error) bool {
	var e dbus.Error
	var p *dbus.Error
	switch {
	case errors.As(err, &e):
	case errors.As(err, &p) && p != nil:
		e = *p
	default:
		return false
	}
	return e.Name == "org.freedesktop.DBus.Error.UnknownObject" || e.Name == "org.freedesktop.DBus.Error.UnknownMethod"
}

// find returns the items that hold e, the one that counts first. It searches by
// e's own attributes, so it only reads (and unlocks) items of that name.
func (k *Keyring) find(e Entry) ([]dbus.ObjectPath, error) {
	found, err := k.scan(attributes(e))
	if err != nil {
		return nil, err
	}
	var items []dbus.ObjectPath
	for _, f := range found {
		if f.entry == e {
			items = append(items, f.path)
		}
	}
	return items, nil
}

func (k *Keyring) search(attrs map[string]string) (unlocked, locked []dbus.ObjectPath, err error) {
	err = k.call(servicePath, ifService+".SearchItems", attrs).Store(&unlocked, &locked)
	return unlocked, locked, err
}

func (k *Keyring) secrets(items []dbus.ObjectPath) (map[dbus.ObjectPath]secret, error) {
	out := map[dbus.ObjectPath]secret{}
	if len(items) == 0 {
		return out, nil
	}
	err := k.call(servicePath, ifService+".GetSecrets", items, k.session).Store(&out)
	return out, err
}

func (k *Keyring) unlock(objects []dbus.ObjectPath) error {
	var unlocked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := k.call(servicePath, ifService+".Unlock", objects).Store(&unlocked, &prompt); err != nil {
		return err
	}
	if prompt == noPrompt {
		return nil
	}
	if !k.interactive {
		return ErrLocked
	}
	return k.prompt(prompt)
}

// prompt shows a keyring dialog (e.g. for the password) and waits for it.
// Dismissing it counts as the keyring staying locked.
func (k *Keyring) prompt(prompt dbus.ObjectPath) error {
	if prompt == noPrompt {
		return nil
	}
	if !k.interactive {
		return ErrLocked
	}
	signals := make(chan *dbus.Signal, 4)
	k.conn.Signal(signals)
	defer k.conn.RemoveSignal(signals)
	// Subscribe before triggering the prompt, or the answer could arrive first.
	match := []dbus.MatchOption{
		dbus.WithMatchObjectPath(prompt),
		dbus.WithMatchInterface(ifPrompt),
		dbus.WithMatchMember("Completed"),
	}
	if err := k.conn.AddMatchSignal(match...); err != nil {
		return err
	}
	defer k.conn.RemoveMatchSignal(match...)
	if err := k.call(prompt, ifPrompt+".Prompt", "").Err; err != nil {
		return err
	}
	timeout := time.After(promptTimeout)
	for {
		select {
		case sig := <-signals:
			if sig.Path != prompt || sig.Name != ifPrompt+".Completed" || len(sig.Body) == 0 {
				continue
			}
			if dismissed, _ := sig.Body[0].(bool); dismissed {
				return ErrLocked
			}
			return nil
		case <-timeout:
			return ErrLocked
		}
	}
}

func (k *Keyring) call(path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	k.calls++
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	return k.conn.Object(dest, path).CallWithContext(ctx, method, 0, args...)
}
