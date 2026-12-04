package clientapi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/peercred"
)

// Test accounts of the desk tests: small fixed IDs, none of them real.
const (
	testDaemonGID = 4100
	testDeskGID   = 4200
)

// statFix replaces part of what a fake reports for a path.
type statFix struct {
	mode     *uint32 // the whole st_mode, type bits included
	uid, gid *uint32
}

func modeFix(m uint32) statFix { return statFix{mode: &m} }
func uidFix(u uint32) statFix  { return statFix{uid: &u} }
func gidFix(g uint32) statFix  { return statFix{gid: &g} }

// fakeDeskSys reads the real file system and reports it as a root-owned one:
// every file and folder is owned by UID 0, in the group gid, and every folder
// has mode 0755, unless fixes names the path. The type of what it finds (a
// symbolic link, a FIFO, a folder) stays real, and so does a regular file's
// own mode.
type fakeDeskSys struct {
	realSys
	gid   uint32
	fixes map[string]statFix
}

func newFakeDeskSys(gid uint32) *fakeDeskSys {
	return &fakeDeskSys{gid: gid, fixes: map[string]statFix{}}
}

func (s *fakeDeskSys) fix(path string, st statInfo, isDir bool) statInfo {
	st.UID, st.GID = 0, s.gid
	if isDir {
		st.Mode = unix.S_IFDIR | 0o755
	}
	f := s.fixes[path]
	if f.mode != nil {
		st.Mode = *f.mode
	}
	if f.uid != nil {
		st.UID = *f.uid
	}
	if f.gid != nil {
		st.GID = *f.gid
	}
	return st
}

func (s *fakeDeskSys) Lstat(path string) (statInfo, error) {
	st, err := s.realSys.Lstat(path)
	if err != nil {
		return st, err
	}
	return s.fix(path, st, st.isType(unix.S_IFDIR)), nil
}

func (s *fakeDeskSys) StatFile(f *os.File) (statInfo, error) {
	st, err := s.realSys.StatFile(f)
	if err != nil {
		return st, err
	}
	return s.fix(f.Name(), st, false), nil
}

// tempBase is a temporary folder whose own path holds no symbolic link.
func tempBase(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return base
}

// writeDeskMap writes text to a map file in a new folder with mode 0640 and
// returns its path.
func writeDeskMap(t *testing.T, text string) string {
	t.Helper()
	dir := filepath.Join(tempBase(t), "etc")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "desks")
	if err := os.WriteFile(path, []byte(text), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	return path
}

// testN4DeskIngress runs the subtests of the desk's local ingress under TestN4.
func testN4DeskIngress(t *testing.T) {
	t.Run("SameUIDWorkloadRefused", func(t *testing.T) {
		h := startDesk(t, deskCfg{service: map[uint32]string{uidWorkload: ServiceWorkload}})
		h.wantRefused(h.connect(uidWorkload), uidWorkload, "service:workload")
		// Even a wrapper erroneously carrying a workload UID is no desk proof.
		entry, _ := h.d.Map().Lookup(uidOwner)
		entry.UID = uidWorkload
		if _, err := h.d.resolve(context.Background(), &deskConn{entry: entry}); err == nil {
			t.Fatal("accepted a service UID at dispatch")
		}
	})
	t.Run("PairingRefusedForDesk", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		p := Principal{Issuer: testAuthority, ClientID: "desk:owner"}
		h.h.setOps(p, "a", "owner.pair-start", "owner.pair-confirm", "owner.pair-reject", "owner.keys-off", "owner.key-revoke")
		d := h.openAs(uidOwner)
		for _, op := range h.h.caps[p]["a"] {
			wantError(t, d.ask(n4Read(op)), CodeForbidden)
		}
		if len(h.h.seen()) != 0 {
			t.Fatal("owner operation reached a handler")
		}
	})
	t.Run("ManagedDaemonHasNoOwnerExtension", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		h.h.setOps(Principal{Issuer: testAuthority, ClientID: "desk:owner"}, "a", "owner.pair-start", "conversation.read")
		d := h.openAs(uidOwner)
		r := d.ask(`{"protocol":"ataniq.client/2","request_id":"h","op":"hello"}`)
		if !r.OK || strings.Contains(string(r.Result), "owner.") || !strings.Contains(string(r.Result), "conversation.read") {
			t.Fatalf("desk hello = %+v", r)
		}
	})
	t.Run("DeskMapGrammarStrict", testDeskMapGrammar)
	t.Run("InheritedDescriptorOnly", testInheritedDescriptorOnly)
	t.Run("SocketModeAndGroupChecked", testSocketModeAndGroupChecked)
	t.Run("NeverBindsOrUnlinks", testNeverBindsOrUnlinks)
	t.Run("InheritedFromUnsearchableFolder", testInheritedFromUnsearchableFolder)
	t.Run("GreetingFailureUnserved", testGreetingFailureUnserved)
	t.Run("MapModeIs0640", testMapModeIs0640)
	t.Run("WritableMapRefused", testWritableMapRefused)
	t.Run("RootUIDRefused", func(t *testing.T) {
		t.Run("map line", func(t *testing.T) {
			path := writeDeskMap(t, "0 root_acct desk:root owner\n")
			if m, err := readDeskMap(newFakeDeskSys(testDaemonGID), path, testDaemonGID); !errors.Is(err, ErrDeskMap) || m.Len() != 0 {
				t.Fatalf("a map line with UID 0 gave %d entries, %v", m.Len(), err)
			}
		})
		t.Run("peer", func(t *testing.T) {
			h := startDesk(t, deskCfg{})
			h.wantRefused(h.connect(0), 0, "root")
		})
	})
	t.Run("PeerErrorRefused", func(t *testing.T) {
		for name, err := range map[string]error{"no pidfd": peercred.ErrNoPidfd, "not unix": peercred.ErrNotUnix} {
			t.Run(name, func(t *testing.T) {
				h := startDesk(t, deskCfg{})
				h.reader.fail(err)
				h.wantRefused(h.connect(uidOwner), 0, "peer-error")
			})
		}
	})
	t.Run("LeadUIDRefused", func(t *testing.T) {
		testServiceUIDRefused(t, ServiceLead, "service:lead", []uint32{uidLead}, true)
	})
	t.Run("HolderUIDRefused", func(t *testing.T) {
		testServiceUIDRefused(t, ServiceHolder, "service:holder", []uint32{uidHolder}, true)
	})
	t.Run("HomeUIDRefused", func(t *testing.T) {
		testServiceUIDRefused(t, ServiceHome, "service:home", []uint32{uidHome}, true)
	})
	t.Run("WorkloadUIDRefused", func(t *testing.T) {
		testServiceUIDRefused(t, ServiceWorkload, "service:workload", []uint32{uidWorkload, uidWorkload + 1}, true)
	})
	t.Run("DaemonUIDRefused", func(t *testing.T) {
		// ServiceUIDs is empty: the effective UID is a daemon all the same.
		testServiceUIDRefused(t, ServiceDaemon, "service:daemon", []uint32{testEUID}, false)
	})
	t.Run("UnknownUIDRefused", func(t *testing.T) {
		h := startDesk(t, deskCfg{service: map[uint32]string{uidLead: ServiceLead}})
		h.wantRefused(h.connect(uidStranger), uidStranger, "unmapped")
	})
	t.Run("V1Refused", testV1Refused)
	t.Run("PrincipalFromMap", testPrincipalFromMap)
	t.Run("IssuerIsInstanceAuthority", testIssuerIsInstanceAuthority)
	t.Run("MapNamingServiceUIDRefused", testMapNamingServiceUIDRefused)
	t.Run("ConfigRefused", testDeskConfigRefused)
	t.Run("ServeEndsWithContext", testServeEndsWithContext)
}

func testMapModeIs0640(t *testing.T) {
	text := deskLineOwner
	cases := []struct {
		name    string
		mode    uint32 // real chmod of the file
		gid     uint32
		wantErr bool
	}{
		{"0640 root and the daemon's group", 0o640, testDaemonGID, false},
		{"0644 is other-readable", 0o644, testDaemonGID, true},
		{"0600 root:root", 0o600, 0, true},
		{"0600 in the daemon's group", 0o600, testDaemonGID, true},
		{"0640 with another group", 0o640, testDaemonGID + 1, true},
		{"0640 in group 0", 0o640, 0, true},
		{"0440", 0o440, testDaemonGID, true},
		{"0660", 0o660, testDaemonGID, true},
		{"0400", 0o400, testDaemonGID, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeDeskMap(t, text)
			if err := os.Chmod(path, os.FileMode(tc.mode)); err != nil {
				t.Fatal(err)
			}
			sys := newFakeDeskSys(testDaemonGID)
			sys.fixes[path] = gidFix(tc.gid)
			m, err := readDeskMap(sys, path, testDaemonGID)
			if tc.wantErr {
				if !errors.Is(err, ErrDeskMap) || m.Len() != 0 {
					t.Fatalf("readDeskMap = %d entries, %v; want a refusal", m.Len(), err)
				}
				return
			}
			if err != nil || m.Len() != 1 {
				t.Fatalf("readDeskMap = %d entries, %v", m.Len(), err)
			}
			if e, ok := m.Lookup(1001); !ok || e.Account != "ataniq-desk-owner" {
				t.Fatalf("entry = %+v, %v", e, ok)
			}
		})
	}
	t.Run("the daemon's group 0 is refused", func(t *testing.T) {
		path := writeDeskMap(t, text)
		if _, err := readDeskMap(newFakeDeskSys(0), path, 0); !errors.Is(err, ErrDeskMap) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a path that is not clean and absolute is refused", func(t *testing.T) {
		path := writeDeskMap(t, text)
		for _, p := range []string{"", "desks", "./desks", path + "/", filepath.Dir(path) + "/../etc/desks", "/"} {
			if _, err := readDeskMap(newFakeDeskSys(testDaemonGID), p, testDaemonGID); !errors.Is(err, ErrDeskMap) {
				t.Fatalf("path %q: err = %v", p, err)
			}
		}
	})
	t.Run("a missing file is refused", func(t *testing.T) {
		path := writeDeskMap(t, text)
		os.Remove(path)
		if _, err := readDeskMap(newFakeDeskSys(testDaemonGID), path, testDaemonGID); !errors.Is(err, ErrDeskMap) || !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("the file is read once up to its limit", func(t *testing.T) {
		pad := strings.Repeat("a", maxDeskMapBytes-len(deskLineOwner)-2)
		ok := writeDeskMap(t, deskLineOwner+"#"+pad+"\n")
		if _, err := readDeskMap(newFakeDeskSys(testDaemonGID), ok, testDaemonGID); err != nil {
			t.Fatalf("a file of 16 KiB: %v", err)
		}
		big := writeDeskMap(t, deskLineOwner+"#"+pad+"a\n")
		if st, _ := os.Stat(big); st.Size() != maxDeskMapBytes+1 {
			t.Fatalf("test file is %d bytes", st.Size())
		}
		if _, err := readDeskMap(newFakeDeskSys(testDaemonGID), big, testDaemonGID); !errors.Is(err, ErrDeskMap) {
			t.Fatalf("a file of 16 KiB and a byte: %v", err)
		}
	})
	t.Run("a file with no entry is ErrNoDesks", func(t *testing.T) {
		path := writeDeskMap(t, "# nobody yet\n")
		if _, err := readDeskMap(newFakeDeskSys(testDaemonGID), path, testDaemonGID); !errors.Is(err, ErrNoDesks) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("the real system refuses a file the test user owns", func(t *testing.T) {
		// Only the seam lets a test report root ownership. Through the real
		// one, a file in a temporary folder is not root-owned.
		if os.Geteuid() == 0 {
			t.Skip("running as root")
		}
		path := writeDeskMap(t, deskLineOwner)
		if _, err := ReadDeskMap(path, uint32(os.Getgid())); !errors.Is(err, ErrDeskMap) {
			t.Fatalf("err = %v", err)
		}
	})
}

func testWritableMapRefused(t *testing.T) {
	refuse := func(t *testing.T, sys deskSys, path string) {
		t.Helper()
		m, err := readDeskMap(sys, path, testDaemonGID)
		if !errors.Is(err, ErrDeskMap) || m.Len() != 0 {
			t.Fatalf("readDeskMap = %d entries, %v; want a refusal", m.Len(), err)
		}
	}
	t.Run("clean case is read", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		if m, err := readDeskMap(newFakeDeskSys(testDaemonGID), path, testDaemonGID); err != nil || m.Len() != 1 {
			t.Fatalf("readDeskMap = %d entries, %v", m.Len(), err)
		}
	})
	for _, mode := range []os.FileMode{0o660, 0o642, 0o646, 0o666, 0o620, 0o602} {
		t.Run("mode "+mode.String(), func(t *testing.T) {
			path := writeDeskMap(t, deskLineOwner)
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			refuse(t, newFakeDeskSys(testDaemonGID), path)
		})
	}
	t.Run("owner not 0", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		sys := newFakeDeskSys(testDaemonGID)
		sys.fixes[path] = uidFix(1000)
		refuse(t, sys, path)
	})
	t.Run("symlink at the map name", func(t *testing.T) {
		real := writeDeskMap(t, deskLineOwner)
		link := filepath.Join(filepath.Dir(real), "desks.link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		sys := newFakeDeskSys(testDaemonGID)
		refuse(t, sys, link)
		if err := func() error { _, err := sys.OpenNoFollow(link); return err }(); !errors.Is(err, unix.ELOOP) {
			t.Fatalf("O_NOFOLLOW open of a symlink = %v, want ELOOP", err)
		}
	})
	t.Run("dangling symlink at the map name", func(t *testing.T) {
		dir := filepath.Dir(writeDeskMap(t, deskLineOwner))
		link := filepath.Join(dir, "gone")
		if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
			t.Fatal(err)
		}
		refuse(t, newFakeDeskSys(testDaemonGID), link)
	})
	t.Run("FIFO", func(t *testing.T) {
		dir := filepath.Dir(writeDeskMap(t, deskLineOwner))
		fifo := filepath.Join(dir, "fifo")
		if err := unix.Mkfifo(fifo, 0o640); err != nil {
			t.Fatal(err)
		}
		refuse(t, newFakeDeskSys(testDaemonGID), fifo)
	})
	t.Run("folder", func(t *testing.T) {
		dir := filepath.Dir(writeDeskMap(t, deskLineOwner))
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o750); err != nil {
			t.Fatal(err)
		}
		sys := newFakeDeskSys(testDaemonGID)
		sys.fixes[sub] = modeFix(unix.S_IFDIR | 0o640)
		refuse(t, sys, sub)
	})
	for name, bit := range map[string]uint32{"setuid": unix.S_ISUID, "setgid": unix.S_ISGID, "sticky": unix.S_ISVTX} {
		t.Run(name, func(t *testing.T) {
			path := writeDeskMap(t, deskLineOwner)
			sys := newFakeDeskSys(testDaemonGID)
			sys.fixes[path] = modeFix(unix.S_IFREG | bit | 0o640)
			refuse(t, sys, path)
		})
	}
	t.Run("ancestor writable by group", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		sys := newFakeDeskSys(testDaemonGID)
		sys.fixes[filepath.Dir(path)] = modeFix(unix.S_IFDIR | 0o775)
		refuse(t, sys, path)
	})
	t.Run("ancestor writable by others", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		sys := newFakeDeskSys(testDaemonGID)
		sys.fixes[filepath.Dir(path)] = modeFix(unix.S_IFDIR | 0o757)
		refuse(t, sys, path)
	})
	t.Run("far ancestor writable", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		sys := newFakeDeskSys(testDaemonGID)
		// The folder two levels up, and the root of the file system.
		sys.fixes[filepath.Dir(filepath.Dir(path))] = modeFix(unix.S_IFDIR | 0o777)
		refuse(t, sys, path)
		sys = newFakeDeskSys(testDaemonGID)
		sys.fixes["/"] = modeFix(unix.S_IFDIR | 0o775)
		refuse(t, sys, path)
	})
	t.Run("ancestor not owned by root", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		for _, dir := range []string{filepath.Dir(path), filepath.Dir(filepath.Dir(path)), "/"} {
			sys := newFakeDeskSys(testDaemonGID)
			sys.fixes[dir] = uidFix(1000)
			refuse(t, sys, path)
		}
	})
	t.Run("ancestor is a symlink", func(t *testing.T) {
		path := writeDeskMap(t, deskLineOwner)
		link := filepath.Join(filepath.Dir(filepath.Dir(path)), "etclink")
		if err := os.Symlink(filepath.Dir(path), link); err != nil {
			t.Fatal(err)
		}
		refuse(t, newFakeDeskSys(testDaemonGID), filepath.Join(link, "desks"))
	})
}
