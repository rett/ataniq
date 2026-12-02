package leaddaemon

import (
	"context"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/homeclient"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/unitid"
)

// mrJudge is the restart judgement of the rig's registry over the fake
// launcher, with its log and its notices.
type mrJudge struct {
	*restartJudge
	lines   *mrLines
	notices *mrNoticeLog
}

func (r *mrRig) judge(b *mrBroker) mrJudge {
	r.t.Helper()
	lines, notices := &mrLines{}, &mrNoticeLog{}
	return mrJudge{restartJudge: &restartJudge{reg: r.reg, launcher: consumedQuery{b.client(r.t)}, notices: notices, logf: lines.logf},
		lines: lines, notices: notices}
}

// size is the journal's size.
func (r *mrRig) size() int {
	r.t.Helper()
	b, err := os.ReadFile(r.regDir() + "/" + leadregistry.FileName)
	if err != nil {
		r.t.Fatal(err)
	}
	return len(b)
}

// current is the current intent of the lead of project.
func (r *mrRig) current(project string) leadregistry.Intent {
	r.t.Helper()
	e, err := r.reg.Get(mrRole(r.t, project))
	if err != nil || e.Intent == nil {
		r.t.Fatalf("Get(%s): %v", project, err)
	}
	return *e.Intent
}

func (j mrJudge) logged(part string) int {
	n := 0
	for _, l := range j.lines.all() {
		if strings.Contains(l, part) {
			n++
		}
	}
	return n
}

func TestManagedRestart(t *testing.T) {
	ctx := context.Background()

	t.Run("UnsentPendingClosedAbandoned", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		line, in := r.launch("alpha")
		b := newMRBroker()
		j := r.judge(b)
		if err := j.first(ctx); err != nil {
			t.Fatal(err)
		}
		got := r.current("alpha")
		if got.ID != in.ID || got.Outcome != leadregistry.OutcomeAbandoned || got.OutcomeReason != leadregistry.OutcomeReasonNeverSent {
			t.Fatalf("the owed launch is %s/%s", got.Outcome, got.OutcomeReason)
		}
		holder, workload := mrUnits(t, line)
		if _, asked := b.counts(); !slices.Equal(asked, []string{holder, workload}) {
			t.Fatalf("asked %v, want both unit names", asked)
		}
		if j.left() || len(j.notices.got) != 0 {
			t.Fatalf("left %v, notices %d", j.left(), len(j.notices.got))
		}
		inh, _ := r.reg.Inhibitions()
		if len(inh) != 0 {
			t.Fatalf("an unsent launch inhibited %d keys", len(inh))
		}
	})

	t.Run("ConsumedPendingInhibited", func(t *testing.T) {
		for _, which := range []string{"holder", "workload"} {
			r := newMRRig(t)
			r.define("alpha")
			line, in := r.launch("alpha")
			holder, workload := mrUnits(t, line)
			b := newMRBroker()
			if which == "holder" {
				b.consume(holder)
			} else {
				b.consume(workload)
			}
			j := r.judge(b)
			if err := j.first(ctx); err != nil {
				t.Fatal(err)
			}
			if got := r.current("alpha"); got.ID != in.ID || got.Outcome != leadregistry.OutcomePending {
				t.Fatalf("%s consumed: the launch is %s", which, got.Outcome)
			}
			inh, err := r.reg.Inhibitions()
			want := assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
			if err != nil || len(inh) != 1 || inh[0].Reason != leadregistry.InhibitUnitWithoutRecord ||
				inh[0].Key != r.key("alpha") || inh[0].Launch == nil || *inh[0].Launch != want {
				t.Fatalf("%s consumed: inhibitions %+v %v", which, inh, err)
			}
			if len(j.notices.got) != 1 || j.notices.got[0].Kind != homeclient.DispositionUnitWithoutRecord || j.left() {
				t.Fatalf("%s consumed: notices %+v, left %v", which, j.notices.got, j.left())
			}
			// A later run judges the same launch again and writes nothing new.
			size := r.size()
			again := r.judge(b)
			if err := again.first(ctx); err != nil {
				t.Fatal(err)
			}
			if r.size() != size || len(again.notices.got) != 0 {
				t.Fatalf("%s consumed: a second run wrote %d bytes and raised %d notices", which, r.size()-size, len(again.notices.got))
			}
		}
	})

	t.Run("LauncherDownWritesNothingAndRetries", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		_, in := r.launch("alpha")
		b := newMRBroker()
		b.setDown(true)
		j := r.judge(b)
		size := r.size()
		if err := j.first(ctx); err != nil {
			t.Fatalf("a launcher that is down is not an error: %v", err)
		}
		if err := j.again(ctx); err != nil {
			t.Fatal(err)
		}
		if r.size() != size || !j.left() || r.current("alpha").Outcome != leadregistry.OutcomePending {
			t.Fatal("a launcher that is down made the judgement write")
		}
		if n := j.logged("(unavailable)"); n != 1 {
			t.Fatalf("the code was logged %d times while it did not change", n)
		}
		b.setDown(false)
		if err := j.again(ctx); err != nil {
			t.Fatal(err)
		}
		if got := r.current("alpha"); got.ID != in.ID || got.Outcome != leadregistry.OutcomeAbandoned || j.left() {
			t.Fatalf("after the launcher came back: %s, left %v", got.Outcome, j.left())
		}
	})

	t.Run("RequestedEntryLeftToTheRestartPass", func(t *testing.T) {
		r := newMRRig(t)
		role := r.define("alpha")
		_, in := r.launch("alpha")
		if _, err := r.reg.RecordDispatch(role, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, unitid.Holder,
			leadregistry.DispatchChange{Stage: leadregistry.StageRequested}); err != nil {
			t.Fatal(err)
		}
		b := newMRBroker()
		j := r.judge(b)
		size := r.size()
		if err := j.first(ctx); err != nil {
			t.Fatal(err)
		}
		if err := j.again(ctx); err != nil {
			t.Fatal(err)
		}
		kinds, _ := b.counts()
		if len(kinds) != 0 || r.size() != size || j.left() || r.current("alpha").Outcome != leadregistry.OutcomePending {
			t.Fatalf("a requested launch was judged: kinds %v", kinds)
		}
		if n := j.logged("left to the restart pass"); n != 1 {
			t.Fatalf("logged %d times", n)
		}
	})

	t.Run("ClosedLaunchUntouched", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		_, in = r.launch("beta")
		r.outcome("beta", in, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
		b := newMRBroker()
		j := r.judge(b)
		size := r.size()
		if err := j.first(ctx); err != nil {
			t.Fatal(err)
		}
		kinds, _ := b.counts()
		if len(kinds) != 0 || r.size() != size || j.left() || len(j.lines.all()) != 0 {
			t.Fatalf("closed launches were judged: kinds %v, lines %v", kinds, j.lines.all())
		}
	})

	t.Run("OnlyConsumedIsAsked", func(t *testing.T) {
		// The port has the one query, and the launcher sees nothing else.
		if n := reflect.TypeOf((*restartLauncher)(nil)).Elem().NumMethod(); n != 1 {
			t.Fatalf("the judgement's launcher port has %d methods", n)
		}
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		line, _ := r.launch("alpha")
		r.launch("beta")
		holder, _ := mrUnits(t, line)
		b := newMRBroker()
		b.consume(holder)
		j := r.judge(b)
		if err := j.first(ctx); err != nil {
			t.Fatal(err)
		}
		kinds, asked := b.counts()
		if len(kinds) != 1 || kinds[brokerwire.KindConsumed] != 4 || len(asked) != 4 || b.starts() != 0 {
			t.Fatalf("the launcher saw %v", kinds)
		}
	})

	// The owed set is fixed at the first judgement: a launch bound after it
	// (the live home client's catch-up, or a start between its bind and its
	// request) is the live daemon's, and is neither asked about nor closed.
	t.Run("BoundAfterTheFirstRoundUntouched", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		r.launch("alpha")
		b := newMRBroker()
		b.setDown(true)
		j := r.judge(b)
		if err := j.first(ctx); err != nil {
			t.Fatal(err)
		}
		line, in := r.launch("beta")
		b.setDown(false)
		if err := j.again(ctx); err != nil {
			t.Fatal(err)
		}
		if got := r.current("beta"); got.ID != in.ID || got.Outcome != leadregistry.OutcomePending {
			t.Fatalf("the launch bound after the first round is %s", got.Outcome)
		}
		holder, workload := mrUnits(t, line)
		if _, asked := b.counts(); slices.Contains(asked, holder) || slices.Contains(asked, workload) {
			t.Fatalf("the launcher was asked about it: %v", asked)
		}
		if r.current("alpha").Outcome != leadregistry.OutcomeAbandoned || j.left() {
			t.Fatal("the owed launch was not judged")
		}
		inh, _ := r.reg.Inhibitions()
		if len(inh) != 0 {
			t.Fatalf("%d inhibitions", len(inh))
		}
	})
}
