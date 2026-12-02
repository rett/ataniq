package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/homeclient"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadregistry"
)

// mrQueue records the notices queued for the seat.
type mrQueue struct {
	mu  sync.Mutex
	got []Notice
}

func (q *mrQueue) QueueNotice(n Notice) {
	q.mu.Lock()
	q.got = append(q.got, n)
	q.mu.Unlock()
}

func (q *mrQueue) notices() []Notice {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]Notice(nil), q.got...)
}

// mrLines collects log lines.
type mrLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *mrLines) logf(format string, a ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, a...))
	l.mu.Unlock()
}

func (l *mrLines) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func TestManagedRegistryPort(t *testing.T) {
	t.Run("HeaderFromTheRegistry", func(t *testing.T) {
		r := newMRRig(t)
		h, err := r.port().Header()
		if err != nil {
			t.Fatal(err)
		}
		root, err := instanceid.OpenRoot(r.state, false)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		onDisk, err := leadregistry.ReadHeaderAt(root)
		if err != nil || onDisk == nil {
			t.Fatalf("ReadHeaderAt: %v", err)
		}
		if h.Version != 3 || h.Authority != onDisk.Authority || h.Incarnation != onDisk.Incarnation ||
			h.LedgerID != mrLedger || h.LaunchLogID != mrLog || h.HomeKeyID == "" {
			t.Fatalf("header %+v, journal %+v", h, onDisk)
		}
		journal, err := os.ReadFile(r.regDir() + "/" + leadregistry.FileName)
		if err != nil {
			t.Fatal(err)
		}
		first, _, _ := bytes.Cut(journal, []byte("\n"))
		for _, want := range []string{h.HomeKeyID, h.LedgerID, h.LaunchLogID} {
			if !bytes.Contains(first, []byte(`"`+want+`"`)) {
				t.Fatalf("the journal's header does not hold %q", want)
			}
		}
		// The home client takes it as the pins' header.
		cfg := r.homeConfig()
		cfg.Registry, cfg.Notices = r.port(), &mrNoticeLog{}
		if _, err := homeclient.New(cfg); err != nil {
			t.Fatalf("homeclient.New: %v", err)
		}
		r.reg.Close()
		if _, err := r.port().Header(); err == nil {
			t.Fatal("a closed registry has a header")
		}
	})

	t.Run("LaunchesAreTheBoundLaunches", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		p := r.port()
		first, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		second := r.record("beta")
		if err := p.BeginLaunchBound(second); err != nil {
			t.Fatalf("BeginLaunchBound through the port: %v", err)
		}
		ls, err := p.Launches()
		if err != nil {
			t.Fatal(err)
		}
		bound, err := r.reg.BoundLaunches()
		if err != nil {
			t.Fatal(err)
		}
		if len(ls) != 2 || len(bound) != 2 || !bytes.Equal(ls[0].Line, first) || !bytes.Equal(ls[1].Line, second) {
			t.Fatalf("launches %d, bound %d", len(ls), len(bound))
		}
		for i := range ls {
			if !bytes.Equal(ls[i].Line, bound[i].Line) || ls[i].Outcome != string(bound[i].Outcome) || ls[i].Reason != string(bound[i].Reason) {
				t.Fatalf("launch %d is not the registry's", i)
			}
		}
		if ls[0].Outcome != "failed" || ls[1].Outcome != "" {
			t.Fatalf("outcomes %q %q", ls[0].Outcome, ls[1].Outcome)
		}
		// A line the registry refuses is refused through the port.
		if err := p.BeginLaunchBound([]byte("not a record\n")); err == nil {
			t.Fatal("a line that is not a record was taken")
		}
	})

	t.Run("OutcomeWordsAreTheRegistrys", func(t *testing.T) {
		for _, o := range []leadregistry.Outcome{leadregistry.OutcomeLaunched, leadregistry.OutcomeAdopted,
			leadregistry.OutcomeFailed, leadregistry.OutcomeAbandoned, leadregistry.OutcomeExpiredUnsent} {
			if !launchrec.SupersededOutcome(string(o)) {
				t.Errorf("the registry's outcome %q is not a word the home client takes", o)
			}
		}
		if launchrec.SupersededOutcome(string(leadregistry.OutcomePending)) {
			t.Error("pending is taken as an outcome")
		}
		// An outcome written through the port, recovered from the log, has
		// that reason.
		r := newMRRig(t)
		r.define("alpha")
		_, in := r.launch("alpha")
		err := r.port().RecordOutcome(homeclient.Outcome{Key: r.key("alpha"), Role: "alpha/lead",
			Launch: assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, Outcome: "launched", RecoveredFromLog: true})
		if err != nil {
			t.Fatal(err)
		}
		ls, _ := r.port().Launches()
		if ls[0].Outcome != "launched" || ls[0].Reason != string(leadregistry.OutcomeReasonRecoveredFromLog) {
			t.Fatalf("launch %+v", ls[0])
		}
	})

	t.Run("InhibitWordsAreTheClients", func(t *testing.T) {
		if string(leadregistry.InhibitUnitWithoutRecord) != homeclient.InhibitUnitWithoutRecord ||
			string(leadregistry.InhibitRegistryBehind) != homeclient.InhibitRegistryBehind {
			t.Fatal("the registry's inhibition reasons are not the home client's")
		}
		r := newMRRig(t)
		p := r.port()
		for _, reason := range []string{homeclient.InhibitUnitWithoutRecord, homeclient.InhibitRegistryBehind} {
			if err := p.Inhibit(homeclient.Inhibition{Key: r.key("alpha"), Reason: reason, Detail: "d"}); err != nil {
				t.Fatalf("%s: %v", reason, err)
			}
		}
		if err := p.Inhibit(homeclient.Inhibition{Key: r.key("alpha"), Reason: "owner"}); !errors.Is(err, leadregistry.ErrInvalid) {
			t.Fatalf("a word the client never writes: %v", err)
		}
		got, err := p.Inhibitions()
		if err != nil || len(got) != 2 || got[0].Reason != homeclient.InhibitUnitWithoutRecord || got[1].Reason != homeclient.InhibitRegistryBehind {
			t.Fatalf("inhibitions %+v %v", got, err)
		}
	})

	t.Run("InhibitionsSurviveARestart", func(t *testing.T) {
		r := newMRRig(t)
		launch := &assignment.LaunchID{Epoch: 2, Intent: strings.Repeat("9f", 16)}
		want := homeclient.Inhibition{Key: r.key("alpha"), Reason: homeclient.InhibitUnitWithoutRecord,
			Detail: "sequence 2: a unit or a consumed name without a registry record", Launch: launch}
		if err := r.port().Inhibit(want); err != nil {
			t.Fatal(err)
		}
		r.reopen()
		got, err := r.port().Inhibitions()
		if err != nil || len(got) != 1 {
			t.Fatalf("after a restart: %+v %v", got, err)
		}
		if got[0].Key != want.Key || got[0].Reason != want.Reason || got[0].Detail != want.Detail || *got[0].Launch != *launch {
			t.Fatalf("after a restart: %+v", got[0])
		}
		// The same inhibition again writes nothing.
		before, _ := os.ReadFile(r.regDir() + "/" + leadregistry.FileName)
		if err := r.port().Inhibit(want); err != nil {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(r.regDir() + "/" + leadregistry.FileName)
		if len(after) != len(before) {
			t.Fatal("a duplicate inhibition wrote")
		}
	})

	t.Run("ServeCheckOnTheRealRegistry", func(t *testing.T) {
		r := newMRRig(t)
		r.define("alpha")
		r.define("beta")
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
		r.launch("beta")
		r.launch("alpha")
		cfg := r.homeConfig()
		cfg.Registry, cfg.Notices = r.port(), &mrNoticeLog{}
		c, err := homeclient.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.ServeCheck(context.Background()); err != nil {
			t.Fatalf("ServeCheck: %v", err)
		}
		if !c.Serving() || len(c.View().Launches) != 3 {
			t.Fatalf("serving %v, %d launches", c.Serving(), len(c.View().Launches))
		}
		// A client pinned to another launch log refuses the registry.
		cfg.Gate.Home.LogID = strings.Repeat("0d", 16)
		if _, err := homeclient.New(cfg); !errors.Is(err, homeclient.ErrNotManaged) {
			t.Fatalf("another log: %v", err)
		}
	})

	t.Run("DispositionsAreLogged", func(t *testing.T) {
		lines := &mrLines{}
		at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		n := &managedNotices{logf: lines.logf, now: func() time.Time { return at }}
		key := assignment.Key{Home: strings.Repeat("ab", 32), Project: "alpha", Role: "lead"}
		intent := strings.Repeat("5a", 16)
		launch := &assignment.LaunchID{Epoch: 4, Intent: intent}
		n.Raise(homeclient.Disposition{Kind: homeclient.DispositionUnitWithoutRecord, Key: &key, Launch: launch,
			Detail: "sequence 4: a unit\x1b[31m or a consumed name"})
		n.Raise(homeclient.Disposition{Kind: homeclient.DispositionRegistryBehind, Detail: "behind"})
		got := lines.all()
		if len(got) != 2 || n.Count() != 2 {
			t.Fatalf("%d lines, count %d", len(got), n.Count())
		}
		if !strings.Contains(got[0], "unit-without-record for alpha/lead at role epoch 4") || strings.ContainsRune(got[0], 0x1b) {
			t.Fatalf("line %q", got[0])
		}
		for _, l := range got {
			if strings.Contains(l, intent) || strings.Contains(l, key.Home) {
				t.Fatalf("a line holds a key's or a launch's bytes: %q", l)
			}
		}
		// After the cards are attached, a disposition is a seat notice too,
		// under the desk's principal; the ones before are not queued.
		q := &mrQueue{}
		desk := clientapi.Principal{Issuer: key.Home, ClientID: "desk:owner"}
		if err := n.attach(q, desk); err != nil {
			t.Fatal(err)
		}
		if err := n.attach(q, desk); err == nil {
			t.Fatal("a second attach was taken")
		}
		if len(q.notices()) != 0 {
			t.Fatal("a disposition raised before the attach was queued")
		}
		n.Raise(homeclient.Disposition{Kind: homeclient.DispositionUnitWithoutRecord, Key: &key, Launch: launch, Detail: "d"})
		qs := q.notices()
		if len(qs) != 1 || qs[0].Kind != homeclient.DispositionUnitWithoutRecord || qs[0].Principal != desk ||
			qs[0].Project != "alpha" || qs[0].Role != "lead" || !qs[0].At.Equal(at) {
			t.Fatalf("queued %+v", qs)
		}
		if n.Count() != 3 {
			t.Fatalf("count %d", n.Count())
		}
	})
}
