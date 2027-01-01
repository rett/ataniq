package localagent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/egressproxy"
)

type noDialer struct{}

func (noDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("no test dials")
}

// proxyTakes says whether the proxy takes the name as one of its hosts.
func proxyTakes(name string) bool {
	_, err := egressproxy.New(egressproxy.Config{
		Hosts: []string{name}, Port: 443, Signature: "test", Dialer: noDialer{}, Log: func(string) {}, DialTime: time.Second,
	})
	return err == nil
}

func manySites(n int) []string {
	var out []string
	for i := range n {
		l := strings.Repeat("a", 61)
		out = append(out, fmt.Sprintf("%s%02d.%s00.%s00.%s.org", l, i, l, l, strings.Repeat("a", 57)))
	}
	return out
}

func TestAccessCheck(t *testing.T) {
	longest := manySites(maxSites)
	if len(longest[0]) != 253 {
		t.Fatalf("the longest name has %d characters", len(longest[0]))
	}
	for _, a := range []Access{
		{}, {Web: WebSearch}, {Web: WebOn}, {Sites: []string{}},
		{Sites: []string{"example.org"}},
		{Web: WebSearch, Sites: []string{"a.example.org", "example.org"}},
		{Web: WebOn, Sites: []string{"1.example.org", "3com.example", "a--b.example", "local.example.org", "xn--bcher-kva.example"}},
		{Sites: longest},
	} {
		if err := a.Check(); err != nil {
			t.Errorf("%+v is refused: %v", a, err)
		}
		for _, name := range a.Sites {
			if !proxyTakes(name) {
				t.Errorf("the proxy does not take %q", name)
			}
		}
	}
	for name, words := range map[string]string{
		"":                                      "empty",
		"localhost":                             "this computer itself",
		"example":                               "no dot",
		"com":                                   "no dot",
		"Example.org":                           "lower case",
		"example.org.":                          "end with a dot",
		"https://example.org":                   "the name alone",
		"example.org/a":                         "the name alone",
		"example.org:443":                       "the name alone",
		"me@example.org":                        "the name alone",
		"*.example.org":                         "without *",
		"*":                                     "without *",
		"192.0.2.1":                             "an address",
		"10.1":                                  "an address",
		"example.1":                             "an address",
		"1":                                     "an address",
		"::1":                                   "an address",
		"2001:db8::1":                           "an address",
		"[::1]":                                 "the name alone",
		"a..example":                            "between its dots",
		".example.org":                          "between its dots",
		"-a.example":                            "between its dots",
		"a-.example":                            "between its dots",
		"a_b.example":                           "between its dots",
		"a b.example":                           "between its dots",
		"a,b.example":                           "between its dots",
		"a)b.example":                           "between its dots",
		"a\n.example":                           "between its dots",
		"bücher.example":                        "xn--",
		strings.Repeat("a", 64) + ".example":    "between its dots",
		strings.Repeat("a.", 126) + "ab":        "at most 253",
		"printer.local":                         ".local",
		"a.internal":                            ".internal",
		"nas.home.arpa":                         ".home.arpa",
		"home.arpa":                             ".arpa",
		"1.2.0.192.in-addr.arpa":                ".arpa",
		"a.localhost":                           ".localhost",
		"a.invalid":                             ".invalid",
		"a.test":                                ".test",
		"a.onion":                               ".onion",
		"nas.lan":                               ".lan",
		"nas.localdomain":                       ".localdomain",
		strings.Repeat("long", 1000) + ".local": "at most 253",
	} {
		err := Access{Sites: []string{name}}.Check()
		refused(t, err, "cannot be a website", words)
		if len(err.Error()) > 600 {
			t.Errorf("the refusal has %d characters", len(err.Error()))
		}
	}
	for _, c := range []struct {
		access Access
		words  string
	}{
		{Access{Web: "off"}, `"off" is not a choice`},
		{Access{Web: "ON"}, `"ON" is not a choice`},
		{Access{Sites: manySites(maxSites + 1)}, "at most 32"},
		{Access{Sites: []string{"b.example", "a.example"}}, `"a.example" comes before "b.example"`},
		{Access{Sites: []string{"a.example", "a.example"}}, "twice"},
		{Access{Web: WebOn, Sites: []string{"a.example", "b.local"}}, ".local"},
	} {
		refused(t, c.access.Check(), c.words)
	}
}

// No text that the proxy refuses as a host may pass.
func FuzzSiteIsAHost(f *testing.F) {
	for _, s := range []string{"example.org", "1.2.3.4", "a..b", "A.b", "a.b.", "::1", "a.0x1", "a.-b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if siteFault(name) == "" && !proxyTakes(name) {
			t.Errorf("the proxy does not take %q", name)
		}
	})
}

// kinds are the kinds of access, by the name of their golden files.
var kinds = map[string]Access{
	"off":          {},
	"search":       {Web: WebSearch},
	"sites":        {Sites: []string{"docs.example.org", "example.org"}},
	"search-sites": {Web: WebSearch, Sites: []string{"docs.example.org", "example.org"}},
	"on":           {Web: WebOn},
}

func TestAccessGolden(t *testing.T) {
	for kind, a := range kinds {
		for name, got := range map[string]string{
			kind + ".json": string(theClient().settingsFor(testVersion, a)),
			kind + ".md":   a.instructions(),
		} {
			want, err := os.ReadFile("testdata/access/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("%s is\n%s\nwant\n%s\nIf a release has the revision %d, raise it by one with this change", name, got, want, revision)
			}
		}
	}
}

// Every access changes the client's rules for its tools and nothing else, and no
// rule that allows something has one against it that denies the whole tool.
func TestAccessSettings(t *testing.T) {
	c := theClient()
	permissions := func(a Access) (rest, rules map[string]any, allow, deny []string) {
		rest = decode(t, c.settingsFor(testVersion, a))
		rules = rest["permissions"].(map[string]any)
		delete(rest, "permissions")
		list := func(key string) (out []string) {
			all, _ := rules[key].([]any)
			for _, r := range all {
				out = append(out, r.(string))
			}
			delete(rules, key)
			return out
		}
		return rest, rules, list("allow"), list("deny")
	}
	rest, rules, none, all := permissions(Access{})
	if none != nil || len(all) != 3 {
		t.Fatalf("off allows %q and denies %q", none, all)
	}
	login := all[0]
	if !strings.Contains(login, "credentials") {
		t.Fatalf("the first rule is %q", login)
	}
	for _, c := range []struct {
		access      Access
		allow, deny []string
	}{
		{Access{Web: WebSearch}, []string{"WebSearch"}, []string{login, "WebFetch"}},
		{Access{Web: WebOn}, []string{"WebFetch", "WebSearch"}, []string{login}},
		{Access{Sites: []string{"example.org"}}, []string{"WebFetch(domain:example.org)"}, []string{login, "WebSearch"}},
		{Access{Web: WebSearch, Sites: []string{"a.example", "b.example"}},
			[]string{"WebSearch", "WebFetch(domain:a.example)", "WebFetch(domain:b.example)"}, []string{login}},
		{Access{Web: WebOn, Sites: []string{"a.example"}},
			[]string{"WebFetch", "WebSearch", "WebFetch(domain:a.example)"}, []string{login}},
	} {
		gotRest, gotRules, allow, deny := permissions(c.access)
		if !slices.Equal(allow, c.allow) || !slices.Equal(deny, c.deny) {
			t.Errorf("%+v allows %q and denies %q, want %q and %q", c.access, allow, deny, c.allow, c.deny)
		}
		if !reflect.DeepEqual(gotRest, rest) || !reflect.DeepEqual(gotRules, rules) {
			t.Errorf("%+v changes other settings too", c.access)
		}
	}
}

// accesses is one of each form, each other than all before it.
func accesses() []Access {
	one, two := []string{"a.example"}, []string{"a.example", "b.example"}
	var out []Access
	for _, web := range []string{WebOn, WebOff, WebSearch} {
		out = append(out, Access{Web: web, Sites: one}, Access{Web: web}, Access{Web: web, Sites: two}, Access{Web: web, Sites: two[1:]})
	}
	return append(out, Access{Sites: manySites(maxSites)})
}

// The values are fixed: with others, every agent that runs over an update loses its
// network when its helper starts again.
func TestAccessDigest(t *testing.T) {
	for want, a := range map[string]Access{
		"8f84d28041fe304f40b27a4893d98d27020e6225e21d3d3aa58948298a00b3d6": {},
		"3dd729ba790d1f0179b08fe38eec42247b722d2a55b3d253fd6607bd709fff29": {Web: WebSearch, Sites: []string{"docs.example.org", "example.org"}},
	} {
		if got := a.Digest(); got != want {
			t.Errorf("%+v has the digest %s, want %s", a, got, want)
		}
	}
	if (Access{Sites: []string{}}).Digest() != (Access{}).Digest() {
		t.Error("an empty list is not as none")
	}
	seen := map[string]Access{}
	for _, a := range append(accesses(),
		// No agent can have these.
		Access{Web: "a.example"}, Access{Sites: []string{"b.example", "a.example"}}, Access{Sites: []string{"a.example", "a.example"}},
		Access{Sites: []string{"a.example b.example"}}, Access{Sites: []string{`a.example" "b.example`}}, Access{Sites: []string{""}},
		Access{Web: `" ["a.example"]`}, Access{Web: "\xff"}, Access{Web: "\ufffd"}, Access{Web: `\xff`},
	) {
		d := a.Digest()
		if was, ok := seen[d]; ok {
			t.Errorf("%+q has the digest of %+q", a, was)
		}
		seen[d] = a
	}
}

func TestAccessOfTheRecord(t *testing.T) {
	f := newFixture(t)
	if _, err := f.open().Access("notes"); !errors.Is(err, ErrNoAgent) {
		t.Errorf("without a state folder: %v", err)
	}
	a := f.new("notes", f.home+"/notes")
	if _, err := f.open().Access("other"); !errors.Is(err, ErrNoAgent) {
		t.Errorf("without the agent: %v", err)
	}
	_, err := f.open().Access("../notes")
	refused(t, err, "cannot be the name")
	is := func(what string, s *Store, want Access) {
		t.Helper()
		if got, err := s.Access("notes"); err != nil || !got.equal(want) {
			t.Errorf("%s: %+v (%v), want %+v", what, got, err, want)
		}
	}
	var want Access
	for _, want = range accesses() {
		if _, err := f.open().SetAccess("notes", want); err != nil {
			t.Fatal(err)
		}
		is("after a change", f.open(), want)
	}

	later := f.open()
	later.revision++
	if _, err := later.Load("notes"); !errors.Is(err, ErrOutdated) {
		t.Fatalf("a later Ataniq loads the agent: %v", err)
	}
	is("with a later Ataniq", later, want)
	f.remove(a.State + "/settings.json")
	is("without another file", f.open(), want)

	earlier := f.open()
	earlier.revision--
	if _, err := earlier.Access("notes"); !errors.Is(err, ErrNewer) {
		t.Errorf("with an earlier Ataniq: %v", err)
	}
	good, err := os.ReadFile(f.recordFile())
	if err != nil {
		t.Fatal(err)
	}
	for what, change := range map[string]func(){
		"another site":   func() { f.change(f.recordFile(), "aa.org", "ab.org") },
		"another folder": func() { f.change(f.recordFile(), "/h/notes", "/h/other") },
		"no seal": func() {
			var r record
			if err := json.Unmarshal(good, &r); err != nil {
				t.Fatal(err)
			}
			r.Seal = ""
			f.write(f.recordFile(), string(r.bytes()), 0o600)
		},
		"cut":   func() { f.write(f.recordFile(), string(good[:len(good)/2]), 0o600) },
		"empty": func() { f.write(f.recordFile(), "", 0o600) },
	} {
		f.write(f.recordFile(), string(good), 0o600)
		change()
		got, err := f.open().Access("notes")
		if !got.equal(Access{}) {
			t.Errorf("%s: the access is %+v", what, got)
		}
		refused(t, err, "notes.json", "cannot be used")
	}
}

func TestSetAccess(t *testing.T) {
	f := newFixture(t)
	f.repository("a = 1")
	before := f.hasRun()
	f.new("other", "")
	other := f.everything(f.state()+"/agents/other", f.state()+"/clients")
	kept := f.kept()
	first := f.everything(f.state() + "/agents/notes")
	digests := map[string]Access{before.ProfileDigest: {}}
	for _, want := range accesses() {
		got, err := f.open().SetAccess("notes", want)
		if err != nil {
			t.Fatalf("%+v: %v", want, err)
		}
		if want.equal(Access{}) {
			same(t, "with no access again", f.everything(f.state()+"/agents/notes"), first)
		} else if was, ok := digests[got.ProfileDigest]; ok {
			t.Errorf("%+v has the digest of %+v", want, was)
		}
		digests[got.ProfileDigest] = want
		if !got.Access.equal(want) {
			t.Errorf("the access is %+v, want %+v", got.Access, want)
		}
		if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) {
			t.Errorf("loaded %+v (%v)\nwant %+v", loaded, err, got)
		}
		if b, err := os.ReadFile(got.State + "/settings.json"); err != nil || string(b) != string(theClient().settingsFor(testVersion, want)) {
			t.Errorf("%+v: the settings are %s (%v)", want, b, err)
		}
		f.fits(fmt.Sprint(want), "a = 1")
		all, err := f.open().List()
		if err != nil || len(all) != 2 || !all[0].Access.equal(want) || !all[1].Access.equal(Access{}) {
			t.Errorf("the list is %+v (%v)", all, err)
		}

		// The same again changes nothing.
		s := f.open()
		s.step = func(string) error { return errStop }
		if again, err := s.SetAccess("notes", want); err != nil || !reflect.DeepEqual(again, got) {
			t.Errorf("the second call gives %+v (%v)", again, err)
		}
	}
	same(t, "after the changes", f.kept(), kept)
	same(t, "the other agent", f.everything(f.state()+"/agents/other", f.state()+"/clients"), other)
}

func TestSetAccessRefuses(t *testing.T) {
	f := newFixture(t)
	if _, err := f.open().SetAccess("notes", Access{}); !errors.Is(err, ErrNoAgent) {
		t.Errorf("without an agent: %v", err)
	}
	f.new("notes", f.home+"/notes")
	before := f.everything(f.home)
	_, err := f.open().SetAccess("notes", Access{Sites: []string{"a.local"}})
	refused(t, err, "a.local", "cannot be a website")
	_, err = f.open().SetAccess("../notes", Access{Web: WebOn})
	refused(t, err, "cannot be the name")
	after := f.everything(f.home)
	same(t, "after the refusals", after, before)
}

// The other changes of an agent leave its access as it is.
func TestAccessStays(t *testing.T) {
	want := Access{Web: WebSearch, Sites: []string{"example.org"}}
	f := newFixture(t)
	f.hasRun()
	if _, err := f.open().SetAccess("notes", want); err != nil {
		t.Fatal(err)
	}
	check := func(what string, got Agent, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) || !got.Access.equal(want) {
			t.Errorf("%s: the access is %+v, and loaded it is %+v (%v)", what, got.Access, loaded.Access, err)
		}
	}
	got, err := f.open().Renew("notes", Tools{Bwrap: "/usr/local/bin/bwrap", Probe: "/opt/probe"})
	check("moved programs", got, err)
	f.repository("a = 1")
	got, err = f.open().RenewGit("notes")
	check("a new repository", got, err)
	f.remove(f.home + "/notes/.git")
	f.repository("a = 2")
	got, err = f.open().RenewGit("notes")
	check("another repository", got, err)
	f.remove(f.home + "/notes/.git")
	got, err = f.open().RenewGit("notes")
	check("no repository", got, err)
	f.installAs("9.9.10", "\x7fELF a newer one")
	got, err = f.open().Renew("notes", got.tools())
	check("a newer client", got, err)
	if got.ClientVersion != "9.9.10" {
		t.Errorf("the client is %s", got.ClientVersion)
	}
}

// A SetAccess is ended at each of its steps in turn. What is left is the old agent
// or one that no start takes, and the next call goes on.
func TestInterruptedSetAccess(t *testing.T) {
	old, want := Access{Web: WebOn}, Access{Sites: []string{"example.org"}}
	for what, next := range map[string]func(f *fixture) (Agent, Access, error){
		"a renewal": func(f *fixture) (Agent, Access, error) {
			a, err := f.open().Renew("notes", f.tools)
			return a, want, err
		},
		"the same": func(f *fixture) (Agent, Access, error) {
			a, err := f.open().SetAccess("notes", want)
			return a, want, err
		},
		"the old one": func(f *fixture) (Agent, Access, error) {
			a, err := f.open().SetAccess("notes", old)
			return a, old, err
		},
		"a third one": func(f *fixture) (Agent, Access, error) {
			a, err := f.open().SetAccess("notes", Access{})
			return a, Access{}, err
		},
	} {
		for stop := 1; ; stop++ {
			f := newFixture(t)
			f.hasRun()
			was, err := f.open().SetAccess("notes", old)
			if err != nil {
				t.Fatal(err)
			}
			kept := f.kept()
			s := f.open()
			n := 0
			s.step = func(string) error {
				if n++; n == stop {
					return errStop
				}
				return nil
			}
			_, err = s.SetAccess("notes", want)
			if err == nil {
				// The record twice and three files, each in two steps.
				if stop != 11 {
					t.Errorf("a change has %d steps", stop-1)
				}
				break
			}
			if !errors.Is(err, errStop) {
				t.Fatal(err)
			}
			at := fmt.Sprintf("%s after step %d", what, stop)
			f.write(f.state()+"/agents/"+newFile, "{", 0o600) // what a loss of power can leave
			got, err := f.open().Load("notes")
			switch {
			case stop == 1:
				if err != nil || !reflect.DeepEqual(got, was) {
					t.Errorf("%s: the old agent is %+v (%v)", at, got, err)
				}
			case stop < 10:
				if !errors.Is(err, ErrOutdated) || !got.Access.equal(want) {
					t.Errorf("%s: Load says %v, with the access %+v", at, err, got.Access)
				}
			case err != nil || !got.Access.equal(want):
				t.Errorf("%s: the new agent is %+v (%v)", at, got, err)
			}
			got, access, err := next(f)
			if err != nil {
				t.Fatalf("%s: %v", at, err)
			}
			if stop == 1 && what == "a renewal" {
				access = old
			}
			if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) || !got.Access.equal(access) {
				t.Errorf("%s: the access is %+v, and loaded it is %+v (%v), want %+v", at, got.Access, loaded.Access, err, access)
			}
			same(t, at, f.kept(), kept)
		}
	}
}

// An agent of an older version gets the access before it was opened again. The
// change is ended at each of its steps in turn.
func TestSetAccessOfAnOlderAgent(t *testing.T) {
	want := Access{Web: WebSearch}
	first := pin{"9.9.1", sum([]byte("\x7fELF the client 1\n"))}
	for stop := 1; ; stop++ {
		f := newFixture(t)
		f.older()
		kept := f.kept()
		s := f.version(2)
		n := 0
		s.step = func(string) error {
			if n++; n == stop {
				return errStop
			}
			return nil
		}
		got, err := s.SetAccess("notes", want)
		if done := err == nil; done {
			if got.ClientVersion != first.version {
				t.Errorf("the client is %s", got.ClientVersion)
			}
			if loaded, err := f.version(2).Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) || !got.Access.equal(want) {
				t.Errorf("loaded %+v (%v)\nwant %+v", loaded, err, got)
			}
			if stop < 10 {
				t.Errorf("a change has only %d steps", stop-1)
			}
			same(t, "after the change", f.kept(), kept)
			return
		}
		if !errors.Is(err, errStop) {
			t.Fatal(err)
		}
		got, err = f.version(2).Renew("notes", f.tools)
		if err != nil {
			t.Fatalf("after step %d: %v", stop, err)
		}
		if access := map[bool]Access{true: {}, false: want}[stop == 1]; !got.Access.equal(access) || got.ClientVersion != "9.9.2" {
			t.Errorf("after step %d the access is %+v, with the client %s", stop, got.Access, got.ClientVersion)
		}
		same(t, "after the renewal", f.kept(), kept)
	}
}

// What is not what Ataniq wrote is neither used nor mended, whatever the access.
func TestSetAccessHealsNothing(t *testing.T) {
	on := Access{Web: WebOn}
	for _, older := range []bool{false, true} {
		for name, change := range map[string]func(f *fixture, state string){
			"settings.json":   func(f *fixture, state string) { f.change(state+"/settings.json", "true", "null") },
			"instructions.md": func(f *fixture, state string) { f.write(state+"/instructions.md", "", 0o600) },
			"inputs.json":     func(f *fixture, state string) { f.change(state+"/inputs.json", "/skills", "/others") },
			"filter.bpf":      func(f *fixture, state string) { f.remove(state + "/filter.bpf") },
			"notes.json": func(f *fixture, state string) {
				f.change(f.recordFile(), `"git": false`, `"git": true `)
			},
		} {
			f := newFixture(t)
			s := f.open()
			if older {
				f.older()
				s = f.version(2)
			} else {
				f.new("notes", f.home+"/notes")
			}
			change(f, f.state()+"/agents/notes")
			before := f.everything(f.home)
			_, err := s.SetAccess("notes", on)
			refused(t, err, name, `"notes"`)
			same(t, "after the refusal", f.everything(f.home), before)
		}
	}
}

// A start takes no files of another access than the record's.
func TestLoadChecksTheAccess(t *testing.T) {
	on := Access{Web: WebOn}
	for _, c := range []struct {
		name   string
		change func(f *fixture, off, on map[string]string)
		words  string
	}{
		{"the access in the record", func(f *fixture, _, _ map[string]string) {
			f.change(f.recordFile(), `"web": "on"`, `"web": "search"`)
		}, "notes.json is not what"},
		{"no access in the record", func(f *fixture, off, _ map[string]string) {
			f.write(f.recordFile(), off["notes.json"], 0o600)
		}, "is not what"},
		{"the settings", func(f *fixture, off, _ map[string]string) {
			f.write(f.state()+"/agents/notes/settings.json", off["settings.json"], 0o600)
		}, "settings.json"},
		{"the inputs", func(f *fixture, off, _ map[string]string) {
			f.write(f.state()+"/agents/notes/inputs.json", off["inputs.json"], 0o600)
		}, "inputs.json"},
		{"the instructions", func(f *fixture, off, _ map[string]string) {
			f.write(f.state()+"/agents/notes/instructions.md", off["instructions.md"], 0o600)
		}, "instructions.md"},
		{"all but the record", func(f *fixture, off, _ map[string]string) {
			for _, n := range []string{"settings.json", "inputs.json", "instructions.md"} {
				f.write(f.state()+"/agents/notes/"+n, off[n], 0o600)
			}
		}, "inputs.json"},
		{"an unknown level", func(f *fixture, _, _ map[string]string) {
			f.rewrite(func(r *record) { r.Access.Web = "all" })
		}, "not a choice"},
		{"an unsorted list", func(f *fixture, _, _ map[string]string) {
			f.rewrite(func(r *record) { r.Access.Sites = []string{"b.example", "a.example"} })
		}, "sorted"},
		{"an empty list", func(f *fixture, _, _ map[string]string) {
			f.change(f.recordFile(), `"web": "on"`, `"web": "on", "sites": []`)
		}, "not what Ataniq wrote"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			a := f.new("notes", f.home+"/notes")
			read := func() map[string]string {
				out := map[string]string{}
				for _, n := range []string{"../notes.json", "settings.json", "inputs.json", "instructions.md"} {
					b, err := os.ReadFile(a.State + "/" + n)
					if err != nil {
						t.Fatal(err)
					}
					out[strings.TrimPrefix(n, "../")] = string(b)
				}
				return out
			}
			off := read()
			if _, err := f.open().SetAccess("notes", on); err != nil {
				t.Fatal(err)
			}
			c.change(f, off, read())
			_, err := f.open().Load("notes")
			refused(t, err, `"notes"`)
			_, err = f.open().Renew("notes", f.tools)
			refused(t, err, c.words)
		})
	}
}

// The Ataniq before the access must not run an agent that has one.
func TestAccessAndAnOlderAtaniq(t *testing.T) {
	f := newFixture(t)
	f.new("notes", f.home+"/notes")
	if _, err := f.open().SetAccess("notes", Access{Web: WebOn}); err != nil {
		t.Fatal(err)
	}
	s := f.open()
	s.revision = 2
	if _, err := s.Load("notes"); !errors.Is(err, ErrNewer) {
		t.Errorf("Load says %v", err)
	}
}

// The record has room for the longest folder with the most websites, also while a
// change is under way.
func TestLongestRecord(t *testing.T) {
	f := newFixture(t)
	folder := f.home
	for len(folder) < 3600 {
		folder += "/" + strings.Repeat("&", 200)
	}
	r := chosen("notes", folder, false, f.pin, Access{Web: WebSearch, Sites: manySites(maxSites)})
	_, r, _, err := f.open().write(r, f.tools)
	if err != nil {
		t.Fatal(err)
	}
	for rel, is := range r.Files {
		r.Files[rel] = slices.Concat(is, is, is)
	}
	if n := len(r.sealed().bytes()); n > maxRecordBytes {
		t.Errorf("a record can have %d bytes, and %d are read", n, maxRecordBytes)
	}
}

// A name that the command takes and the proxy never lets work would be a promise
// that the agent cannot keep.
func TestNotPublicIsTheListOfTheProxy(t *testing.T) {
	if want := egressproxy.SpecialEnds(); !slices.Equal(notPublic, want) {
		t.Errorf("the last labels are\n%q, and the proxy has\n%q", notPublic, want)
	}
}
