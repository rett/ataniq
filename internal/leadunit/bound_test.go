package leadunit

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/unitid"
)

const (
	bAuthority   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	bAuthorityB  = "0123456789abcdef" + "ffffffffffffffffffffffffffffffffffffffffffffffff"
	bIncarnation = "00112233445566778899aabbccddeeff"
	bLeadIntent  = "89abcdef0123456789abcdef01234567"
	bCoordIntent = "fedcba9876543210fedcba9876543210"
	bSlice       = "ataniq-0123456789abcdef.slice"
	bHolderUser  = "ataniq-h01"
	bWorkUser    = "ataniq-w01"
	bGoDir       = "/run/ataniq-launcher/go/"
)

// bLead is the tuple of a lead launch: project p, epoch 3.
func bLead() unitid.Tuple {
	return unitid.Tuple{
		Authority: bAuthority, Incarnation: bIncarnation, Role: "p/lead",
		Launch: unitid.Launch{Epoch: 3, Intent: bLeadIntent},
	}
}

// bCoord is the tuple of a coordinator of the lead launch of bLead.
func bCoord() unitid.Tuple {
	return unitid.Tuple{
		Authority: bAuthority, Incarnation: bIncarnation, Role: "p/coord/f",
		Launch: unitid.Launch{Epoch: 2, Intent: bCoordIntent},
		Parent: &unitid.Launch{Epoch: 3, Intent: bLeadIntent},
	}
}

func bName(t *testing.T, tuple unitid.Tuple, p unitid.Purpose) string {
	t.Helper()
	n, err := tuple.UnitName(p)
	if err != nil {
		t.Fatalf("UnitName(%v): %v", p, err)
	}
	return n
}

// bFile returns an open descriptor that the test closes.
func bFile(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r
}

// bSpec builds the valid bound spec of tuple for p, with the parent its rules
// ask for.
func bSpec(t *testing.T, tuple unitid.Tuple, p unitid.Purpose) Spec {
	t.Helper()
	name := bName(t, tuple, p)
	s := Spec{
		Unit: name, Epoch: tuple.Launch.Epoch, Intent: tuple.Launch.Intent,
		Argv: []string{"/usr/lib/ataniq/ataniq-holder"}, WorkDir: "/run/ataniq",
		Bound: &Bound{Tuple: tuple, Purpose: p},
		Slice: bSlice, GoFile: bGoDir + name,
	}
	switch p {
	case unitid.Holder:
		s.User, s.Group = bHolderUser, bHolderUser
		s.Stdio = &Stdio{Input: bFile(t)}
		if tuple.Parent != nil {
			s.Parent = bName(t, bLead(), unitid.Holder)
		}
	case unitid.Workload:
		s.User, s.Group = bWorkUser, bWorkUser
		f := bFile(t)
		s.Stdio = &Stdio{Input: f, Output: f, Error: f}
		s.Parent = bName(t, tuple, unitid.Holder)
		s.Network = bNetwork()
	}
	return s
}

// bState builds the State an honest inspection of the unit of s gives.
func bState(s Spec) State {
	return State{
		Unit: s.Unit, Loaded: true, Active: ActiveActive, InvocationID: "inv", ControlGroup: "/cg", ControlGroupID: "cgid",
		MainPID: 10, BootID: "boot", Names: []string{s.Unit}, Transient: true,
		Slice: s.Slice, User: s.User, Parent: s.Parent,
	}
}

// bReady places the go-file of each spec, so that a start of it can run.
func bReady(t *testing.T, f *Fake, specs ...Spec) {
	t.Helper()
	for _, s := range specs {
		if err := f.PlaceGoFile(s.GoFile); err != nil {
			t.Fatal(err)
		}
	}
}

func bStart(t *testing.T, f *Fake, s Spec) State {
	t.Helper()
	bReady(t, f, s)
	st, err := f.Start(context.Background(), s)
	if err != nil {
		t.Fatalf("Start %s: %v", s.Unit, err)
	}
	return st
}

func bWantInvalid(t *testing.T, what string, s Spec) {
	t.Helper()
	if err := s.Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("%s: Validate = %v, want ErrInvalidSpec", what, err)
	}
}

func bWantUnbound(t *testing.T, what string, s Spec, st State, allowed []string) {
	t.Helper()
	err := MatchBound(s, st, allowed)
	if !errors.Is(err, ErrUnbound) {
		t.Errorf("%s: MatchBound = %v, want ErrUnbound", what, err)
	}
	if errors.Is(err, ErrInvalidSpec) || errors.Is(err, ErrNotLoaded) {
		t.Errorf("%s: MatchBound = %v, wraps another sentinel", what, err)
	}
}

// bRefuses checks that s matches a State, then that changing exactly one
// field of that State makes MatchBound refuse it with ErrUnbound.
func bRefuses(t *testing.T, what string, s Spec, allowed []string, change func(*State)) {
	t.Helper()
	good := bState(s)
	if err := MatchBound(s, good, allowed); err != nil {
		t.Fatalf("%s: the matching State is refused first: %v", what, err)
	}
	bad := good
	change(&bad)
	if reflect.DeepEqual(bad, good) {
		t.Fatalf("%s: the change did not change the State", what)
	}
	bWantUnbound(t, what, s, bad, allowed)
}

func TestBoundUnit(t *testing.T) {
	t.Run("NameMustDerive", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
			if err := bSpec(t, bLead(), p).Validate(); err != nil {
				t.Errorf("derived %s name refused: %v", p, err)
			}
			if err := bSpec(t, bCoord(), p).Validate(); err != nil {
				t.Errorf("derived coordinator %s name refused: %v", p, err)
			}
		}
		next := bLead()
		next.Launch.Epoch++
		otherInc := bLead()
		otherInc.Incarnation = strings.Repeat("a", 32)
		hexName := "ataniq-m2-" + strings.Repeat("c0de", 8) + "-holder.service"
		if _, _, err := unitid.ParseName(hexName); err != nil {
			t.Fatalf("fixture name is not well-formed: %v", err)
		}
		upper := "ataniq-m2-" + strings.ToUpper(s.Unit[len("ataniq-m2-"):len("ataniq-m2-")+unitid.StemLen]) + "-holder.service"
		if upper == s.Unit {
			t.Fatal("fixture: the upper-case variant is the name")
		}
		for what, name := range map[string]string{
			"other purpose": bName(t, bLead(), unitid.Workload),
			"next epoch":    bName(t, next, unitid.Holder),
			"incarnation":   bName(t, otherInc, unitid.Holder),
			"legacy":        "ataniq-lead-p.service",
			"random hex":    hexName,
			"upper case":    upper,
		} {
			c := s
			c.Unit, c.GoFile = name, bGoDir+name
			err := c.Validate()
			if !errors.Is(err, ErrInvalidSpec) || !strings.Contains(err.Error(), "derived") {
				t.Errorf("%s: Validate = %v, want ErrInvalidSpec naming the derivation", what, err)
			}
		}
		c := s
		c.Epoch++
		bWantInvalid(t, "epoch", c)
		c = s
		c.Intent = strings.Repeat("0", 32)
		bWantInvalid(t, "intent", c)
		c = s
		c.Bound = &Bound{Tuple: bLead(), Purpose: "supervisor"}
		bWantInvalid(t, "unknown purpose", c)
		c = s
		bad := bLead()
		bad.Authority = "xyz"
		c.Bound = &Bound{Tuple: bad, Purpose: unitid.Holder}
		if err := c.Validate(); !errors.Is(err, ErrInvalidSpec) || !errors.Is(err, unitid.ErrInvalid) {
			t.Errorf("invalid tuple: Validate = %v, want ErrInvalidSpec and unitid.ErrInvalid", err)
		}
		other := bState(bSpec(t, next, unitid.Holder))
		bWantUnbound(t, "another derived name", s, other, nil)
	})

	t.Run("LegacyDescriptionNeverOurs", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		legacy := s
		legacy.Unit, legacy.Bound, legacy.Parent = "ataniq-lead-p.service", nil, ""
		st := bState(s)
		st.Unit, st.Names = legacy.Unit, []string{legacy.Unit}
		st.SetDescription(legacy.Description()) // the v1 text of this launch's epoch and intent
		if !st.Ours || st.Epoch != s.Epoch || st.Intent != s.Intent {
			t.Fatalf("fixture: description is not read as ours: %+v", st)
		}
		bWantUnbound(t, "legacy name", s, st, nil)

		f := NewFake(NewFakeClock(epoch0))
		if err := f.AddForeign(legacy.Unit, legacy.Description()); err != nil {
			t.Fatal(err)
		}
		got, err := f.Inspect(context.Background(), legacy.Unit)
		if err != nil || !got.Ours {
			t.Fatalf("Inspect = %+v, %v", got, err)
		}
		bWantUnbound(t, "foreign legacy unit", s, got, nil)
		if err := f.AddForeign(s.Unit, legacy.Description()); err != nil {
			t.Fatal(err)
		}
		got, _ = f.Inspect(context.Background(), s.Unit)
		bWantUnbound(t, "foreign unit under the bound name", s, got, nil)
	})

	t.Run("BoundDescriptionNeverParsed", func(t *testing.T) {
		lead := bSpec(t, bLead(), unitid.Holder)
		coord := bSpec(t, bCoord(), unitid.Workload)
		for spec, want := range map[*Spec]string{
			&lead:  "ataniq managed holder p/lead e3 89abcdef 0123456789abcdef",
			&coord: "ataniq managed workload p/coord/f e2 fedcba98 0123456789abcdef",
		} {
			if got := spec.Description(); got != want {
				t.Errorf("Description = %q, want %q", got, want)
			}
			if e, i, ok := ParseDescription(want); ok || e != 0 || i != "" {
				t.Errorf("ParseDescription(%q) = %d, %q, %v", want, e, i, ok)
			}
			var st State
			st.SetDescription(want)
			if st.Description != want || st.Ours || st.Epoch != 0 || st.Intent != "" {
				t.Errorf("SetDescription(%q) = %+v", want, st)
			}
			for _, desc := range []string{"", want, "ataniq lead epoch=9 intent=zz", "garbage"} {
				st := bState(*spec)
				st.SetDescription(desc)
				if err := MatchBound(*spec, st, nil); err != nil {
					t.Errorf("description %q: MatchBound = %v", desc, err)
				}
				st.Epoch, st.Intent, st.Ours = 99, "x", true
				if err := MatchBound(*spec, st, nil); err != nil {
					t.Errorf("description %q and Ours set by hand: MatchBound = %v", desc, err)
				}
			}
			st = bState(*spec)
			st.SetDescription(want)
			st.Slice = "ataniq-ffffffffffffffff.slice"
			bWantUnbound(t, "perfect description, wrong slice", *spec, st, nil)
		}
	})

	t.Run("AliasRefused", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		for what, names := range map[string][]string{
			"a second name":      {s.Unit, "alias.service"},
			"the alias first":    {"alias.service", s.Unit},
			"only another name":  {"alias.service"},
			"empty":              {},
			"nil":                nil,
			"the name repeated":  {s.Unit, s.Unit},
			"an empty name only": {""},
		} {
			bRefuses(t, what, s, nil, func(st *State) { st.Names = names })
		}
	})

	t.Run("FragmentRefused", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		bRefuses(t, "fragment", s, nil, func(st *State) { st.FragmentPath = "/etc/systemd/system/" + s.Unit })
		bRefuses(t, "source", s, nil, func(st *State) { st.SourcePath = "/etc/ataniq/unit.conf" })
		// systemd reports the file it keeps for a transient unit; that path
		// for the unit's own name passes, and nothing else does.
		own := bState(s)
		own.FragmentPath = "/run/systemd/transient/" + s.Unit
		if err := MatchBound(s, own, nil); err != nil {
			t.Errorf("the transient file of the unit itself is refused: %v", err)
		}
		if got := TransientFragmentPath(s.Unit); got != own.FragmentPath {
			t.Errorf("TransientFragmentPath = %q, want %q", got, own.FragmentPath)
		}
		other := bName(t, bLead(), unitid.Workload)
		for what, p := range map[string]string{
			"another unit's transient file": "/run/systemd/transient/" + other,
			"a unit file of its own name":   "/etc/systemd/system/" + s.Unit,
			"a persistent runtime file":     "/run/systemd/system/" + s.Unit,
			"a trailing slash":              "/run/systemd/transient/" + s.Unit + "/",
			"a suffix":                      "/run/systemd/transient/" + s.Unit + ".d",
			"a relative path":               "run/systemd/transient/" + s.Unit,
			"an unclean path":               "/run/systemd/transient/../transient/" + s.Unit,
			"the folder alone":              "/run/systemd/transient/",
		} {
			bRefuses(t, what, s, nil, func(st *State) { st.FragmentPath = p })
		}
		own.SourcePath = "/run/systemd/transient/" + s.Unit
		bWantUnbound(t, "source path set to the transient file", s, own, nil)
	})

	t.Run("DropInOutsideAllowListRefused", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		allowed := []string{"/etc/systemd/system/service.d/10-site.conf"}
		good := bState(s)
		good.DropInPaths = []string{allowed[0]}
		if err := MatchBound(s, good, allowed); err != nil {
			t.Fatalf("an allowed drop-in is refused: %v", err)
		}
		if err := MatchBound(s, bState(s), nil); err != nil {
			t.Fatalf("no drop-in with a nil list is refused: %v", err)
		}
		for what, c := range map[string]struct {
			drop    []string
			allowed []string
		}{
			"outside the list":      {[]string{"/etc/systemd/system/service.d/20-other.conf"}, allowed},
			"nil list":              {[]string{allowed[0]}, nil},
			"one of two is outside": {[]string{allowed[0], "/run/x.conf"}, allowed},
			"prefix of an allowed":  {[]string{"/etc/systemd/system/service.d/10-site.conf.d/x.conf"}, allowed},
			"allowed is a prefix":   {[]string{"/etc/systemd/system/service.d"}, allowed},
			"unit folder prefix":    {[]string{"/etc/systemd/system/" + s.Unit + ".d/x.conf"}, []string{"/etc/systemd/system/"}},
			"prefix drop-in folder": {[]string{"/etc/systemd/system/ataniq-m2-.service.d/x.conf"}, []string{"/etc/systemd/system/ataniq-m2-.service.d"}},
			"empty list, one entry": {[]string{allowed[0]}, []string{}},
		} {
			st := bState(s)
			st.DropInPaths = c.drop
			bWantUnbound(t, what, s, st, c.allowed)
		}
	})

	t.Run("WrongSliceRefused", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		bRefuses(t, "other slice", s, nil, func(st *State) { st.Slice = "ataniq-ffffffffffffffff.slice" })
		bRefuses(t, "empty slice", s, nil, func(st *State) { st.Slice = "" })
		bRefuses(t, "system slice", s, nil, func(st *State) { st.Slice = "system.slice" })
	})

	t.Run("WrongUserRefused", func(t *testing.T) {
		w := bSpec(t, bLead(), unitid.Workload)
		bRefuses(t, "holder user on a workload", w, nil, func(st *State) { st.User = bHolderUser })
		bRefuses(t, "empty user", w, nil, func(st *State) { st.User = "" })
		bRefuses(t, "root", w, nil, func(st *State) { st.User = "root" })
	})

	t.Run("NotTransientRefused", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		bRefuses(t, "not transient", s, nil, func(st *State) { st.Transient = false })
	})

	t.Run("WorkloadBindsToHolder", func(t *testing.T) {
		w := bSpec(t, bLead(), unitid.Workload)
		if w.Parent != bName(t, bLead(), unitid.Holder) {
			t.Fatalf("fixture: parent %q", w.Parent)
		}
		next := bLead()
		next.Launch.Epoch++
		for what, parent := range map[string]string{
			"empty":                 "",
			"another launch":        bName(t, next, unitid.Holder),
			"its own name":          w.Unit,
			"its own workload name": bName(t, bLead(), unitid.Workload),
		} {
			c := w
			c.Parent = parent
			bWantInvalid(t, "workload parent "+what, c)
		}
		for what, parent := range map[string]string{
			"another name": "ataniq-lead-p.service",
			"its own name": bName(t, bLead(), unitid.Holder),
			"other holder": bName(t, next, unitid.Holder),
		} {
			h := bSpec(t, bLead(), unitid.Holder)
			h.Parent = parent
			bWantInvalid(t, "lead holder with a parent: "+what, h)
		}
		bRefuses(t, "empty parent", w, nil, func(st *State) { st.Parent = "" })
		bRefuses(t, "another parent", w, nil, func(st *State) { st.Parent = bName(t, next, unitid.Holder) })
		h := bSpec(t, bLead(), unitid.Holder)
		bRefuses(t, "a parent on a lead holder", h, nil, func(st *State) { st.Parent = w.Parent })
	})

	t.Run("CoordinatorHolderBindsToParentHolder", func(t *testing.T) {
		h := bSpec(t, bCoord(), unitid.Holder)
		want := bName(t, bLead(), unitid.Holder)
		if h.Parent != want {
			t.Fatalf("fixture: parent %q, want %q", h.Parent, want)
		}
		nextLead := bLead()
		nextLead.Launch.Epoch++
		otherProject := bLead()
		otherProject.Role = "q/lead"
		for what, parent := range map[string]string{
			"empty":                  "",
			"another lead launch":    bName(t, nextLead, unitid.Holder),
			"another project's lead": bName(t, otherProject, unitid.Holder),
			"the lead's workload":    bName(t, bLead(), unitid.Workload),
			"its own name":           h.Unit,
			"its own workload":       bName(t, bCoord(), unitid.Workload),
		} {
			c := h
			c.Parent = parent
			bWantInvalid(t, "coordinator holder parent "+what, c)
		}
		w := bSpec(t, bCoord(), unitid.Workload)
		if w.Parent != h.Unit {
			t.Fatalf("fixture: workload parent %q, want %q", w.Parent, h.Unit)
		}
		w.Parent = want
		bWantInvalid(t, "coordinator workload bound to the lead's holder", w)
		bRefuses(t, "state parent empty", h, nil, func(st *State) { st.Parent = "" })
		bRefuses(t, "state parent is the coordinator's own holder", h, nil, func(st *State) { st.Parent = h.Unit })
	})

	t.Run("UnboundM2NameIsErrUnbound", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		hexName := "ataniq-m2-" + strings.Repeat("0123456789abcdef", 2) + "-holder.service"
		stem, p, err := unitid.ParseName(hexName)
		if err != nil || p != unitid.Holder || len(stem) != unitid.StemLen {
			t.Fatalf("fixture: ParseName = %q, %v, %v", stem, p, err)
		}
		for what, name := range map[string]string{
			"random hex":               hexName,
			"the right stem, workload": bName(t, bLead(), unitid.Workload),
		} {
			if _, _, err := unitid.ParseName(name); err != nil {
				t.Fatalf("%s: fixture name does not parse: %v", what, err)
			}
			st := bState(s)
			st.Unit, st.Names = name, []string{name}
			bWantUnbound(t, what, s, st, nil)
		}
	})

	t.Run("TwoRootsSameLabelDistinct", func(t *testing.T) {
		a := bLead()
		b := bLead()
		b.Authority = bAuthorityB
		if len(b.Authority) != 64 || a.Authority[:16] != b.Authority[:16] || a.Authority == b.Authority {
			t.Fatal("fixture: the authorities must share 16 hex and differ")
		}
		f := NewFake(NewFakeClock(epoch0))
		var specs [2]Spec
		var states [2]State
		for i, tuple := range []unitid.Tuple{a, b} {
			specs[i] = bSpec(t, tuple, unitid.Holder)
			states[i] = bStart(t, f, specs[i])
		}
		if specs[0].Description() != specs[1].Description() {
			t.Errorf("descriptions differ: %q and %q", specs[0].Description(), specs[1].Description())
		}
		if specs[0].Unit == specs[1].Unit {
			t.Fatalf("the names are equal: %q", specs[0].Unit)
		}
		for i := 0; i < 2; i++ {
			if err := MatchBound(specs[i], states[i], nil); err != nil {
				t.Errorf("spec %d against its own State: %v", i, err)
			}
			bWantUnbound(t, "crossed", specs[i], states[1-i], nil)
			bWantUnbound(t, "crossed, hand-built", specs[i], bState(specs[1-i]), nil)
		}
		wa, wb := bSpec(t, a, unitid.Workload), bSpec(t, b, unitid.Workload)
		if wa.Parent == wb.Parent {
			t.Errorf("the workloads bind to the same holder %q", wa.Parent)
		}
	})

	t.Run("ScratchSpecUnchanged", func(t *testing.T) {
		s := validSpec()
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		if got, want := s.Description(), "ataniq lead epoch=7 intent=intent-0001"; got != want {
			t.Errorf("Description = %q, want %q", got, want)
		}
		if p := ManagedProperties(s); len(p) != 0 {
			t.Errorf("ManagedProperties = %v", p)
		}
		f := NewFake(NewFakeClock(epoch0))
		st, err := f.Start(context.Background(), s)
		if err != nil || !st.Loaded || !st.Ours {
			t.Fatalf("Start = %+v, %v", st, err)
		}
		if st.Names != nil || st.Transient || st.FragmentPath != "" || st.SourcePath != "" || st.DropInPaths != nil || st.Slice != "" || st.User != "" {
			t.Errorf("a scratch unit's State has a new field set: %+v", st)
		}
		for what, set := range map[string]func(*Spec){
			"user":   func(s *Spec) { s.User = bHolderUser },
			"group":  func(s *Spec) { s.Group = bHolderUser },
			"slice":  func(s *Spec) { s.Slice = bSlice },
			"gofile": func(s *Spec) { s.GoFile = bGoDir + s.Unit },
			"stdio":  func(s *Spec) { s.Stdio = &Stdio{Input: bFile(t)} },
		} {
			c := validSpec()
			set(&c)
			bWantInvalid(t, what+" on an unbound spec", c)
		}
		if err := MatchBound(s, bState(s), nil); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("MatchBound of an unbound spec = %v, want ErrInvalidSpec", err)
		}
	})

	t.Run("SpecCarriesUserGroupSlice", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		for what, set := range map[string]func(*Spec){
			"no user":              func(s *Spec) { s.User = "" },
			"no group":             func(s *Spec) { s.Group = "" },
			"no slice":             func(s *Spec) { s.Slice = "" },
			"user root":            func(s *Spec) { s.User = "root" },
			"group root":           func(s *Spec) { s.Group = "root" },
			"numeric user":         func(s *Spec) { s.User = "1000" },
			"numeric group":        func(s *Spec) { s.Group = "0" },
			"upper user":           func(s *Spec) { s.User = "Ataniq" },
			"upper group":          func(s *Spec) { s.Group = "ataniqG" },
			"long user":            func(s *Spec) { s.User = "a" + strings.Repeat("b", 31) },
			"user with a dot":      func(s *Spec) { s.User = "ataniq.h01" },
			"user with dash first": func(s *Spec) { s.User = "-ataniq" },
			"user with NUL":        func(s *Spec) { s.User = "ataniq\x00" },
			"slice -.slice":        func(s *Spec) { s.Slice = "-.slice" },
			"slice a--b":           func(s *Spec) { s.Slice = "a--b.slice" },
			"slice no suffix":      func(s *Spec) { s.Slice = "ataniq-x" },
			"slice upper":          func(s *Spec) { s.Slice = "Ataniq.slice" },
			"slice empty base":     func(s *Spec) { s.Slice = ".slice" },
			"slice trailing":       func(s *Spec) { s.Slice = "a-.slice" },
			"slice too long":       func(s *Spec) { s.Slice = strings.Repeat("a", 250) + ".slice" },
		} {
			c := s
			set(&c)
			bWantInvalid(t, what, c)
		}
		for _, u := range []string{"a", "_a", "ataniq-h01", "a" + strings.Repeat("b", 30), "rootx"} {
			c := s
			c.User, c.Group = u, u
			if err := c.Validate(); err != nil {
				t.Errorf("user %q refused: %v", u, err)
			}
		}
		for _, sl := range []string{"a.slice", "ataniq.slice", "ataniq-0123456789abcdef.slice", "a-b-c.slice"} {
			c := s
			c.Slice = sl
			if err := c.Validate(); err != nil {
				t.Errorf("slice %q refused: %v", sl, err)
			}
		}
		want := []Property{
			{Name: "User", Value: bHolderUser}, {Name: "Group", Value: bHolderUser},
			{Name: "Slice", Value: bSlice}, {Name: "ConditionPathExists", Value: s.GoFile},
		}
		if got := ManagedProperties(s); !reflect.DeepEqual(got, want) {
			t.Errorf("ManagedProperties = %v, want %v", got, want)
		}
		f := NewFake(NewFakeClock(epoch0))
		st := bStart(t, f, s)
		if st.Slice != bSlice || st.User != bHolderUser || !st.Transient || !reflect.DeepEqual(st.Names, []string{s.Unit}) {
			t.Errorf("State after a start: %+v", st)
		}
	})

	t.Run("GoFileConditionInSpec", func(t *testing.T) {
		s := bSpec(t, bLead(), unitid.Holder)
		for what, gf := range map[string]string{
			"missing":        "",
			"relative":       "run/ataniq-launcher/go/" + s.Unit,
			"unclean":        "/run/ataniq-launcher/../ataniq-launcher/go/" + s.Unit,
			"double slash":   "/run//go/" + s.Unit,
			"trailing slash": bGoDir + s.Unit + "/",
			"NUL":            bGoDir + s.Unit + "\x00",
			"newline":        bGoDir + "x\n" + s.Unit,
			"other base":     bGoDir + bName(t, bLead(), unitid.Workload),
			"a folder":       "/run/ataniq-launcher/go",
			"root":           "/",
		} {
			c := s
			c.GoFile = gf
			bWantInvalid(t, what, c)
		}
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		got := ManagedProperties(s)
		if len(got) != 4 || got[3] != (Property{Name: "ConditionPathExists", Value: bGoDir + s.Unit}) {
			t.Errorf("ConditionPathExists is not exactly the go file: %v", got)
		}
	})

	t.Run("StdioPerPurpose", func(t *testing.T) {
		f1, f2, f3 := bFile(t), bFile(t), bFile(t)
		h := bSpec(t, bLead(), unitid.Holder)
		w := bSpec(t, bLead(), unitid.Workload)
		h.Stdio = &Stdio{Input: f1}
		w.Stdio = &Stdio{Input: f1, Output: f2, Error: f3}
		for what, s := range map[string]Spec{"holder": h, "workload": w} {
			if err := s.Validate(); err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
		for what, set := range map[string]func(*Spec){
			"holder with output":   func(s *Spec) { s.Stdio = &Stdio{Input: f1, Output: f2} },
			"holder with error":    func(s *Spec) { s.Stdio = &Stdio{Input: f1, Error: f3} },
			"holder without input": func(s *Spec) { s.Stdio = &Stdio{} },
			"holder no stdio":      func(s *Spec) { s.Stdio = nil },
			"holder output only":   func(s *Spec) { s.Stdio = &Stdio{Output: f2} },
		} {
			c := h
			set(&c)
			bWantInvalid(t, what, c)
		}
		for what, set := range map[string]func(*Spec){
			"workload without input":  func(s *Spec) { s.Stdio = &Stdio{Output: f2, Error: f3} },
			"workload without output": func(s *Spec) { s.Stdio = &Stdio{Input: f1, Error: f3} },
			"workload without error":  func(s *Spec) { s.Stdio = &Stdio{Input: f1, Output: f2} },
			"workload input only":     func(s *Spec) { s.Stdio = &Stdio{Input: f1} },
			"workload no stdio":       func(s *Spec) { s.Stdio = nil },
		} {
			c := w
			set(&c)
			bWantInvalid(t, what, c)
		}
		// clone copies the struct and shares the descriptors.
		c := w.clone()
		if c.Stdio == w.Stdio || c.Stdio.Input != w.Stdio.Input {
			t.Errorf("clone: stdio pointer shared %v or descriptor duplicated", c.Stdio == w.Stdio)
		}
		orig := bSpec(t, bCoord(), unitid.Holder)
		cl := orig.clone()
		cl.Bound.Tuple.Parent.Epoch = 99
		cl.Bound.Tuple.Role = "x"
		if orig.Bound.Tuple.Parent.Epoch != 3 || orig.Bound.Tuple.Role != "p/coord/f" {
			t.Errorf("clone shares the bound tuple: %+v", orig.Bound.Tuple)
		}
	})

	t.Run("MatchWithoutStdio", func(t *testing.T) {
		// After a restart nothing holds the descriptors, and the check before
		// a signal has no argv, group or go-file to rebuild either: only the
		// identity members count.
		for what, s := range map[string]Spec{
			"lead holder":          bSpec(t, bLead(), unitid.Holder),
			"lead workload":        bSpec(t, bLead(), unitid.Workload),
			"coordinator holder":   bSpec(t, bCoord(), unitid.Holder),
			"coordinator workload": bSpec(t, bCoord(), unitid.Workload),
		} {
			st := bState(s)
			full := s
			if err := MatchBound(full, st, nil); err != nil {
				t.Fatalf("%s: the full spec is refused: %v", what, err)
			}
			s.Stdio = nil
			if err := s.Validate(); !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("%s: Validate of a spec without stdio = %v, want ErrInvalidSpec", what, err)
			}
			if err := MatchBound(s, st, nil); err != nil {
				t.Errorf("%s: a spec without stdio is refused: %v", what, err)
			}
			s.Argv, s.WorkDir, s.Group, s.GoFile = nil, "", "", ""
			if err := MatchBound(s, st, nil); err != nil {
				t.Errorf("%s: a spec with identity members only is refused: %v", what, err)
			}
			// The identity members still count.
			for what2, change := range map[string]func(*Spec){
				"a user of root":   func(c *Spec) { c.User = "root" },
				"an empty slice":   func(c *Spec) { c.Slice = "" },
				"another name":     func(c *Spec) { c.Unit = "ataniq-m2-x.service" },
				"another epoch":    func(c *Spec) { c.Epoch++ },
				"another intent":   func(c *Spec) { c.Intent = bCoordIntent + "0" },
				"another parent":   func(c *Spec) { c.Parent = "other.service" },
				"another purpose":  func(c *Spec) { c.Bound = &Bound{Tuple: c.Bound.Tuple, Purpose: "other"} },
				"an invalid tuple": func(c *Spec) { c.Bound = &Bound{Tuple: unitid.Tuple{}, Purpose: c.Bound.Purpose} },
			} {
				c := s
				change(&c)
				if err := MatchBound(c, st, nil); !errors.Is(err, ErrInvalidSpec) {
					t.Errorf("%s, %s: MatchBound = %v, want ErrInvalidSpec", what, what2, err)
				}
			}
		}
	})

	t.Run("MatchingStateAccepted", func(t *testing.T) {
		lh := bSpec(t, bLead(), unitid.Holder)
		lw := bSpec(t, bLead(), unitid.Workload)
		ch := bSpec(t, bCoord(), unitid.Holder)
		cw := bSpec(t, bCoord(), unitid.Workload)
		for what, s := range map[string]Spec{"lead holder": lh, "lead workload": lw, "coordinator holder": ch, "coordinator workload": cw} {
			if err := MatchBound(s, bState(s), nil); err != nil {
				t.Errorf("%s: hand-built State refused: %v", what, err)
			}
		}
		f := NewFake(NewFakeClock(epoch0))
		ctx := context.Background()
		for _, s := range []Spec{lh, lw, ch, cw} {
			bStart(t, f, s)
			st, err := f.Inspect(ctx, s.Unit)
			if err != nil {
				t.Fatal(err)
			}
			if err := MatchBound(s, st, nil); err != nil {
				t.Errorf("%s: started on the fake and read back: %v", s.Unit, err)
			}
		}
		st, err := f.Inspect(ctx, "ataniq-lead-p.service")
		if err != nil || st.Loaded {
			t.Fatalf("Inspect of an unloaded unit: %+v, %v", st, err)
		}
		missing := lh
		got := MatchBound(missing, State{Unit: missing.Unit, Active: ActiveUnknown}, nil)
		if !errors.Is(got, ErrNotLoaded) || errors.Is(got, ErrUnbound) {
			t.Errorf("not loaded: MatchBound = %v, want ErrNotLoaded", got)
		}
		if err := MatchBound(lh, State{}, nil); !errors.Is(err, ErrNotLoaded) {
			t.Errorf("zero State: MatchBound = %v, want ErrNotLoaded", err)
		}
		bad := lh
		bad.User = "root"
		if err := MatchBound(bad, bState(lh), nil); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("invalid spec: MatchBound = %v, want ErrInvalidSpec", err)
		}
	})
}
