package assert

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

// Assertion 2 checks the five capability sets and no-new-privs in every
// identity mode: a set that is not zero, or a NoNewPrivs that is not 1, fails,
// and a line that cannot be read is not-checked, as a missing id line is.
func TestCapabilitiesEveryMode(t *testing.T) {
	type line struct{ name, good string }
	caps := []line{
		{"CapInh", "0000000000000000"},
		{"CapPrm", "0000000000000000"},
		{"CapEff", "0000000000000000"},
		{"CapBnd", "0000000000000000"},
		{"CapAmb", "0000000000000000"},
		{"NoNewPrivs", "1"},
	}
	// capBlock renders the six lines, with one value replaced or one line dropped.
	capBlock := func(set map[string]string, drop string) string {
		var b strings.Builder
		for _, l := range caps {
			if l.name == drop {
				continue
			}
			v := l.good
			if s, ok := set[l.name]; ok {
				v = s
			}
			fmt.Fprintf(&b, "%s:\t%s\n", l.name, v)
		}
		return b.String()
	}
	// The default (root) mode judges assertion 2 by its environment and these
	// lines alone, so a wrong or missing line shows there.
	for _, l := range caps {
		bad := "0000000000000001"
		if l.name == "NoNewPrivs" {
			bad = "0"
		}
		t.Run(l.name+" not zero", func(t *testing.T) {
			s := testSpec(profile.Runtimes()[0])
			f := goodSystem(s)
			f.setFile(procStatus, "Name:\tprobe\n"+capBlock(map[string]string{l.name: bad}, "")+"Seccomp:\t0\n")
			want(t, RunInside(s, f), 2, StatusFailed, l.name)
		})
		t.Run(l.name+" missing", func(t *testing.T) {
			s := testSpec(profile.Runtimes()[0])
			f := goodSystem(s)
			f.setFile(procStatus, "Name:\tprobe\n"+capBlock(nil, l.name)+"Seccomp:\t0\n")
			want(t, RunInside(s, f), 2, StatusNotChecked, "no "+l.name+" line")
		})
	}
	// The status that cannot be read at all is one not-checked question.
	t.Run("no status", func(t *testing.T) {
		s := testSpec(profile.Runtimes()[0])
		f := goodSystem(s)
		f.readErr[procStatus] = syscall.EACCES
		want(t, RunInside(s, f), 2, StatusNotChecked, procStatus)
	})
	// The user mode checks the capability sets too, beside the ids and files.
	t.Run("user mode, a capability set is not zero", func(t *testing.T) {
		s := userSpec()
		f := goodSystem(s)
		f.setFile(procStatus, "Name:\tprobe\nUid:\t1000\t1000\t1000\t1000\nGid:\t1000\t1000\t1000\t1000\n"+
			capBlock(map[string]string{"CapBnd": "0000003fffffffff"}, "")+"Seccomp:\t0\n")
		want(t, RunInside(s, f), 2, StatusFailed, "CapBnd")
	})
}

// testMachineID is a made-up id in the form of one made for a lead.
const testMachineID = "0123456789ab4cde8f0123456789abcd"

// testRecords is where the samples of the user mode have the Qargi records.
const testRecords = "/ataniq/records"

// userSpec is testSpec for the mode of the fixed ordinary user.
func userSpec() Spec {
	s := testSpec(profile.Runtimes()[0])
	s.Identity = profile.IdentityUser
	s.ManagedInstructions, s.ManagedSkills, _ = profile.ManagedPlaces(s.Runtime, s.Identity)
	s.MachineID = testMachineID
	s.QargiRecords = testRecords
	return s
}

// Assertion 2 in the user mode: the environment, the ids and the two files.
func TestUserModeInside(t *testing.T) {
	status := func(uid, gid string) string { return "Name:\tprobe\nUid:\t" + uid + "\nGid:\t" + gid + "\n" }
	const good = "1000\t1000\t1000\t1000"
	const passwd, group = "/etc/passwd", "/etc/group"
	for _, tt := range []struct {
		name   string
		mutate func(f *fakeSys)
		status Status
		detail string
	}{
		{"as the profile says", func(f *fakeSys) {}, StatusOK, "uid 1000 and gid 1000"},
		{"uid 0", func(f *fakeSys) { f.setFile(procStatus, status("0\t0\t0\t0", good)) }, StatusFailed, `Uid: is "0 0 0 0"`},
		{"a saved uid 0", func(f *fakeSys) { f.setFile(procStatus, status("1000\t1000\t0\t1000", good)) }, StatusFailed, "Uid:"},
		{"another gid", func(f *fakeSys) { f.setFile(procStatus, status(good, "1001\t1001\t1001\t1001")) }, StatusFailed, "Gid:"},
		{"no Uid line", func(f *fakeSys) { f.setFile(procStatus, "Name:\tprobe\nGid:\t"+good+"\n") }, StatusNotChecked, "no Uid: line"},
		{"no status", func(f *fakeSys) { f.readErr[procStatus] = syscall.EACCES }, StatusNotChecked, procStatus},
		{"the host's passwd file", func(f *fakeSys) { f.setFile(passwd, "someone:x:1000:1000::/srv/someone:/bin/sh\n") }, StatusFailed, `"/etc/passwd" is not the sandbox's own`},
		{"one more line in the group file", func(f *fakeSys) { f.setFile(group, string(f.nodes[group].data)+"x:x:1:\n") }, StatusFailed, `"/etc/group" is not the sandbox's own`},
		{"no group file", func(f *fakeSys) { delete(f.nodes, group) }, StatusFailed, `"/etc/group" cannot be read`},
		{"a writable passwd file", func(f *fakeSys) { f.writable[passwd] = true }, StatusFailed, `"/etc/passwd" is writable`},
		{"a passwd file on a writable mount", func(f *fakeSys) {
			for i := range f.mounts {
				if f.mounts[i].Point == passwd {
					f.mounts[i].Options = "rw,relatime"
				}
			}
		}, StatusFailed, `"/etc/passwd" is on a writable mount`},
		{"a changed environment", func(f *fakeSys) { f.env = append(f.env, "X=1") }, StatusFailed, "unexpected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := userSpec()
			f := goodSystem(s)
			tt.mutate(f)
			want(t, RunInside(s, f), 2, tt.status, tt.detail)
		})
	}
	// Another mode is judged by its environment and by the capability sets and
	// no-new-privs, never by its ids or the two files.
	s := testSpec(profile.Runtimes()[0])
	want(t, RunInside(s, goodSystem(s)), 2, StatusOK, "the environment equals the allowlist of 3 variables")
	if d := find(t, RunInside(s, goodSystem(s)), 2).Detail; strings.Contains(d, "uid") {
		t.Errorf("the detail of another mode names an id: %q", d)
	}
}

func TestSpecNamesTheUserModeOnly(t *testing.T) {
	h := HostFacts{
		HolderPaths: []string{"/run/example/holder.sock"}, LoopbackTCP: "127.0.0.1:40123",
		AbstractSocket: "example-canary-1", ProviderHost: "api.example.org", ManagedMarker: "m",
	}
	spec := func(in profile.Inputs) (Spec, []byte) {
		t.Helper()
		s, err := NewSpec(in, []profile.EnvVar{{Name: "PWD", Value: "/work/ataniq"}}, h)
		if err != nil {
			t.Fatal(err)
		}
		data, err := EncodeSpec(s)
		if err != nil {
			t.Fatal(err)
		}
		return s, data
	}
	if s, data := spec(profileInputs(profile.Runtimes()[0])); s.Identity != "" || bytes.Contains(data, []byte(`"identity"`)) ||
		s.ManagedInstructions != "" || s.ManagedSkills != "" || s.MachineID != "" || bytes.Contains(data, []byte(`"machine_id"`)) || bytes.Contains(data, []byte(`"managed_instructions"`)) || bytes.Contains(data, []byte(`"managed_skills"`)) {
		t.Errorf("the spec of the root mode names an identity or a managed place: %q %q %q", s.Identity, s.ManagedInstructions, s.ManagedSkills)
	}
	if s, data := spec(profileInputs(profile.Runtimes()[0])); s.QargiRecords != "" || bytes.Contains(data, []byte(`"qargi_records"`)) {
		t.Errorf("the spec of the root mode names the records at %q", s.QargiRecords)
	}
	in := profileInputs(profile.Runtimes()[0])
	in.Identity, in.PasswdFile, in.GroupFile = profile.IdentityUser, "/srv/owned/bound/passwd", "/srv/owned/bound/group"
	in.EmptyInstruction, in.EmptySkills = "/srv/owned/bound/empty-instructions", "/srv/owned/bound/empty-skills"
	in.MachineIDFile, in.EmptyMnt = "/srv/owned/bound/machine-id", "/srv/owned/bound/empty-mnt"
	h.MachineID = testMachineID
	s, data := spec(in)
	if s.MachineID != testMachineID || !bytes.Contains(data, []byte(`"machine_id": "`+testMachineID+`"`)) {
		t.Errorf("the spec names the machine id %q", s.MachineID)
	}
	if s.QargiRecords != in.QargiRecordsInside || !bytes.Contains(data, []byte(`"qargi_records": "`+in.QargiRecordsInside+`"`)) {
		t.Errorf("the spec names the records at %q", s.QargiRecords)
	}
	if s.Identity != profile.IdentityUser || !bytes.Contains(data, []byte(`"identity": "user"`)) {
		t.Errorf("the spec of the user mode names the identity %q", s.Identity)
	}
	dir := path.Dir(profile.ManagedSettingsDefaultInside(s.Runtime))
	if s.ManagedInstructions != dir+"/"+s.Runtime.InstructionFileName() || s.ManagedSkills != dir+"/"+s.Runtime.ConfigDirName()+"/skills" {
		t.Errorf("the spec names the managed places %q and %q", s.ManagedInstructions, s.ManagedSkills)
	}
	if got, err := DecodeSpecBytes(data); err != nil || got.Identity != profile.IdentityUser {
		t.Errorf("decoded: %q %v", got.Identity, err)
	}
	for _, id := range []profile.IdentityMode{profile.IdentityRoot, profile.IdentityOwner, "wheel"} {
		bad := testSpec(profile.Runtimes()[0])
		bad.Identity = id
		if r := refusalOf(t, bad.Validate()); r.Field != "identity" {
			t.Errorf("%q: refused at %q", id, r.Field)
		}
	}
}

// The places are the profile's or the spec is refused: with the fixed user none
// may be left out or changed, and no other mode or runtime may name one.
func TestSpecHoldsTheManagedPlaces(t *testing.T) {
	first, second := profile.Runtimes()[0], profile.Runtimes()[1]
	for _, tt := range []struct {
		name  string
		spec  func() Spec
		field string
	}{
		{"no instruction file", func() Spec { s := userSpec(); s.ManagedInstructions = ""; return s }, "managed_instructions"},
		{"no skills", func() Spec { s := userSpec(); s.ManagedSkills = ""; return s }, "managed_skills"},
		{"the config folder's file", func() Spec {
			s := userSpec()
			s.ManagedInstructions = profile.InstructionInside(first)
			return s
		}, "managed_instructions"},
		{"the config folder's skills", func() Spec { s := userSpec(); s.ManagedSkills = profile.SkillsInside(first); return s }, "managed_skills"},
		{"the root mode", func() Spec { s := userSpec(); s.Identity, s.MachineID = "", ""; return s }, "managed_instructions"},
		{"a machine id in the root mode", func() Spec { s := userSpec(); s.Identity = ""; return s }, "machine_id"},
		{"no machine id", func() Spec { s := userSpec(); s.MachineID = ""; return s }, "machine_id"},
		{"a machine id of a host's form", func() Spec { s := userSpec(); s.MachineID = strings.Repeat("1", 32); return s }, "machine_id"},
		{"a machine id with its newline", func() Spec { s := userSpec(); s.MachineID += "\n"; return s }, "machine_id"},
		{"no place of the records", func() Spec { s := userSpec(); s.QargiRecords = ""; return s }, "qargi_records"},
		{"an unclean place of the records", func() Spec { s := userSpec(); s.QargiRecords = "/var/lib/../q"; return s }, "qargi_records"},
		{"a place of the records in the root mode", func() Spec {
			s := testSpec(first)
			s.QargiRecords = testRecords
			return s
		}, "qargi_records"},
		{"skills alone in the root mode", func() Spec {
			s := userSpec()
			s.Identity, s.ManagedInstructions, s.MachineID = "", "", ""
			return s
		}, "managed_skills"},
		{"a runtime without the places", func() Spec {
			s, u := testSpec(second), userSpec()
			s.Identity, s.ManagedInstructions, s.MachineID = profile.IdentityUser, u.ManagedInstructions, u.MachineID
			return s
		}, "managed_instructions"},
	} {
		if r := refusalOf(t, tt.spec().Validate()); r.Field != tt.field {
			t.Errorf("%s: refused at %q, want %q", tt.name, r.Field, tt.field)
		}
	}
	s := testSpec(second)
	s.Identity, s.MachineID, s.QargiRecords = profile.IdentityUser, testMachineID, testRecords
	if err := s.Validate(); err != nil {
		t.Errorf("the user mode of a runtime without the places: %v", err)
	}
	want(t, RunInside(s, goodSystem(s)), 8, StatusOK, "is a regular file and read-only")
}

// Assertion 8 in the user mode: the managed instruction file and skills on the
// read-only root, and the empty covers in the config folder.
func TestManagedPlacesInside(t *testing.T) {
	s := userSpec()
	instructions, skills := s.ManagedInstructions, s.ManagedSkills
	coverFile, coverDir := profile.InstructionInside(s.Runtime), profile.SkillsInside(s.Runtime)
	above := path.Dir(instructions)
	writableMount := func(point string) func(*fakeSys) {
		return func(f *fakeSys) {
			for i := range f.mounts {
				if f.mounts[i].Point == point {
					f.mounts[i].Options = "rw,relatime"
				}
			}
		}
	}
	noMount := func(point string) func(*fakeSys) {
		return func(f *fakeSys) {
			for i := range f.mounts {
				if f.mounts[i].Point == point {
					f.mounts = append(f.mounts[:i], f.mounts[i+1:]...)
					return
				}
			}
		}
	}
	link := func(p string) func(*fakeSys) {
		return func(f *fakeSys) { f.nodes[p] = fakeNode{info: FileInfo{Mode: fs.ModeSymlink | 0o777}} }
	}
	type row struct {
		name   string
		mutate func(f *fakeSys)
		status Status
		detail string
	}
	rows := []row{
		{"as the profile says", func(f *fakeSys) {}, StatusOK, "on the read-only root"},
		{"one byte of instructions", func(f *fakeSys) { f.setFile(instructions, "x") }, StatusOK, "which is not empty"},
		{"no skill at all", func(f *fakeSys) { delete(f.nodes, skills+"/sample/SKILL.md") }, StatusOK, ""},

		{"an empty instruction file", func(f *fakeSys) { f.setFile(instructions, "") }, StatusFailed, "managed instruction file \"" + instructions + "\" is empty"},
		{"a folder for the instruction file", func(f *fakeSys) { f.setDir(instructions) }, StatusFailed, "not a regular file"},
		{"a file for the skills", func(f *fakeSys) { f.setFile(skills, "x") }, StatusFailed, "not a folder"},
		{"instructions that cannot be read", func(f *fakeSys) { f.readErr[instructions] = syscall.EACCES }, StatusNotChecked, "cannot be read"},

		{"a file with content for the cover", func(f *fakeSys) { f.setFile(coverFile, "x") }, StatusFailed, "cover of the instruction file \"" + coverFile + "\" is not empty"},
		{"a long file for the cover", func(f *fakeSys) { f.setFile(coverFile, "several bytes") }, StatusFailed, "is not empty"},
		{"a cover folder with a skill", func(f *fakeSys) { f.setFile(coverDir+"/own/SKILL.md", "x") }, StatusFailed, "cover of the skills folder \"" + coverDir + "\" is not empty"},
		{"a cover folder that cannot be listed", func(f *fakeSys) { f.dirErr[coverDir] = syscall.EACCES }, StatusNotChecked, "whether it is empty"},

		{"a writable root", writableMount("/"), StatusFailed, "is on a writable root"},
		{"a folder above that can be written", func(f *fakeSys) { f.writable[above] = true }, StatusFailed, "\"" + above + "\" is writable by access(W_OK)"},
		{"a folder above that is a mount", func(f *fakeSys) { f.setMount(above, true) }, StatusFailed, "is not on the root's mount but on the one at \"" + above + "\""},
		{"no mount IDs", func(f *fakeSys) { f.noMountID = true }, StatusNotChecked, "no mount ID"},
	}
	for what, p := range map[string]string{"instruction file": instructions, "skills": skills, "cover file": coverFile, "cover folder": coverDir} {
		rows = append(rows,
			row{what + " missing", func(f *fakeSys) { delete(f.nodes, p) }, StatusFailed, "\"" + p + "\" does not exist"},
			row{what + " a link", link(p), StatusFailed, "\"" + p + "\" is "},
			row{what + " unreadable", func(f *fakeSys) { f.lstatErr[p] = syscall.EACCES }, StatusNotChecked, p},
			row{what + " writable", func(f *fakeSys) { f.writable[p] = true }, StatusFailed, "\"" + p + "\" is writable by access(W_OK)"},
			row{what + " on a writable mount", writableMount(p), StatusFailed, "\"" + p + "\" is on a writable mount"},
			row{what + " not a mount", noMount(p), StatusFailed, "\"" + p + "\""},
		)
	}
	for _, tt := range rows {
		t.Run(tt.name, func(t *testing.T) {
			f := goodSystem(s)
			tt.mutate(f)
			want(t, RunInside(s, f), 8, tt.status, tt.detail)
		})
	}
	// The managed settings are still judged, beside the new places.
	f := goodSystem(s)
	f.setFile(s.ManagedSettings, "{}")
	want(t, RunInside(s, f), 8, StatusFailed, "does not contain the marker text")
	// Another mode asks about none of the four.
	s = testSpec(s.Runtime)
	f = goodSystem(s)
	for _, p := range []string{instructions, skills, coverFile, coverDir} {
		f.lstatErr[p] = syscall.EACCES
	}
	want(t, RunInside(s, f), 8, StatusOK, "read-only, and contains the marker text")
}
