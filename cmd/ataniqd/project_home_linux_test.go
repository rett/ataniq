package main

import (
	"bytes"
	"crypto/ed25519"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/instanceid"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadregistry"
)

// phmManagedRoot makes a state root that holds a managed registry (version
// 3), as the registry's own test rig does: an instance and no registry, then
// OpenManaged with made-up pins, then Close.
func phmManagedRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	f, err := instanceid.OpenRoot(root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := instanceid.InitAt(f, ""); err != nil {
		t.Fatal(err)
	}
	pins := leadregistry.HomePins{
		Key:         ed25519.NewKeyFromSeed([]byte("project-home managed root seed..")).Public().(ed25519.PublicKey),
		LedgerID:    strings.Repeat("7b3e90c1", 4),
		LaunchLogID: strings.Repeat("c4a1f02d", 4),
		BootID:      "3d6f1a2b-8c9e-4f70-a1b2-c3d4e5f60718",
	}
	r, err := leadregistry.OpenManaged(filepath.Join(root, leadregistry.DirName), leadregistry.Options{}, pins)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

// phmTree is every path under root with its mode, size and bytes.
func phmTree(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d", path, info.Mode(), info.Size())
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			line += fmt.Sprintf(" %x", b)
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const phmRefusal = "ataniqd project-home: this state directory holds a managed registry (version 3): a managed project is enrolled at its home, not here\n"

func TestProjectHomeRefusesManagedRoot(t *testing.T) {
	refused := func(t *testing.T, root string, flags ...string) {
		t.Helper()
		ta := newTestApp(t, nil)
		args := append(append([]string{"project-home", "--state-dir", root}, flags...), "sample")
		if code := ta.run(args); code != leaddaemon.ExitConfig || ta.err.String() != phmRefusal || ta.out.Len() != 0 {
			t.Fatalf("%v: exit %d, stdout %q, stderr %q", flags, code, ta.out.String(), ta.err.String())
		}
	}

	t.Run("RefusedWithReason", func(t *testing.T) {
		refused(t, phmManagedRoot(t), "--home", "self")
	})

	t.Run("NothingWritten", func(t *testing.T) {
		root := phmManagedRoot(t)
		before := phmTree(t, root)
		refused(t, root, "--home", "self")
		if after := phmTree(t, root); !slices.Equal(before, after) {
			t.Fatalf("the state directory changed:\nbefore %q\nafter  %q", before, after)
		}
		if len(before) < 3 {
			t.Fatalf("tree = %q", before)
		}
	})

	t.Run("EveryFlagRefused", func(t *testing.T) {
		root := phmManagedRoot(t)
		before := phmTree(t, root)
		for _, flags := range [][]string{
			{"--home", "self"},
			{"--home", strings.Repeat("5e", 32)},
			{"--home", "self", "--replace"},
			{"--home", "self", "--confirm-self"},
			{"--home", "self", "--confirm-self", "--replace"},
			{"--home", strings.Repeat("5e", 32), "--confirm-self", "--replace"},
		} {
			refused(t, root, flags...)
		}
		if after := phmTree(t, root); !slices.Equal(before, after) {
			t.Fatal("a refused enrollment changed the state directory")
		}
	})

	t.Run("ScratchRootStillEnrolls", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "state")
		id, err := leadregistry.InitInstance(root, leadregistry.DirName, "")
		if err != nil {
			t.Fatal(err)
		}
		ta := newTestApp(t, nil)
		if code := ta.run([]string{"project-home", "--state-dir", root, "--home", "self", "sample"}); code != 0 ||
			ta.out.String() != "project=sample home_authority="+id.Authority+"\n" || strings.Contains(ta.err.String(), "managed registry") {
			t.Fatalf("scratch enrollment: exit %d: %s%s", code, ta.out.String(), ta.err.String())
		}
	})
}

func TestProjectHomeEnrollment(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	args := []string{"project-home", "--state-dir", root, "--home", "self", "sample"}
	ta := newTestApp(t, nil)
	if code := ta.run(args); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), instanceid.ErrMissing.Error()) {
		t.Fatalf("missing identity: exit %d: %s", code, ta.err.String())
	}
	id, err := leadregistry.InitInstance(root, leadregistry.DirName, "")
	if err != nil {
		t.Fatal(err)
	}
	if code := ta.run(args); code != 0 {
		t.Fatalf("enroll: exit %d: %s", code, ta.err.String())
	}
	if ta.out.String() != "project=sample home_authority="+id.Authority+"\n" {
		t.Fatal(ta.out.String())
	}
	path := filepath.Join(root, leadregistry.DirName, leadregistry.FileName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if code := ta.run(args); code != 0 {
		t.Fatalf("enroll: exit %d: %s", code, ta.err.String())
	}
	peer, err := leadregistry.InitInstance(filepath.Join(t.TempDir(), "peer"), leadregistry.DirName, "")
	if err != nil {
		t.Fatal(err)
	}
	args[4] = peer.Authority
	if code := ta.run(args); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), "home_authority="+id.Authority) {
		t.Fatalf("conflicting enrollment: exit %d: %s", code, ta.err.String())
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("retry changed the journal")
	}
}

func TestProjectHomeExecutorConfirmation(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	id, err := leadregistry.InitInstance(root, leadregistry.DirName, "")
	if err != nil {
		t.Fatal(err)
	}
	peer := strings.Repeat("a", 64)
	ta := newTestApp(t, nil)
	enroll := func(home string, flags ...string) int {
		ta.err.Reset()
		args := append([]string{"project-home", "--state-dir", root, "--home", home}, flags...)
		return ta.run(append(args, "sample"))
	}
	if code := enroll(peer); code != 0 {
		t.Fatal(ta.err.String())
	}
	for _, home := range []string{"self", id.Authority} {
		if code := enroll(home); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), "--confirm-self") || !strings.Contains(ta.err.String(), peer) {
			t.Fatalf("unconfirmed claim: exit %d: %s", code, ta.err.String())
		}
	}
	if code := enroll("self", "--confirm-self"); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), "different assignment") {
		t.Fatalf("confirmation alone replaced a home: exit %d: %s", code, ta.err.String())
	}
	if code := enroll("self", "--replace"); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), "--confirm-self") {
		t.Fatalf("unconfirmed replacement: exit %d: %s", code, ta.err.String())
	}
	for range 2 {
		if code := enroll("self", "--confirm-self", "--replace"); code != 0 || !strings.Contains(ta.err.String(), "warning:") {
			t.Fatalf("confirmed replacement: exit %d: %s", code, ta.err.String())
		}
	}
	if code := enroll("self"); code != leaddaemon.ExitState || !strings.Contains(ta.err.String(), peer) {
		t.Fatal("lost executor history after reopening a now-local home")
	}
}

func TestMalformedHomeIsUsageBeforeStateAccess(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	for _, bad := range []string{"", "SELF", strings.Repeat("0", 63), strings.Repeat("0", 65), strings.Repeat("F", 64), strings.Repeat("z", 64)} {
		ta := newTestApp(t, nil)
		code := ta.run([]string{"project-home", "--state-dir", root, "--home", bad, "sample"})
		if code != leaddaemon.ExitUsage || !strings.Contains(ta.err.String(), "self or an authority ID of 64 lowercase hex digits") {
			t.Errorf("%q: exit %d: %s", bad, code, ta.err.String())
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("invalid input touched the root: %v", err)
	}
}

func TestProjectHomeUsage(t *testing.T) {
	for _, args := range [][]string{
		{}, {"--home", "self", "sample"}, {"--state-dir", "/sample", "sample"},
		{"--state-dir", "/sample", "--home", "self", "sample/lead"},
		{"--state-dir", "/sample", "--home", "self", "sample", "extra"},
	} {
		ta := newTestApp(t, nil)
		if code := ta.run(append([]string{"project-home"}, args...)); code != leaddaemon.ExitUsage || !strings.Contains(ta.err.String(), projectHomeUsage) {
			t.Errorf("%v: exit %d: %s", args, code, ta.err.String())
		}
	}
}
