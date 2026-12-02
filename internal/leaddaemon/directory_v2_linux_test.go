package leaddaemon

import (
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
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

func TestDirectoryRegistryFallbackStale(t *testing.T) {
	t.Run("NoSnapshotRowsFromRegistry", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		// The snapshot's rows, were there any, are not read without Present.
		f.snap = DirectorySnapshot{Rows: f.snap.Rows[:0], Stale: true, Reason: "home-unreachable"}
		rows, _ := dv2Read(t, h)
		if len(rows) != 2 {
			t.Fatalf("rows with the home down = %+v", rows)
		}
		for _, row := range rows {
			define := f.entry(t, row.ProjectID).Assignment.Head
			if !row.Stale || row.StaleReason != "home-unreachable" || row.Generation != define.Generation ||
				row.BindingID != define.BindingID || row.Launch == nil || row.Launch.Epoch != 7 {
				t.Fatalf("fallback row = %+v", row)
			}
		}
	})

	t.Run("FallbackSameTargetAsSnapshot", func(t *testing.T) {
		// For an unchanged ledger the target and the launch are the same with
		// the home up and down, so a window opened earlier still names a
		// visible row for the brake.
		h, f := newDirectoryFixture(t)
		up, _ := dv2Read(t, h)
		dv2HomeDown(f, "home-unreachable")
		down, _ := dv2Read(t, h)
		if len(up) != 2 || len(down) != 2 {
			t.Fatalf("up %+v, down %+v", up, down)
		}
		for i := range up {
			if up[i].Target != down[i].Target || up[i].DirectoryTarget != down[i].DirectoryTarget ||
				up[i].Launch == nil || down[i].Launch == nil || up[i].Launch.ID() != down[i].Launch.ID() ||
				up[i].Stale || !down[i].Stale {
				t.Fatalf("row %d: up %+v, down %+v", i, up[i], down[i])
			}
		}
	})

	t.Run("ReasonCarried", func(t *testing.T) {
		for _, reason := range []string{"home-unreachable", "witness-stale", "registry-behind", "serve-check", "snapshot-malformed", strings.Repeat("a", 64)} {
			h, f := newDirectoryFixture(t)
			dv2HomeDown(f, reason)
			rows, _ := dv2Read(t, h)
			for _, row := range rows {
				if !row.Stale || row.StaleReason != reason {
					t.Fatalf("reason %q: row %+v", reason, row)
				}
			}
		}
	})

	t.Run("ReasonSanitized", func(t *testing.T) {
		for _, reason := range []string{"Home-Down", "home down", "home_down", "é", "home\nunreachable", strings.Repeat("a", 65), "-\x00"} {
			for _, present := range []bool{false, true} {
				h, f := newDirectoryFixture(t)
				f.snap.Present, f.snap.Stale, f.snap.Reason = present, true, reason
				rows, _ := dv2Read(t, h)
				if len(rows) != 2 {
					t.Fatalf("reason %q, present %v: rows %+v", reason, present, rows)
				}
				for _, row := range rows {
					if !row.Stale || row.StaleReason != "stale" {
						t.Fatalf("reason %q, present %v: row %+v", reason, present, row)
					}
				}
			}
		}
	})

	t.Run("NoReasonStillStale", func(t *testing.T) {
		cases := map[string]func(*directoryFixture){
			// No snapshot and no word from the port, even one that says it
			// is not stale.
			"AbsentNotStale": func(f *directoryFixture) { f.snap = DirectorySnapshot{} },
			"AbsentStale":    func(f *directoryFixture) { f.snap = DirectorySnapshot{Stale: true} },
		}
		for name, change := range cases {
			h, f := newDirectoryFixture(t)
			change(f)
			rows, _ := dv2Read(t, h)
			for _, row := range rows {
				if len(rows) != 2 || !row.Stale || row.StaleReason != "no-snapshot" {
					t.Fatalf("%s: rows %+v", name, rows)
				}
			}
		}
		// A stale snapshot that is present but gives no reason.
		h, f := newDirectoryFixture(t)
		f.snap.Stale = true
		rows, _ := dv2Read(t, h)
		for _, row := range rows {
			if len(rows) != 2 || !row.Stale || row.StaleReason != "stale" {
				t.Fatalf("present, stale, no reason: rows %+v", rows)
			}
		}
		// No snapshot port at all.
		_, g := newDirectoryFixture(t)
		bare := NewDirectoryHandler(g, nil, instanceid.Identity{Binding: instanceid.Binding{Authority: strings.Repeat("a", 64), Incarnation: dv2Incarnation}},
			func(clientapi.Principal) DirectoryScope { return g.scope })
		rows, _ = dv2Read(t, bare)
		for _, row := range rows {
			if len(rows) != 2 || !row.Stale || row.StaleReason != "no-snapshot" {
				t.Fatalf("no snapshot port: rows %+v", rows)
			}
		}
	})

	t.Run("StaleSnapshotMarked", func(t *testing.T) {
		// A snapshot that is present but not fresh gives its rows, stale.
		h, f := newDirectoryFixture(t)
		f.snap.Stale, f.snap.Reason = true, "witness-stale"
		dv2Commit(t, f, "alpha", 3, "bind-alpha-3")
		rows, _ := dv2Read(t, h)
		if len(rows) != 2 || dv2Find(t, rows, "alpha").Generation != 3 {
			t.Fatalf("stale snapshot rows = %+v", rows)
		}
		for _, row := range rows {
			if !row.Stale || row.StaleReason != "witness-stale" {
				t.Fatalf("stale snapshot row = %+v", row)
			}
		}
	})

	t.Run("FreshSnapshotNotStale", func(t *testing.T) {
		h, f := newDirectoryFixture(t)
		// A reason without Stale is not carried.
		f.snap.Reason = "home-unreachable"
		rows, _ := dv2Read(t, h)
		for _, row := range rows {
			if len(rows) != 2 || row.Stale || row.StaleReason != "" {
				t.Fatalf("fresh snapshot rows = %+v", rows)
			}
		}
	})

	t.Run("SnapshotRowMissingHidden", func(t *testing.T) {
		// With a snapshot, a key the ledger does not hold is not shown, stale
		// or not.
		for _, stale := range []bool{false, true} {
			h, f := newDirectoryFixture(t)
			f.snap.Stale, f.snap.Reason = stale, "witness-stale"
			f.dropRow("alpha")
			rows, _ := dv2Read(t, h)
			dv2Absent(t, rows, "alpha")
			if len(rows) != 1 || rows[0].ProjectID != "beta" {
				t.Fatalf("stale %v: rows %+v", stale, rows)
			}
		}
		// Two rows with one key: the snapshot cannot be used, and the rows
		// come from the registry, stale.
		h, f := newDirectoryFixture(t)
		f.snap.Rows = append(f.snap.Rows, *f.row(t, "alpha"))
		rows, _ := dv2Read(t, h)
		for _, row := range rows {
			if len(rows) != 2 || !row.Stale || row.StaleReason != "snapshot-malformed" {
				t.Fatalf("duplicate key: rows %+v", rows)
			}
		}
	})

	t.Run("NoAssignmentDropped", func(t *testing.T) {
		for name, change := range map[string]func(*leadregistry.Assignment) *leadregistry.Assignment{
			"NoAssignment":   func(*leadregistry.Assignment) *leadregistry.Assignment { return nil },
			"GenerationZero": func(a *leadregistry.Assignment) *leadregistry.Assignment { a.Head.Generation = 0; return a },
			"NoBindingID":    func(a *leadregistry.Assignment) *leadregistry.Assignment { a.Head.BindingID = ""; return a },
			"KeyProject":     func(a *leadregistry.Assignment) *leadregistry.Assignment { a.Head.Key.Project = "beta"; return a },
		} {
			for _, down := range []bool{false, true} {
				h, f := newDirectoryFixture(t)
				if down {
					dv2HomeDown(f, "home-unreachable")
				}
				a := *f.entry(t, "alpha").Assignment
				f.entry(t, "alpha").Assignment = change(&a)
				rows, _ := dv2Read(t, h)
				dv2Absent(t, rows, "alpha")
				if len(rows) != 1 {
					t.Fatalf("%s, home down %v: rows %+v", name, down, rows)
				}
			}
		}
		// A snapshot row with no generation or binding is not shown either.
		h, f := newDirectoryFixture(t)
		f.row(t, "alpha").Head.Generation = 0
		rows, _ := dv2Read(t, h)
		dv2Absent(t, rows, "alpha")
	})

	t.Run("MalformedLaunchDropped", func(t *testing.T) {
		for name, change := range map[string]func(*leadregistry.Intent){
			"EpochZero":   func(in *leadregistry.Intent) { in.Epoch = 0 },
			"IntentUpper": func(in *leadregistry.Intent) { in.ID = strings.ToUpper(in.ID) },
			"IntentShort": func(in *leadregistry.Intent) { in.ID = in.ID[:31] },
			"IntentEmpty": func(in *leadregistry.Intent) { in.ID = "" },
			"NoBinding":   func(in *leadregistry.Intent) { in.Binding = nil },
		} {
			for _, down := range []bool{false, true} {
				h, f := newDirectoryFixture(t)
				if down {
					dv2HomeDown(f, "home-unreachable")
				}
				change(f.entry(t, "alpha").Intent)
				rows, _ := dv2Read(t, h)
				dv2Absent(t, rows, "alpha")
				if len(rows) != 1 {
					t.Fatalf("%s, home down %v: rows %+v", name, down, rows)
				}
			}
		}
	})

	t.Run("ScratchEntriesNoRows", func(t *testing.T) {
		// A scratch registry (version 2), defined and launched, has no
		// assignment in any entry: it gives no rows, with a snapshot that
		// holds the key or without one.
		root := filepath.Join(t.TempDir(), "state")
		enrollTestProjects(t, root, "alpha")
		id, err := instanceid.Load(root)
		if err != nil {
			t.Fatal(err)
		}
		reg, err := leadregistry.Open(filepath.Join(root, RegistryDirName), leadregistry.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer closeTestRegistry(t, reg)
		role := lead(t, "alpha")
		if _, err := reg.Define(role, leadregistry.ManagerAtaniq, profile()); err != nil {
			t.Fatal(err)
		}
		if _, err := reg.BeginLaunch(role); err != nil {
			t.Fatal(err)
		}
		entries, err := reg.List()
		if err != nil || len(entries) != 1 || entries[0].Assignment != nil || entries[0].Intent == nil {
			t.Fatalf("scratch entries = %+v, %v", entries, err)
		}
		head := dv2Head(id.Authority, "alpha", 2, "bind-alpha")
		holder := dv2Holder(id.Authority, head)
		holder.Incarnation = id.Incarnation
		for _, snap := range []DirectorySnapshot{
			{Present: true, Rows: []DirectoryLedgerRow{{Head: head, Holder: holder}}},
			{Stale: true, Reason: "home-unreachable"},
		} {
			h := NewDirectoryHandler(reg, dv2Fixed(snap), id, func(clientapi.Principal) DirectoryScope { return DirectoryScope{"alpha": ""} })
			if rows, _ := dv2Read(t, h); len(rows) != 0 {
				t.Fatalf("scratch registry rows = %+v", rows)
			}
		}
	})

	t.Run("NeverLaunchedNullLaunch", func(t *testing.T) {
		for _, down := range []bool{false, true} {
			h, f := newDirectoryFixture(t)
			if down {
				dv2HomeDown(f, "home-unreachable")
			}
			alpha := f.entry(t, "alpha")
			alpha.Epoch, alpha.Intent = 0, nil
			rows, s := dv2Read(t, h)
			row := dv2Find(t, rows, "alpha")
			if row.Launch != nil || dv2Find(t, rows, "beta").Launch == nil {
				t.Fatalf("home down %v: rows %+v", down, rows)
			}
			res := s.ask(s.target, clientapi.OpDirectoryList)
			if !res.OK || !strings.Contains(string(res.Result), `"launch":null`) {
				t.Fatalf("home down %v: wire = %s", down, res.Result)
			}
		}
	})
}

// dv2Fixed is a snapshot port with one value.
type dv2Fixed DirectorySnapshot

func (s dv2Fixed) DirectorySnapshot() DirectorySnapshot { return DirectorySnapshot(s) }
