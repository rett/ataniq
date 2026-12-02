package command

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"
)

// The cases of TestN4 (the desk sends of N4 section 3.3) are registered by the
// files of the package, so that a slice of the work brings its own cases and
// the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}

var (
	deskP  = DeskPrincipal{Issuer: "instance", ClientID: "desk:owner"}
	otherP = DeskPrincipal{Issuer: "instance", ClientID: "desk:other"}
)

var errStore = errors.New("store failed")

// fakeTexts is a TextStore in memory with failure switches and a call log.
type fakeTexts struct {
	m                         map[string]string
	putErr, getErr, removeErr error
	listErr                   error
	calls                     []string
}

func newTexts() *fakeTexts { return &fakeTexts{m: map[string]string{}} }

func (s *fakeTexts) Put(id, text string) error {
	s.calls = append(s.calls, "put "+id)
	if s.putErr != nil {
		return s.putErr
	}
	if _, ok := s.m[id]; ok {
		return fmt.Errorf("text %s exists", id)
	}
	s.m[id] = text
	return nil
}

func (s *fakeTexts) Get(id string) (string, error) {
	s.calls = append(s.calls, "get "+id)
	if s.getErr != nil {
		return "", s.getErr
	}
	text, ok := s.m[id]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrTextMissing, id)
	}
	return text, nil
}

func (s *fakeTexts) Remove(id string) error {
	s.calls = append(s.calls, "remove "+id)
	if s.removeErr != nil {
		return s.removeErr
	}
	delete(s.m, id)
	return nil
}

func (s *fakeTexts) List() ([]string, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []string
	for id := range s.m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func (s *fakeTexts) copy() *fakeTexts {
	c := newTexts()
	for k, v := range s.m {
		c.m[k] = v
	}
	return c
}

// fakeGate answers the dispatch gate: the programmed verdict, or answer when
// it is set. mu, when set, stands for the control mutex.
type fakeGate struct {
	mu      *sync.Mutex
	verdict GateVerdict
	answer  func(GateInput) GateVerdict
	inputs  []GateInput
}

func (g *fakeGate) GateDispatch(in GateInput) GateVerdict {
	if g.mu != nil {
		g.mu.Lock()
		defer g.mu.Unlock()
	}
	g.inputs = append(g.inputs, in)
	if g.answer != nil {
		return g.answer(in)
	}
	return g.verdict
}

// deskRig is a desk machine with its fakes.
type deskRig struct {
	m     *Machine
	j     *fakeJournal
	texts *fakeTexts
	gate  *fakeGate
}

func newDesk(t *testing.T) *deskRig {
	t.Helper()
	r := &deskRig{j: &fakeJournal{}, texts: newTexts(), gate: &fakeGate{verdict: GateVerdict{Pass: true}}}
	m, err := NewDesk(testLimits(), r.j, DeskParts{Gate: r.gate, Texts: r.texts})
	if err != nil {
		t.Fatal(err)
	}
	r.m = m
	return r
}

// restore restores the rig's journal into a new machine over the same fakes.
func (r *deskRig) restore(t *testing.T, now time.Time) *deskRig {
	t.Helper()
	n := &deskRig{j: &fakeJournal{}, texts: r.texts, gate: r.gate}
	m, err := RestoreDesk(testLimits(), n.j, r.j.recs, DeskParts{Gate: r.gate, Texts: r.texts}, now)
	if err != nil {
		t.Fatal(err)
	}
	n.m = m
	return n
}

// lead2 is the target v2 (clientapi.DirectoryTarget.ID) of the lead of
// project under the authority "auth" and the role "lead", at the generation
// and binding ID.
func lead2(project string, gen uint64, binding string) string {
	return lead2Gen(project, strconv.FormatUint(gen, 10), binding)
}

// lead2Gen is lead2 with the generation field's bytes as given.
func lead2Gen(project, gen, binding string) string {
	f := func(s string) string { return strconv.Itoa(len(s)) + ":" + s }
	return "lead2/" + f("auth") + f(project) + f("lead") + f(gen) + f(binding)
}

// v2 is the target v2 of a target in these tests: its lead at generation 1.
func v2(to Target) string { return lead2(to.Project(), 1, "b1") }

// bind is a valid binding of p under epoch for the target, with an admission
// ID made from the command id.
func bind(p DeskPrincipal, epoch uint64, to Target, id string) DeskBinding {
	return DeskBinding{
		Principal: p, Epoch: epoch, Target: v2(to), Launch: "launch-" + to.Project() + "-1",
		BoundSession: "7:key-1", AdmissionID: textDigest(id)[:32],
	}
}

func deskMsg(id string, to Target) Message {
	return Message{ID: id, From: Daemon(), To: to, Kind: "send", Body: "desk body " + id}
}

// send admits a desk send of p under epoch with the given expected turn.
func (r *deskRig) send(t *testing.T, id string, p DeskPrincipal, epoch uint64, to Target, turn Turn, now time.Time) Admission {
	t.Helper()
	b := bind(p, epoch, to, id)
	b.ExpectedTurn = turn
	adm, err := r.m.SubmitDesk(deskMsg(id, to), b, now)
	if err != nil {
		t.Fatalf("SubmitDesk(%s): %v", id, err)
	}
	return adm
}
