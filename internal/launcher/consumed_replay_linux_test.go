package launcher

import (
	"os"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
)

func TestConsumedReplayRules(t *testing.T) {
	hdr, err := encodeLine(headerLine{Format: headerFormat, LauncherID: strings.Repeat("ab", 16), Version: 1})
	if err != nil {
		t.Fatal(err)
	}
	h := strings.TrimSuffix(string(hdr), "\n")
	cons := consumedFor(t, "p/lead", 1, intentOf('a'), nil, bootA)
	coord := consumedFor(t, "p/coord/f", 1, intentOf('b'), &launchRef{Intent: intentOf('a'), RoleEpoch: 1}, bootA)
	holder, workload := cons.Names[0], cons.Names[1]
	type step = record
	build := func(steps ...step) (*consumedState, error) {
		st, err := newState([]byte(h))
		if err != nil {
			return nil, err
		}
		for _, r := range steps {
			b := r.base()
			b.Seq, b.PrevHash, b.Kind = st.headSeq+1, st.headHash, r.kind()
			line, err := encodeLine(r)
			if err != nil {
				return nil, err
			}
			commit, err := st.accept(r, line[:len(line)-1])
			if err != nil {
				return nil, err
			}
			commit()
		}
		return st, nil
	}
	if _, err := build(cons, &sendRec{Name: holder}, &resultRec{Name: holder, Outcome: outcomeLost},
		&observedRec{Name: holder, InvocationID: invA, CgroupPath: "/a", CgroupID: "1"}, &goneRec{Name: holder, InvocationID: invA},
		&neverSentRec{Name: workload}, coord); err != nil {
		t.Fatalf("a legal sequence: %v", err)
	}
	cons2 := func() *consumedRec { c := *cons; c.Names = []string{holder, workload}; return &c }
	bad := map[string][]step{
		"send twice":                     {cons, &sendRec{Name: holder}, &sendRec{Name: holder}},
		"send of an unknown name":        {cons, &sendRec{Name: "ataniq-m2-" + strings.Repeat("0", 32) + "-holder.service"}},
		"result before send":             {cons, &resultRec{Name: holder, Outcome: outcomeOK}},
		"result twice":                   {cons, &sendRec{Name: holder}, &resultRec{Name: holder, Outcome: outcomeOK}, &resultRec{Name: holder, Outcome: outcomeLost}},
		"result with another outcome":    {cons, &sendRec{Name: holder}, &resultRec{Name: holder, Outcome: "maybe"}},
		"after result refused":           {cons, &sendRec{Name: holder}, &resultRec{Name: holder, Outcome: outcomeRefused}, &fencedRec{Name: holder}},
		"observed before send":           {cons, &observedRec{Name: holder, InvocationID: invA, CgroupPath: "/a", CgroupID: "1"}},
		"observed twice":                 {cons, &sendRec{Name: holder}, &observedRec{Name: holder, InvocationID: invA, CgroupPath: "/a", CgroupID: "1"}, &observedRec{Name: holder, InvocationID: invA, CgroupPath: "/a", CgroupID: "1"}},
		"observed without an invocation": {cons, &sendRec{Name: holder}, &observedRec{Name: holder, CgroupPath: "/a", CgroupID: "1"}},
		"gone without observed":          {cons, &sendRec{Name: holder}, &goneRec{Name: holder, InvocationID: invA}},
		"gone of another invocation":     {cons, &sendRec{Name: holder}, &observedRec{Name: holder, InvocationID: invA, CgroupPath: "/a", CgroupID: "1"}, &goneRec{Name: holder, InvocationID: invB}},
		"never-sent after send":          {cons, &sendRec{Name: holder}, &neverSentRec{Name: holder}},
		"closed twice":                   {cons, &fencedRec{Name: holder}, &bootEndedRec{Name: holder}},
		"consumed twice":                 {cons, cons2()},
		"a supervisor":                   {consumedFor(t, "supervisor", 1, intentOf('a'), nil, bootA)},
		"coordinator without a parent":   {func() record { c := *coord; c.Parent = nil; return &c }()},
		"lead with a parent":             {func() record { c := *cons; c.Parent = &launchRef{Intent: intentOf('a'), RoleEpoch: 1}; return &c }()},
		"names of two launches":          {func() record { c := *cons; c.Names = []string{holder, coord.Names[1]}; return &c }()},
		"a workload name first":          {func() record { c := *cons; c.Names = []string{workload, holder}; return &c }()},
		"epoch 0":                        {func() record { c := *cons; c.LaunchID.RoleEpoch = 0; return &c }()},
		"boot id that is not one":        {func() record { c := *cons; c.BootID = "boot"; return &c }()},
	}
	for name, steps := range bad {
		if _, err := build(steps...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := newState([]byte(strings.Replace(h, `"version":1`, `"version":2`, 1))); err == nil {
		t.Error("a header of version 2")
	}
	if _, err := replay([]byte(h)); err == nil {
		t.Error("a file without a final LF")
	}
}

// A line whose kind is not of the table puts none of the kind's text in an
// error: the reason of a degraded record is the detail of a record-rollback
// refusal, which the daemon reads.
func TestConsumedUnknownKindNamesNoText(t *testing.T) {
	spoil := func(t *testing.T, path string) {
		t.Helper()
		b := readFile(t, path)
		bad := strings.Replace(b, `"kind":"send"`, `"kind":"held-text-7f3a91"`, 1)
		if bad == b {
			t.Fatal("the record holds no send line")
		}
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("the store", func(t *testing.T) {
		tr := newTree(t)
		c := tr.storeOf(newClock())
		leadLaunch(t, c, 1, intentOf('a'), bootA)
		c.Close()
		spoil(t, tr.recordPath())
		c = tr.storeOf(newClock())
		if !c.degraded || !strings.Contains(c.why, "line 3") || strings.Contains(c.why, "held") {
			t.Errorf("degraded %v, why %q, want it to name line 3 and not the kind", c.degraded, c.why)
		}
	})
	t.Run("the refusal", func(t *testing.T) {
		rg := newRig(t)
		rg.startLead(1, 'a')
		rg.srv.Close()
		spoil(t, rg.tree.recordPath())
		rg.start()
		line, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		_, ref := rg.startHolder(line)
		if ref == nil || ref.Code != brokerwire.CodeRecordRollback || strings.Contains(ref.Detail, "held") {
			t.Errorf("refusal %+v, want record-rollback without the kind", ref)
		}
	})
}
