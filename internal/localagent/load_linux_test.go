package localagent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

func TestFindClient(t *testing.T) {
	program := theClient().Program
	for _, c := range []struct {
		name  string
		setup func(f *fixture)
		words []string // none: the client is accepted
	}{
		{"the program behind a link", func(f *fixture) {}, nil},
		{"the program itself", func(f *fixture) {
			f.write(f.base+"/x/"+program, "\x7fELF a stand-in for the client\n", 0o755)
			f.env["PATH"] = f.base + "/x"
		}, nil},
		{"a file that cannot be run comes first", func(f *fixture) {
			f.write(f.base+"/x/"+program, "text", 0o644)
			f.env["PATH"] = f.base + "/x:" + f.env["PATH"]
		}, nil},
		{"none", func(f *fixture) { f.env["PATH"] = "/nonexistent" }, []string{"no program", "version 2.1.351 or newer"}},
		{"only by a relative folder", func(f *fixture) { f.env["PATH"] = "bin:." }, []string{"no program"}},
		{"a wrapper", func(f *fixture) {
			f.write(f.base+"/x/"+program, "#!/bin/sh\nexec "+f.exe+" \"$@\"\n", 0o755)
			f.env["PATH"] = f.base + "/x:" + f.env["PATH"]
		}, []string{"/x/" + program, "is a script", "#!/bin/sh", "first in your PATH"}},
		{"a link to a wrapper", func(f *fixture) {
			f.write(f.base+"/x/start.js", "#!/usr/bin/env node\n", 0o755)
			f.link(f.base+"/x/start.js", f.base+"/y/"+program)
			f.env["PATH"] = f.base + "/y"
		}, []string{"/y/" + program, "a link to", "/x/start.js", "is a script"}},
		{"a wrapper, and the client in the system's folder", func(f *fixture) {
			f.write(f.base+"/x/"+program, "#!/bin/sh\nexec /opt/other\n", 0o755)
			f.env["PATH"] = f.base + "/x"
			f.link(f.exe, f.usualPlaces()[0])
		}, nil},
		{"none, and the client in the home", func(f *fixture) {
			f.env["PATH"] = "/nonexistent"
			f.write(f.usualPlaces()[0], "\x7fELF newer", 0o755)
			f.link(f.exe, f.usualPlaces()[1])
		}, nil},
		{"a wrapper, and other files elsewhere", func(f *fixture) {
			f.write(f.base+"/x/"+program, "#!/bin/sh\nexec "+f.exe+"\n", 0o755)
			f.env["PATH"] = f.base + "/x"
			f.write(f.usualPlaces()[0], "\x7fELF newer", 0o755)
			f.write(f.usualPlaces()[1], "#!/bin/sh\nexec "+f.exe+"\n", 0o755)
		}, []string{"/x/" + program, "is a script", "first in your PATH", "also looked at ", "/h/.local/share/", "cannot use that either"}},
		{"another version in the PATH, and the client elsewhere", func(f *fixture) {
			f.write(f.base+"/x/"+program, "\x7fELF newer", 0o755)
			f.env["PATH"] = f.base + "/x"
			f.link(f.exe, f.usualPlaces()[0])
		}, []string{"/x/" + program, "does not say which version"}},
		{"no program", func(f *fixture) { f.write(f.exe, "text", 0o755) }, []string{"not a program for Linux"}},
		{"an empty file", func(f *fixture) { f.write(f.exe, "", 0o755) }, []string{"not a program for Linux"}},
		{"an older version", func(f *fixture) {
			f.write(f.base+"/x/2.1.350", "\x7fELF older", 0o755)
			f.link(f.base+"/x/2.1.350", f.base+"/y/"+program)
			f.env["PATH"] = f.base + "/y"
		}, []string{"is version 2.1.350", "needs version 2.1.351 or newer", "Install version 2.1.351 or newer"}},
		{"another tool's starter", func(f *fixture) {
			f.write(f.base+"/x/tool", "\x7fELF tool", 0o755)
			f.link(f.base+"/x/tool", f.base+"/y/"+program)
			f.env["PATH"] = f.base + "/y"
		}, []string{"/x/tool", "may be another program"}},
		{"one changed byte", func(f *fixture) { f.change(f.exe, "stand-in", "stand-on") }, []string{"SHA-256", "version " + testVersion}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.setup(f)
			a, err := f.open().New("notes", "", f.tools)
			if c.words != nil {
				refused(t, err, c.words...)
				if left, _ := os.ReadDir(f.state() + "/clients"); len(left) > 0 {
					t.Errorf("a refused client left %v", left)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(a.Inputs.Sources.AgentInstall + "/bin/" + program)
			if err != nil || sum(got) != f.pin.sha256 {
				t.Errorf("the copy is %q (%v)", got, err)
			}
		})
	}
}

// usualPlaces are the files of client.json as the fixture's store has them.
func (f *fixture) usualPlaces() []string {
	f.t.Helper()
	places := f.open().client.Places
	if len(places) != 2 || !strings.HasPrefix(places[1], "~/") || !strings.HasSuffix(places[1], "/"+versionSlot) {
		f.t.Fatalf("the places are %q", places)
	}
	return []string{places[0], f.home + strings.TrimSuffix(places[1][1:], versionSlot) + f.pin.version}
}

func TestClientFrom(t *testing.T) {
	f := newFixture(t)
	f.env["PATH"] = "/nonexistent"
	place := f.usualPlaces()[1]
	f.link(f.exe, place)
	s := f.open()
	if _, err := s.New("notes", "", f.tools); err != nil {
		t.Fatal(err)
	}
	if want := place + " (a link to " + f.exe + ")"; s.ClientFrom() != want {
		t.Errorf("the client is from %q, want %q", s.ClientFrom(), want)
	}
}

// Load refuses every change of what New wrote.
func TestLoadRefusesChanges(t *testing.T) {
	copied := "clients/" + theClient().Program + "/" + testVersion
	exe := copied + "/bin/" + theClient().Program
	for _, c := range []struct {
		name   string
		change func(f *fixture, at string)
		words  []string
	}{
		{"a byte of the client", func(f *fixture, at string) { f.change(at+exe, "stand-in", "stand-on") }, []string{"copy of the client", "SHA-256"}},
		{"the client can be written", func(f *fixture, at string) { f.chmod(at+exe, 0o755) }, []string{"copy of the client", "permissions"}},
		{"a file beside the client", func(f *fixture, at string) {
			f.chmod(at+copied, 0o755)
			f.write(at+copied+"/more", "", 0o555)
			f.chmod(at+copied, 0o555)
		}, []string{"copy of the client", `"more"`}},
		{"a link for the client", func(f *fixture, at string) {
			f.chmod(at+copied+"/bin", 0o755)
			f.remove(at + exe)
			f.link(f.exe, at+exe)
			f.chmod(at+copied+"/bin", 0o555)
		}, []string{"copy of the client", "not a regular file"}},
		{"no client", func(f *fixture, at string) {
			f.chmod(at+copied, 0o755)
			f.chmod(at+copied+"/bin", 0o755)
			f.remove(at + copied)
		}, []string{"copy of the client"}},
		{"the folder in the record", func(f *fixture, at string) {
			f.change(at+"agents/notes.json", "/ataniq/notes", "/.ssh")
		}, []string{`agent "notes"`, `".ssh"`}},
		{"the digest in the record", func(f *fixture, at string) {
			b, _ := os.ReadFile(at + "agents/notes.json")
			_, rest, _ := strings.Cut(string(b), `"profile_digest": "`)
			f.change(at+"agents/notes.json", rest[:64], strings.Repeat("0", 64))
		}, []string{"another sandbox"}},
		{"a key in the record", func(f *fixture, at string) {
			f.change(at+"agents/notes.json", `"version": 1,`, `"version": 1, "more": 1,`)
		}, []string{"record", "not what Ataniq wrote"}},
		{"half a record", func(f *fixture, at string) { f.write(at+"agents/notes.json", "{", 0o600) }, []string{"record"}},
		{"another agent's record", func(f *fixture, at string) {
			f.change(at+"agents/notes.json", `"name": "notes"`, `"name": "other"`)
		}, []string{"record"}},
		{"a record for others to read", func(f *fixture, at string) { f.chmod(at+"agents/notes.json", 0o644) }, []string{"permissions"}},
		{"the settings", func(f *fixture, at string) { f.change(at+"agents/notes/settings.json", "true", "null") }, []string{"settings.json"}},
		{"the filter", func(f *fixture, at string) { f.write(at+"agents/notes/filter.bpf", "", 0o600) }, []string{"filter.bpf"}},
		{"a source in the inputs", func(f *fixture, at string) {
			f.change(at+"agents/notes/inputs.json", "/agents/notes/skills", "/agents/notes/other")
		}, []string{"inputs.json", "not what Ataniq wrote"}},
		{"a key in the inputs", func(f *fixture, at string) {
			f.change(at+"agents/notes/inputs.json", `"canary": false`, `"canary": false, "network": "open"`)
		}, []string{"start inputs", "network"}},
		{"no inputs", func(f *fixture, at string) { f.remove(at + "agents/notes/inputs.json") }, []string{"start inputs"}},
		{"another state folder", func(f *fixture, at string) {
			if err := os.Rename(f.home+"/.local/state", f.home+"/moved"); err != nil {
				f.t.Fatal(err)
			}
			f.env["XDG_STATE_HOME"] = f.home + "/moved"
		}, []string{"another one now"}},
		{"another pin", func(f *fixture, at string) { f.pin.version = "9.9.10" }, []string{testVersion, "9.9.10"}},
		{"an open state root", func(f *fixture, at string) { f.chmod(at, 0o755) }, []string{"permissions"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.new("notes", "")
			c.change(f, f.state()+"/")
			_, err := f.open().Load("notes")
			refused(t, err, c.words...)
			if errors.Is(err, ErrNoAgent) {
				t.Error("the refusal says there is no agent")
			}
		})
	}
}

// A changed copy is not used for the next agent either.
func TestNewRefusesAChangedCopy(t *testing.T) {
	f := newFixture(t)
	a := f.new("one", "")
	f.change(a.Inputs.Sources.AgentInstall+"/bin/"+theClient().Program, "stand-in", "stand-on")
	_, err := f.open().New("two", "", f.tools)
	refused(t, err, "copy of the client", "chmod -R u+w")
	if got := names(t, f.open()); got != "one" {
		t.Errorf("the agents are %q", got)
	}
}

// One command reads the copy once for all agents, and the next one reads it again.
func TestLoaderReadsTheCopyOnce(t *testing.T) {
	f := newFixture(t)
	f.new("one", "")
	a := f.new("two", "")
	exe := a.Inputs.Sources.AgentInstall + "/bin/" + theClient().Program
	s := f.open()
	load := s.Loader()
	if _, err := load("one"); err != nil {
		t.Fatal(err)
	}
	f.change(exe, "stand-in", "stand-on")
	if got, err := load("two"); err != nil || !reflect.DeepEqual(got, a) {
		t.Errorf("the copy was read again: %+v (%v)", got, err)
	}
	load = s.Loader()
	for _, name := range []string{"one", "two"} {
		_, err := load(name)
		refused(t, err, "copy of the client")
	}
	_, err := s.Load("two")
	refused(t, err, "copy of the client")
}

func TestList(t *testing.T) {
	f := newFixture(t)
	if all, err := f.open().List(); err != nil || all != nil {
		t.Errorf("with no agent the list is %v (%v)", all, err)
	}
	if _, err := os.Lstat(f.home + "/.local"); err == nil {
		t.Error("a list made folders")
	}
	if _, err := f.open().Load("notes"); !errors.Is(err, ErrNoAgent) {
		t.Errorf("Load says %v", err)
	}
	for _, n := range []string{"b", "a", "c"} {
		f.new(n, "")
	}
	f.write(f.state()+"/agents/b.json", "{", 0o600)
	f.write(f.state()+"/agents/Not a name.json", "{", 0o600)
	all, err := f.open().List()
	if err != nil || names(t, f.open()) != "a b c" {
		t.Fatalf("the list is %+v (%v)", all, err)
	}
	if all[0].Problem != nil || all[2].Problem != nil || all[2].Folder != f.home+"/ataniq/c" {
		t.Errorf("the list is %+v", all)
	}
	refused(t, all[1].Problem, "record", `"b"`)
	// Its folder is not known, so no folder is known to be free.
	_, err = f.open().New("d", "", f.tools)
	refused(t, err, `"b"`)
}

// The profile is the one the start makes of the inputs, but for the workspace.
func TestProfileFollowsTheInputs(t *testing.T) {
	f := newFixture(t)
	f.repository("a = 1")
	a := f.new("notes", f.home+"/notes")
	in := a.Inputs
	in.Network, in.AgentEnv = network, a.Env
	in.EgressSocketDir = a.Egress
	binds, err := sandboxstart.BindTable(in, uint32(os.Geteuid()), uint32(os.Getegid()))
	if err != nil {
		t.Fatal(err)
	}
	want := rows(binds)
	if binds, err = a.Profile.Binds(); err != nil {
		t.Fatal(err)
	}
	got := rows(binds)
	tree := profile.TreeInside("notes")
	if !strings.Contains(got[tree], " "+f.home+"/notes ") {
		t.Errorf("the workspace row is %q", got[tree])
	}
	delete(got, tree)
	delete(want, tree)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the rows are %v\nwant %v", got, want)
	}
	theirs, err := sandboxstart.ProfileDigest(in, uint32(os.Geteuid()), uint32(os.Getegid()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("digest %s, the start's own %s", a.ProfileDigest, theirs)
	if a.Profile.EgressSocketDir != a.Egress || a.Egress == "" {
		t.Errorf("the profile binds %q as the folder of the proxy's socket, want %q", a.Profile.EgressSocketDir, a.Egress)
	}
	if !a.Profile.SeccompEnabled() || a.Profile.Network != network {
		t.Error("the profile has no filter or another network")
	}
}

func TestMakeRuntimeFolders(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", "")
	for range 2 {
		if err := a.MakeRuntimeFolders(); err != nil {
			t.Fatal(err)
		}
	}
	if want := f.base + "/r/ataniq/local/leads/notes-lead"; a.Runtime != want {
		t.Errorf("the runtime folder is %s, want %s", a.Runtime, want)
	}
	if want := f.base + "/r/ataniq/egress/notes"; a.Egress != want {
		t.Errorf("the egress folder is %s, want %s", a.Egress, want)
	}
	for _, d := range []string{a.Runtime, a.Egress} {
		if st, err := os.Lstat(d); err != nil || st.Mode() != os.ModeDir|0o700 {
			t.Errorf("%s: %v, %v", d, st, err)
		}
	}
	f.chmod(f.base+"/r/ataniq/egress", 0o755)
	refused(t, a.MakeRuntimeFolders(), "permissions")
	f.remove(f.base + "/r/ataniq/egress")
	f.link(f.home, f.base+"/r/ataniq/egress")
	refused(t, a.MakeRuntimeFolders(), "symbolic link")
	f.chmod(f.base+"/r", 0o755)
	refused(t, a.MakeRuntimeFolders(), "permissions")
}

func TestOpen(t *testing.T) {
	for _, c := range []struct {
		name string
		env  map[string]string
		word string
	}{
		{"no home", map[string]string{"HOME": ""}, "HOME"},
		{"no runtime folder", map[string]string{"XDG_RUNTIME_DIR": ""}, "ordinary login"},
		{"a home that is not there", map[string]string{"HOME": "/nonexistent/home"}, "not this user's own"},
		{"another user's home", map[string]string{"HOME": "/"}, "not this user's own"},
		{"the name of the home inside", map[string]string{"HOME": profile.HomeInside}, "home inside the sandbox"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			_, err := Open(func(name string) string {
				if v, ok := c.env[name]; ok {
					return v
				}
				return f.env[name]
			})
			refused(t, err, c.word)
		})
	}
	// The user's own folders may be links: they are resolved once.
	f := newFixture(t)
	f.mkdir(f.base+"/disk", f.home+"/.local")
	f.link(f.base+"/disk", f.home+"/.local/state")
	a := f.new("notes", "")
	if want := f.base + "/disk/ataniq/local/agents/notes"; a.State != want {
		t.Errorf("the state is %s, want %s", a.State, want)
	}
}

func decode(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// theHook is the one hook that an agent has: it hands the client's questions to the
// network helper, and waits for ten minutes more than the user has to answer.
func theHook(t *testing.T) any {
	t.Helper()
	policy, err := sandboxnet.LookupPolicy(network)
	if err != nil {
		t.Fatal(err)
	}
	seconds := (12*time.Hour + 10*time.Minute).Seconds()
	return map[string]any{"PermissionRequest": []any{map[string]any{"hooks": []any{
		map[string]any{"type": "http", "url": policy.ProxyURL() + "/ask", "timeout": seconds},
	}}}}
}

// The settings are the managed kit's, but for what belongs to Qargi and to a
// lead that nobody sits beside, and for the hook.
func TestSettings(t *testing.T) {
	c := theClient()
	data := c.settings(pinVersion)
	if !bytes.Contains(data, []byte(c.marker())) || c.marker() == "" {
		t.Error("the settings lack their marker")
	}
	if strings.Contains(strings.ToLower(string(data)), "qargi") || bytes.Contains(data, []byte("@")) {
		t.Errorf("the settings name Qargi or keep a slot:\n%s", data)
	}
	kitFile, err := os.ReadFile("../../packs/" + c.Program + "/sandbox/dev/" + pinVersion + "/managed-settings.json")
	if err != nil {
		t.Fatal(err)
	}
	got, kit := decode(t, data), decode(t, kitFile)
	rules, kitRules := got["permissions"].(map[string]any), kit["permissions"].(map[string]any)
	if hooks := got["hooks"]; !reflect.DeepEqual(hooks, theHook(t)) {
		t.Errorf("the hooks are %v", hooks)
	}
	for _, k := range []string{"hooks", "env", "permissions"} {
		delete(got, k)
		delete(kit, k)
	}
	if !reflect.DeepEqual(got, kit) {
		t.Errorf("the switches are %v\nthe kit's are %v", got, kit)
	}
	want := map[string]any{
		"defaultMode":                  "default",
		"disableAutoMode":              kitRules["disableAutoMode"],
		"disableBypassPermissionsMode": kitRules["disableBypassPermissionsMode"],
		// The rest of the kit's list is the client's questions, which the user
		// answers here.
		"deny": kitRules["deny"].([]any)[:3],
	}
	if !reflect.DeepEqual(rules, want) {
		t.Errorf("the permissions are %v, want %v", rules, want)
	}
	for _, off := range []string{"WebFetch", "WebSearch"} {
		if !slices.Contains(rules["deny"].([]any), any(off)) {
			t.Errorf("%s is not off", off)
		}
	}

	// The pin and the variables are the kit's too.
	script, err := os.ReadFile("../../qualification/devlaunch/agent-kit.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(script, []byte("_VERSION="+pinVersion+" ")) || !bytes.Contains(script, []byte("_SHA256="+pinSHA256+" ")) {
		t.Error("the pin is not the kit's")
	}
	for _, v := range c.env() {
		if v.Name != markerName && !bytes.Contains(script, []byte(`"`+v.Name+"="+v.Value+`"`)) {
			t.Errorf("the kit has no %s=%s", v.Name, v.Value)
		}
	}
}

// The provider's terms forbid to restrict the ways to sign in.
func TestSettingsLeaveTheSignInAlone(t *testing.T) {
	c := theClient()
	var keys []string
	var walk func(v any)
	walk = func(v any) {
		if m, ok := v.(map[string]any); ok {
			for k, v := range m {
				keys = append(keys, k)
				walk(v)
			}
		}
	}
	walk(decode(t, c.settings(pinVersion)))
	if len(keys) < 20 {
		t.Fatalf("found only the keys %v", keys)
	}
	for _, k := range keys {
		low := strings.ToLower(k)
		for _, w := range []string{"login", "logout", "auth", "apikey", "api_key", "token", "organization", "orguuid", "credential", "base_url"} {
			if strings.Contains(low, w) {
				t.Errorf("the setting %s is about the sign-in", k)
			}
		}
	}
}
