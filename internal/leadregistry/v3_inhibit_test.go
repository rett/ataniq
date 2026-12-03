package leadregistry

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/leadrole"
)

// inhibition is an inhibition of the lead of project at this rig's home.
func (g *v3Rig) inhibition(project string, reason InhibitReason, launch *assignment.LaunchID) Inhibition {
	return Inhibition{Key: assignment.Key{Home: g.id.Authority, Project: project, Role: "lead"}, Reason: reason,
		Detail: "sequence 4: a unit or a consumed name without a registry record", Launch: launch}
}

// wantInhibitions fails the test unless the registry holds exactly these, in
// this order.
func wantInhibitions(t *testing.T, r *Registry, want ...Inhibition) {
	t.Helper()
	got, err := r.Inhibitions()
	if err != nil {
		t.Fatalf("Inhibitions: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("%d inhibitions, want %d", len(got), len(want))
	}
	for i := range got {
		if !got[i].same(want[i]) || got[i].Detail != want[i].Detail {
			t.Fatalf("inhibition %d is %+v, want %+v", i, got[i], want[i])
		}
	}
}

// rawInhibit is the payload of an inhibit record as written text: the key
// member, the reason member and the rest are given as JSON members of the
// payload, so a case can repeat one.
func rawInhibit(members ...string) json.RawMessage {
	return json.RawMessage("{" + strings.Join(members, ",") + "}")
}

func TestRegistryV3Inhibit(t *testing.T) {
	launch := &assignment.LaunchID{Epoch: 3, Intent: strings.Repeat("ab", 16)}

	t.Run("DurableAcrossReopen", func(t *testing.T) {
		g := newV3Rig(t)
		first := g.inhibition("alpha", InhibitUnitWithoutRecord, launch)
		second := g.inhibition("beta", InhibitRegistryBehind, nil)
		for _, in := range []Inhibition{first, second} {
			if err := g.r.Inhibit(in); err != nil {
				t.Fatalf("Inhibit: %v", err)
			}
		}
		wantInhibitions(t, g.r, first, second)
		g.reopen()
		wantInhibitions(t, g.r, first, second)
		// The record names no role, and the copies share nothing.
		lines := journalLines(g.journal())
		if last := string(lines[len(lines)-1]); !strings.Contains(last, `"kind":"inhibit","payload":`) {
			t.Fatalf("the inhibit line: %s", last)
		}
		got, _ := g.r.Inhibitions()
		got[0].Launch.Epoch = 99
		wantInhibitions(t, g.r, first, second)
	})

	t.Run("DuplicateWritesNothing", func(t *testing.T) {
		g := newV3Rig(t)
		in := g.inhibition("alpha", InhibitUnitWithoutRecord, launch)
		if err := g.r.Inhibit(in); err != nil {
			t.Fatal(err)
		}
		before, mode := fileState(t, g.dir)
		size := len(before)
		again := in
		again.Detail = "another note of the same inhibition"
		if err := g.r.Inhibit(again); err != nil {
			t.Fatalf("a duplicate: %v", err)
		}
		if got := len(g.journal()); got != size {
			t.Fatalf("a duplicate wrote: %d bytes, was %d", got, size)
		}
		wantUntouched(t, g.dir, before, mode)
		wantInhibitions(t, g.r, in)
		// Another launch, another reason or no launch is another inhibition.
		other := in
		other.Launch = &assignment.LaunchID{Epoch: 4, Intent: strings.Repeat("cd", 16)}
		noLaunch := in
		noLaunch.Launch = nil
		behind := in
		behind.Reason = InhibitRegistryBehind
		for _, o := range []Inhibition{other, noLaunch, behind} {
			if err := g.r.Inhibit(o); err != nil {
				t.Fatal(err)
			}
		}
		wantInhibitions(t, g.r, in, other, noLaunch, behind)
	})

	t.Run("ClosedReasonList", func(t *testing.T) {
		g := newV3Rig(t)
		before, mode := fileState(t, g.dir)
		for _, reason := range []InhibitReason{"", "unit-without-records", "Registry-Behind", "owner", "stale"} {
			if err := g.r.Inhibit(g.inhibition("alpha", reason, nil)); !errors.Is(err, ErrInvalid) {
				t.Fatalf("reason %q: %v", reason, err)
			}
		}
		// The words are the home client's (held equal by the daemon's test).
		if InhibitUnitWithoutRecord != "unit-without-record" || InhibitRegistryBehind != "registry-behind" {
			t.Fatal("the reason words moved")
		}
		bad := []func(*Inhibition){
			func(in *Inhibition) { in.Key.Home = strings.Repeat("A", 64) },
			func(in *Inhibition) { in.Key.Project = "" },
			func(in *Inhibition) { in.Key.Role = "" },
			func(in *Inhibition) { in.Launch = &assignment.LaunchID{Epoch: 0, Intent: strings.Repeat("ab", 16)} },
			func(in *Inhibition) { in.Launch = &assignment.LaunchID{Epoch: 1, Intent: "short"} },
		}
		for i, mod := range bad {
			in := g.inhibition("alpha", InhibitUnitWithoutRecord, nil)
			mod(&in)
			if err := g.r.Inhibit(in); !errors.Is(err, ErrInvalid) {
				t.Fatalf("malformed inhibition %d: %v", i, err)
			}
		}
		// A key of another home is refused too.
		foreign := g.inhibition("alpha", InhibitUnitWithoutRecord, nil)
		foreign.Key.Home = strings.Repeat("ef", 32)
		if err := g.r.Inhibit(foreign); !errors.Is(err, ErrInvalid) {
			t.Fatalf("a foreign home: %v", err)
		}
		wantUntouched(t, g.dir, before, mode)
		wantInhibitions(t, g.r)
		// A crafted line of another reason, or of another home, is damage.
		for _, body := range []*inhibitPayload{
			{Key: assignment.Key{Home: g.id.Authority, Project: "alpha", Role: "lead"}, Reason: "owner"},
			{Key: foreign.Key, Reason: InhibitRegistryBehind},
		} {
			n := len(journalLines(g.journal()))
			err := g.tryOpen(g.journalPlus(g.craft(kindInhibit, leadrole.Role{}, body)))
			wantCorrupt(t, err, n+1, "a crafted inhibition")
		}
	})

	t.Run("BoundedDetail", func(t *testing.T) {
		g := newV3Rig(t)
		in := g.inhibition("alpha", InhibitRegistryBehind, nil)
		in.Detail = strings.Repeat("d", MaxInhibitDetailBytes)
		if err := g.r.Inhibit(in); err != nil {
			t.Fatalf("a detail of %d bytes: %v", MaxInhibitDetailBytes, err)
		}
		before, mode := fileState(t, g.dir)
		for _, detail := range []string{strings.Repeat("d", MaxInhibitDetailBytes+1), "a line\nbreak", "a\x00nul", "\xff\xfe"} {
			bad := g.inhibition("beta", InhibitRegistryBehind, nil)
			bad.Detail = detail
			if err := g.r.Inhibit(bad); !errors.Is(err, ErrInvalid) {
				t.Fatalf("detail %q: %v", detail, err)
			}
		}
		wantUntouched(t, g.dir, before, mode)
		wantInhibitions(t, g.r, in)
	})

	t.Run("ScratchRegistryRefused", func(t *testing.T) {
		dir, authority := instanceRegistry(t)
		r, err := Open(dir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		before, mode := fileState(t, dir)
		in := Inhibition{Key: assignment.Key{Home: authority, Project: "alpha", Role: "lead"}, Reason: InhibitUnitWithoutRecord}
		if err := r.Inhibit(in); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("Inhibit in a scratch registry: %v", err)
		}
		// Validation comes first: a malformed one is ErrInvalid there too.
		in.Reason = "owner"
		if err := r.Inhibit(in); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrCrossMode) {
			t.Fatalf("a malformed inhibition in a scratch registry: %v", err)
		}
		if got, err := r.Inhibitions(); !errors.Is(err, ErrCrossMode) || got != nil {
			t.Fatalf("Inhibitions of a scratch registry: %v", err)
		}
		wantUntouched(t, dir, before, mode)
	})

	t.Run("InhibitLineInV2JournalCorrupt", func(t *testing.T) {
		dir, authority := instanceRegistry(t)
		r, err := Open(dir, Options{})
		if err != nil {
			t.Fatal(err)
		}
		r.Close()
		data := mustReadJournal(t, dir)
		lines := journalLines(data)
		body := &inhibitPayload{Key: assignment.Key{Home: authority, Project: "alpha", Role: "lead"}, Reason: InhibitUnitWithoutRecord}
		line := craftIn(t, false, lines, len(lines), uint64(len(lines)), kindInhibit, leadrole.Role{}, body)
		putJournal(t, dir, append(data, line...))
		r, err = Open(dir, Options{})
		if err == nil {
			r.Close()
		}
		wantCorrupt(t, err, len(lines)+1, "an inhibition in a version 2 journal")
	})

	t.Run("RepeatedKeyMemberIsDamage", func(t *testing.T) {
		g := newV3Rig(t)
		home := g.id.Authority
		key := func(project string) string {
			return fmt.Sprintf(`{"home":%q,"project":%q,"role":"lead"}`, home, project)
		}
		const reason = `"reason":"unit-without-record"`
		intentA, intentB := strings.Repeat("ab", 16), strings.Repeat("cd", 16)
		launch := func(members string) string { return `"launch":{"epoch":"3",` + members + `}` }
		for _, c := range []struct {
			name string
			body json.RawMessage
		}{
			{"project twice", rawInhibit(
				fmt.Sprintf(`"key":{"home":%q,"project":"alpha","project":"beta","role":"lead"}`, home), reason, `"detail":""`)},
			{"project and a case alias", rawInhibit(
				fmt.Sprintf(`"key":{"home":%q,"project":"alpha","Project":"beta","role":"lead"}`, home), reason, `"detail":""`)},
			{"reason twice", rawInhibit(
				`"key":`+key("alpha"), reason, `"reason":"registry-behind"`, `"detail":""`)},
			{"key twice", rawInhibit(
				`"key":`+key("alpha"), `"key":`+key("beta"), reason, `"detail":""`)},
			{"intent twice", rawInhibit(
				`"key":`+key("alpha"), reason, `"detail":""`,
				launch(`"intent":"`+intentA+`","intent":"`+intentB+`"`))},
		} {
			n := len(journalLines(g.journal()))
			err := g.tryOpen(g.journalPlus(g.craft(kindInhibit, leadrole.Role{}, c.body)))
			wantCorrupt(t, err, n+1, c.name)
			if text := err.Error(); strings.Contains(text, "beta") || strings.Contains(text, intentB) || strings.Contains(text, "registry-behind") {
				t.Fatalf("%s: the text holds the second value: %v", c.name, err)
			}
		}
		// The control: the line of the first case without its repeat replays,
		// and inhibits the project that it names.
		once := g.craft(kindInhibit, leadrole.Role{}, rawInhibit(`"key":`+key("alpha"), reason, `"detail":""`))
		before := g.journal()
		g.r.Close()
		putJournal(t, g.dir, append(append([]byte{}, before...), once...))
		g.open()
		wantInhibitions(t, g.r, Inhibition{Key: assignment.Key{Home: home, Project: "alpha", Role: "lead"}, Reason: InhibitUnitWithoutRecord})
	})

	t.Run("ReasonValueNotInErrors", func(t *testing.T) {
		g := newV3Rig(t)
		before, mode := fileState(t, g.dir)
		// holds is the part of text that shows one of the values.
		holds := func(text string, values ...string) bool {
			for _, v := range values {
				if strings.Contains(text, v) || strings.Contains(text, fmt.Sprintf("%q", v)) {
					return true
				}
			}
			return false
		}
		for _, c := range []struct{ value, mark string }{
			{"zq7-4471-9902", "zq7-4471-9902"},
			{"\x1b]52;c;zqmark\x07", "zqmark"},
		} {
			err := g.r.Inhibit(g.inhibition("alpha", InhibitReason(c.value), nil))
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "inhibition reason") || holds(err.Error(), c.value, c.mark) {
				t.Fatalf("Inhibit with reason %q: %v", c.value, err)
			}
			wantUntouched(t, g.dir, before, mode)
			n := len(journalLines(g.journal()))
			body := &inhibitPayload{Key: assignment.Key{Home: g.id.Authority, Project: "alpha", Role: "lead"}, Reason: InhibitReason(c.value)}
			err = g.tryOpen(g.journalPlus(g.craft(kindInhibit, leadrole.Role{}, body)))
			wantCorrupt(t, err, n+1, "a crafted reason")
			var ce *CorruptError
			if !errors.As(err, &ce) || holds(err.Error(), c.value, c.mark) || holds(ce.Reason, c.value, c.mark) {
				t.Fatalf("the corrupt journal's text holds the reason %q: %v", c.value, err)
			}
		}
		// These already hold: no other text of the record is copied either.
		const dirty = "\x1b]52;c;zqmark\x07"
		for _, mod := range []func(*Inhibition){
			func(in *Inhibition) { in.Key.Project = dirty },
			func(in *Inhibition) { in.Key.Role = dirty },
			func(in *Inhibition) { in.Detail = dirty },
		} {
			in := g.inhibition("alpha", InhibitUnitWithoutRecord, nil)
			mod(&in)
			if err := g.r.Inhibit(in); !errors.Is(err, ErrInvalid) || holds(err.Error(), dirty, "zqmark") {
				t.Fatalf("a dirty text: %v", err)
			}
		}
		wantUntouched(t, g.dir, before, mode)
	})
}
