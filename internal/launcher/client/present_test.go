package client_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"ataniq/internal/homeclient"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/unitid"
)

var _ homeclient.Units = (*client.Client)(nil)

// presence is the launch the cases ask about, and every scripted launcher
// they made with the names they asked, for InspectIsTheOnlyRequest.
type presence struct {
	line, recLine    string
	holder, workload string
	asked            []askedOf
}

type askedOf struct {
	s     *script
	names []string
}

func newPresence(t *testing.T) *presence {
	line, rec := record(t, "p/lead", 1, 'c')
	holder, err := rec.Tuple().UnitName(unitid.Holder)
	if err != nil {
		t.Fatal(err)
	}
	workload, err := rec.Tuple().UnitName(unitid.Workload)
	if err != nil {
		t.Fatal(err)
	}
	return &presence{line: line, recLine: strings.TrimSuffix(line, "\n"), holder: holder, workload: workload}
}

// answering is a launcher that answers every inspect with the body body
// gives for the asked name.
func (p *presence) answering(t *testing.T, body func(name string) *brokerwire.StateBody) *script {
	return newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
		name := ""
		if r, ok := req.(*brokerwire.NameRequest); ok {
			name = r.Name
		}
		return &brokerwire.OK{State: body(name)}, nil, false
	})
}

// ask asks s whether name is present, and records it.
func (p *presence) ask(t *testing.T, s *script, name string) (bool, error) {
	t.Helper()
	present, err := s.client().Present(context.Background(), []byte(p.line), name)
	p.note(s, name)
	return present, err
}

func (p *presence) note(s *script, name string) {
	for i := range p.asked {
		if p.asked[i].s == s {
			p.asked[i].names = append(p.asked[i].names, name)
			return
		}
	}
	p.asked = append(p.asked, askedOf{s, []string{name}})
}

// fakeBody is leadunit.Fake's state of a unit, as the launcher's inspect
// sends a manager's state (internal/launcher's stateBody).
func fakeBody(t *testing.T, unit string) *brokerwire.StateBody {
	t.Helper()
	f := leadunit.NewFake(leadunit.NewFakeClock(time.Unix(1_800_000_000, 0)))
	st, err := f.Inspect(context.Background(), unit)
	if err != nil {
		t.Fatal(err)
	}
	if st.Loaded || st.Active != leadunit.ActiveUnknown {
		t.Fatalf("the fake's state of a unit it lacks is loaded %v, %s", st.Loaded, st.Active)
	}
	return &brokerwire.StateBody{
		Unit: st.Unit, Loaded: st.Loaded, Active: string(st.Active), InvocationID: st.InvocationID,
		ControlGroup: st.ControlGroup, ControlGroupID: st.ControlGroupID, MainPID: st.MainPID, BootID: st.BootID,
		Parent: st.Parent, Names: append([]string{}, st.Names...), Transient: st.Transient,
		FragmentPath: st.FragmentPath, SourcePath: st.SourcePath, DropInPaths: append([]string{}, st.DropInPaths...),
		Slice: st.Slice, User: st.User,
	}
}

type presenceCase struct {
	name string
	run  func(t *testing.T, p *presence)
}

var presenceCases = []presenceCase{
	{"LoadedIsPresent", func(t *testing.T, p *presence) {
		s := p.answering(t, func(name string) *brokerwire.StateBody { return stateBody(name, true) })
		for _, name := range []string{p.holder, p.workload} {
			if present, err := p.ask(t, s, name); !present || err != nil {
				t.Errorf("a loaded, active unit: %v %v", present, err)
			}
		}
	}},

	{"NotLoadedInactiveIsAbsent", func(t *testing.T, p *presence) {
		for what, body := range map[string]func(name string) *brokerwire.StateBody{
			// The launcher's answer for a unit the manager does not have: the
			// system manager maps not-found to not loaded, active unknown.
			"not loaded, unknown (the launcher's not-found answer)": func(name string) *brokerwire.StateBody { return stateBody(name, false) },
			"not loaded, inactive": func(name string) *brokerwire.StateBody {
				b := stateBody(name, false)
				b.Active = string(leadunit.ActiveInactive)
				return b
			},
			"leadunit.Fake's state of a unit it lacks": func(name string) *brokerwire.StateBody { return fakeBody(t, name) },
		} {
			s := p.answering(t, body)
			for _, name := range []string{p.holder, p.workload} {
				if present, err := p.ask(t, s, name); present || err != nil {
					t.Errorf("%s: %v %v", what, present, err)
				}
			}
		}
	}},

	{"NotLoadedOtherStateIsPresent", func(t *testing.T, p *presence) {
		bodies := map[string]func(b *brokerwire.StateBody){}
		for _, a := range []leadunit.ActiveState{leadunit.ActiveFailed, leadunit.ActiveActivating, leadunit.ActiveDeactivating, leadunit.ActiveActive} {
			bodies["not loaded, "+string(a)] = func(b *brokerwire.StateBody) { b.Active = string(a) }
		}
		// Not loaded, unknown or inactive, but with a sign of life.
		for _, a := range []leadunit.ActiveState{leadunit.ActiveUnknown, leadunit.ActiveInactive} {
			bodies["not loaded, "+string(a)+", an invocation"] = func(b *brokerwire.StateBody) { b.Active, b.InvocationID = string(a), inv }
			bodies["not loaded, "+string(a)+", a control group"] = func(b *brokerwire.StateBody) { b.Active, b.ControlGroup = string(a), cgroup }
			bodies["not loaded, "+string(a)+", a control group id"] = func(b *brokerwire.StateBody) { b.Active, b.ControlGroupID = string(a), "1:2:0" }
			bodies["not loaded, "+string(a)+", a main process"] = func(b *brokerwire.StateBody) { b.Active, b.MainPID = string(a), 77 }
		}
		for what, edit := range bodies {
			s := p.answering(t, func(name string) *brokerwire.StateBody {
				b := stateBody(name, false)
				edit(b)
				return b
			})
			if present, err := p.ask(t, s, p.holder); !present || err != nil {
				t.Errorf("%s: %v %v", what, present, err)
			}
		}
	}},

	{"RefusalIsPresent", func(t *testing.T, p *presence) {
		for _, code := range []string{brokerwire.CodeUnavailable, brokerwire.CodeNotLoaded, brokerwire.CodeUnbound} {
			s := newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
				return nil, &brokerwire.Refused{Code: code, Detail: "test refusal"}, false
			})
			present, err := p.ask(t, s, p.workload)
			var ref *client.Refusal
			if !present || !errors.As(err, &ref) || ref.Code != code {
				t.Errorf("refusal %s: %v %v", code, present, err)
			}
		}
	}},

	{"UnreachableIsPresent", func(t *testing.T, p *presence) {
		// A dial that fails.
		dials := 0
		c, err := client.New(client.Config{
			Dial:  func(context.Context) (net.Conn, error) { dials++; return nil, errors.New("no launcher here") },
			Peers: &peercred.Fake{Cred: peercred.Cred{}}, Timeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		if present, err := c.Present(context.Background(), []byte(p.line), p.holder); !present || err == nil || dials != 1 {
			t.Errorf("a failed dial: %v %v, %d dials", present, err, dials)
		}
		// A peer that is not root: nothing is written.
		s := p.answering(t, func(name string) *brokerwire.StateBody { return stateBody(name, false) })
		s.peer.UID = 1000
		if present, err := p.ask(t, s, p.holder); !present || err == nil {
			t.Errorf("a peer that is not root: %v %v", present, err)
		}
		// A dropped connection.
		s = newScript(t, func(kind byte, req brokerwire.Request) (*brokerwire.OK, *brokerwire.Refused, bool) {
			return nil, nil, true
		})
		if present, err := p.ask(t, s, p.holder); !present || err == nil {
			t.Errorf("a dropped connection: %v %v", present, err)
		}
	}},

	{"UnreadableLineIsPresentNoDial", func(t *testing.T, p *presence) {
		s := p.answering(t, func(name string) *brokerwire.StateBody { return stateBody(name, false) })
		for what, line := range map[string][]byte{"a line that does not decode": []byte("not a launch record\n"), "an empty line": nil} {
			if present, err := s.client().Present(context.Background(), line, p.holder); !present || err == nil {
				t.Errorf("%s: %v %v", what, present, err)
			}
		}
		if n := s.dials.Load(); n != 0 {
			t.Errorf("%d dials", n)
		}
	}},

	{"OtherUnitIsPresentNoDial", func(t *testing.T, p *presence) {
		s := p.answering(t, func(name string) *brokerwire.StateBody { return stateBody(name, false) })
		present, err := s.client().Present(context.Background(), []byte(p.line), "ataniq-other.service")
		if !present || !errors.Is(err, leadunit.ErrUnbound) {
			t.Errorf("another unit: %v %v", present, err)
		}
		if n := s.dials.Load(); n != 0 {
			t.Errorf("%d dials", n)
		}
	}},
}

func TestUnitPresence(t *testing.T) {
	p := newPresence(t)
	for _, c := range presenceCases {
		t.Run(c.name, func(t *testing.T) { c.run(t, p) })
	}

	t.Run("InspectIsTheOnlyRequest", func(t *testing.T) {
		// Every case again, so that this one stands alone.
		all := newPresence(t)
		for _, c := range presenceCases {
			c.run(t, all)
		}
		requests := 0
		for _, a := range all.asked {
			a.s.mu.Lock()
			got := append([]served(nil), a.s.got...)
			a.s.mu.Unlock()
			for _, g := range got {
				requests++
				r, ok := g.req.(*brokerwire.NameRequest)
				if g.kind != brokerwire.KindInspect || !ok {
					t.Errorf("the launcher received request kind %d", g.kind)
					continue
				}
				if r.Line != all.recLine {
					t.Error("an inspect did not carry the record's line without its LF")
				}
				found := false
				for _, name := range a.names {
					found = found || r.Name == name
				}
				if !found {
					t.Errorf("an inspect asked for %q, which the case did not ask", r.Name)
				}
			}
		}
		if requests == 0 {
			t.Fatal("no case sent a request")
		}
	})
}
