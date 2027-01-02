package localagent

import (
	"errors"
	"maps"
	"os"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/mountpoints"
)

// release is the agent that a release made. Its files in testdata have @BASE@ for
// the test's folder. So the digest of the inputs and the seal, which depend on it,
// are filled in here.
type release struct {
	name     string
	revision int
	access   Access
}

var (
	release0023 = release{"0.0.23", 2, Access{}}
	release0024 = release{"0.0.24", 3, Access{Web: WebSearch, Sites: []string{"example.org"}}}
)

// put makes the release's agent "notes". It gives its files, by their path below
// the agent's State, and the record.
func (f *fixture) put(rel release) (a Agent, files map[string]string, r record) {
	t := f.t
	t.Helper()
	a = f.new("notes", f.home+"/notes") // for the folders and the client's copy
	read := func(name string) string {
		b, err := os.ReadFile("testdata/agent-" + rel.name + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "@BASE@", f.base)
	}
	filter, err := filterBytes()
	if err != nil {
		t.Fatal(err)
	}
	inputs := read("inputs.json")
	files = map[string]string{
		"inputs.json": inputs, "settings.json": read("settings.json"), "instructions.md": read("instructions.md"),
		"git/config": read("gitconfig"), "filter.bpf": string(filter),
	}
	for name, data := range files {
		f.write(a.State+"/"+name, data, 0o600)
	}
	unsealed := strings.Replace(read("record.json"), "@INPUTS@", sum([]byte(inputs)), 1)
	seal := sum([]byte(strings.Replace(unsealed, ",\n  \"seal\": \"@SEAL@\"", "", 1)))
	f.write(f.recordFile(), strings.Replace(unsealed, "@SEAL@", seal, 1), 0o600)
	r, err = f.open().readRecordOf("notes")
	if err != nil || r.Revision != rel.revision {
		t.Fatalf("the record is %+v (%v)", r, err)
	}
	return a, files, r
}

// insert puts more behind the one place in the file that has the text after.
func (f *fixture) insert(files map[string]string, name, after, more string) {
	f.t.Helper()
	if strings.Count(files[name], after) != 1 {
		f.t.Fatalf("%s is %s", name, files[name])
	}
	files[name] = strings.Replace(files[name], after, after+more, 1)
}

// brought is the files of a release after an update, which changes nothing else: the
// settings get the hook, and the inputs follow.
func (f *fixture) brought(files map[string]string) map[string]string {
	f.t.Helper()
	out := maps.Clone(files)
	f.insert(out, "settings.json", `    "DISABLE_UPDATES": "1"`+"\n  },\n", `  "hooks": {
    "PermissionRequest": [
      {
        "hooks": [
          {
            "timeout": 43800,
            "type": "http",
            "url": "http://127.0.0.1:21443/ask"
          }
        ]
      }
    ]
  },
`)
	out["inputs.json"] = strings.Replace(out["inputs.json"], sum([]byte(files["settings.json"])), sum([]byte(out["settings.json"])), 1)
	f.insert(out, "inputs.json", `    "`+f.home+`/.gnupg",`+"\n", `    "`+f.state()+`/keys",`+"\n")
	return out
}

func TestAgentOfRelease0023(t *testing.T) { testRelease(t, release0023) }
func TestAgentOfRelease0024(t *testing.T) { testRelease(t, release0024) }

func testRelease(t *testing.T, rel release) {
	f := newFixture(t)
	a, files, _ := f.put(rel)
	got, err := f.open().Load("notes")
	if !errors.Is(err, ErrOutdated) || got.Folder != a.Folder || !got.Access.equal(rel.access) {
		t.Fatalf("loaded %+v (%v)", got, err)
	}
	if got, err = f.open().Renew("notes", f.tools); err != nil {
		t.Fatal(err)
	}
	other := newFixture(t)
	other.new("notes", other.home+"/notes")
	made, err := other.open().SetAccess("notes", rel.access)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Access.equal(rel.access) || got.SignIn != Subscription || got.ProfileDigest != made.ProfileDigest {
		t.Errorf("the access is %+v, the sign-in %q and the digest %s, and that of a new agent %s", got.Access, got.SignIn, got.ProfileDigest, made.ProfileDigest)
	}
	for name, want := range f.brought(files) {
		if b, err := os.ReadFile(a.State + "/" + name); err != nil || string(b) != want {
			t.Errorf("%s is %q (%v), want %q", name, b, err, want)
		}
	}
	if loaded, err := f.open().Load("notes"); err != nil || !reflect.DeepEqual(loaded, got) {
		t.Errorf("loaded %+v (%v)", loaded, err)
	}

	// The steps of a start.
	if err := errors.Join(got.CheckFolder(), got.MakeRuntimeFolders(),
		mountpoints.Prepare(got.Profile, mountpoints.PrepareOptions{NoLeadHasRun: true}), got.CheckFolder()); err != nil {
		t.Error(err)
	}
	if rep, err := mountpoints.Check(got.Profile); err != nil || !rep.OK() {
		t.Errorf("the mount points: %v, %v", err, rep.Err())
	}
}

// An update mends no file of a release that was changed, and changes nothing then.
func TestChangedAgentOfARelease(t *testing.T) {
	for _, rel := range []release{release0023, release0024} {
		for name, change := range map[string][2]string{
			"settings.json":   {`"allowManagedHooksOnly": true`, `"allowManagedHooksOnly": null`},
			"inputs.json":     {"/skills", "/others"},
			"instructions.md": {"Ataniq", "Nobody"},
			"git/config":      {"notes@", "other@"},
			"filter.bpf":      {"\x00", "\x01"},
		} {
			f := newFixture(t)
			a, _, _ := f.put(rel)
			f.change(a.State+"/"+name, change[0], change[1])
			before := f.everything(f.home)
			_, err := f.open().Renew("notes", f.tools)
			refused(t, err, name, "not what Ataniq wrote")
			_, err = f.open().SetKey("notes", testKey)
			refused(t, err, name, "not what Ataniq wrote", "the sign-in of the agent")
			same(t, rel.name+" with another "+name, f.everything(f.home), before)
		}
	}
}
