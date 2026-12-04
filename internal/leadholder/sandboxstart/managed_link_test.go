//go:build linux

package sandboxstart

import (
	"encoding/json"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/unitid"
)

func TestManagedLink(t *testing.T) {
	tup := sampleTuple("sample")

	t.Run("TupleRoundTrip", func(t *testing.T) {
		l, err := WireLaunch(tup)
		if err != nil {
			t.Fatal(err)
		}
		if l.Role != tup.Role || l.RoleEpoch != 3 || l.Intent != tup.Launch.Intent || l.Authority != tup.Authority || l.Incarnation != tup.Incarnation {
			t.Errorf("wire launch %+v", l)
		}
		back, err := TupleOf(l)
		if err != nil {
			t.Fatal(err)
		}
		if back.Role != tup.Role || back.Launch != tup.Launch || back.Authority != tup.Authority || back.Incarnation != tup.Incarnation || back.Parent != nil {
			t.Errorf("tuple %+v, want %+v", back, tup)
		}
		bad := l
		bad.Intent = "short"
		if _, err := TupleOf(bad); err == nil {
			t.Error("a launch unitid refuses crossed")
		}
	})

	t.Run("OnlyALeadCrosses", func(t *testing.T) {
		sup := tup
		sup.Role = "supervisor"
		coord := tup
		coord.Role = "sample/coord/f1"
		coord.Parent = &unitid.Launch{Epoch: 1, Intent: strings.Repeat("d4", 16)}
		for name, x := range map[string]unitid.Tuple{"supervisor": sup, "coordinator": coord} {
			if _, err := WireLaunch(x); err == nil {
				t.Errorf("%s: WireLaunch crossed", name)
			}
			if _, err := StemOf(x); err == nil {
				t.Errorf("%s: StemOf gave a stem", name)
			}
			l := startwire.Launch{Authority: x.Authority, Incarnation: x.Incarnation, Role: x.Role, RoleEpoch: 1, Intent: x.Launch.Intent}
			if _, err := TupleOf(l); err == nil {
				t.Errorf("%s: TupleOf crossed", name)
			}
		}
	})

	t.Run("StemIsTheHolderNameWithoutItsPurpose", func(t *testing.T) {
		stem, err := StemOf(tup)
		if err != nil {
			t.Fatal(err)
		}
		h, _ := tup.UnitName(unitid.Holder)
		w, _ := tup.UnitName(unitid.Workload)
		if stem+"-holder.service" != h || stem+"-workload.service" != w || !isStem(stem) {
			t.Errorf("stem %q of %q and %q", stem, h, w)
		}
	})

	t.Run("WalkCarriesNoPathOrDetail", func(t *testing.T) {
		const mark = "zqmark"
		w := wireWalk(assert.StartWalk{Made: true, Problems: 2, PreviousStopped: true, FirstPath: "/x/" + mark, Detail: mark})
		b, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), mark) || w != (startwire.Walk{Made: true, Problems: 2}) {
			t.Errorf("wire walk %s", b)
		}
		back := walkFromWire(w, true, "the holder's words")
		if back != (assert.StartWalk{Made: true, Problems: 2, PreviousStopped: true, Detail: "the holder's words"}) {
			t.Errorf("fact %+v", back)
		}
		if walkFromWire(w, false, "").PreviousStopped {
			t.Error("the starter's walk says the previous instance stopped")
		}
	})

	t.Run("IdentitiesRoundTrip", func(t *testing.T) {
		ids := []assert.FileIdentity{{Device: 1, Inode: 2}, {Device: 3, Inode: 1 << 40}}
		if back := idsFromWire(wireIDs(ids)); len(back) != 2 || back[0] != ids[0] || back[1] != ids[1] {
			t.Errorf("identities %v", back)
		}
		if w := wireIDs(ids); w[1] != (startwire.FileID{Dev: 3, Ino: 1 << 40}) {
			t.Errorf("wire %v", w)
		}
	})

	t.Run("StepsCarryNoErrorText", func(t *testing.T) {
		const mark = "zqmark"
		recs := []StepRecord{{Name: StepValidate, Status: StepOK}, {Name: StepCheck, Status: StepFailed, Error: mark}}
		w := wireSteps(recs)
		b, _ := json.Marshal(w)
		if strings.Contains(string(b), mark) || len(w) != 2 || w[1] != (startwire.Step{Name: StepCheck, Status: "failed"}) {
			t.Errorf("wire steps %s", b)
		}
		if back := stepsFromWire(w); back[1] != (StepRecord{Name: StepCheck, Status: StepFailed}) {
			t.Errorf("records %v", back)
		}
	})

	t.Run("MaxSpecBytesAgree", func(t *testing.T) {
		if startwire.MaxSpecBytes != assert.MaxSpecBytes {
			t.Errorf("startwire.MaxSpecBytes %d, assert.MaxSpecBytes %d", startwire.MaxSpecBytes, assert.MaxSpecBytes)
		}
	})

	t.Run("LaunchFolderOfTheHookFolder", func(t *testing.T) {
		stem, _ := StemOf(tup)
		got, err := LaunchFolderOf("/r/i/hook/" + stem)
		if err != nil || got != "/r/i/holder/"+stem {
			t.Errorf("launch folder %q, %v", got, err)
		}
		for _, bad := range []string{"/r/i/x/" + stem, "r/i/hook/" + stem, "/r/i/hook/not-a-stem", "/r/i/hook/" + stem + "/", "/hook/" + stem} {
			if _, err := LaunchFolderOf(bad); err == nil {
				t.Errorf("%q: not refused", bad)
			}
		}
	})
}
