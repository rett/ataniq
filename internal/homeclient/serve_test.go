package homeclient

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
)

// goodChain is the fixture registry's three launches, in three projects.
func goodChain(t *testing.T) [][]byte {
	return chain(t, tHomeKey, 4, hex64("77665544"),
		recSpec{Key: leadKey("alpha")}, recSpec{Key: leadKey("beta")}, recSpec{Key: leadKey("gamma")})
}

func init() {
	hc("ServeCheckRefusesBadBinding", func(t *testing.T) {
		lead := func(p string) recSpec { return recSpec{Key: leadKey(p)} }
		// flipSignature changes one character inside the signature's armor, so
		// the line is still well formed and only the signature fails.
		flipSignature := func(line []byte) []byte {
			out := bytes.Clone(line)
			at := bytes.Index(out, []byte(`"signature":"`))
			i := at + len(`"signature":"`) + 200
			if out[i] == 'A' {
				out[i] = 'B'
			} else {
				out[i] = 'A'
			}
			return out
		}
		bad := map[string]struct {
			lines func() [][]byte
			why   string
		}{
			"flipped signature byte": {func() [][]byte {
				l := goodChain(t)
				l[1] = flipSignature(l[1])
				return l
			}, "bad-signature"},
			"another key": {func() [][]byte {
				l := goodChain(t)
				l[0] = seal(t, tOtherKey, recSpec{Key: leadKey("alpha"), Seq: 4, Prev: hex64("77665544")}.build())
				return l
			}, "bad-signature"},
			"another log id": {func() [][]byte {
				s := lead("alpha")
				s.Edit = func(r *launchrec.Record) { r.LogID = hex32("abcd") }
				return chain(t, tHomeKey, 4, hex64("77665544"), s)
			}, "foreign-log"},
			"another incarnation": {func() [][]byte {
				s := lead("alpha")
				s.Edit = func(r *launchrec.Record) { r.Holder.Incarnation = hex32("abcd") }
				return chain(t, tHomeKey, 4, hex64("77665544"), s)
			}, "foreign-instance"},
			"another authority": {func() [][]byte {
				s := lead("alpha")
				s.Edit = func(r *launchrec.Record) { r.Holder.Authority = hex64("abcd") }
				return chain(t, tHomeKey, 4, hex64("77665544"), s)
			}, "foreign-instance"},
			"a sequence gap": {func() [][]byte {
				first := chain(t, tHomeKey, 4, hex64("77665544"), lead("alpha"))
				second := chain(t, tHomeKey, 6, launchrec.ChainHash(first[0]), lead("beta"))
				return append(first, second...)
			}, "sequence"},
			"a broken previous_hash": {func() [][]byte {
				first := chain(t, tHomeKey, 4, hex64("77665544"), lead("alpha"))
				second := chain(t, tHomeKey, 5, hex64("99999999"), lead("beta"))
				return append(first, second...)
			}, "previous_hash"},
			"a unit that does not derive": {func() [][]byte {
				first := chain(t, tHomeKey, 4, hex64("77665544"), lead("alpha"))
				s := recSpec{Key: leadKey("beta"), Seq: 5, Prev: launchrec.ChainHash(first[0])}
				r := s.build()
				r.Unit.Name = first0Unit(t, first[0])
				return append(first, signRaw(t, tHomeKey, r))
			}, "name-mismatch"},
		}
		for name, tc := range bad {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.reg.add(tc.lines()...)
				c := r.start()
				err := c.ServeCheck(context.Background())
				if !errors.Is(err, ErrServeCheck) {
					t.Fatalf("ServeCheck = %v, want a serve-check refusal", err)
				}
				var se *ServeError
				if !errors.As(err, &se) || !strings.Contains(se.Detail, tc.why) {
					t.Fatalf("detail %v does not name %q", err, tc.why)
				}
				if len(se.Detail) > MaxDetail {
					t.Fatalf("detail of %d bytes", len(se.Detail))
				}
				if c.Serving() {
					t.Fatal("serving after a failed serve check")
				}
				if n := r.dialCount(); n != 0 {
					t.Fatalf("the serve check dialed %d times", n)
				}
			})
		}
		t.Run("an outcome the registry does not write", func(t *testing.T) {
			r := newRig(t)
			r.reg.add(goodChain(t)...)
			r.reg.setOutcome(1, "pending")
			if err := r.start().ServeCheck(context.Background()); !errors.Is(err, ErrServeCheck) {
				t.Fatalf("ServeCheck = %v", err)
			}
		})
		t.Run("the fixture registry passes", func(t *testing.T) {
			r := newRig(t)
			r.reg.add(goodChain(t)...)
			for i, o := range []string{"launched", "", "failed"} {
				r.reg.setOutcome(i, o)
			}
			c := r.serve()
			if !c.Serving() {
				t.Fatal("not serving after a passed serve check")
			}
			if n := r.dialCount(); n != 0 {
				t.Fatalf("the serve check dialed %d times", n)
			}
		})
		t.Run("a binding from another boot passes", func(t *testing.T) {
			r := newRig(t)
			first := chain(t, tHomeKey, 4, hex64("77665544"), recSpec{Key: leadKey("alpha"), Boot: tOtherBoot})
			second := chain(t, tHomeKey, 5, launchrec.ChainHash(first[0]), lead("beta"))
			r.reg.add(append(first, second...)...)
			r.serve()
		})
		t.Run("the registry's own failures", func(t *testing.T) {
			for name, tune := range map[string]func(*rig){
				"header unreadable":      func(r *rig) { r.reg.errHeader = errors.New("x") },
				"launches unreadable":    func(r *rig) { r.reg.errLaunches = errors.New("x") },
				"inhibitions unreadable": func(r *rig) { r.reg.errInhibitions = errors.New("x") },
			} {
				r := newRig(t)
				c := r.start()
				tune(r)
				if err := c.ServeCheck(context.Background()); !errors.Is(err, ErrServeCheck) {
					t.Fatalf("%s: ServeCheck = %v", name, err)
				}
			}
		})
	})

	hc("StopRecordResolvesVerifiedLaunches", func(t *testing.T) {
		r := newRig(t)
		lines := goodChain(t)
		r.reg.add(lines...)
		r.reg.setOutcome(0, "launched")
		c := r.serve()
		for i, p := range []string{"alpha", "beta", "gamma"} {
			rec, err := launchrec.Decode(lines[i])
			if err != nil {
				t.Fatal(err)
			}
			v, err := c.StopRecord(leadKey(p), leadRole(p), rec.LaunchID())
			if err != nil {
				t.Fatalf("StopRecord(%s): %v", p, err)
			}
			if !bytes.Equal(v.Line, lines[i]) || v.Sequence != uint64(4+i) {
				t.Fatalf("StopRecord(%s) returned another record", p)
			}
			v.Line[0] ^= 1 // a copy: the caller's change must not reach the cache
			again, _ := c.StopRecord(leadKey(p), leadRole(p), rec.LaunchID())
			if !bytes.Equal(again.Line, lines[i]) {
				t.Fatal("StopRecord shares its line with the caller")
			}
		}
		other := assignment.LaunchID{Epoch: 9, Intent: hex32("12345678")}
		if _, err := c.StopRecord(leadKey("alpha"), leadRole("alpha"), other); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("an unknown launch gave %v", err)
		}
		rec, _ := launchrec.Decode(lines[0])
		if _, err := c.StopRecord(leadKey("beta"), leadRole("alpha"), rec.LaunchID()); !errors.Is(err, ErrNoRecord) {
			t.Fatalf("another key's launch gave %v", err)
		}
		if n := r.dialCount(); n != 0 {
			t.Fatalf("a stop dialed %d times", n)
		}

		v := c.View()
		if len(v.Launches) != 3 || v.Launches[0].Outcome != "launched" || v.Launches[1].Outcome != "" {
			t.Fatalf("view launches = %+v", v.Launches)
		}
		if v.Launches[2].Key != leadKey("gamma") || v.Launches[2].HolderUnit == "" || v.Launches[2].WorkloadUnit == "" ||
			v.Launches[2].HolderUnit == v.Launches[2].WorkloadUnit || v.Launches[2].TupleDigest == "" {
			t.Fatalf("view launch = %+v", v.Launches[2])
		}
		if !v.Stale || v.Snapshot != nil || v.Reason != ReasonRegistryBehind {
			t.Fatalf("a view with no snapshot: stale %v snapshot %v reason %q", v.Stale, v.Snapshot, v.Reason)
		}
	})

	hc("ServingStopsOnABadLineAfterServe", func(t *testing.T) {
		r := newRig(t)
		lines := goodChain(t)
		r.reg.add(lines...)
		c := r.serve()
		// A line signed by another key appears after the serve check.
		bad := seal(t, tOtherKey, recSpec{Key: leadKey("delta"), Seq: 7, Prev: launchrec.ChainHash(lines[2])}.build())
		r.reg.add(bad)
		v := c.View()
		if len(v.Launches) != 3 || !v.Stale || v.Reason != ReasonServeCheck {
			t.Fatalf("view: %d launches, stale %v, reason %q", len(v.Launches), v.Stale, v.Reason)
		}
		if c.Serving() {
			t.Fatal("still serving over a line that does not verify")
		}
		// A stop still has the verified prefix.
		rec, _ := launchrec.Decode(lines[2])
		if _, err := c.StopRecord(leadKey("gamma"), leadRole("gamma"), rec.LaunchID()); err != nil {
			t.Fatalf("StopRecord: %v", err)
		}
		if err := c.ServeCheck(context.Background()); !errors.Is(err, ErrServeCheck) {
			t.Fatalf("ServeCheck: %v", err)
		}
		// Once the registry verifies again, the serve check passes again.
		r.reg.truncate(3)
		if err := c.ServeCheck(context.Background()); err != nil || !c.Serving() {
			t.Fatalf("ServeCheck over the repaired registry: %v", err)
		}
		if n := r.dialCount(); n != 0 {
			t.Fatalf("dialed %d times", n)
		}
	})

	hc("NewChecksItsConfig", func(t *testing.T) {
		for name, tune := range map[string]func(*Config){
			"no registry":  func(c *Config) { c.Registry = nil },
			"no peers":     func(c *Config) { c.Peers = nil },
			"no clock":     func(c *Config) { c.Clock = nil },
			"no notices":   func(c *Config) { c.Notices = nil },
			"no home uid":  func(c *Config) { c.HomeUID = 0 },
			"no boot id":   func(c *Config) { c.BootID = "" },
			"no home key":  func(c *Config) { c.Gate.Home.PublicKey = nil },
			"no identity":  func(c *Config) { c.Gate.Identity.Authority = "" },
			"a bad signer": func(c *Config) { c.Gate.Signer = homegate.KeySigner(tOtherKey) },
		} {
			r := newRig(t)
			tune(&r.cfg)
			if _, err := New(r.cfg); err == nil {
				t.Errorf("%s: New passed", name)
			}
		}
		r := newRig(t)
		r.cfg.RetryWaits = nil
		r.cfg.FreshFor = 0
		c, err := New(r.cfg)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.cfg.RetryWaits) != len(homegate.BindRetryWaits) || c.cfg.FreshFor != DefaultFreshFor {
			t.Fatalf("defaults: %v %v", c.cfg.RetryWaits, c.cfg.FreshFor)
		}
	})

	hc("RefusesScratchRegistry", func(t *testing.T) {
		for name, tune := range map[string]func(*RegistryHeader){
			"a version 2 registry":  func(h *RegistryHeader) { h.Version = 2 },
			"a version 4 registry":  func(h *RegistryHeader) { h.Version = 4 },
			"another launch log id": func(h *RegistryHeader) { h.LaunchLogID = hex32("abcd") },
			"another home key":      func(h *RegistryHeader) { h.HomeKeyID = homegate.KeyID(pubOf(tOtherKey)) },
			"another ledger id":     func(h *RegistryHeader) { h.LedgerID = hex32("abcd") },
			"another authority":     func(h *RegistryHeader) { h.Authority = hex64("abcd") },
			"another incarnation":   func(h *RegistryHeader) { h.Incarnation = hex32("abcd") },
		} {
			r := newRig(t)
			r.reg.add(goodChain(t)...)
			tune(&r.reg.hdr)
			_, err := New(r.cfg)
			if !errors.Is(err, ErrNotManaged) {
				t.Fatalf("%s: New = %v", name, err)
			}
			if !strings.Contains(err.Error(), "header.") {
				t.Fatalf("%s: the refusal does not name the member: %v", name, err)
			}
			if h, l := r.reg.reads(); h != 1 || l != 0 || r.dialCount() != 0 {
				t.Fatalf("%s: header reads %d, launch reads %d, dials %d", name, h, l, r.dialCount())
			}
		}
		r := newRig(t)
		r.reg.errHeader = errors.New("x")
		if _, err := New(r.cfg); !errors.Is(err, ErrNotManaged) {
			t.Fatalf("an unreadable header: %v", err)
		}
	})
}

// first0Unit is the unit name of a line, for a record that carries another's.
func first0Unit(t *testing.T, line []byte) string {
	rec, err := launchrec.Decode(line)
	if err != nil {
		t.Fatal(err)
	}
	return rec.Unit.Name
}
