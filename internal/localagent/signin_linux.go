package localagent

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
)

// SignIn is how the client of an agent signs in to its provider.
type SignIn string

const (
	// Subscription is a sign-in on the client's own screen. Ataniq never sees it.
	Subscription SignIn = ""
	// APIKey is a key of the user that the network helper adds to the agent's
	// requests. The agent has a placeholder for it.
	APIKey SignIn = "key"
)

const (
	// keysDir has the key of each agent in a file of its own, below the state root.
	// The list of paths that are never mounted has it, so a start with any of it in
	// the sandbox is refused.
	keysDir = "keys"

	minKey = 20
	maxKey = 500
)

// ErrNoKey is an agent with an API key for its sign-in, and no key.
var ErrNoKey = errors.New("the agent has no key")

func keyFile(name string) string { return keysDir + "/" + name }

// newKeyFile is a key that is not in its place yet. No agent has a name with a dot.
func newKeyFile(name string) string { return keyFile(name) + ".new" }

// checkKey judges the form alone. What it says never holds a part of the key.
func checkKey(key string) error {
	if len(key) < minKey || len(key) > maxKey {
		return refuse(nil, "this cannot be an API key: it has %d characters, and a key has %d to %d", len(key), minKey, maxKey)
	}
	for _, c := range []byte(key) {
		if c <= ' ' || c > '~' {
			return refuse(nil, "this cannot be an API key: it has a blank, a line end or another character that no key has")
		}
	}
	return nil
}

func checkSignIn(s SignIn) error {
	if !slices.Contains([]SignIn{Subscription, APIKey}, s) {
		return fmt.Errorf("%q is not a way to sign in", string(s))
	}
	return nil
}

// SetKey gives the agent an API key. An agent that has one gets the new one in its
// place, and its helper uses that from the next request on. Another agent signs in
// with the key from its next start on, by the rules of [Store.SetAccess]. Its login
// stays in its own folders and is not used.
//
// When it is ended or fails, the key can already be in its file. Another SetKey
// goes on from there, and [Store.RemoveKey] deletes it.
func (s *Store) SetKey(name, key string) (Agent, error) {
	if err := checkKey(key); err != nil {
		return Agent{}, err
	}
	t, unlock, err := s.change(name)
	if err != nil {
		return Agent{}, err
	}
	defer unlock()
	return s.alter(t, name, "sign-in", func(r *record) { r.SignIn = APIKey }, func() error {
		return s.writeKey(t, name, key)
	})
}

// RemoveKey deletes the agent's API key at once, whatever state the agent is in.
// From its next start on the agent signs in with a subscription again.
func (s *Store) RemoveKey(name string) (Agent, error) {
	t, unlock, err := s.change(name)
	if err != nil {
		return Agent{}, err
	}
	defer unlock()
	if err := t.dropKey(name); err != nil {
		return Agent{}, err
	}
	return s.alter(t, name, "sign-in", func(r *record) { r.SignIn = Subscription }, nil)
}

func (s *Store) writeKey(t *tree, name, key string) error {
	if err := t.mkdir(keysDir); err != nil {
		return err
	}
	if err := s.swap(t, newKeyFile(name), keyFile(name), []byte(key)); err != nil {
		return errors.Join(err, t.removeAll(newKeyFile(name)))
	}
	return nil
}

// dropKey deletes the key, and one that an interrupted SetKey left.
func (t *tree) dropKey(name string) error {
	switch _, err := t.Lstat(keysDir); {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return wrap(t.abs(keysDir), err)
	}
	return errors.Join(t.removeAll(newKeyFile(name)), t.removeAll(keyFile(name)))
}

// Key reads the agent's API key. It is for the network helper, which asks for each
// request, and for nothing that shows or logs what it gets. No error holds a part
// of the key.
func (s *Store) Key(name string) (string, error) {
	if err := CheckName(name); err != nil {
		return "", err
	}
	t, err := s.openState(openTree)
	if err != nil {
		return "", err
	}
	defer t.Close()
	if err := t.hasKey(name); err != nil {
		return "", err
	}
	data, err := t.readOwn(keyFile(name), maxKey)
	if err != nil {
		return "", refuse(err, "the API key of the agent %q cannot be read: %v", name, err)
	}
	if checkKey(string(data)) != nil {
		return "", refuse(nil, "the file with the API key of the agent %q does not hold a key", name)
	}
	return string(data), nil
}

// hasKey refuses an agent without a key. It does not read the key: a command that
// only loads the agent need not have it in its memory.
func (t *tree) hasKey(name string) error {
	info, err := t.Lstat(keyFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(ErrNoKey, "the agent %q signs in with an API key, and its key is gone: give it a key again, or remove the key to go back to your subscription", name)
	}
	if err == nil {
		err = checkOwn(t.abs(keyFile(name)), info, fileMode, false)
	}
	if err == nil {
		err = t.private(keysDir)
	}
	if err != nil {
		return refuse(err, "the API key of the agent %q cannot be used: %v", name, err)
	}
	return nil
}

// Helper is what the network helper needs of an agent's record.
type Helper struct {
	Access Access
	SignIn SignIn
}

// Helper reads it from the record alone, as [Store.Access] does and for the same
// reason.
func (s *Store) Helper(name string) (Helper, error) {
	r, err := s.sealedRecord(name)
	if err != nil {
		return Helper{}, err
	}
	return Helper{r.Access, r.SignIn}, nil
}

// Digest is what the helper gets on its command line: [Access.Digest] with a
// subscription, and with a key another one for each access. Like that one it never
// changes its form.
func (h Helper) Digest() string {
	if h.SignIn == Subscription {
		return h.Access.Digest()
	}
	return sum(fmt.Appendf(nil, "ataniq-access/2 %q %q %q", h.SignIn, h.Access.Web, h.Access.Sites))
}

// HelperDigest is the [Helper.Digest] that the helper of this agent is started
// with.
func (a Agent) HelperDigest() string { return Helper{a.Access, a.SignIn}.Digest() }

// APIHost is the one host that the helper sends an API key to.
func (s *Store) APIHost() string { return s.client.Key.Host }
