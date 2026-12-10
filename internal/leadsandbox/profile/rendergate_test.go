package profile

import (
	"strings"
	"testing"
)

// sampleGate is an invented render gate folder, outside the fixture's state
// root and apart from every other source of the fixture.
const sampleGate = "/run/sample-render"

func withGate(rt Runtime, dir string) Inputs {
	in := fixture(rt)
	in.RenderGateDir = dir
	return in
}

// gateRows are the rows of the render gate role and the rows at or below its
// inside path.
func gateRows(t []Bind) (byRole, byPlace []Bind) {
	for _, b := range t {
		if b.SourceRole == RoleRenderGate {
			byRole = append(byRole, b)
		}
		if b.Inside == RenderGateInside || below(b.Inside, RenderGateInside) {
			byPlace = append(byPlace, b)
		}
	}
	return byRole, byPlace
}

func TestRenderGateInsidePaths(t *testing.T) {
	if RenderGateInside != "/ataniq/render" || RenderGateSocketName != "render.sock" || RenderGateSocketInside != "/ataniq/render/render.sock" {
		t.Errorf("the render gate is at %s, its socket %s (%s)", RenderGateInside, RenderGateSocketInside, RenderGateSocketName)
	}
}

// The row is in the table only when the inputs name the folder, and then it
// is exactly one read-only bind of the folder at the fixed path, the last row
// before the remount.
func TestRenderGateRowOnlyWhenNamed(t *testing.T) {
	for _, rt := range Runtimes() {
		role, place := gateRows(mustBinds(t, fixture(rt)))
		if len(role) != 0 || len(place) != 0 {
			t.Errorf("%s: a table without the folder has render gate rows: %v %v", rt, rows(role), rows(place))
		}
		tab := mustBinds(t, withGate(rt, sampleGate))
		role, place = gateRows(tab)
		if len(role) != 1 || len(place) != 1 {
			t.Fatalf("%s: want one render gate row, got %v at its place %v", rt, rows(role), rows(place))
		}
		want := Bind{Kind: KindRoBind, Inside: RenderGateInside, Source: sampleGate, SourceRole: RoleRenderGate, IsDir: true}
		if role[0] != want {
			t.Errorf("%s: the render gate row is %+v, want %+v", rt, role[0], want)
		}
		if n := len(tab); tab[n-2] != want || tab[n-1].Kind != KindRemountRO {
			t.Errorf("%s: the render gate row is not the last before the remount: %v", rt, rows(tab[n-2:]))
		}
		if len(tab) != len(mustBinds(t, fixture(rt)))+1 {
			t.Errorf("%s: the folder adds more than one row", rt)
		}
		if err := ValidateTable(tab); err != nil {
			t.Errorf("%s: the table with the render gate is refused: %v", rt, err)
		}
	}
}

// A table without the row keeps the digest it had before the row existed; the
// row changes the digest; the host path of the folder is not in it.
func TestRenderGateDigest(t *testing.T) {
	if got := mustDigest(t, fixture(gateRuntime)); got != gateGolden {
		t.Errorf("the digest without the render gate changed: %s", got)
	}
	for _, rt := range Runtimes() {
		without, with := mustDigest(t, fixture(rt)), mustDigest(t, withGate(rt, sampleGate))
		if without == with {
			t.Errorf("%s: the render gate row does not change the digest", rt)
		}
		if other := mustDigest(t, withGate(rt, "/run/another-render")); other != with {
			t.Errorf("%s: the folder's host path is in the digest: %s and %s", rt, with, other)
		}
		oh := otherHost(rt)
		oh.RenderGateDir = "/run/third-render"
		if got := mustDigest(t, oh); got != with {
			t.Errorf("%s: two hosts with the render gate, two digests: %s and %s", rt, with, got)
		}
	}
}

func TestRenderGateFolderRefusals(t *testing.T) {
	for _, tt := range []struct {
		name, dir, reason string
	}{
		{"relative", "run/sample-render", "absolute"},
		{"not clean", "/run/sample-render/", "clean"},
		{"the root", "/", "file system root"},
		{"in the state root", "/srv/state/render", "outside the state root"},
		{"the state root", "/srv/state", "outside the state root"},
		{"above the state root", "/srv", "outside the state root"},
		{"in the lead's holder folder", "/srv/state/leads/sample-lead/holder/render", "outside the state root"},
		{"a never-mounted path", "/home/owner/.ssh", "never"},
		{"another row's source", "/srv/owned/qargi", "render gate folder"},
		{"above another row's source", "/srv/owned", "render gate folder"},
		{"below another row's source", "/srv/owned/agent/" + string(gateRuntime) + "/2.1.0/render", "render gate folder"},
		{"a host row's folder", "/usr/lib/render", "render gate folder"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := withGate(gateRuntime, tt.dir).Validate()
			if err == nil {
				t.Fatalf("the render gate folder %q is accepted", tt.dir)
			}
			if r := refusalOf(t, err); !strings.Contains(r.Field+" "+r.Reason, tt.reason) {
				t.Errorf("refusal %v does not say %q", err, tt.reason)
			}
		})
	}
}

// A table whose render gate row is not the profile's is refused: another
// destination, a writable bind, a file, an optional row, a second row, a row
// of another role at or below the place, a source shared with another row.
func TestValidateTableRefusesAChangedRenderGateRow(t *testing.T) {
	good := mustBinds(t, withGate(gateRuntime, sampleGate))
	if err := ValidateTable(good); err != nil {
		t.Fatalf("the unchanged table is refused: %v", err)
	}
	at := -1
	for i, b := range good {
		if b.SourceRole == RoleRenderGate {
			at = i
		}
	}
	if at < 0 {
		t.Fatal("no render gate row")
	}
	change := func(edit func(*Bind)) []Bind {
		c := append([]Bind(nil), good...)
		edit(&c[at])
		return c
	}
	insert := func(b Bind) []Bind {
		c := append([]Bind(nil), good[:len(good)-1]...)
		return append(c, b, good[len(good)-1])
	}
	for _, tt := range []struct {
		name   string
		table  []Bind
		reason string
	}{
		{"writable", change(func(b *Bind) { b.Kind = KindRwBind }), "read-only bind"},
		{"another destination", change(func(b *Bind) { b.Inside = "/ataniq/render2" }), "must bind at"},
		{"another destination under /ataniq", change(func(b *Bind) { b.Inside = "/ataniq/gate" }), "must bind at"},
		{"a file", change(func(b *Bind) { b.IsDir = false }), "not a file"},
		{"optional", change(func(b *Bind) { b.Optional = true }), "only a host read-only bind"},
		{"another role at its place", change(func(b *Bind) { b.SourceRole = RoleExtra }), "only the render gate row"},
		{"a second row", insert(Bind{Kind: KindRoBind, Inside: "/ataniq/render2", Source: "/run/second-render", SourceRole: RoleRenderGate, IsDir: true}), "second render gate row"},
		{"a row below it", insert(Bind{Kind: KindRoBind, Inside: RenderGateSocketInside, Source: "/srv/owned/sock", SourceRole: RoleExtra}), "below " + RenderGateInside},
		{"another row from its folder", insert(Bind{Kind: KindRoBind, Inside: "/ataniq/x", Source: sampleGate, SourceRole: RoleExtra, IsDir: true}), "render gate folder"},
		{"another row from inside its folder", insert(Bind{Kind: KindRoBind, Inside: "/ataniq/x", Source: sampleGate + "/" + RenderGateSocketName, SourceRole: RoleExtra}), "render gate folder"},
		{"a row of another role at its place", func() []Bind {
			c := mustBinds(t, fixture(gateRuntime))
			n := len(c)
			return append(append(c[:n-1:n-1], Bind{Kind: KindRoBind, Inside: RenderGateInside, Source: "/srv/owned/sock", SourceRole: RoleExtra, IsDir: true}), c[n-1])
		}(), "only the render gate row"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateTable(tt.table)
			if err == nil {
				t.Fatal("the changed table is accepted")
			}
			if r := refusalOf(t, err); !strings.Contains(r.Reason, tt.reason) {
				t.Errorf("refusal %v does not say %q", err, tt.reason)
			}
		})
	}
}

// The place is reserved: the records cannot take it, with or without the gate.
func TestRenderGatePlaceIsReserved(t *testing.T) {
	for _, dir := range []string{"", sampleGate} {
		in := withGate(gateRuntime, dir)
		in.QargiRecordsInside = RenderGateInside
		if err := in.Validate(); err == nil {
			t.Errorf("records at %s accepted (render gate folder %q)", RenderGateInside, dir)
		}
	}
}
