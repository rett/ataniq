package unitid_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/rand"
	"strings"
	"testing"

	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

const (
	authA = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	authB = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	incA  = "00112233445566778899aabbccddeeff"
	incB  = "ffeeddccbbaa99887766554433221100"
	intA  = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
	intB  = "ffeeddccbbaa99887766554433221100"
	intC  = "0f0e0d0c0b0a09080706050403020100"
)

func lead() unitid.Tuple {
	return unitid.Tuple{Authority: authA, Incarnation: incA, Role: "alpha/lead",
		Launch: unitid.Launch{Epoch: 3, Intent: intA}}
}

func coord() unitid.Tuple {
	return unitid.Tuple{Authority: authA, Incarnation: incA, Role: "alpha/coord/beta",
		Launch: unitid.Launch{Epoch: 1, Intent: intB},
		Parent: &unitid.Launch{Epoch: 3, Intent: intA}}
}

func must(t *testing.T, tu unitid.Tuple) (unitid.Digest, string, string) {
	t.Helper()
	d, err := tu.Digest()
	if err != nil {
		t.Fatalf("Digest(%+v): %v", tu, err)
	}
	h, err := d.UnitName(unitid.Holder)
	if err != nil {
		t.Fatal(err)
	}
	w, err := d.UnitName(unitid.Workload)
	if err != nil {
		t.Fatal(err)
	}
	return d, h, w
}

func TestUnitID(t *testing.T) {
	t.Run("Golden", func(t *testing.T) {
		// The canonical bytes below were written out by hand from the
		// note's section 2.2: the domain string, then eight members, each a
		// 4-byte big-endian length and its bytes. The digests were computed
		// outside Go: the bytes were produced by a separate script, written
		// to a file, and the file was fed to sha256sum.
		for _, c := range []struct {
			name      string
			tuple     unitid.Tuple
			canonical string
			digest    string
			holder    string
			workload  string
		}{
			{
				name:  "lead",
				tuple: lead(),
				canonical: "6174616e69712e756e69742e7632" + "00" + // "ataniq.unit.v2" NUL
					"00000001" + "32" + // version "2"
					"00000040" + hex.EncodeToString([]byte(authA)) +
					"00000020" + hex.EncodeToString([]byte(incA)) +
					"0000000a" + hex.EncodeToString([]byte("alpha/lead")) +
					"00000001" + "33" + // epoch "3"
					"00000020" + hex.EncodeToString([]byte(intA)) +
					"00000000" + "00000000", // no parent
				digest:   "dcc284846b7f3604c4813779ab3041c95cf735f4f0cd3ab79db9dd86ec73f237",
				holder:   "ataniq-m2-dcc284846b7f3604c4813779ab3041c9-holder.service",
				workload: "ataniq-m2-dcc284846b7f3604c4813779ab3041c9-workload.service",
			},
			{
				name:  "coordinator",
				tuple: coord(),
				canonical: "6174616e69712e756e69742e7632" + "00" +
					"00000001" + "32" +
					"00000040" + hex.EncodeToString([]byte(authA)) +
					"00000020" + hex.EncodeToString([]byte(incA)) +
					"00000010" + hex.EncodeToString([]byte("alpha/coord/beta")) +
					"00000001" + "31" + // epoch "1"
					"00000020" + hex.EncodeToString([]byte(intB)) +
					"00000001" + "33" + // parent epoch "3"
					"00000020" + hex.EncodeToString([]byte(intA)),
				digest:   "b07fe2ece451cab191434a2359fdc40d7009ccde63c819d19f84a15338e8a6a9",
				holder:   "ataniq-m2-b07fe2ece451cab191434a2359fdc40d-holder.service",
				workload: "ataniq-m2-b07fe2ece451cab191434a2359fdc40d-workload.service",
			},
		} {
			t.Run(c.name, func(t *testing.T) {
				want, err := hex.DecodeString(c.canonical)
				if err != nil {
					t.Fatal(err)
				}
				got, err := c.tuple.CanonicalBytes()
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Fatalf("canonical bytes\n got %x\nwant %x", got, want)
				}
				d, h, w := must(t, c.tuple)
				if d.String() != c.digest || h != c.holder || w != c.workload {
					t.Fatalf("digest %s holder %s workload %s", d, h, w)
				}
			})
		}
	})

	t.Run("TwoRootsSameRoleDistinct", func(t *testing.T) {
		a, b := lead(), lead()
		b.Authority = authB
		da, ha, wa := must(t, a)
		db, hb, wb := must(t, b)
		if da == db || ha == hb || wa == wb {
			t.Fatal("two authorities share a digest or a name")
		}
	})

	t.Run("RestoreChangesName", func(t *testing.T) {
		a, b := coord(), coord()
		b.Incarnation = incB
		_, ha, wa := must(t, a)
		_, hb, wb := must(t, b)
		if ha == hb || wa == wb {
			t.Fatal("a new incarnation kept a name")
		}
	})

	t.Run("EpochChangesName", func(t *testing.T) {
		a, b := lead(), lead()
		b.Launch.Epoch++
		_, ha, wa := must(t, a)
		_, hb, wb := must(t, b)
		if ha == hb || wa == wb {
			t.Fatal("a new epoch kept a name")
		}
	})

	t.Run("IntentChangesName", func(t *testing.T) {
		a, b := lead(), lead()
		b.Launch.Intent = intC
		_, ha, wa := must(t, a)
		_, hb, wb := must(t, b)
		if ha == hb || wa == wb {
			t.Fatal("a new intent kept a name")
		}
	})

	t.Run("ParentChangesName", func(t *testing.T) {
		base := coord()
		_, h0, w0 := must(t, base)
		epoch := coord()
		epoch.Parent = &unitid.Launch{Epoch: 4, Intent: intA}
		intent := coord()
		intent.Parent = &unitid.Launch{Epoch: 3, Intent: intC}
		for name, tu := range map[string]unitid.Tuple{"parent epoch": epoch, "parent intent": intent} {
			_, h, w := must(t, tu)
			if h == h0 || w == w0 {
				t.Errorf("a new %s kept a name", name)
			}
		}
	})

	t.Run("PurposeOnlySuffix", func(t *testing.T) {
		for _, tu := range []unitid.Tuple{lead(), coord()} {
			d, h, w := must(t, tu)
			hs, hp, err := unitid.ParseName(h)
			if err != nil || hp != unitid.Holder {
				t.Fatalf("holder %q: %q %v %v", h, hs, hp, err)
			}
			ws, wp, err := unitid.ParseName(w)
			if err != nil || wp != unitid.Workload {
				t.Fatalf("workload %q: %q %v %v", w, ws, wp, err)
			}
			if hs != ws || hs != d.String()[:32] {
				t.Fatalf("stems %q %q, digest %s", hs, ws, d)
			}
			if strings.TrimSuffix(h, "-holder.service") != strings.TrimSuffix(w, "-workload.service") {
				t.Fatalf("names %q and %q do not share a stem", h, w)
			}
			// The digest is a property of the tuple, not of the purpose.
			d2, err := tu.Digest()
			if err != nil || d2 != d {
				t.Fatal("digest changed between derivations")
			}
		}
	})

	t.Run("LengthPrefixUnambiguous", func(t *testing.T) {
		a := unitid.Tuple{Authority: authA, Incarnation: incA, Role: "p/coord/f1",
			Launch: unitid.Launch{Epoch: 2, Intent: intA}, Parent: &unitid.Launch{Epoch: 1, Intent: intB}}
		b := unitid.Tuple{Authority: authA, Incarnation: incA, Role: "p/coord/f",
			Launch: unitid.Launch{Epoch: 12, Intent: intA}, Parent: &unitid.Launch{Epoch: 1, Intent: intB}}
		ba, err := a.CanonicalBytes()
		if err != nil {
			t.Fatal(err)
		}
		bb, err := b.CanonicalBytes()
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(ba, bb) {
			t.Fatal("canonical bytes agree")
		}
		da, _, _ := must(t, a)
		db, _, _ := must(t, b)
		if da == db {
			t.Fatal("digests agree")
		}
		// The members agree when written end to end without lengths.
		if strings.ReplaceAll(a.Role+"2", "/", "") != strings.ReplaceAll(b.Role+"12", "/", "") {
			t.Fatal("test premise: the plain concatenations of role and epoch should agree")
		}
		// Parent epoch 1 and parent intent against an absent parent.
		c := a
		c.Parent = nil
		c.Role = "p/lead"
		d := a
		d.Role = "p/coord/f"
		dc, _, _ := must(t, c)
		dd, _, _ := must(t, d)
		if dc == dd {
			t.Fatal("an absent parent equals a present one")
		}
	})

	t.Run("MaxCoordinatorFits", func(t *testing.T) {
		long := strings.Repeat("p", 63)
		tu := unitid.Tuple{Authority: authA, Incarnation: incA, Role: long + "/coord/" + long,
			Launch: unitid.Launch{Epoch: 1<<64 - 1, Intent: intA}, Parent: &unitid.Launch{Epoch: 1<<64 - 1, Intent: intB}}
		_, h, w := must(t, tu)
		if len(h) != 57 || len(w) != 59 {
			t.Fatalf("lengths %d and %d", len(h), len(w))
		}
		if unitid.MaxNameLen != 59 {
			t.Fatalf("MaxNameLen = %d", unitid.MaxNameLen)
		}
		for _, tu := range []unitid.Tuple{lead(), coord()} {
			_, h, w := must(t, tu)
			if len(h) != 57 || len(w) != 59 {
				t.Fatalf("lengths %d and %d", len(h), len(w))
			}
		}
	})

	t.Run("PassesValidateUnitName", func(t *testing.T) {
		rng := rand.New(rand.NewSource(7))
		for i := 0; i < 200; i++ {
			tu := coord()
			if i%2 == 0 {
				tu = lead()
			}
			tu.Launch.Intent = randHex(rng, 32)
			tu.Incarnation = randHex(rng, 32)
			tu.Launch.Epoch = uint64(rng.Int63()) + 1
			_, h, w := must(t, tu)
			for _, n := range []string{h, w} {
				if err := leadunit.ValidateUnitName(n); err != nil {
					t.Fatalf("%q: %v", n, err)
				}
			}
		}
	})

	t.Run("RoleGrammarMatchesLeadrole", func(t *testing.T) {
		long := strings.Repeat("a", 63)
		corpus := []string{
			"supervisor", "Supervisor", "SUPERVISOR", "supervisor/", "supervisor/lead", "supervisor/coord/supervisor",
			"a/lead", "0/lead", "my-proj-2/lead", "a--b/lead", "lead/lead", "coord/lead", "ataniq/lead",
			long + "/lead", long + "a/lead", strings.Repeat("a", 1000) + "/lead",
			"p/coord/f", "p/coord/lead", "p/coord/coord", "coord/coord/coord", long + "/coord/" + long,
			long + "a/coord/f", "p/coord/" + long + "a",
			"", "/", "/lead", "lead", "coord", "a", "a/", "a/Lead", "a/leader", "a/lead/", "a/lead\n", " a/lead", "a /lead",
			"A/lead", "foo.bar/lead", "foo/bar/lead", "../lead", "a_b/lead", "-a/lead", "a-/lead", "-/lead", "--/lead",
			"é/lead", "a\x00/lead", "a/lead\x00", "supervisor\x00", "supervisor\n", "a/coord/b/c", "p/coord", "p/coord/",
			"/coord/f", "p/coord/f/", "p//f", "p/Coord/f", "p/coordinator/f", "p/coord/-f", "p/coord/f-", "p/coord/f_g",
			"p/coord/ f", "p/coord/f\x00", "p/coord/..", "coord/f", "p/coord/f/g", "p/coord/f/coord/g",
		}
		rng := rand.New(rand.NewSource(20260101))
		const alphabet = "abz09-/_. A\x00\nZ"
		piece := func() string {
			n := 1 + rng.Intn(4)
			if rng.Intn(20) == 0 {
				n = 60 + rng.Intn(6)
			}
			b := make([]byte, n)
			for i := range b {
				if rng.Intn(12) == 0 {
					b[i] = alphabet[rng.Intn(len(alphabet))]
				} else {
					b[i] = "abc019-"[rng.Intn(7)]
				}
			}
			return string(b)
		}
		for i := 0; i < 6000; i++ {
			switch rng.Intn(5) {
			case 0:
				corpus = append(corpus, piece()+"/lead")
			case 1, 2:
				corpus = append(corpus, piece()+"/coord/"+piece())
			case 3:
				corpus = append(corpus, piece()+"/"+piece()+"/"+piece())
			default:
				b := make([]byte, rng.Intn(12))
				for j := range b {
					b[j] = alphabet[rng.Intn(len(alphabet))]
				}
				corpus = append(corpus, string(b))
			}
		}
		var accepted int
		for _, s := range corpus {
			r, perr := leadrole.Parse(s)
			kind, uerr := unitid.ClassifyRole(s)
			if (perr == nil) != (uerr == nil) {
				t.Fatalf("%q: leadrole.Parse %v, unitid %v", s, perr, uerr)
			}
			if uerr != nil {
				if !errors.Is(uerr, unitid.ErrInvalid) {
					t.Fatalf("%q: error %v does not wrap ErrInvalid", s, uerr)
				}
				continue
			}
			accepted++
			if r.String() != s {
				t.Fatalf("%q: Parse(s).String() = %q", s, r.String())
			}
			if isCoord := r.Kind() == leadrole.KindCoordinator; isCoord != (kind == unitid.RoleCoordinator) {
				t.Fatalf("%q: coordinator kind disagrees", s)
			}
			want := map[leadrole.Kind]unitid.RoleKind{
				leadrole.KindLead: unitid.RoleLead, leadrole.KindSupervisor: unitid.RoleSupervisor,
				leadrole.KindCoordinator: unitid.RoleCoordinator,
			}[r.Kind()]
			if kind != want {
				t.Fatalf("%q: kind %v, want %v", s, kind, want)
			}
		}
		if accepted < 500 || accepted > len(corpus)-500 {
			t.Fatalf("corpus of %d accepted %d: not a useful mix", len(corpus), accepted)
		}
	})

	t.Run("ParentOnlyForCoordinator", func(t *testing.T) {
		p := &unitid.Launch{Epoch: 1, Intent: intA}
		noParent := coord()
		noParent.Parent = nil
		leadWith := lead()
		leadWith.Parent = p
		supWith := unitid.Tuple{Authority: authA, Incarnation: incA, Role: "supervisor",
			Launch: unitid.Launch{Epoch: 1, Intent: intA}, Parent: p}
		supWithout := supWith
		supWithout.Parent = nil
		for name, tu := range map[string]unitid.Tuple{"coordinator without parent": noParent, "lead with parent": leadWith, "supervisor with parent": supWith} {
			if err := tu.Validate(); !errors.Is(err, unitid.ErrInvalid) {
				t.Errorf("%s: Validate = %v", name, err)
			}
			if b, err := tu.CanonicalBytes(); err == nil || b != nil {
				t.Errorf("%s: encoded", name)
			}
		}
		for name, tu := range map[string]unitid.Tuple{"lead": lead(), "supervisor": supWithout, "coordinator": coord()} {
			if err := tu.Validate(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	t.Run("RefusesBadMembers", func(t *testing.T) {
		mut := func(f func(*unitid.Tuple)) unitid.Tuple {
			tu := coord()
			p := *tu.Parent
			tu.Parent = &p
			f(&tu)
			return tu
		}
		upper := strings.ToUpper(authA)
		for _, c := range []struct {
			name string
			tu   unitid.Tuple
		}{
			{"empty authority", mut(func(t *unitid.Tuple) { t.Authority = "" })},
			{"short authority", mut(func(t *unitid.Tuple) { t.Authority = authA[:63] })},
			{"long authority", mut(func(t *unitid.Tuple) { t.Authority = authA + "0" })},
			{"upper-case authority", mut(func(t *unitid.Tuple) { t.Authority = upper })},
			{"non-hex authority", mut(func(t *unitid.Tuple) { t.Authority = authA[:63] + "g" })},
			{"signed authority", mut(func(t *unitid.Tuple) { t.Authority = "+" + authA[1:] })},
			{"NUL authority", mut(func(t *unitid.Tuple) { t.Authority = authA[:63] + "\x00" })},
			{"space authority", mut(func(t *unitid.Tuple) { t.Authority = " " + authA[1:] })},
			{"empty incarnation", mut(func(t *unitid.Tuple) { t.Incarnation = "" })},
			{"short incarnation", mut(func(t *unitid.Tuple) { t.Incarnation = incA[:31] })},
			{"long incarnation", mut(func(t *unitid.Tuple) { t.Incarnation = incA + "0" })},
			{"upper-case incarnation", mut(func(t *unitid.Tuple) { t.Incarnation = strings.ToUpper(incA) })},
			{"empty role", mut(func(t *unitid.Tuple) { t.Role = "" })},
			{"upper-case role", mut(func(t *unitid.Tuple) { t.Role = "Alpha/coord/beta" })},
			{"role with space", mut(func(t *unitid.Tuple) { t.Role = "alpha/coord/be ta" })},
			{"role with NUL", mut(func(t *unitid.Tuple) { t.Role = "alpha/coord/beta\x00" })},
			{"role trailing slash", mut(func(t *unitid.Tuple) { t.Role = "alpha/coord/beta/" })},
			{"role feature with hyphen end", mut(func(t *unitid.Tuple) { t.Role = "alpha/coord/beta-" })},
			{"role project 64 bytes", mut(func(t *unitid.Tuple) { t.Role = strings.Repeat("a", 64) + "/coord/b" })},
			{"zero epoch", mut(func(t *unitid.Tuple) { t.Launch.Epoch = 0 })},
			{"empty intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = "" })},
			{"short intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = intA[:31] })},
			{"long intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = intA + "0" })},
			{"upper-case intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = strings.ToUpper(intA) })},
			{"signed intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = "-" + intA[1:] })},
			{"NUL intent", mut(func(t *unitid.Tuple) { t.Launch.Intent = "\x00" + intA[1:] })},
			{"zero parent epoch", mut(func(t *unitid.Tuple) { t.Parent.Epoch = 0 })},
			{"empty parent intent", mut(func(t *unitid.Tuple) { t.Parent.Intent = "" })},
			{"short parent intent", mut(func(t *unitid.Tuple) { t.Parent.Intent = intA[:31] })},
			{"upper-case parent intent", mut(func(t *unitid.Tuple) { t.Parent.Intent = strings.ToUpper(intA) })},
			{"space parent intent", mut(func(t *unitid.Tuple) { t.Parent.Intent = intA[:31] + " " })},
			{"zero tuple", unitid.Tuple{}},
		} {
			t.Run(c.name, func(t *testing.T) {
				if err := c.tu.Validate(); !errors.Is(err, unitid.ErrInvalid) {
					t.Errorf("Validate = %v", err)
				}
				if b, err := c.tu.CanonicalBytes(); !errors.Is(err, unitid.ErrInvalid) || b != nil {
					t.Errorf("CanonicalBytes = %x, %v", b, err)
				}
				if d, err := c.tu.Digest(); !errors.Is(err, unitid.ErrInvalid) || d.Valid() || d.String() != "" {
					t.Errorf("Digest = %v, %v", d, err)
				}
				for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
					if n, err := c.tu.UnitName(p); !errors.Is(err, unitid.ErrInvalid) || n != "" {
						t.Errorf("UnitName(%q) = %q, %v", p, n, err)
					}
				}
			})
		}
		d, _, _ := must(t, lead())
		for _, p := range []unitid.Purpose{"", "Holder", "holder ", "other", "holder.service"} {
			if n, err := d.UnitName(p); !errors.Is(err, unitid.ErrInvalid) || n != "" {
				t.Errorf("purpose %q: %q, %v", p, n, err)
			}
		}
		var zero unitid.Digest
		for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
			if n, err := zero.UnitName(p); !errors.Is(err, unitid.ErrInvalid) || n != "" {
				t.Errorf("zero digest, %q: %q, %v", p, n, err)
			}
		}
		if zero.Valid() || zero.String() != "" {
			t.Error("the zero digest is usable")
		}
	})

	t.Run("ParseNameSyntaxOnly", func(t *testing.T) {
		for _, tu := range []unitid.Tuple{lead(), coord()} {
			d, h, w := must(t, tu)
			for _, c := range []struct {
				name string
				want unitid.Purpose
			}{{h, unitid.Holder}, {w, unitid.Workload}} {
				stem, p, err := unitid.ParseName(c.name)
				if err != nil || p != c.want || stem != d.String()[:32] {
					t.Errorf("ParseName(%q) = %q, %q, %v", c.name, stem, p, err)
				}
			}
		}
		// A parse is not a binding: random hex parses too.
		rng := rand.New(rand.NewSource(11))
		for i := 0; i < 100; i++ {
			stem := randHex(rng, 32)
			for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
				got, gp, err := unitid.ParseName("ataniq-m2-" + stem + "-" + string(p) + ".service")
				if err != nil || got != stem || gp != p {
					t.Fatalf("random stem %s: %q %q %v", stem, got, gp, err)
				}
			}
		}
		const ok = "dcc284846b7f3604c4813779ab3041c9"
		for _, bad := range []string{
			"", ".service", "ataniq-m2-.service",
			"ataniq-lead-alpha.service", "ataniq-supervisor.service", "ataniq-coord-alpha_beta.service",
			"ataniq-lead-scratch-alpha.service", "ataniq-m1-" + ok + "-holder.service",
			"ataniq-m2-" + strings.ToUpper(ok) + "-holder.service",
			"ataniq-m2-" + ok[:31] + "-holder.service",
			"ataniq-m2-" + ok + "0-holder.service",
			"ataniq-m2-" + ok[:31] + "g-holder.service",
			"ataniq-m2-" + ok + "-other.service",
			"ataniq-m2-" + ok + "-Holder.service",
			"ataniq-m2-" + ok + "-.service",
			"ataniq-m2-" + ok + ".service",
			"ataniq-m2-" + ok + "-holder",
			"ataniq-m2-" + ok + "-holder.service.service",
			"ataniq-m2-" + ok + "-holder.service.d",
			"ataniq-m2-" + ok + "-holder.service ",
			" ataniq-m2-" + ok + "-holder.service",
			"ataniq-m2-" + ok + "-holder.service\n",
			"ataniq-m2-" + ok + "-holder.service\x00",
			"ataniq-m2-" + ok + "-holder@x.service",
			"ataniq-m2-" + ok + "-holder-workload.service",
			"ataniq-m2-" + ok + "--holder.service",
			"ataniq-m2-" + ok + "-holder.socket",
			"ataniq-m2-" + ok + "-holder.scope",
			"ataniq-m2-" + ok + "-holder.d",
			"-ataniq-m2-" + ok + "-holder.service",
			"ataniq-m2-ataniq-m2-" + ok + "-holder.service",
			"ataniq-m2-" + ok + "-workload.service-holder.service",
		} {
			if stem, p, err := unitid.ParseName(bad); !errors.Is(err, unitid.ErrInvalid) || stem != "" || p != "" {
				t.Errorf("ParseName(%q) = %q, %q, %v", bad, stem, p, err)
			}
		}
	})
}

func randHex(rng *rand.Rand, n int) string {
	const digits = "0123456789abcdef"
	b := make([]byte, n)
	for i := range b {
		b[i] = digits[rng.Intn(16)]
	}
	return string(b)
}
