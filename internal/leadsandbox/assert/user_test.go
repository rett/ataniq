package assert

import (
	"bytes"
	"fmt"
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

// userSpec is testSpec for the mode of the fixed ordinary user.
func userSpec() Spec {
	s := testSpec(profile.Runtimes()[0])
	s.Identity = profile.IdentityUser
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
	if s, data := spec(profileInputs(profile.Runtimes()[0])); s.Identity != "" || bytes.Contains(data, []byte(`"identity"`)) {
		t.Errorf("the spec of the root mode names an identity: %q", s.Identity)
	}
	in := profileInputs(profile.Runtimes()[0])
	in.Identity, in.PasswdFile, in.GroupFile = profile.IdentityUser, "/srv/owned/bound/passwd", "/srv/owned/bound/group"
	in.EmptyInstruction, in.EmptySkills = "/srv/owned/bound/empty-instructions", "/srv/owned/bound/empty-skills"
	s, data := spec(in)
	if s.Identity != profile.IdentityUser || !bytes.Contains(data, []byte(`"identity": "user"`)) {
		t.Errorf("the spec of the user mode names the identity %q", s.Identity)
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
