package leaddaemon

import (
	"strings"
	"testing"

	"ataniq/internal/clientapi"
)

// These tests read the directory of target v2 over a stream on net.Pipe, from
// the fixture of directory_linux_test.go: no socket, no home and no unit.

// dv2Read lists the directory once on a new stream and returns the rows and
// the aggregate list target.
func dv2Read(t *testing.T, h *DirectoryHandler) ([]clientapi.DirectoryRow, directoryStream) {
	t.Helper()
	s := openDirectoryStream(t, h)
	return s.list(t), s
}

// dv2Find is the row of project, failing the test without one.
func dv2Find(t *testing.T, rows []clientapi.DirectoryRow, project string) clientapi.DirectoryRow {
	t.Helper()
	for _, r := range rows {
		if r.ProjectID == project {
			return r
		}
	}
	t.Fatalf("no row for %s in %+v", project, rows)
	return clientapi.DirectoryRow{}
}

// dv2Absent fails the test when rows has a row of project.
func dv2Absent(t *testing.T, rows []clientapi.DirectoryRow, project string) {
	t.Helper()
	for _, r := range rows {
		if r.ProjectID == project {
			t.Fatalf("row of %s shown: %+v", project, rows)
		}
	}
}

// dv2HomeDown makes the fixture's snapshot absent, with reason.
func dv2HomeDown(f *directoryFixture, reason string) {
	f.snap = DirectorySnapshot{Stale: true, Reason: reason}
}

// dv2Relaunch writes a launch-begin of project's lead at the next epoch, with
// a new intent, under an unchanged define.
func dv2Relaunch(t *testing.T, f *directoryFixture, project string) {
	t.Helper()
	e := f.entry(t, project)
	e.Epoch++
	e.Intent = dv2Launch(project, e.Epoch)
	f.revision++
}

// dv2Commit moves project's ledger row in the snapshot to generation and
// binding, still held by this daemon.
func dv2Commit(t *testing.T, f *directoryFixture, project string, generation uint64, binding string) {
	t.Helper()
	r := f.row(t, project)
	r.Head.Generation, r.Head.BindingID = generation, binding
	r.Holder.BindingID = binding
}

func TestDirectoryRelaunchKeepsTarget(t *testing.T) {
	for _, mode := range []struct {
		name string
		down bool
	}{{"SnapshotSameHead", false}, {"FallbackSameDefine", true}} {
		t.Run(mode.name, func(t *testing.T) {
			h, f := newDirectoryFixture(t)
			if mode.down {
				dv2HomeDown(f, "home-unreachable")
			}
			before := dv2Find(t, func() []clientapi.DirectoryRow { r, _ := dv2Read(t, h); return r }(), "alpha")
			dv2Relaunch(t, f, "alpha")
			after := dv2Find(t, func() []clientapi.DirectoryRow { r, _ := dv2Read(t, h); return r }(), "alpha")
			if after.Target != before.Target || after.DirectoryTarget != before.DirectoryTarget {
				t.Fatalf("relaunch moved the target: %+v => %+v", before, after)
			}
			if after.Launch == nil || after.Launch.Epoch != before.Launch.Epoch+1 || after.Launch.Intent == before.Launch.Intent {
				t.Fatalf("relaunch launch: %+v => %+v", before.Launch, after.Launch)
			}
			if after.Stale != mode.down {
				t.Fatalf("stale = %v with the home down %v", after.Stale, mode.down)
			}
		})
	}

	t.Run("LaunchIDMoves", func(t *testing.T) {
		for _, down := range []bool{false, true} {
			h, f := newDirectoryFixture(t)
			if down {
				dv2HomeDown(f, "")
			}
			rows, _ := dv2Read(t, h)
			before := dv2Find(t, rows, "alpha").Launch.ID()
			dv2Relaunch(t, f, "alpha")
			rows, _ = dv2Read(t, h)
			after := dv2Find(t, rows, "alpha").Launch.ID()
			if before == after || !strings.HasPrefix(after, "launch/8/") || before != "launch/7/"+dv2Intent("alpha", 7) {
				t.Fatalf("home down %v: launch ID %q => %q", down, before, after)
			}
			// The other lead's launch does not move.
			if got := dv2Find(t, rows, "beta").Launch.ID(); got != "launch/7/"+dv2Intent("beta", 7) {
				t.Fatalf("beta's launch ID = %q", got)
			}
		}
	})

	t.Run("ListTargetMoves", func(t *testing.T) {
		for _, down := range []bool{false, true} {
			h, f := newDirectoryFixture(t)
			if down {
				dv2HomeDown(f, "home-unreachable")
			}
			_, old := dv2Read(t, h)
			dv2Relaunch(t, f, "alpha")
			_, fresh := dv2Read(t, h)
			if old.target == fresh.target {
				t.Fatalf("home down %v: the list target did not move with the launch", down)
			}
			// The old list target is forbidden: the client asks for a new hello.
			res := old.ask(old.target, clientapi.OpDirectoryList)
			if res.OK || res.Error == nil || res.Error.Code != clientapi.CodeForbidden {
				t.Fatalf("home down %v: old list target = %+v", down, res)
			}
		}
	})
}

func TestDirectoryCommitChangesTarget(t *testing.T) {
	t.Run("GenerationMoves", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		rows, _ := dv2Read(t, h)
		before := dv2Find(t, rows, "alpha")
		f.row(t, "alpha").Head.Generation = 3
		rows, _ = dv2Read(t, h)
		after := dv2Find(t, rows, "alpha")
		if after.Generation != 3 || after.BindingID != before.BindingID || after.Target == before.Target {
			t.Fatalf("generation commit: %+v => %+v", before, after)
		}
	})

	t.Run("BindingIDMoves", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		rows, _ := dv2Read(t, h)
		before := dv2Find(t, rows, "alpha")
		dv2Commit(t, f, "alpha", 2, "bind-alpha-2")
		rows, _ = dv2Read(t, h)
		after := dv2Find(t, rows, "alpha")
		if after.BindingID != "bind-alpha-2" || after.Generation != before.Generation || after.Target == before.Target {
			t.Fatalf("binding commit: %+v => %+v", before, after)
		}
	})

	t.Run("LaunchKept", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		rows, _ := dv2Read(t, h)
		before := dv2Find(t, rows, "alpha")
		dv2Commit(t, f, "alpha", 3, "bind-alpha-3")
		rows, _ = dv2Read(t, h)
		after := dv2Find(t, rows, "alpha")
		if after.Target == before.Target || after.Generation != 3 || after.BindingID != "bind-alpha-3" ||
			after.Launch == nil || *after.Launch != *before.Launch {
			t.Fatalf("commit: %+v => %+v", before, after)
		}
		if dv2Find(t, rows, "beta").Generation != 2 {
			t.Fatalf("beta moved with alpha: %+v", rows)
		}
	})

	t.Run("FallbackDefineMoves", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		dv2HomeDown(f, "home-unreachable")
		rows, _ := dv2Read(t, h)
		before := dv2Find(t, rows, "alpha")
		a := *f.entry(t, "alpha").Assignment
		a.Head.Generation, a.Head.BindingID = 3, "bind-alpha-3"
		f.entry(t, "alpha").Assignment = &a
		f.revision++
		rows, _ = dv2Read(t, h)
		after := dv2Find(t, rows, "alpha")
		if after.Target == before.Target || after.Generation != 3 || after.BindingID != "bind-alpha-3" || !after.Stale ||
			after.Launch == nil || *after.Launch != *before.Launch {
			t.Fatalf("newer define with the home down: %+v => %+v", before, after)
		}
	})

	t.Run("SnapshotAheadOfDefine", func(t *testing.T) {
		// The ledger committed; the registry's define still has the old
		// head. The snapshot wins, and the row is fresh.
		h, f := newDirectoryFixture(t)
		dv2Commit(t, f, "alpha", 3, "bind-alpha-3")
		rows, _ := dv2Read(t, h)
		row := dv2Find(t, rows, "alpha")
		want := clientapi.DirectoryTarget{Authority: h.authority, ProjectID: "alpha", LeadRole: "alpha/lead", Generation: 3, BindingID: "bind-alpha-3"}
		if row.DirectoryTarget != want || row.Target != want.ID() || row.Stale {
			t.Fatalf("snapshot ahead of the define: %+v", row)
		}
		if f.entry(t, "alpha").Assignment.Head.Generation != 2 {
			t.Fatal("the fixture's define moved")
		}
	})

	t.Run("CommittedAwayHidden", func(t *testing.T) {
		// The ledger committed the row to another daemon: the row is not
		// this daemon's to show, whatever the registry says.
		h, f := newDirectoryFixture(t)
		dv2Commit(t, f, "alpha", 3, "bind-alpha-3")
		f.row(t, "alpha").Holder.Authority = strings.Repeat("c", 64)
		rows, _ := dv2Read(t, h)
		dv2Absent(t, rows, "alpha")
		if len(rows) != 1 || rows[0].ProjectID != "beta" {
			t.Fatalf("rows after a commit away = %+v", rows)
		}
	})
}
