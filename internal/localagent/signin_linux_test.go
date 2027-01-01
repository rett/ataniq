package localagent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/agentegress"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

// These only have the form of a key.
const (
	testKey  = "made-up-key-number-one-0123456789"
	otherKey = "made-up-key-number-two-9876543210"
)

func (f *fixture) keyFile() string { return f.state() + "/keys/notes" }

func (f *fixture) setKey(key string) Agent {
	f.t.Helper()
	a, err := f.open().SetKey("notes", key)
	if err != nil {
		f.t.Fatal(err)
	}
	return a
}

// secret fails when a text has a part of one of the test's keys.
func secret(t *testing.T, what, text string) {
	t.Helper()
	for _, part := range []string{testKey[:12], testKey[12:], otherKey[12:]} {
		if strings.Contains(text, part) {
			t.Errorf("%s has the key: %q", what, text)
		}
	}
}

func TestKeyForm(t *testing.T) {
	for _, key := range []string{strings.Repeat("a", minKey), strings.Repeat("~", maxKey), testKey, `!"#$%&'()*+,-./:;<=>?@`} {
		if err := checkKey(key); err != nil {
			t.Errorf("%q is refused: %v", key, err)
		}
	}
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	before := f.everything(f.home)
	for _, key := range []string{
		"", strings.Repeat("a", minKey-1), strings.Repeat("a", maxKey+1),
		testKey + "\n", testKey + "\r\n", " " + testKey, testKey + " x", testKey + "\t", testKey + "\x00", testKey + "\x7f",
		testKey + "\u00e9", testKey + "\xff", testKey + "\r\nX-Other: 1",
	} {
		_, err := f.open().SetKey("notes", key)
		refused(t, err, "cannot be an API key")
		secret(t, "the refusal", err.Error())
	}
	same(t, "after the refusals", f.everything(f.home), before)
}

func TestSetKey(t *testing.T) {
	f := newFixture(t)
	if _, err := f.open().SetKey("notes", testKey); !errors.Is(err, ErrNoAgent) {
		t.Errorf("without an agent: %v", err)
	}
	was := f.hasRun()
	kept := f.kept()
	files := f.everything(f.state() + "/agents/notes")
	a := f.setKey(testKey)
	if a.SignIn != APIKey || a.ProfileDigest == was.ProfileDigest {
		t.Errorf("the sign-in is %q, and the digest %s, was %s", a.SignIn, a.ProfileDigest, was.ProfileDigest)
	}
	for p, mode := range map[string]fs.FileMode{f.keyFile(): 0o600, f.state() + "/keys": fs.ModeDir | 0o700} {
		if info, err := os.Lstat(p); err != nil || info.Mode() != mode {
			t.Errorf("%s: %v (%v)", p, info, err)
		}
	}
	if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, a) {
		t.Errorf("loaded %+v (%v)", loaded, err)
	}
	if all, err := f.open().List(); err != nil || len(all) != 1 || all[0].SignIn != APIKey {
		t.Errorf("the list is %+v (%v)", all, err)
	}

	// A second key takes the place of the first, and nothing else changes.
	agent := f.everything(f.state()+"/agents", f.state()+"/clients")
	if again := f.setKey(otherKey); !reflect.DeepEqual(again, a) {
		t.Errorf("with another key the agent is %+v", again)
	}
	same(t, "with another key", f.everything(f.state()+"/agents", f.state()+"/clients"), agent)
	if key, err := f.open().Key("notes"); err != nil || key != otherKey {
		t.Errorf("the key is %q (%v)", key, err)
	}

	back, err := f.open().RemoveKey("notes")
	if err != nil || !reflect.DeepEqual(back, was) {
		t.Errorf("without the key the agent is %+v (%v)", back, err)
	}
	same(t, "without the key", f.everything(f.state()+"/agents/notes"), files)
	if left, err := os.ReadDir(f.state() + "/keys"); err != nil || len(left) != 0 {
		t.Errorf("%v is left (%v)", left, err)
	}
	if _, err := f.open().Key("notes"); !errors.Is(err, ErrNoKey) {
		t.Errorf("the key after its removal: %v", err)
	}
	if again, err := f.open().RemoveKey("notes"); err != nil || !reflect.DeepEqual(again, was) {
		t.Errorf("a second removal gives %+v (%v)", again, err)
	}
	same(t, "the login", f.kept(), kept)
}

// The settings with a key are those without one, but for the two that lead to the
// network helper. Nothing in them is a key.
func TestSettingsWithAKey(t *testing.T) {
	c := theClient()
	policy, err := sandboxnet.LookupPolicy(network)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Key.Env) != 1 {
		t.Fatalf("the variables are %v", c.Key.Env)
	}
	for kind, access := range kinds {
		want := decode(t, c.settingsFor(testVersion, access))
		want["apiKeyHelper"] = "echo not-a-key-ataniq-adds-it-outside"
		for name := range c.Key.Env {
			want["env"].(map[string]any)[name] = policy.ProxyURL() + agentegress.ProviderPrefix
		}
		if got := decode(t, c.withKey(c.settingsFor(testVersion, access))); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the settings are %v, want %v", kind, got, want)
		} else if !reflect.DeepEqual(got["hooks"], theHook(t)) {
			t.Errorf("%s: the hooks are %v", kind, got["hooks"])
		}
	}
	if !strings.Contains(policy.ProxyURL(), "//127.0.0.1:") || !slices.Contains(policy.TunnelHosts(), c.Key.Host) {
		t.Errorf("the helper is at %s and the key is for %q", policy.ProxyURL(), c.Key.Host)
	}

	f := newFixture(t)
	plain := f.new("notes", f.home+"/notes")
	a := f.setKey(testKey)
	b, err := os.ReadFile(a.State + "/settings.json")
	if err != nil || string(b) != string(c.withKey(c.settingsFor(testVersion, Access{}))) {
		t.Errorf("the file is %s (%v)", b, err)
	}
	// The client has the variable from its start on.
	var more []profile.EnvVar
	for _, v := range a.Env {
		if !slices.Contains(plain.Env, v) {
			more = append(more, v)
		}
	}
	if len(a.Env) != len(plain.Env)+1 || len(more) != 1 || more[0].Value != policy.ProxyURL()+agentegress.ProviderPrefix {
		t.Errorf("the variables are %v", a.Env)
	}
}

// The key is in its own file and nowhere else on the disk or in what the start gets,
// and no mount of the sandbox has that file.
func TestKeyStaysOutside(t *testing.T) {
	f := newFixture(t)
	f.repository("a = 1")
	f.new("notes", f.home+"/notes")
	a := f.setKey(testKey)
	if err := a.MakeRuntimeFolders(); err != nil {
		t.Fatal(err)
	}
	for p, data := range f.everything(f.base) {
		if p != f.keyFile() {
			secret(t, p, data)
		}
	}
	for what, v := range map[string]any{"the agent": a, "its profile": a.Profile, "its inputs": a.Inputs} {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		secret(t, what, string(b)+fmt.Sprintf("%+v", v))
	}

	binds, err := a.Profile.Binds()
	if err != nil {
		t.Fatal(err)
	}
	keys := f.state() + "/keys"
	for _, b := range binds {
		if b.Source != "" && (strings.HasPrefix(f.keyFile()+"/", b.Source+"/") || strings.HasPrefix(b.Source+"/", keys+"/")) {
			t.Errorf("%s shows the keys at %s", b.Source, b.Inside)
		}
	}
	// A row that did would be refused.
	for _, source := range []string{keys, f.keyFile(), f.state()} {
		in := a.Profile
		in.AssignmentDir = source
		if _, err := in.Binds(); err == nil {
			t.Errorf("the profile binds %s", source)
		}
	}
	if !slices.Contains(a.Inputs.NeverMounted, keys) || !slices.Contains(a.Profile.NeverMounted, keys) {
		t.Error("the keys are not among the paths that are never mounted")
	}

	// No agent works in a folder from which the keys can be reached.
	for _, folder := range []string{keys, f.state(), f.home + "/.local/state"} {
		if _, err := f.open().New("other", folder, f.tools); err == nil {
			t.Errorf("an agent works in %s", folder)
		}
	}
}

func TestKeyThatCannotBeUsed(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *fixture)
		loads  bool // a start does not read the key
		words  string
	}{
		"gone":               {func(f *fixture) { f.remove(f.keyFile()) }, false, "its key is gone"},
		"its folder is gone": {func(f *fixture) { f.remove(f.state() + "/keys") }, false, "its key is gone"},
		"open to others":     {func(f *fixture) { f.chmod(f.keyFile(), 0o640) }, false, "other permissions"},
		"an open folder":     {func(f *fixture) { f.chmod(f.state()+"/keys", 0o755) }, false, "other permissions"},
		"a folder": {func(f *fixture) {
			f.remove(f.keyFile())
			f.mkdir(f.keyFile())
		}, false, "not a regular file"},
		"a link": {func(f *fixture) {
			f.write(f.base+"/x", testKey, 0o600)
			f.remove(f.keyFile())
			f.link(f.base+"/x", f.keyFile())
		}, false, "not a regular file"},
		"a second name": {func(f *fixture) {
			if err := os.Link(f.keyFile(), f.base+"/x"); err != nil {
				f.t.Fatal(err)
			}
		}, true, "cannot be read"},
		"empty":             {func(f *fixture) { f.write(f.keyFile(), "", 0o600) }, true, "does not hold a key"},
		"with a line end":   {func(f *fixture) { f.write(f.keyFile(), testKey+"\n", 0o600) }, true, "does not hold a key"},
		"with two lines":    {func(f *fixture) { f.write(f.keyFile(), testKey+"\r\nX: 1", 0o600) }, true, "does not hold a key"},
		"longer than a key": {func(f *fixture) { f.write(f.keyFile(), strings.Repeat(testKey, 20), 0o600) }, true, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.new("notes", f.home+"/notes")
			want := f.setKey(testKey)
			c.change(f)
			_, err := f.open().Key("notes")
			refused(t, err, `"notes"`, c.words)
			secret(t, "the refusal", err.Error())
			_, loadErr := f.open().Load("notes")
			if !c.loads {
				refused(t, loadErr, `"notes"`, c.words)
				_, loadErr = f.open().Loader()("notes")
				refused(t, loadErr, `"notes"`, c.words)
			} else if loadErr != nil {
				t.Errorf("Load says %v", loadErr)
			}
			if name == "a folder" || name == "an open folder" {
				return // the user has to look at these
			}
			if got := f.setKey(otherKey); !reflect.DeepEqual(got, want) {
				t.Errorf("with a new key the agent is %+v", got)
			}
			if key, err := f.open().Key("notes"); err != nil || key != otherKey {
				t.Errorf("the key is %q (%v)", key, err)
			}
			if b, err := os.ReadFile(f.base + "/x"); err == nil && string(b) != testKey {
				t.Errorf("the other file is %q now", b)
			}
		})
	}
}

func TestKeyOfNoAgent(t *testing.T) {
	f := newFixture(t)
	for _, name := range []string{"notes", "../notes", "", "notes.new"} {
		if _, err := f.open().Key(name); err == nil {
			t.Errorf("there is a key of %q", name)
		}
	}
	f.new("notes", f.home+"/notes")
	f.setKey(testKey)
	f.new("other", "")
	if _, err := f.open().Key("other"); !errors.Is(err, ErrNoKey) {
		t.Errorf("the key of another agent: %v", err)
	}
}

// The other changes of an agent leave its sign-in as it is.
func TestSignInStays(t *testing.T) {
	f := newFixture(t)
	f.hasRun()
	f.setKey(testKey)
	check := func(what string, got Agent, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) || got.SignIn != APIKey {
			t.Errorf("%s: the sign-in is %q, and loaded it is %+v (%v)", what, got.SignIn, loaded, err)
		}
		if key, err := f.open().Key("notes"); err != nil || key != testKey {
			t.Errorf("%s: the key is %q (%v)", what, key, err)
		}
	}
	got, err := f.open().SetAccess("notes", Access{Web: WebOn})
	check("another access", got, err)
	got, err = f.open().Renew("notes", Tools{Bwrap: "/usr/local/bin/bwrap", Probe: "/opt/probe"})
	check("moved programs", got, err)
	f.repository("a = 1")
	got, err = f.open().RenewGit("notes")
	check("a new repository", got, err)
	f.remove(f.home + "/notes/.git")
	f.repository("a = 2")
	got, err = f.open().RenewGit("notes")
	check("another repository", got, err)
	later := f.open()
	later.revision++
	if _, err = later.Renew("notes", got.tools()); err != nil {
		t.Fatal(err)
	}
	if got, err = later.Load("notes"); err != nil || got.SignIn != APIKey || !got.Access.equal(Access{Web: WebOn}) {
		t.Errorf("after an update the agent is %+v (%v)", got, err)
	}
}

// A SetKey and a RemoveKey are ended at each of their steps in turn. What is left is
// an agent of one of the two kinds or one that no start takes, and each way on works.
func TestInterruptedKey(t *testing.T) {
	for what, c := range map[string]struct {
		before, change func(s *Store) error
	}{
		"set": {func(*Store) error { return nil }, func(s *Store) error { _, err := s.SetKey("notes", testKey); return err }},
		"replace": {func(s *Store) error { _, err := s.SetKey("notes", otherKey); return err },
			func(s *Store) error { _, err := s.SetKey("notes", testKey); return err }},
		"remove": {func(s *Store) error { _, err := s.SetKey("notes", testKey); return err },
			func(s *Store) error { _, err := s.RemoveKey("notes"); return err }},
	} {
		for next, on := range map[string]func(s *Store) (Agent, error){
			"set":    func(s *Store) (Agent, error) { return s.SetKey("notes", testKey) },
			"remove": func(s *Store) (Agent, error) { return s.RemoveKey("notes") },
		} {
			for stop := 1; ; stop++ {
				f := newFixture(t)
				f.hasRun()
				if err := c.before(f.open()); err != nil {
					t.Fatal(err)
				}
				s := f.open()
				n := 0
				s.step = func(string) error {
					if n++; n == stop {
						return errStop
					}
					return nil
				}
				err := c.change(s)
				if err == nil {
					// The key, the record twice, the settings and the inputs in two
					// steps each.
					if want := map[string]int{"set": 11, "replace": 3, "remove": 9}[what]; stop != want {
						t.Errorf("%s has %d steps", what, stop-1)
					}
					break
				}
				if !errors.Is(err, errStop) {
					t.Fatal(err)
				}
				at := fmt.Sprintf("%s after step %d, then %s", what, stop, next)
				if _, err := os.Lstat(f.keyFile() + ".new"); err == nil {
					t.Errorf("%s: a new key is left", at)
				}
				if got, err := f.open().Load("notes"); err != nil && !errors.Is(err, ErrOutdated) && !errors.Is(err, ErrNoKey) {
					t.Errorf("%s: Load gives %+v (%v)", at, got, err)
				}
				f.mkdir(f.state() + "/keys")
				f.write(f.keyFile()+".new", otherKey, 0o600) // what a loss of power can leave
				got, err := on(f.open())
				if err != nil {
					t.Fatalf("%s: %v", at, err)
				}
				if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) || (got.SignIn == APIKey) != (next == "set") {
					t.Errorf("%s: the agent is %+v, and loaded it is %+v (%v)", at, got, loaded, err)
				}
				want := map[string]string{"set": "notes", "remove": ""}[next]
				var left []string
				entries, err := os.ReadDir(f.state() + "/keys")
				for _, e := range entries {
					left = append(left, e.Name())
				}
				if err != nil || strings.Join(left, " ") != want {
					t.Errorf("%s: the keys are %q (%v)", at, left, err)
				}
			}
		}
	}
}

// The key goes whatever state the agent is in.
func TestRemoveKeyOfADamagedAgent(t *testing.T) {
	for name, change := range map[string]func(f *fixture, a Agent){
		"half a record":      func(f *fixture, _ Agent) { f.write(f.recordFile(), "{", 0o600) },
		"other settings":     func(f *fixture, a Agent) { f.write(a.State+"/settings.json", "{}", 0o600) },
		"no copy of client":  func(f *fixture, a Agent) { f.chmod(a.Inputs.Sources.AgentInstall, 0o700) },
		"an unknown sign-in": func(f *fixture, _ Agent) { f.rewrite(func(r *record) { r.SignIn = "other" }) },
	} {
		f := newFixture(t)
		f.new("notes", f.home+"/notes")
		change(f, f.setKey(testKey))
		_, err := f.open().Load("notes")
		refused(t, err, "")
		if _, err = f.open().RemoveKey("notes"); err == nil {
			t.Errorf("%s: the agent was mended", name)
		}
		if _, err := os.Lstat(f.keyFile()); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the key is left (%v)", name, err)
		}
	}
}

func TestRemoveDeletesTheKey(t *testing.T) {
	f := newFixture(t)
	f.hasRun()
	f.new("other", "")
	if _, err := f.open().SetKey("other", otherKey); err != nil {
		t.Fatal(err)
	}
	f.setKey(testKey)
	f.write(f.keyFile()+".new", testKey, 0o600)
	s := f.open()
	s.step = func(string) error { return errStop }
	if err := s.Remove("notes"); !errors.Is(err, errStop) {
		t.Fatal(err)
	}
	for p, data := range f.everything(f.base) {
		if strings.Contains(data, testKey) {
			t.Errorf("after the first step the key is in %s", p)
		}
	}
	if err := f.open().Remove("notes"); err != nil {
		t.Fatal(err)
	}
	if key, err := f.open().Key("other"); err != nil || key != otherKey {
		t.Errorf("the key of the other agent is %q (%v)", key, err)
	}
	f.mkdir(f.home + "/notes")
	if a := f.new("notes", f.home+"/notes"); a.SignIn != Subscription {
		t.Errorf("a new agent of the name has the sign-in %q", a.SignIn)
	}
}

// The values are fixed, as those of [Access.Digest] are.
func TestHelperDigest(t *testing.T) {
	for want, h := range map[string]Helper{
		"7f98f4f82161e22180fe7a1a4824511e3950c45f80a8d40b31dec5506923c411": {SignIn: APIKey},
		"3e8a71bb6e98667b4fd28e7daf131936b566a2ee36d6d933c82a84b9a9c72b76": {Access{Web: WebSearch, Sites: []string{"docs.example.org", "example.org"}}, APIKey},
	} {
		if got := h.Digest(); got != want {
			t.Errorf("%+v has the digest %s, want %s", h, got, want)
		}
	}
	seen := map[string]Helper{}
	for _, a := range accesses() {
		if got := (Helper{Access: a}).Digest(); got != a.Digest() {
			t.Errorf("with a subscription %+v has the digest %s, want %s", a, got, a.Digest())
		}
		for _, h := range []Helper{{a, Subscription}, {a, APIKey}} {
			if was, ok := seen[h.Digest()]; ok {
				t.Errorf("%+v has the digest of %+v", h, was)
			}
			seen[h.Digest()] = h
		}
	}
}

func TestHelperOfTheRecord(t *testing.T) {
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	access := Access{Web: WebSearch}
	if _, err := f.open().SetAccess("notes", access); err != nil {
		t.Fatal(err)
	}
	a := f.setKey(testKey)
	later := f.open()
	later.revision++
	h, err := later.Helper("notes")
	if err != nil || h.SignIn != APIKey || !h.Access.equal(access) || h.Digest() != a.HelperDigest() {
		t.Errorf("the helper gets %+v (%v)", h, err)
	}
	f.change(f.recordFile(), `"sign_in": "key"`, `"sign_in": "kex"`)
	_, err = f.open().Helper("notes")
	refused(t, err, "notes.json", "cannot be used")
	f.change(f.recordFile(), `,
  "sign_in": "kex"`, "")
	_, err = f.open().Helper("notes")
	refused(t, err, "notes.json", "not what Ataniq wrote")
}
