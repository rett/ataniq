package localagent

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/mountpoints"
)

// TestAgentOfRelease0023 takes the agent that the release 0.0.23 made. Its files
// in testdata have @BASE@ for the test's folder. So the digest of the inputs and
// the seal, which depend on it, are filled in here.
func TestAgentOfRelease0023(t *testing.T) {
	f := newFixture(t)
	a := f.new("notes", f.home+"/notes") // for the folders and the client's copy
	read := func(name string) string {
		b, err := os.ReadFile("testdata/agent-0.0.23/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "@BASE@", f.base)
	}
	filter, err := filterBytes()
	if err != nil {
		t.Fatal(err)
	}
	inputs, settings := read("inputs.json"), read("settings.json")
	files := map[string]string{
		"inputs.json": inputs, "settings.json": settings, "instructions.md": read("instructions.md"),
		"git/config": read("gitconfig"), "filter.bpf": string(filter),
	}
	for rel, data := range files {
		f.write(a.State+"/"+rel, data, 0o600)
	}
	unsealed := strings.Replace(read("record.json"), "@INPUTS@", sum([]byte(inputs)), 1)
	seal := sum([]byte(strings.Replace(unsealed, ",\n  \"seal\": \"@SEAL@\"", "", 1)))
	f.write(f.recordFile(), strings.Replace(unsealed, "@SEAL@", seal, 1), 0o600)
	record, err := f.open().readRecordOf("notes")
	if err != nil || record.Revision != 2 {
		t.Fatalf("the record is %+v (%v)", record, err)
	}

	got, err := f.open().Load("notes")
	if !errors.Is(err, ErrOutdated) || got.Folder != a.Folder || !got.Access.equal(Access{}) {
		t.Fatalf("loaded %+v (%v)", got, err)
	}
	if got, err = f.open().Renew("notes", f.tools); err != nil {
		t.Fatal(err)
	}
	if !got.Access.equal(Access{}) || got.ProfileDigest != record.ProfileDigest {
		t.Errorf("the access is %+v and the digest %s, was %s", got.Access, got.ProfileDigest, record.ProfileDigest)
	}
	for rel, want := range files {
		if b, err := os.ReadFile(a.State + "/" + rel); err != nil || string(b) != want {
			t.Errorf("%s is %q (%v), was %q", rel, b, err, want)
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
