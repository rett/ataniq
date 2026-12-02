package consoleclient

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/clientapi"
)

// The dev launch member as the console reads it: the view and the leads
// listing carry a copy of it, a malformed one gives neither.

// bandFixture is a made-up dev launch member.
func bandFixture() *clientapi.DevLaunch {
	return &clientapi.DevLaunch{
		WaiverSHA256: strings.Repeat("0123456789abcdef", 4),
		Words:        "acorn almond anchor anvil apple arrow aspen atlas",
		NotAfter:     time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC),
		Epoch:        3,
		Projects:     []string{"alpha", "beta"},
	}
}

// bandHandler is a clientapi.Handler whose hello and status carry the members
// it holds.
type bandHandler struct {
	hello, status *clientapi.DevLaunch
	statusResult  clientapi.StatusResult
}

func (h *bandHandler) Hello(context.Context) clientapi.HelloResult {
	r := clientapi.HelloResult{Version: "0.0.0-test"}
	r.DevLaunch = h.hello.Clone()
	return r
}

func (h *bandHandler) Status(context.Context) (clientapi.StatusResult, error) {
	r := h.statusResult
	r.DevLaunch = h.status.Clone()
	return r, nil
}

// withMember returns the JSON object result with the text member appended
// once for each of members, as a raw result: the real server refuses to
// write a malformed member.
func withMember(t *testing.T, result any, members ...string) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.TrimSuffix(string(raw), "}")
	for _, m := range members {
		s += `,"dev_launch":` + m
	}
	return json.RawMessage(s + "}")
}

// rawResult is a success line carrying a raw result.
func rawResult(t *testing.T, req clientapi.Request, result json.RawMessage) []byte {
	t.Helper()
	return respLine(t, clientapi.Response{Protocol: clientapi.Protocol, RequestID: req.RequestID, OK: true, Result: result})
}

func bandMemberJSON(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(bandFixture())
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

const sevenWordsMember = `{"waiver_sha256":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",` +
	`"words":"acorn almond anchor anvil apple arrow aspen","not_after":"2026-01-08T00:00:00Z","epoch":3,"projects":["alpha","beta"]}`

const emptyListing = `{"max_running":2,"running":0,"leads":[]}`

func TestDevLaunchView(t *testing.T) {
	t.Run("ReadCarriesBand", func(t *testing.T) {
		dir := startServer(t, &bandHandler{hello: bandFixture(), status: bandFixture()}, clientapi.Options{})
		r := read(t, dir)
		if r.State != StateOK {
			t.Fatalf("state %q, want a view", r.State)
		}
		if !reflect.DeepEqual(r.View.DevBand, bandFixture()) {
			t.Fatalf("DevBand = %+v, want %+v", r.View.DevBand, bandFixture())
		}
		r.View.DevBand.Projects[0] = "changed"
		again := read(t, dir)
		if !reflect.DeepEqual(again.View.DevBand, bandFixture()) {
			t.Fatalf("a second read gave %+v after the first's value was changed", again.View.DevBand)
		}
	})

	t.Run("EitherResultCarriesIt", func(t *testing.T) {
		for name, h := range map[string]*bandHandler{
			"only the hello":  {hello: bandFixture()},
			"only the status": {status: bandFixture()},
		} {
			r := read(t, startServer(t, h, clientapi.Options{}))
			if r.State != StateOK || !reflect.DeepEqual(r.View.DevBand, bandFixture()) {
				t.Errorf("%s: state %q, DevBand %+v", name, r.State, r.View.DevBand)
			}
		}
	})

	t.Run("AbsentByDefault", func(t *testing.T) {
		started := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		status := clientapi.StatusResult{Daemon: clientapi.DaemonStatus{PID: 4242, StartedAt: started, LastReconcileCompleted: true}}
		r := read(t, startServer(t, &bandHandler{statusResult: status}, clientapi.Options{}))
		if r.State != StateOK {
			t.Fatalf("state %q, want a view", r.State)
		}
		if r.View.DevBand != nil {
			t.Fatalf("DevBand = %+v without the member", r.View.DevBand)
		}
		want := View{Daemon: Daemon{Version: "0.0.0-test", PID: 4242, StartedAt: started, ReconcileCompleted: true}}
		if !reflect.DeepEqual(r.View, want) {
			t.Fatalf("view = %+v, want %+v", r.View, want)
		}
	})

	t.Run("MalformedGivesNoView", func(t *testing.T) {
		good := bandMemberJSON(t)
		for name, members := range map[string][]string{
			"null":          {"null"},
			"seven words":   {sevenWordsMember},
			"present twice": {good, good},
		} {
			for _, op := range []string{clientapi.OpHello, clientapi.OpStatus} {
				f := startFake(t, func(req clientapi.Request) []byte {
					if req.Op == clientapi.OpHello {
						if op == clientapi.OpHello {
							return rawResult(t, req, withMember(t, goodHello(), members...))
						}
						return okLine(t, req, goodHello())
					}
					return rawResult(t, req, withMember(t, clientapi.StatusResult{}, members...))
				})
				r := read(t, f.dir)
				if r.State != StateBadAnswer || !reflect.DeepEqual(r.View, View{}) {
					t.Errorf("%s in the %s: state %q, view %+v; want a bad answer and no view", name, op, r.State, r.View)
				}
			}
		}
	})

	t.Run("LeadsListingCarriesBand", func(t *testing.T) {
		var hello atomic.Value
		hello.Store(bandMemberJSON(t))
		p := startRawPeer(t, func(req clientapi.Request) []byte {
			if req.Op == clientapi.OpHello {
				if m := hello.Load().(string); m != "" {
					return rawResult(t, req, withMember(t, leadHello(), strings.Split(m, "\n")...))
				}
				return rawOK(t, req, leadHello())
			}
			return rawResult(t, req, json.RawMessage(emptyListing))
		})
		l := newLeads(t, p.dir)
		first, err := l.List()
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if !reflect.DeepEqual(first.DevBand, bandFixture()) {
			t.Fatalf("DevBand = %+v, want %+v", first.DevBand, bandFixture())
		}
		first.DevBand.Projects[0] = "changed"
		second, err := l.List()
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if !reflect.DeepEqual(second.DevBand, bandFixture()) || second.DevBand == first.DevBand {
			t.Fatalf("the second listing's DevBand is not a fresh copy: %+v", second.DevBand)
		}

		hello.Store("")
		plain := newLeads(t, p.dir)
		out, err := plain.List()
		if err != nil || out.DevBand != nil {
			t.Fatalf("without the member: %+v, %v", out.DevBand, err)
		}

		for name, m := range map[string]string{
			"null":          "null",
			"seven words":   sevenWordsMember,
			"present twice": bandMemberJSON(t) + "\n" + bandMemberJSON(t),
		} {
			hello.Store(m)
			bad := newLeads(t, p.dir)
			out, err := bad.List()
			if !isUnavailable(err, StateBadAnswer) || out.DevBand != nil {
				t.Errorf("%s: List gave %+v, %v; want a bad answer", name, out, err)
			}
		}
	})

	t.Run("LeadsNewConnectionRereads", func(t *testing.T) {
		var band, hangUpList atomic.Bool
		band.Store(true)
		p := startRawPeer(t, func(req clientapi.Request) []byte {
			if req.Op == clientapi.OpHello {
				if band.Load() {
					return rawResult(t, req, withMember(t, leadHello(), bandMemberJSON(t)))
				}
				return rawOK(t, req, leadHello())
			}
			if hangUpList.CompareAndSwap(true, false) {
				return []byte{}
			}
			return rawResult(t, req, json.RawMessage(emptyListing))
		})
		l := newLeads(t, p.dir)
		out, err := l.List()
		if err != nil || out.DevBand == nil {
			t.Fatalf("first List: %+v, %v", out.DevBand, err)
		}
		// The daemon restarts without the member: the connection drops and the
		// next hello has none.
		band.Store(false)
		hangUpList.Store(true)
		out, err = l.List()
		if err != nil {
			t.Fatalf("List after the drop: %v", err)
		}
		if out.DevBand != nil {
			t.Fatalf("a new connection kept the old hello's member: %+v", out.DevBand)
		}
		if n := strings.Count(strings.Join(p.sent(), " "), clientapi.OpHello); n != 2 {
			t.Fatalf("%d hellos, want one per connection (2): %v", n, p.sent())
		}
	})
}
