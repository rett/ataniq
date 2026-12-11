package rbstate

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The provider tests launch on renv-a (admit_test.go) through a scripted
// transport: the fixture pack's exchange against api.bfl.ai, with results on
// download-2.test.invalid, the one download host the envelope allows.

// step is one scripted provider answer; at moves the clock once the request
// is sent, and then, when set, runs after that.
type step struct {
	resp Response
	err  error
	at   string
	then func()
}

func TestLateFetchSettlesReadyUsage(t *testing.T) {
	for _, media := range []string{"", "image/png"} {
		e := newAdmitEnv(t, nil)
		net := e.m.transport
		net.script(submitted("job-1"), ready("job-1", resultURL),
			step{resp: Response{Status: 200, MediaType: media}, err: ErrWallClock})
		answer := e.send(t, "att-1", "intent-1", nil, false)
		sends(t, net, "submit", "poll", "fetch")
		r := e.provided(t, answer, 1, rbrecord.FetchFailed, "settled", "open")
		if r.Units.Reserved != 0 || r.Units.Settled == 0 || len(r.Outputs) != 0 || *r.Delivery != "none" {
			t.Fatalf("late fetch: units %+v, delivery %v, %d outputs", r.Units, r.Delivery, len(r.Outputs))
		}
	}
}

func TestSendBudgetAtAdmissionFence(t *testing.T) {
	const wall = "2026-12-09T10:00:00Z"
	for _, kind := range []string{"submit", "poll", "fetch"} {
		t.Run(kind, func(t *testing.T) {
			start := time.Unix(100, 0)
			now := start.Add(time.Second)
			net := new(scripted)
			net.script(answered(503, ""))
			b := &Broker{deps: Deps{Transport: net, Clock: clockFunc(func() string { return wall })}}
			b.deps.Monotonic = func() time.Time {
				at := now
				// Model a credential write taking the state lock immediately
				// after the sample if the send has left that lock available.
				if b.state.TryLock() {
					now = now.Add(3 * time.Second)
					b.state.Unlock()
				}
				return at
			}
			var budget operationBudget
			budget.charge(wall, start, 5*time.Second)
			op := operation{b: b, env: &rbrecord.Envelope{NotBefore: wall, ExpiresAt: "2026-12-09T11:00:00Z"},
				a: &Attempt{}, operationBudget: &budget}
			b.domains.Lock()
			_, err := op.send(Request{Op: kind})
			b.domains.Unlock()
			if err != nil || len(net.sent) != 1 {
				t.Fatalf("send: %v, %d requests", err, len(net.sent))
			}
			if !now.Equal(start.Add(time.Second)) {
				t.Error("dispatch sampled the elapsed clock outside the state lock")
			}
			if got, want := net.sent[0].Deadline, start.Add(5*time.Second); !got.Equal(want) {
				t.Errorf("transport deadline %v, want %v", got, want)
			}
		})
	}
}

// scripted is a Transport that answers from a script and records every
// request it is given. A request beyond the script is counted and answered
// as a lost connection. It holds a key under every label but those in
// missing (KeyHolder).
type scripted struct {
	m          *memory
	steps      []step
	sent       []Request
	suspend    bool
	unscripted int
	missing    map[string]bool
}

func (s *scripted) HoldsKey(label string) bool { return !s.missing[label] }

func (s *scripted) Send(r Request) (Response, error) {
	r.Body = bytes.Clone(r.Body)
	s.sent = append(s.sent, r)
	if len(s.steps) == 0 {
		s.unscripted++
		return Response{}, errors.New("unscripted request")
	}
	st := s.steps[0]
	s.steps = s.steps[1:]
	if st.at != "" {
		s.m.now = st.at
	}
	if st.then != nil {
		st.then()
	}
	return st.resp, st.err
}

func (s *scripted) SuspendBeforeFetch() bool {
	v := s.suspend
	s.suspend = false
	return v
}

func (s *scripted) script(steps ...step) {
	s.steps, s.sent, s.unscripted, s.suspend = steps, nil, 0, false
}

func answered(status int, body string) step {
	return step{resp: Response{Status: status, Body: []byte(body)}}
}

func pollURL(job string) string { return "https://api.bfl.ai/v1/get_result?id=" + job }

// submitted accepts job, with usage that agrees with one 1024x1024 image.
func submitted(job string) step {
	return answered(200, fmt.Sprintf(`{"id": %q, "polling_url": %q, "cost": 3.0, "output_mp": 1.05}`, job, pollURL(job)))
}

func pending(job string) step {
	return answered(200, fmt.Sprintf(`{"id": %q, "status": "Pending"}`, job))
}

func ready(job string, urls ...string) step {
	list := ""
	for i, u := range urls {
		if i > 0 {
			list += ", "
		}
		list += fmt.Sprintf("%q", u)
	}
	return answered(200, fmt.Sprintf(`{"id": %q, "status": "Ready", "result": {"samples": [%s]}, "cost": 3, "output_mp": 1.05}`, job, list))
}

func fetched(media string, b []byte) step {
	return step{resp: Response{Status: 200, Body: b, MediaType: media}}
}

var outputPNG = []byte("\x89PNG\r\n\x1a\nprovider output")

const resultURL = "https://download-2.test.invalid/results/1.png"

// provided checks the answer of an operation: one signed attempt receipt at
// sequence with code (or none) and status, in state. It returns the
// receipt.
func (e *admitEnv) provided(t *testing.T, a Answer, sequence int64, c rbrecord.Code, status, state string) *rbrecord.Receipt {
	t.Helper()
	if a.Kind != "receipt" || code(a) != c || a.EnvelopeState == nil || *a.EnvelopeState != state ||
		len(a.Receipts) != 1 || len(a.Returned) != 0 {
		t.Fatalf("answer %s %q (%v) in %v, want a %q receipt in %s", a.Kind, code(a), a.Err, a.EnvelopeState, c, state)
	}
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, a.Receipts[0])
	if r.Kind != "attempt" || int64(r.Sequence) != sequence || r.Status == nil || *r.Status != status ||
		(c == "") != (r.Code == nil) || (r.Code != nil && *r.Code != c) || string(r.EnvelopeState) != state ||
		r.Provider == nil || r.Units == nil || r.Terms == nil || r.KeyLabel == nil || r.StopDetail != nil {
		t.Fatalf("receipt %+v", r)
	}
	s, w := e.m.docs(t)
	if err := EnvelopeAgrees(s, w, "renv-a"); err != nil || !w.Envelopes["renv-a"].Current.Committed {
		t.Fatalf("witness: %v", err)
	}
	return r
}

// sends requires the scripted transport to have been given exactly ops, in
// order, and nothing beyond its script.
func sends(t *testing.T, n *scripted, ops ...string) {
	t.Helper()
	var got []string
	for _, r := range n.sent {
		got = append(got, r.Op)
	}
	if !slices.Equal(got, ops) || n.unscripted != 0 || len(n.steps) != 0 {
		t.Fatalf("sent %v (%d unscripted, %d steps left), want %v", got, n.unscripted, len(n.steps), ops)
	}
}

// stopped requires the envelope's unresolved stops to be exactly codes, by
// the broker.
func (e *admitEnv) stopped(t *testing.T, codes ...rbrecord.Code) {
	t.Helper()
	var got []rbrecord.Code
	for _, s := range e.entry(t).Stopped {
		if s.By != "broker" {
			t.Fatalf("stop %+v", s)
		}
		got = append(got, rbrecord.Code(s.Code))
	}
	if !slices.Equal(got, codes) {
		t.Fatalf("stops %v, want %v", got, codes)
	}
}

func withWallClock(seconds int) func(map[string]any) {
	return func(r map[string]any) { r["operation"].(map[string]any)["wall_clock_seconds"] = seconds }
}

func TestOperationTimeBudget(t *testing.T) {
	t.Run("elapsed during requests", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.b.deps.Monotonic = time.Now
			n := e.m.transport
			// The wall reading repeats across a correction while elapsed
			// time advances during both requests.
			start := time.Now()
			accept, result := submitted("job-1"), ready("job-1", resultURL)
			accept.then = func() { time.Sleep(1250 * time.Millisecond) }
			result.then = func() { time.Sleep(time.Second) }
			n.script(accept, result)
			e.send(t, "att-1", "intent-1", withWallClock(2), false)
			sends(t, n, "submit", "poll")
			if got := n.sent[1].Deadline; !got.Equal(start.Add(2 * time.Second)) {
				t.Fatalf("poll timeout %s", got)
			}
		})
	})
	t.Run("ready observes deadline", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		result := ready("job-1", resultURL)
		result.then = func() {
			e.b.deps.Clock = clockFunc(func() string {
				e.b.deps.Clock = e.m
				return "2026-12-09T10:00:30Z"
			})
		}
		e.m.transport.script(submitted("job-1"), result)
		e.send(t, "att-1", "intent-1", withWallClock(30), false)
		sends(t, e.m.transport, "submit", "poll")
	})
	t.Run("elapsed while paused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.b.deps.Monotonic = time.Now
			n := e.m.transport
			wait, result := pending("job-1"), ready("job-1", resultURL)
			wait.at, result.at = "2026-12-09T10:00:50Z", e.m.now
			n.script(submitted("job-1"), wait, result)
			n.suspend = true
			a := e.send(t, "att-1", "intent-1", withWallClock(60), false)
			if a.Handle == nil || time.Until(n.sent[2].Deadline) != 10*time.Second {
				t.Fatalf("expected a pause after a poll with ten seconds left")
			}
			time.Sleep(3 * time.Second)
			n.script(fetched("image/png", outputPNG))
			e.b.Complete(*a.Handle)
			sends(t, n, "fetch")
			if got := time.Until(n.sent[0].Deadline); got != 7*time.Second {
				t.Fatalf("resumed fetch timeout %s", got)
			}
		})
	})
}

func TestProvider(t *testing.T) {
	t.Run("submit, poll and fetch send the exact requests", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(submitted("job/1 é"), pending("job/1 é"), ready("job/1 é", resultURL), fetched("image/png", outputPNG))
		// The provider's polling address names the encoded job id.
		n.steps[0] = answered(200, `{"id": "job/1 é", "polling_url": "https://api.bfl.ai/v1/get_result?id=job%2F1%20%C3%A9", "cost": 3.0, "output_mp": 1.05}`)
		r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, "", "settled", "open")
		sends(t, n, "submit", "poll", "poll", "fetch")
		a := e.attempt(t, "att-1")
		body, err := base64.StdEncoding.DecodeString(a.BodyB64)
		if err != nil {
			t.Fatal(err)
		}
		submit, poll, fetch := n.sent[0], n.sent[1], n.sent[3]
		if submit.Method != "POST" || submit.URL != "https://api.bfl.ai/v1/flux-3.1-quality" ||
			submit.AuthHeader == nil || *submit.AuthHeader != "x-key" || submit.KeyLabel != "flux-prepaid-test" ||
			submit.ContentType == nil || *submit.ContentType != "application/json" || !bytes.Equal(submit.Body, body) ||
			rbjson.ByteDigest(submit.Body) != string(a.Request.SHA256) || !submit.Deadline.Equal(e.b.deps.Monotonic().Add(300*time.Second)) {
			t.Fatalf("submit %+v", submit)
		}
		if poll.Method != "GET" || poll.URL != "https://api.bfl.ai/v1/get_result?id=job%2F1%20%C3%A9" ||
			poll.AuthHeader == nil || *poll.AuthHeader != "x-key" || poll.ContentType != nil || poll.Body != nil ||
			!reflectEqual(n.sent[1], n.sent[2]) {
			t.Fatalf("poll %+v", poll)
		}
		if fetch.Method != "GET" || fetch.URL != resultURL || fetch.AuthHeader != nil || fetch.KeyLabel != "" ||
			fetch.ContentType != nil || fetch.Body != nil || fetch.MaxBytes != 20_000_000 {
			t.Fatalf("fetch %+v", fetch)
		}
		digest := rbrecord.Digest(rbjson.ByteDigest(outputPNG))
		if *r.Provider.JobRef != rbrecord.Digest(rbjson.ByteDigest([]byte("job/1 é"))) || *r.Provider.HTTPStatus != 200 ||
			*r.Delivery != "complete" || r.Units.Reserved != 0 || r.Units.Settled != 1 || r.Units.Overrun != 0 ||
			r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) || r.Usage.Source != "provider-reported" ||
			len(r.Usage.Readings) != 4 || r.Cost == nil || r.Cost.Value != "3" || r.Cost.Phase != "ready" ||
			!slices.Equal(r.Outputs, []rbrecord.PublishedOutput{{Slot: "intent-1-image-1", SHA256: digest,
				MediaType: "image/png", Size: rbrecord.Count(len(outputPNG))}}) {
			t.Fatalf("receipt %+v", r)
		}
		stored := a.Outputs["intent-1-image-1"]
		if a.Phase != PhaseSettled || a.Reserved != 0 || a.SlotsLeft != 0 || *a.JobID != "job/1 é" ||
			a.ReadyAt == nil || !slices.Equal(a.ResultURLs, []string{resultURL}) || stored.SHA256 != string(digest) ||
			stored.BodyB64 != base64.StdEncoding.EncodeToString(outputPNG) || !slices.Equal(a.Receipts, []int64{1}) {
			t.Fatalf("attempt %+v", a)
		}
		if entry := e.entry(t); entry.EvidenceBytes != 12 || len(entry.Stopped) != 0 {
			t.Fatalf("entry %+v", entry)
		}
	})

	t.Run("each answer is recorded before the next request", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
		e.m.log = nil
		e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, "", "settled", "open")
		write := []string{"witness", AfterPrepare, "store", AfterStore, "witness"}
		var want []string
		want = append(want, write...)                      // T-admit
		want = append(want, append(write, AfterRecord)...) // T-accept
		want = append(want, append(write, AfterRecord)...) // T-ready
		want = append(want, append(write, AfterRecord)...) // T-fetched
		want = append(want, write...)                      // settlement and receipt
		if !slices.Equal(e.m.log, want) {
			t.Fatalf("writes %v, want %v", e.m.log, want)
		}
		for _, point := range []string{"accepted", "ready", "fetched"} {
			t.Run("a crash after "+point, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				n := e.m.transport
				n.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
				crashAfterRecords(t, e, map[string]int{"accepted": 1, "ready": 2, "fetched": 3}[point])
				a := e.attempt(t, "att-1")
				switch point {
				case "accepted":
					if a.Phase != PhaseAccepted || a.JobID == nil || len(n.sent) != 1 {
						t.Fatalf("attempt %+v after %d sends", a, len(n.sent))
					}
				case "ready":
					if a.Phase != PhaseReady || a.ReadyAt == nil || len(a.ResultURLs) != 1 || len(n.sent) != 2 {
						t.Fatalf("attempt %+v after %d sends", a, len(n.sent))
					}
				case "fetched":
					if a.Phase != PhaseReady || len(a.Outputs) != 1 || len(a.Receipts) != 0 || len(n.sent) != 3 {
						t.Fatalf("attempt %+v after %d sends", a, len(n.sent))
					}
				}
			})
		}
	})

	t.Run("the wall clock of a deferred launch", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		e.admitted(t, e.send(t, "att-1", "intent-1", withWallClock(120), true))
		e.tick("2026-12-09T10:00:30Z")
		late := pending("job-1")
		late.at = "2026-12-09T10:02:30Z"
		n.script(submitted("job-1"), late)
		r := e.provided(t, e.execute("att-1"), 1, rbrecord.ProviderTimeout, "uncertain", "open")
		// The poll after the wall clock ran out is never sent.
		sends(t, n, "submit", "poll")
		if !n.sent[0].Deadline.Equal(e.b.deps.Monotonic().Add(120*time.Second)) || !n.sent[1].Deadline.Equal(n.sent[0].Deadline) {
			t.Fatalf("deadlines %v %v", n.sent[0].Deadline, n.sent[1].Deadline)
		}
		if *r.Provider.HTTPStatus != 200 || r.Provider.JobRef == nil || r.Units.Reserved != 1 ||
			r.Usage.Source != "derived" || r.Delivery != nil || r.Time != "2026-12-09T10:02:30Z" {
			t.Fatalf("receipt %+v", r)
		}
		if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || *a.JobID != "job-1" || a.Reserved != 1 || a.SlotsLeft != 2 {
			t.Fatalf("attempt %+v", a)
		}
		// A transport that finds the wall clock spent is a timeout too.
		e2 := newAdmitEnv(t, nil)
		e2.m.transport.script(submitted("job-2"), pending("job-2"), step{err: ErrWallClock})
		e2.provided(t, e2.send(t, "att-2", "intent-2", withWallClock(1), false), 1, rbrecord.ProviderTimeout, "uncertain", "open")
		if got := e2.m.transport.sent[0].Deadline.Sub(e2.b.deps.Monotonic()); got != time.Second {
			t.Fatalf("timeout %v", got)
		}
	})

	t.Run("a redirect is never followed and stops the envelope", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			steps  []step
			ops    []string
			status string
		}{
			{"at submit", []step{answered(307, "{}")}, []string{"submit"}, "uncertain"},
			{"at poll", []step{submitted("job-1"), answered(302, "{}")}, []string{"submit", "poll"}, "uncertain"},
			{"at fetch", []step{submitted("job-1"), ready("job-1", resultURL), {resp: Response{Status: 301, MediaType: "image/png"}}},
				[]string{"submit", "poll", "fetch"}, "settled"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				e.m.transport.script(tc.steps...)
				r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.RedirectRefused, tc.status, "stopped")
				sends(t, e.m.transport, tc.ops...)
				e.stopped(t, rbrecord.RedirectRefused)
				if tc.status == "settled" && (*r.Delivery != "none" || len(r.Outputs) != 0) {
					t.Fatalf("receipt %+v", r)
				}
				// The stop holds: a new launch is refused, nothing sent.
				e.m.transport.script()
				e.refusal(t, e.send(t, "att-2", "intent-2", nil, false), 2, rbrecord.EnvelopeStopped, "refused", -1, "stopped")
				sends(t, e.m.transport)
			})
		}
	})

	t.Run("no retries", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			steps []step
			code  rbrecord.Code
			http  *int64
		}{
			{"submit 503", []step{answered(503, `{"x": NaN}`)}, rbrecord.ProviderNoAnswer, ptr(int64(503))},
			{"connection lost", []step{{err: ErrConnectionLost}}, rbrecord.ProviderNoAnswer, nil},
			{"poll 503", []step{submitted("job-1"), answered(503, "")}, rbrecord.PollFailed, ptr(int64(503))},
			{"poll connection lost", []step{submitted("job-1"), {err: ErrConnectionLost}}, rbrecord.PollFailed, ptr(int64(200))},
		} {
			t.Run(tc.name, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				n := e.m.transport
				n.script(tc.steps...)
				r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, tc.code, "uncertain", "open")
				if len(n.sent) != len(tc.steps) || n.unscripted != 0 || !equalPtr(r.Provider.HTTPStatus, tc.http) {
					t.Fatalf("%d sends for %d steps; http %v", len(n.sent), len(tc.steps), r.Provider.HTTPStatus)
				}
				if a := e.attempt(t, "att-1"); a.Phase != PhaseUncertain || a.Reserved != 1 || a.SlotsLeft != 2 {
					t.Fatalf("attempt %+v", a)
				}
			})
		}
	})

	t.Run("a polling address that is not the poll URL", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(answered(200, `{"id": "job-1", "polling_url": "https://api.bfl.ai/v1/get_result?id=job-2", "cost": 3.0}`))
		r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.PollURLMismatch, "uncertain", "stopped")
		sends(t, n, "submit")
		e.stopped(t, rbrecord.PollURLMismatch)
		// T-accept came first: the job is stored with its submit reading.
		if a := e.attempt(t, "att-1"); a.JobID == nil || *a.JobID != "job-1" || len(a.Readings) != 1 || r.Provider.JobRef == nil {
			t.Fatalf("attempt %+v", a)
		}
	})

	t.Run("a result host outside the download lists", func(t *testing.T) {
		for _, address := range []string{
			"https://download-1.test.invalid/results/1.png", // the pack's, not the envelope's
			"http://download-2.test.invalid/results/1.png",
			"https://download-2.test.invalid:8443/results/1.png",
			"https://download-2.test.invalid@evil.test.invalid/1.png",
		} {
			t.Run(address, func(t *testing.T) {
				e := newAdmitEnv(t, nil)
				n := e.m.transport
				n.script(submitted("job-1"), ready("job-1", address))
				r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.DownloadHostNotAllowed, "settled", "stopped")
				sends(t, n, "submit", "poll")
				if *r.Delivery != "none" || r.Units.Settled != 1 || r.Cumulative != (rbrecord.Counters{Calls: 1, Settled: 1}) {
					t.Fatalf("receipt %+v", r)
				}
			})
		}
	})

	t.Run("zero charge only under a qualification", func(t *testing.T) {
		noCredit := answered(402, `{"detail": "Insufficient credits"}`)
		e := newAdmitEnv(t, nil)
		e.m.transport.script(noCredit)
		r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.ProviderNoCredit, "refused", "open")
		if r.Units.Reserved != 0 || r.Units.Settled != 0 || r.Cumulative != (rbrecord.Counters{Calls: 1}) ||
			*r.Provider.HTTPStatus != 402 || r.Provider.JobRef != nil || r.Usage.Source != "derived" {
			t.Fatalf("receipt %+v", r)
		}
		if a := e.attempt(t, "att-1"); a.Phase != PhaseRefused || a.Reserved != 0 || a.SlotsLeft != 0 {
			t.Fatalf("attempt %+v", a)
		}

		trial := newAdmitEnv(t, trialEnvelope)
		trial.m.transport.script(noCredit)
		r = trial.provided(t, trial.send(t, "att-1", "intent-1", nil, false), 1,
			rbrecord.ProviderRejectedBillingUnknown, "uncertain", "open")
		if r.Units.Reserved != 1 || r.Cumulative != (rbrecord.Counters{Calls: 1, ReservedOpen: 1}) {
			t.Fatalf("trial receipt %+v", r)
		}

		// The attempt's own record decides, and only while it is stored.
		s, _ := e.m.docs(t)
		a := e.attempt(t, "att-1")
		if !zeroChargeQualified(s, a) {
			t.Fatal("the attempt's own qualification does not qualify zero charge")
		}
		delete(s.Qualifications, *a.Qualification)
		if zeroChargeQualified(s, a) {
			t.Fatal("a removed qualification qualifies zero charge")
		}
		a.Qualification = nil
		if zeroChargeQualified(s, a) {
			t.Fatal("no qualification qualifies zero charge")
		}
	})

	t.Run("a pause before the fetch answers polling", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		n := e.m.transport
		n.script(submitted("job-1"), ready("job-1", resultURL))
		n.suspend = true
		a := e.send(t, "att-1", "intent-1", nil, false)
		if a.Kind != "polling" || a.Handle == nil || a.Code != nil || *a.EnvelopeState != "open" || len(a.Receipts) != 0 {
			t.Fatalf("answer %+v", a)
		}
		sends(t, n, "submit", "poll")
		d, c := e.b.Handle(*a.Handle)
		got := e.attempt(t, "att-1")
		if c != "" || d.Attempt != "att-1" || d.Phase != PhaseReady || d.Rev != got.Rev || len(got.Receipts) != 0 {
			t.Fatalf("handle %+v %q for attempt %+v", d, c, got)
		}
	})

	t.Run("an execution sends through the recheck", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:01:00Z")
		// The wall clock is this process's: a new one never sends it.
		e.m.transport.script()
		deps := e.m.deps()
		deps.Packs, deps.Signer = e.packs, e.signer
		other := New(deps)
		want(t, e.unchanged(t, func() Answer { return other.Execute("renv-a", "att-1") }), "error", rbrecord.StaleOperation)
		sends(t, e.m.transport)
	})
}

// crashAfterRecords launches att-1 on e and requires it to crash at the
// after-record boundary number n.
func crashAfterRecords(t *testing.T, e *admitEnv, n int) {
	t.Helper()
	passed := 0
	e.m.onCheckpoint = func(point string) {
		if point == AfterRecord {
			passed++
			if passed == n {
				panic(crash{})
			}
		}
	}
	defer func() {
		e.m.onCheckpoint = nil
		if r := recover(); r == nil {
			t.Fatalf("no crash at after-record %d", n)
		} else if _, ok := r.(crash); !ok {
			panic(r)
		}
	}()
	e.send(t, "att-1", "intent-1", nil, false)
}

func reflectEqual(a, b Request) bool {
	return a.Op == b.Op && a.Method == b.Method && a.URL == b.URL && equalPtr(a.AuthHeader, b.AuthHeader) &&
		a.KeyLabel == b.KeyLabel && equalPtr(a.ContentType, b.ContentType) && bytes.Equal(a.Body, b.Body) &&
		a.Deadline.Equal(b.Deadline) && a.MaxBytes == b.MaxBytes
}

func TestEarlierElapsedReadingKeepsSpentBudget(t *testing.T) {
	e := newAdmitEnv(t, nil)
	start := time.Unix(5000, 0)
	mono := start
	e.b.deps.Monotonic = func() time.Time { return mono }
	n := e.m.transport
	submit, wait := submitted("job-1"), pending("job-1")
	submit.then = func() { mono = start.Add(8 * time.Second) }
	wait.then = func() { mono = start.Add(4 * time.Second) }
	n.script(submit, wait, ready("job-1", resultURL))
	n.suspend = true
	a := e.send(t, "att-1", "intent-1", withWallClock(10), false)
	sends(t, n, "submit", "poll", "poll")
	if a.Handle == nil {
		t.Fatal("missing ready handle")
	}
	d, code := e.b.Handle(*a.Handle)
	if code != "" || d.elapsedDeadline.Sub(d.latestMono) != 2*time.Second {
		t.Fatal("paused fetch did not retain its two remaining seconds")
	}
	for _, poll := range n.sent[1:] {
		if !poll.Deadline.Equal(start.Add(10 * time.Second)) {
			t.Errorf("poll deadline %v, want %v", poll.Deadline, start.Add(10*time.Second))
		}
	}
	mono = start.Add(time.Second)
	n.script(fetched("image/png", outputPNG))
	e.provided(t, e.b.Complete(*a.Handle), 1, "", "settled", "open")
	sends(t, n, "fetch")
	if got := n.sent[0].Deadline; !got.Equal(start.Add(10 * time.Second)) {
		t.Errorf("resumed fetch deadline %v, want %v", got, start.Add(10*time.Second))
	}
}

func TestRefusedSubmitChargesBothClocks(t *testing.T) {
	const first = "2026-12-09T10:00:00Z"
	const expiry = "2026-12-09T10:00:09Z"
	wall, _ := ParseTime(first)
	start := time.Unix(100, 0)
	for _, tc := range []struct {
		name, reading string
		floor         bool
		left          time.Duration
	}{
		{"window closed", expiry, false, time.Second},
		{"behind witness", expiry, true, time.Second},
		{"invalid clock", "", false, 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &Broker{deps: Deps{
				Clock:     clockFunc(func() string { return tc.reading }),
				Monotonic: func() time.Time { return start.Add(8 * time.Second) },
			}, hasFloor: tc.floor, floor: wall.Add(time.Minute)}
			var budget operationBudget
			budget.charge(first, start, 10*time.Second)
			op := operation{b: b, env: &rbrecord.Envelope{NotBefore: first, ExpiresAt: expiry}, operationBudget: &budget}
			_, err := op.send(Request{Op: "submit"})
			var closed *windowClosed
			if tc.name == "window closed" && !errors.As(err, &closed) || tc.name != "window closed" && !errors.Is(err, errBehindFloor) {
				t.Fatalf("refusal %v", err)
			}
			// A retry after both clocks move back cannot recover either reading.
			if got := budget.remaining(wall, start); got != tc.left {
				t.Fatalf("retry has %v left, want %v", got, tc.left)
			}
		})
	}
}

func TestInvalidInitialWallConsumesElapsedTime(t *testing.T) {
	const firstValid = "2026-12-09T10:00:00Z"
	const limit = 10 * time.Second
	start := time.Unix(10, 0)
	for _, elapsed := range []time.Duration{8 * time.Second, limit, limit + time.Second} {
		var budget operationBudget
		if budget.charge("", start, limit) || budget.charge("invalid", start.Add(elapsed), limit) {
			t.Fatal("invalid wall reading accepted")
		}
		// Even a backwards elapsed sample at recovery cannot extend the deadline.
		if !budget.charge(firstValid, start.Add(elapsed/2), limit) {
			t.Fatal("valid wall reading refused")
		}
		wall, _ := ParseTime(firstValid)
		if left := budget.remaining(wall, start); left != limit-elapsed {
			t.Errorf("after %v, remaining %v", elapsed, left)
		}
	}
}
