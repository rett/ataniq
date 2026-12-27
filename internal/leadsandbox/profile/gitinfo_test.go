package profile

import (
	"slices"
	"strings"
	"testing"
)

const sampleGitInfo = "/srv/owned/git-info/arc-lead"

// gitInfoMode is the user mode with the info folder from the system's folder.
func gitInfoMode(in Inputs) Inputs {
	in = userMode(in)
	in.ExtraPlaceholders = nil
	in.GitInfoDir = sampleGitInfo
	return in
}

// The folder changes the source and the role of one row and nothing else: the
// row keeps its place, its kind and its flags.
func TestGitInfoBinds(t *testing.T) {
	for _, rt := range Runtimes() {
		in := gitInfoMode(fixture(rt))
		plain := in
		plain.GitInfoDir = ""
		want, got := mustBinds(t, plain), mustBinds(t, in)
		i := slices.IndexFunc(want, func(b Bind) bool { return b.Inside == TreeInside(in.Project)+"/.git/info" })
		if i < 0 || want[i].SourceRole != RoleGitMeta || want[i].Kind != KindRoBind {
			t.Fatalf("%s: the row without the folder is not the copy's: %d", rt, i)
		}
		want[i].Source, want[i].SourceRole = sampleGitInfo, "git-info"
		if !slices.Equal(got, want) {
			t.Errorf("%s: the table is\n%+v\nwant\n%+v", rt, got, want)
		}
	}
}

// The digest tells a profile with the folder from one without it, and does not
// depend on where the folder is.
func TestGitInfoDigest(t *testing.T) {
	in := gitInfoMode(fixture(firstRuntime))
	plain, moved := in, in
	plain.GitInfoDir, moved.GitInfoDir = "", "/etc/other/git-info"
	if mustDigest(t, in) == mustDigest(t, plain) {
		t.Error("the folder does not change the digest")
	}
	if mustDigest(t, in) != mustDigest(t, moved) {
		t.Error("the place of the folder changes the digest")
	}
}

func TestGitInfoRefusals(t *testing.T) {
	for _, tt := range []struct {
		name          string
		mutate        func(*Inputs)
		field, reason string
	}{
		{"the root mode", func(in *Inputs) { *in = fixture(firstRuntime); in.GitInfoDir = sampleGitInfo }, "git info folder", "only \"user\""},
		{"a relative folder", func(in *Inputs) { in.GitInfoDir = "git-info" }, "git info folder", "absolute"},
		{"the root folder", func(in *Inputs) { in.GitInfoDir = "/" }, "git info folder", "file system root"},
		{"a folder in the state root", func(in *Inputs) { in.GitInfoDir = in.StateRoot + "/git-info" }, "git info folder", "outside the state root"},
		{"a folder the lead can write", func(in *Inputs) { in.GitInfoDir = in.Layout().Tree() + "/.git/info" }, "git info folder", "outside the state root"},
		{"a folder above the state root", func(in *Inputs) { in.GitInfoDir = "/srv" }, "git info folder", "not above it"},
		{"extra placeholders beside it", func(in *Inputs) {
			in.ExtraPlaceholders = []Placeholder{{Rel: ".envrc", Source: "/srv/owned/envrc"}}
		}, "git info folder", "extra placeholders"},
	} {
		in := gitInfoMode(fixture(firstRuntime))
		tt.mutate(&in)
		ref := refusalOf(t, in.Validate())
		if ref.Field != tt.field || !strings.Contains(ref.Reason, tt.reason) {
			t.Errorf("%s: refused at %q with %q, want %q with %q", tt.name, ref.Field, ref.Reason, tt.field, tt.reason)
		}
	}
}
