package profile

import (
	"strings"
	"testing"
)

// userMode is the inputs in the mode of the fixed ordinary user.
func userMode(in Inputs) Inputs {
	in.Identity = IdentityUser
	in.PasswdFile = "/srv/owned/bound/arc-lead/passwd"
	in.GroupFile = "/srv/owned/bound/arc-lead/group"
	return in
}

// The two files, written out. The home is the HOME of the environment and the
// shell its SHELL; no line can come from a host.
const (
	wantPasswd = "root:x:0:0:root:/:/bin/false\nlead:x:1000:1000:lead:/home/lead:/bin/bash\nnobody:x:65534:65534:nobody:/:/bin/false\n"
	wantGroup  = "root:x:0:\nlead:x:1000:\nnobody:x:65534:\n"
)

func TestUserFiles(t *testing.T) {
	passwd, group, ok := IdentityUser.UserFiles()
	if !ok || passwd != wantPasswd || group != wantGroup {
		t.Errorf("the files of the user mode are %q %q %v", passwd, group, ok)
	}
	for _, m := range []IdentityMode{IdentityRoot, IdentityOwner, "", "wheel"} {
		if p, g, ok := m.UserFiles(); ok || p != "" || g != "" {
			t.Errorf("the mode %q has files of its own: %q %q", m, p, g)
		}
	}
	for _, rt := range Runtimes() {
		env := envMap(t, userMode(fixture(rt)))
		line := strings.Split(strings.Split(passwd, "\n")[1], ":")
		if env["USER"] != line[0] || env["LOGNAME"] != line[0] || env["HOME"] != line[5] || env["SHELL"] != line[6] {
			t.Errorf("%s: the environment %q %q %q %q is not the passwd line %q", rt, env["USER"], env["LOGNAME"], env["HOME"], env["SHELL"], line)
		}
	}
}

func TestUserFlags(t *testing.T) {
	f, err := userMode(fixture(firstRuntime)).Flags()
	if err != nil {
		t.Fatal(err)
	}
	want := "--die-with-parent --unshare-all --share-net --unshare-user --uid 1000 --gid 1000 --cap-drop ALL --clearenv"
	if got := strings.Join(f, " "); got != want {
		t.Errorf("user flags = %q\nwant %q", got, want)
	}
}

// The user mode changes the sources of two rows and nothing else of the table.
func TestUserBinds(t *testing.T) {
	for _, rt := range Runtimes() {
		root, user := mustBinds(t, fixture(rt)), mustBinds(t, userMode(fixture(rt)))
		if len(root) != len(user) {
			t.Fatalf("%s: %d rows and %d", rt, len(root), len(user))
		}
		own := map[string]Bind{
			"/etc/passwd": {Kind: KindRoBind, Inside: "/etc/passwd", Source: "/srv/owned/bound/arc-lead/passwd", SourceRole: "passwd"},
			"/etc/group":  {Kind: KindRoBind, Inside: "/etc/group", Source: "/srv/owned/bound/arc-lead/group", SourceRole: "group"},
		}
		for i := range root {
			want := root[i]
			if b, ok := own[want.Inside]; ok {
				want = b
				delete(own, b.Inside)
			}
			if user[i] != want {
				t.Errorf("%s: row %d is %+v, want %+v", rt, i, user[i], want)
			}
		}
		if len(own) != 0 {
			t.Errorf("%s: no row for %v", rt, own)
		}
	}
}

func TestUserRefusals(t *testing.T) {
	rootMode := func(in Inputs) Inputs { return in }
	for _, tt := range []struct {
		name          string
		mode          func(Inputs) Inputs
		mutate        func(*Inputs)
		field, reason string
	}{
		{"an id", userMode, func(in *Inputs) { in.OwnerUID = 1000 }, "identity", "fixed"},
		{"a group id", userMode, func(in *Inputs) { in.OwnerGID = 1000 }, "identity", "fixed"},
		{"a name", userMode, func(in *Inputs) { in.OwnerUser = "someone" }, "identity", "fixed"},
		{"no passwd file", userMode, func(in *Inputs) { in.PasswdFile = "" }, "passwd file", "empty"},
		{"no group file", userMode, func(in *Inputs) { in.GroupFile = "" }, "group file", "empty"},
		{"a relative passwd file", userMode, func(in *Inputs) { in.PasswdFile = "passwd" }, "passwd file", "absolute"},
		{"a passwd file the lead can write", userMode, func(in *Inputs) { in.PasswdFile = in.Layout().Home() + "/passwd" }, "bind /etc/passwd", "lead can write"},
		{"a passwd file in the root mode", rootMode, func(in *Inputs) { in.PasswdFile = "/srv/owned/passwd" }, "passwd file", "host's own"},
		{"a group file in the root mode", rootMode, func(in *Inputs) { in.GroupFile = "/srv/owned/group" }, "group file", "host's own"},
	} {
		in := tt.mode(fixture(firstRuntime))
		tt.mutate(&in)
		ref := refusalOf(t, in.Validate())
		if ref.Field != tt.field || !strings.Contains(ref.Reason, tt.reason) {
			t.Errorf("%s: refused at %q with %q, want %q with %q", tt.name, ref.Field, ref.Reason, tt.field, tt.reason)
		}
	}
}

const goldenUser = "2ac10fc455937d5ceb7a8c6758df18271e8f46d86bec1aac4e4c6c82a8bbec15"

func TestUserDigest(t *testing.T) {
	in := userMode(fixture(firstRuntime))
	base := mustDigest(t, in)
	if base != goldenUser {
		t.Errorf("digest = %s\nwant %s", base, goldenUser)
	}
	// Host data, the places of the two files included, is not in it.
	if other := mustDigest(t, userMode(otherHost(firstRuntime))); other != base {
		t.Errorf("two hosts, two digests: %s and %s", base, other)
	}
	moved := in
	moved.PasswdFile, moved.GroupFile = "/run/other/passwd", "/run/other/group"
	if mustDigest(t, moved) != base {
		t.Error("the place of the files changes the digest")
	}
	// The mode, its ids, its name and both files are.
	owner := fixture(firstRuntime)
	owner.Identity, owner.OwnerUID, owner.OwnerGID, owner.OwnerUser = IdentityOwner, UserUID, UserGID, UserName
	if d := mustDigest(t, owner); d == base || d == goldenFirst {
		t.Error("the owner mode with the same ids and name has the digest of another mode")
	}
	if base == goldenFirst {
		t.Error("the mode does not change the digest")
	}
	enc := string(in.definition().encode())
	if !strings.Contains(enc, wantPasswd) || !strings.HasSuffix(enc, wantGroup) {
		t.Error("the encoding does not hold the two files")
	}
	for name, mutate := range map[string]func(*definition){
		"uid":         func(d *definition) { d.Flags = flagSet("1001", "1000") },
		"gid":         func(d *definition) { d.Flags = flagSet("1000", "1001") },
		"passwd file": func(d *definition) { d.Passwd += "x:x:1:1::/:/bin/sh\n" },
		"group file":  func(d *definition) { d.Group += "x:x:1:\n" },
		"boundary":    func(d *definition) { d.Passwd, d.Group = d.Passwd+d.Group[:1], d.Group[1:] },
		"user name": func(d *definition) {
			for i := range d.EnvValues {
				if d.EnvValues[i].Name == EnvUser {
					d.EnvValues[i].Value = "other"
				}
			}
		},
	} {
		d := in.definition()
		mutate(&d)
		if d.digest() == base {
			t.Errorf("another %s keeps the digest", name)
		}
	}
	// The other modes have no such field: their encoding ends as before.
	d := fixture(firstRuntime).definition()
	d.Passwd, d.Group = "x", "y"
	if d.digest() != goldenFirst {
		t.Error("the files are encoded for the root mode")
	}
}
