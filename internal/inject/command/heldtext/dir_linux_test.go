package heldtext

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/inject/command"
)

const bound = 64

func open(t *testing.T) (*Dir, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := Open(dir, bound)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, dir
}

func mustPut(t *testing.T, d *Dir, id, text string) {
	t.Helper()
	if err := d.Put(id, text); err != nil {
		t.Fatalf("Put(%s): %v", id, err)
	}
}

// writeRaw writes a file into the folder behind the store's back.
func writeRaw(t *testing.T, dir, name, text string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func wantGetError(t *testing.T, d *Dir, id string) {
	t.Helper()
	if text, err := d.Get(id); err == nil || errors.Is(err, command.ErrTextMissing) {
		t.Fatalf("Get(%s) = %q, %v; want a refusal", id, text, err)
	}
}

// setUmask sets the process's umask and returns the one before.
func setUmask(mask int) int { return syscall.Umask(mask) }

// passGate lets every desk send pass.
type passGate struct{}

func (passGate) GateDispatch(command.GateInput) command.GateVerdict {
	return command.GateVerdict{Pass: true}
}

func TestHeldText(t *testing.T) {
	t.Run("PutGetRoundTrip", func(t *testing.T) {
		d, _ := open(t)
		text := "[ataniq-msg id=a1 from=ataniq kind=send]\nline one\nline two ü"
		mustPut(t, d, "a1", text)
		if got, err := d.Get("a1"); err != nil || got != text {
			t.Fatalf("Get = %q, %v", got, err)
		}
	})

	t.Run("FileIs0600", func(t *testing.T) {
		d, dir := open(t)
		old := setUmask(0o077)
		mustPut(t, d, "a1", "x")
		setUmask(0)
		mustPut(t, d, "a2", "y")
		setUmask(old)
		for _, id := range []string{"a1", "a2"} {
			fi, err := os.Stat(filepath.Join(dir, id))
			if err != nil || fi.Mode() != 0o600 {
				t.Fatalf("%s: mode %v, %v", id, fi.Mode(), err)
			}
		}
	})

	t.Run("PutRefusesExisting", func(t *testing.T) {
		d, _ := open(t)
		mustPut(t, d, "a1", "first")
		if err := d.Put("a1", "second"); err == nil {
			t.Fatal("Put over an existing text")
		}
		if got, _ := d.Get("a1"); got != "first" {
			t.Fatalf("the text is %q", got)
		}
	})

	t.Run("PutRefusesBadID", func(t *testing.T) {
		d, dir := open(t)
		for _, id := range []string{"", ".tmp-a", "../a", "a/b", "A1", "-a", strings.Repeat("a", 65)} {
			if err := d.Put(id, "x"); err == nil {
				t.Errorf("Put(%q) was taken", id)
			}
		}
		if names, _ := os.ReadDir(dir); len(names) != 0 {
			t.Fatalf("files %v", names)
		}
	})

	t.Run("PutRefusesOversize", func(t *testing.T) {
		d, dir := open(t)
		if err := d.Put("a1", strings.Repeat("x", bound+1)); err == nil {
			t.Fatal("an oversize text was taken")
		}
		mustPut(t, d, "a2", strings.Repeat("x", bound))
		if names, _ := os.ReadDir(dir); len(names) != 1 {
			t.Fatalf("files %v", names)
		}
	})

	t.Run("PutSyncsFileAndFolder", func(t *testing.T) {
		d, _ := open(t)
		var syncs []string
		d.synced = func(what string) { syncs = append(syncs, what) }
		mustPut(t, d, "a1", "x")
		if !reflect.DeepEqual(syncs, []string{"file", "folder"}) {
			t.Fatalf("Put synced %v", syncs)
		}
		syncs = nil
		if err := d.Remove("a1"); err != nil || !reflect.DeepEqual(syncs, []string{"folder"}) {
			t.Fatalf("Remove synced %v, %v", syncs, err)
		}
	})

	t.Run("GetRefusesSymlink", func(t *testing.T) {
		d, dir := open(t)
		mustPut(t, d, "a1", "x")
		if err := os.Symlink(filepath.Join(dir, "a1"), filepath.Join(dir, "a2")); err != nil {
			t.Fatal(err)
		}
		wantGetError(t, d, "a2")
	})

	t.Run("GetRefusesOversize", func(t *testing.T) {
		d, dir := open(t)
		writeRaw(t, dir, "a1", strings.Repeat("x", bound+1), 0o600)
		wantGetError(t, d, "a1")
	})

	t.Run("GetRefusesWrongMode", func(t *testing.T) {
		d, dir := open(t)
		for _, mode := range []os.FileMode{0o644, 0o400, 0o700, 0o660} {
			writeRaw(t, dir, "a1", "x", mode)
			wantGetError(t, d, "a1")
			os.Remove(filepath.Join(dir, "a1"))
		}
		if err := os.Mkdir(filepath.Join(dir, "a2"), 0o700); err != nil {
			t.Fatal(err)
		}
		wantGetError(t, d, "a2")
	})

	t.Run("GetMissingIsErrTextMissing", func(t *testing.T) {
		d, _ := open(t)
		if _, err := d.Get("a1"); !errors.Is(err, command.ErrTextMissing) {
			t.Fatalf("Get of a missing text: %v", err)
		}
	})

	t.Run("RemoveAbsentIsNil", func(t *testing.T) {
		d, _ := open(t)
		if err := d.Remove("a1"); err != nil {
			t.Fatal(err)
		}
		mustPut(t, d, "a1", "x")
		if err := d.Remove("a1"); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Get("a1"); !errors.Is(err, command.ErrTextMissing) {
			t.Fatalf("Get after Remove: %v", err)
		}
	})

	t.Run("ListOnlyValidNames", func(t *testing.T) {
		d, dir := open(t)
		mustPut(t, d, "b.2", "x")
		mustPut(t, d, "a1", "x")
		for _, n := range []string{".tmp-c3", "Upper", "with space", "-dash"} {
			writeRaw(t, dir, n, "x", 0o600)
		}
		if ids, err := d.List(); err != nil || !reflect.DeepEqual(ids, []string{"a1", "b.2"}) {
			t.Fatalf("List = %v, %v", ids, err)
		}
	})

	t.Run("StaleTempReplaced", func(t *testing.T) {
		d, dir := open(t)
		writeRaw(t, dir, ".tmp-a1", "stale and long", 0o644)
		mustPut(t, d, "a1", "fresh")
		if got, err := d.Get("a1"); err != nil || got != "fresh" {
			t.Fatalf("Get = %q, %v", got, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, ".tmp-a1")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the stale temporary file is left: %v", err)
		}
	})

	t.Run("OpenRefusesGroupWritable", func(t *testing.T) {
		for _, mode := range []os.FileMode{0o770, 0o750, 0o705, 0o701} {
			dir := t.TempDir()
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir, bound); err == nil {
				t.Errorf("Open of a folder with mode %v", mode)
			}
		}
		dir := t.TempDir()
		writeRaw(t, dir, "file", "x", 0o600)
		if _, err := Open(filepath.Join(dir, "file"), bound); err == nil {
			t.Error("Open of a file")
		}
		if _, err := Open(filepath.Join(dir, "missing"), bound); err == nil {
			t.Error("Open of a missing folder")
		}
	})

	t.Run("OpenRefusesSymlinkedFolder", func(t *testing.T) {
		dir := t.TempDir()
		real := filepath.Join(dir, "real")
		if err := os.Mkdir(real, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(link, bound); err == nil {
			t.Fatal("Open of a symlink")
		}
		if d, err := Open(real, bound); err != nil {
			t.Fatalf("Open of the folder itself: %v", err)
		} else {
			d.Close()
		}
	})

	t.Run("OpenRefusesRelative", func(t *testing.T) {
		dir := t.TempDir()
		for _, p := range []string{"held", "./held", dir + "/", dir + "/x/..", dir + "//held", ""} {
			if _, err := Open(p, bound); err == nil {
				t.Errorf("Open(%q) was taken", p)
			}
		}
		if _, err := Open(dir, 0); err == nil {
			t.Error("Open with no size bound")
		}
	})

	// A crash after the sync of ".tmp-<id>" and before its rename leaves a
	// plaintext no id names: the restore sweep removes it.
	t.Run("RestoreSweepsPartlyWrittenTexts", func(t *testing.T) {
		d, dir := open(t)
		mustPut(t, d, "orphan", "x")
		writeRaw(t, dir, ".tmp-d9", "secret held text", 0o600)
		writeRaw(t, dir, ".tmp-d8", "wider mode", 0o644)
		l := command.DefaultLimits()
		l.QueueTimeLimit = time.Minute
		now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
		if _, err := command.RestoreDesk(l, &journal{}, nil, command.DeskParts{Gate: passGate{}, Texts: d}, now); err != nil {
			t.Fatal(err)
		}
		names, err := os.ReadDir(dir)
		if err != nil || len(names) != 0 {
			t.Fatalf("after the restore the folder holds %v, %v", names, err)
		}
		// A store with nothing to sweep is not touched, and a later Put works.
		syncs := 0
		d.synced = func(string) { syncs++ }
		if err := d.SweepTemp(); err != nil || syncs != 0 {
			t.Fatalf("SweepTemp of a clean folder: %v after %d syncs", err, syncs)
		}
		mustPut(t, d, "d9", "fresh")
	})

	// The sweep removes only the names Put writes, ".tmp-" and a command id.
	// A failure never copies a name it did not check into the error: another
	// ".tmp-" entry fails the restore with a fixed diagnostic, and a failed
	// removal of a checked name names only its id.
	t.Run("SweepNeverEchoesUncheckedNames", func(t *testing.T) {
		const marker = "HELD TEXT: the owner's secret"
		l := command.DefaultLimits()
		l.QueueTimeLimit = time.Minute
		now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
		for _, c := range []struct{ name, want string }{
			{".tmp-" + marker, "heldtext: a temporary entry with a malformed name"},
			{".tmp-", "heldtext: a temporary entry with a malformed name"},
			{".tmp-d7", "heldtext: remove the partly written text of d7: directory not empty"},
		} {
			d, dir := open(t)
			if err := os.Mkdir(filepath.Join(dir, c.name), 0o700); err != nil {
				t.Fatal(err)
			}
			writeRaw(t, filepath.Join(dir, c.name), "inner", marker, 0o600)
			err := d.SweepTemp()
			if err == nil || err.Error() != c.want {
				t.Errorf("SweepTemp with %q: %v, want %q", c.name, err, c.want)
			}
			_, err = command.RestoreDesk(l, &journal{}, nil, command.DeskParts{Gate: passGate{}, Texts: d}, now)
			if err == nil || strings.Contains(err.Error(), marker) || strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), c.want) {
				t.Errorf("RestoreDesk with %q: %v", c.name, err)
			}
			if _, err := os.Lstat(filepath.Join(dir, c.name)); err != nil {
				t.Errorf("%q: %v", c.name, err)
			}
		}
	})

	t.Run("SatisfiesTextStore", func(t *testing.T) {
		d, dir := open(t)
		var store command.TextStore = d
		l := command.DefaultLimits()
		l.QueueTimeLimit = time.Minute
		j := &journal{}
		m, err := command.NewDesk(l, j, command.DeskParts{Gate: passGate{}, Texts: store})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 11, 16, 12, 0, 0, 0, time.UTC)
		b := command.DeskBinding{
			Principal: command.DeskPrincipal{Issuer: "instance", ClientID: "desk:owner"}, Epoch: 1,
			Target: "lead2/4:auth1:a4:lead1:12:b1", Launch: "launch-a-1", BoundSession: "7:key-1", AdmissionID: strings.Repeat("ab", 16),
		}
		msg := command.Message{ID: "d1", From: command.Daemon(), To: command.LeadTarget("a"), Kind: "send", Body: "short"}
		adm, err := m.SubmitDesk(msg, b, now)
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(filepath.Join(dir, "d1")); err != nil || fi.Mode() != 0o600 {
			t.Fatalf("the side text: %v, %v", fi, err)
		}
		dsp, err := m.BeginDispatch(command.LeadTarget("a"), now)
		if err != nil || dsp.Text != adm.Text {
			t.Fatalf("BeginDispatch = %+v, %v", dsp, err)
		}
		if _, err := m.RecordFence("d1", command.FenceResult{Written: command.WrittenNothing, Outcome: command.OutcomeRefusedText}, now); err != nil {
			t.Fatal(err)
		}
		if ids, err := d.List(); err != nil || len(ids) != 0 {
			t.Fatalf("texts after the send ended: %v, %v", ids, err)
		}
	})
}

// journal keeps records in memory.
type journal struct{ recs []command.Record }

func (j *journal) Append(r command.Record) error { j.recs = append(j.recs, r); return nil }
