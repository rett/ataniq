package profile

import (
	"slices"
	"strings"
	"testing"
)

// userMode is the inputs in the mode of the fixed ordinary user.
func userMode(in Inputs) Inputs {
	in.Identity = IdentityUser
	in.PasswdFile = "/srv/owned/bound/arc-lead/passwd"
	in.GroupFile = "/srv/owned/bound/arc-lead/group"
	if _, _, ok := ManagedPlaces(in.Runtime, IdentityUser); ok {
		in.EmptyInstruction = "/srv/owned/bound/arc-lead/empty-instructions"
		in.EmptySkills = "/srv/owned/bound/arc-lead/empty-skills"
	}
	in.MachineIDFile = "/srv/owned/bound/arc-lead/machine-id"
	in.EmptyMnt = "/srv/owned/bound/arc-lead/empty-mnt"
	return in
}

// The places on the read-only root, for the user mode of a runtime whose
// managed settings have a default path, and for nothing else.
func TestManagedPlaces(t *testing.T) {
	n := 0
	for _, rt := range append(Runtimes(), "", "other") {
		instruction, skills := ManagedInstructionInside(rt), ManagedSkillsInside(rt)
		want := ManagedSettingsDefaultInside(rt) != ""
		if (instruction != "") != want || (skills != "") != want {
			t.Errorf("%q: the places are %q and %q", rt, instruction, skills)
		}
		for _, m := range []IdentityMode{IdentityRoot, IdentityOwner, IdentityUser, ""} {
			i, s, ok := ManagedPlaces(rt, m)
			switch {
			case ok != (want && m == IdentityUser):
				t.Errorf("%q in the mode %q: ok is %v", rt, m, ok)
			case ok && (i != instruction || s != skills), !ok && (i != "" || s != ""):
				t.Errorf("%q in the mode %q: the places are %q and %q", rt, m, i, s)
			case ok:
				n++
			}
		}
	}
	if n != 1 {
		t.Errorf("%d runtimes have the places, want one", n)
	}
	dir := strings.TrimSuffix(ManagedSettingsDefaultInside(firstRuntime), "/managed-settings.json")
	if got, want := ManagedInstructionInside(firstRuntime), dir+"/"+firstRuntime.InstructionFileName(); got != want {
		t.Errorf("the instruction file is at %q, want %q", got, want)
	}
	if got, want := ManagedSkillsInside(firstRuntime), dir+"/"+firstRuntime.ConfigDirName()+"/skills"; got != want {
		t.Errorf("the skills are at %q, want %q", got, want)
	}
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

// The user mode changes the sources of the passwd and the group row. For a
// runtime with managed places it also binds the instruction file and the skills
// there, right after the managed settings and outside every folder the lead can
// write, and an empty file and an empty folder at their places in the config
// folder. The four places of UserPlaces come last, before the root is made
// read-only. Nothing else of the table changes.
func TestUserBinds(t *testing.T) {
	for _, rt := range Runtimes() {
		in := userMode(fixture(rt))
		root, user := mustBinds(t, fixture(rt)), mustBinds(t, in)
		if instruction, skills, ok := ManagedPlaces(rt, IdentityUser); ok {
			i := 0
			for user[i].SourceRole != RoleManagedSettings {
				i++
			}
			want := []Bind{
				{Kind: KindRoBind, Inside: skills, Source: in.LeadSkills, SourceRole: "skills", IsDir: true},
				{Kind: KindRoBind, Inside: instruction, Source: in.InstructionFile, SourceRole: "instructions"},
			}
			if !slices.Equal(user[i+1:i+3], want) {
				t.Errorf("%s: after the managed settings come %+v, want %+v", rt, user[i+1:i+3], want)
			}
			user = slices.Delete(slices.Clone(user), i+1, i+3)
			for j, b := range root {
				switch b.Inside {
				case SkillsInside(rt):
					root[j].Source, root[j].SourceRole = in.EmptySkills, "empty-skills"
				case InstructionInside(rt):
					root[j].Source, root[j].SourceRole = in.EmptyInstruction, "empty-instructions"
				}
			}
		}
		places := []Bind{
			{Kind: KindRoBind, Inside: "/etc/machine-id", Source: "/srv/owned/bound/arc-lead/machine-id", SourceRole: "machine-id"},
			{Kind: KindRoBind, Inside: "/mnt", Source: "/srv/owned/bound/arc-lead/empty-mnt", SourceRole: "empty-mnt", IsDir: true},
			{Kind: KindTmpfs, Inside: "/var/tmp", IsDir: true},
			{Kind: KindTmpfs, Inside: "/run/lock", IsDir: true},
		}
		last := len(user) - 1
		if got := user[last-len(places) : last]; !slices.Equal(got, places) {
			t.Errorf("%s: before the last row come %+v, want %+v", rt, got, places)
		}
		user = slices.Delete(slices.Clone(user), last-len(places), last)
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
		{"no empty instruction file", userMode, func(in *Inputs) { in.EmptyInstruction = "" }, "empty instruction file", "empty"},
		{"no empty skills folder", userMode, func(in *Inputs) { in.EmptySkills = "" }, "empty skills folder", "empty"},
		{"a relative empty skills folder", userMode, func(in *Inputs) { in.EmptySkills = "skills" }, "empty skills folder", "absolute"},
		{"an empty skills folder the lead can write", userMode, func(in *Inputs) { in.EmptySkills = in.Layout().Home() + "/none" }, "bind " + SkillsInside(firstRuntime), "lead can write"},
		{"an instruction file the lead can write", userMode, func(in *Inputs) { in.InstructionFile = in.Layout().Home() + "/mine" }, "bind " + ManagedInstructionInside(firstRuntime), "lead can write"},
		{"an empty instruction file in the root mode", rootMode, func(in *Inputs) { in.EmptyInstruction = "/srv/owned/none" }, "empty instruction file", "lead's own"},
		{"an empty skills folder in the root mode", rootMode, func(in *Inputs) { in.EmptySkills = "/srv/owned/none" }, "empty skills folder", "lead's own"},
		{"an empty instruction file for a runtime without the places", func(in Inputs) Inputs { return userMode(fixture(firstRuntime.Other())) },
			func(in *Inputs) { in.EmptyInstruction = "/srv/owned/none" }, "empty instruction file", "lead's own"},
		{"a passwd file in the root mode", rootMode, func(in *Inputs) { in.PasswdFile = "/srv/owned/passwd" }, "passwd file", "host's own"},
		{"no machine id file", userMode, func(in *Inputs) { in.MachineIDFile = "" }, "machine id file", "empty"},
		{"no empty mnt folder", userMode, func(in *Inputs) { in.EmptyMnt = "" }, "empty mnt folder", "empty"},
		{"a relative machine id file", userMode, func(in *Inputs) { in.MachineIDFile = "machine-id" }, "machine id file", "absolute"},
		{"a machine id file the lead can write", userMode, func(in *Inputs) { in.MachineIDFile = in.Layout().Home() + "/id" }, "bind /etc/machine-id", "lead can write"},
		{"an empty mnt folder the lead can write", userMode, func(in *Inputs) { in.EmptyMnt = in.Layout().Home() + "/none" }, "bind /mnt", "lead can write"},
		{"a machine id file in the root mode", rootMode, func(in *Inputs) { in.MachineIDFile = "/srv/owned/machine-id" }, "machine id file", "does not show it"},
		{"an empty mnt folder in the root mode", rootMode, func(in *Inputs) { in.EmptyMnt = "/srv/owned/none" }, "empty mnt folder", "does not show it"},
		{"records in a temporary place", userMode, func(in *Inputs) { in.QargiRecordsInside = "/var/tmp/records" }, "bind /var/tmp/records", "before its parent"},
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

// The records are the one read-write place the inputs choose. In the user mode
// it may not hold one of the two temporary folders: bubblewrap would make the
// mount point on the host, in the records folder. A folder beside them is as good
// as any other. In the other direction, the records never lie below a place of the
// mode. A mode without the two folders takes /var and /run as before.
func TestRecordsAndTheTemporaryFolders(t *testing.T) {
	records := func(mode func(Inputs) Inputs, rt Runtime, inside string) error {
		in := mode(fixture(rt))
		in.QargiRecordsInside = inside
		_, err := in.Binds()
		return err
	}
	rootMode := func(in Inputs) Inputs { return in }
	for _, rt := range Runtimes() {
		for _, tt := range []struct{ inside, field, reason string }{
			{"/var", "Qargi records inside path", "sources.qargi_records_inside must not be /var: the sandbox has a tmpfs at /var/tmp"},
			{"/run", "Qargi records inside path", "sources.qargi_records_inside must not be /run: the sandbox has a tmpfs at /run/lock"},
			{"/var/tmp", "Qargi records inside path", "sources.qargi_records_inside must not be /var/tmp: the sandbox has a tmpfs at /var/tmp"},
			{"/var/tmp/q", "bind /var/tmp/q", "is bound before its parent /var/tmp"},
			{"/run/lock/q", "bind /run/lock/q", "is bound before its parent /run/lock"},
			{"/mnt/q", "bind /mnt/q", "is bound before its parent /mnt"},
		} {
			err := records(userMode, rt, tt.inside)
			if err == nil {
				t.Errorf("%s: the records at %s are accepted", rt, tt.inside)
				continue
			}
			if ref := refusalOf(t, err); ref.Field != tt.field || ref.Reason != tt.reason {
				t.Errorf("%s, records at %s: refusal = {%q, %q}, want {%q, %q}", rt, tt.inside, ref.Field, ref.Reason, tt.field, tt.reason)
			}
		}
		for _, inside := range []string{"/var/lib/q", "/run/q", "/var/tmpq"} {
			if err := records(userMode, rt, inside); err != nil {
				t.Errorf("%s, records at %s: %v", rt, inside, err)
			}
		}
		for _, inside := range []string{"/var", "/run"} {
			if err := records(rootMode, rt, inside); err != nil {
				t.Errorf("%s, root mode, records at %s: %v", rt, inside, err)
			}
		}
	}
}

// place is the row of the definition with the source role.
func place(d *definition, role string) *Bind {
	i := slices.IndexFunc(d.Binds, func(b Bind) bool { return b.SourceRole == role })
	return &d.Binds[i]
}

const goldenUser = "17d85f8f8fc7f47697f301e8206b8d34ebd76a329e495bf390a5af96d82d0588"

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
	moved.EmptyInstruction, moved.EmptySkills = "/run/other/no-file", "/run/other/no-skills"
	moved.MachineIDFile, moved.EmptyMnt = "/run/other/machine-id", "/run/other/no-mnt"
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
	if !strings.Contains(enc, wantPasswd) || !strings.HasSuffix(enc, wantGroup+"\x18ataniq-lead-machine-id/1") {
		t.Error("the encoding does not hold the two files and the rule of the machine id")
	}
	for name, mutate := range map[string]func(*definition){
		"uid":               func(d *definition) { d.Flags = flagSet("1001", "1000") },
		"gid":               func(d *definition) { d.Flags = flagSet("1000", "1001") },
		"passwd file":       func(d *definition) { d.Passwd += "x:x:1:1::/:/bin/sh\n" },
		"group file":        func(d *definition) { d.Group += "x:x:1:\n" },
		"machine id rule":   func(d *definition) { d.MachineIDRule = "ataniq-lead-machine-id/2" },
		"machine id row":    func(d *definition) { place(d, RoleMachineID).SourceRole = RoleHost },
		"mnt row":           func(d *definition) { place(d, RoleEmptyMnt).SourceRole = RoleHost },
		"boundary":          func(d *definition) { d.Passwd, d.Group = d.Passwd+d.Group[:1], d.Group[1:] },
		"instruction place": func(d *definition) { place(d, RoleInstructions).Inside = InstructionInside(firstRuntime) },
		"skills place":      func(d *definition) { place(d, RoleSkills).Inside = SkillsInside(firstRuntime) },
		"cover": func(d *definition) {
			place(d, RoleEmptyInstructions).SourceRole = RoleInstructions
		},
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
	d.Passwd, d.Group, d.MachineIDRule = "x", "y", "z"
	if d.digest() != goldenFirst {
		t.Error("the files are encoded for the root mode")
	}
}
