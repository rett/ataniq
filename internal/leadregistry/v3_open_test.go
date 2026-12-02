package leadregistry

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadrole"
)

func init() {
	v3("CrossModeRefusals", func(t *testing.T) {
		g := newV3Rig(t)
		g.r.Close()
		before, mode := fileState(t, g.dir)

		// Open of a managed journal, whole and with an unfinished tail: refused
		// with nothing written, the tail still in place.
		if r, err := Open(g.dir, Options{}); !errors.Is(err, ErrCrossMode) {
			if err == nil {
				r.Close()
			}
			t.Fatalf("Open of a version 3 journal: %v", err)
		}
		wantUntouched(t, g.dir, before, mode)
		torn := append(bytes.Clone(before), `{"seq":1,"time":"2026-01-02`...)
		putJournal(t, g.dir, torn)
		if _, err := Open(g.dir, testOpts(1)); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("Open of a version 3 journal with a tail: %v", err)
		}
		wantUntouched(t, g.dir, torn, mode)

		// OpenManaged of the version 1 fixture and of a version 2 journal, each
		// whole and with a tail, in a state root with an instance.
		v1, _ := readV1Base(t)
		v2Dir, _ := instanceRegistry(t)
		v2, _ := fileState(t, v2Dir)
		for name, data := range map[string][]byte{
			"version 1":              v1,
			"version 1 with a tail":  append(bytes.Clone(v1), `{"seq":99`...),
			"version 2":              v2,
			"version 2 with a tail":  append(bytes.Clone(v2), `{"seq":1,"ti`...),
			"version 1 header alone": bytes.SplitAfterN(v1, []byte("\n"), 2)[0],
		} {
			_, dir, _ := newV3Root(t)
			putJournal(t, dir, data)
			if err := os.Chmod(filepath.Join(dir, FileName), 0o600); err != nil {
				t.Fatal(err)
			}
			if r, err := OpenManaged(dir, Options{Rand: noRand{t}}, v3Pins()); !errors.Is(err, ErrCrossMode) {
				if err == nil {
					r.Close()
				}
				t.Fatalf("OpenManaged of %s: %v", name, err)
			}
			wantUntouched(t, dir, data, 0o600)
		}

		// A state root without an instance is refused, never given a version 1
		// journal.
		bare := filepath.Join(t.TempDir(), "reg")
		if _, err := OpenManaged(bare, Options{Rand: noRand{t}}, v3Pins()); !errors.Is(err, instanceid.ErrMissing) {
			t.Fatalf("OpenManaged without an instance: %v", err)
		}
		if _, err := os.Stat(filepath.Join(bare, FileName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a journal was made without an instance: %v", err)
		}

		// The other entry points on a managed journal.
		putJournal(t, g.dir, before)
		root, err := instanceid.OpenRoot(g.root, false)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if _, err := ReadMissingHomesAt(root, g.id.Binding, nil); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("ReadMissingHomesAt: %v", err)
		}
		if b, err := ReadHeaderAt(root); err != nil || b == nil || *b != g.id.Binding {
			t.Fatalf("ReadHeaderAt: %+v %v", b, err)
		}
		res, err := InitInstanceAt(root, "registry", "")
		if err != nil || res.Journal != "existing" || res.Identity != g.id {
			t.Fatalf("InitInstanceAt of the same instance: %+v %v", res, err)
		}
		wantUntouched(t, g.dir, before, mode)
		otherRoot, otherDir, _ := newV3Root(t)
		putJournal(t, otherDir, before)
		other, err := instanceid.OpenRoot(otherRoot, false)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if _, err := InitInstanceAt(other, "registry", ""); !errors.Is(err, ErrForeignInstance) {
			t.Fatalf("InitInstanceAt of another instance's journal: %v", err)
		}
		wantUntouched(t, otherDir, before, mode)
		wantUntouched(t, g.dir, before, mode)
	})

	v3("HeaderPinsChecked", func(t *testing.T) {
		g := newV3Rig(t)
		if !g.r.Managed() {
			t.Fatal("OpenManaged gave a registry that is not managed")
		}
		g.r.Close()
		first, _, _ := bytes.Cut(g.journal(), []byte("\n"))
		var env envelope
		if err := json.Unmarshal(first, &env); err != nil {
			t.Fatal(err)
		}
		members := orderedMembers(t, env.Payload)
		want := []string{"format", "version", "authority", "incarnation", "home_key_id", "ledger_id", "launch_log_id"}
		if strings.Join(members, ",") != strings.Join(want, ",") {
			t.Fatalf("header members %v, want %v", members, want)
		}
		var h headerPayload
		if err := json.Unmarshal(env.Payload, &h); err != nil {
			t.Fatal(err)
		}
		if h.Format != formatName || h.Version != 3 || h.Authority != g.id.Authority || h.Incarnation != g.id.Incarnation ||
			h.HomeKeyID != wire.KeyID(g.pins.Key) || h.LedgerID != v3Ledger || h.LaunchLogID != v3Log {
			t.Fatalf("header %+v", h)
		}
		before, mode := fileState(t, g.dir)

		// Reopening with the same pins is silent; with another key, ledger or
		// log it is refused, and nothing is written.
		g.open()
		g.r.Close()
		wantUntouched(t, g.dir, before, mode)
		for name, mod := range map[string]func(*HomePins){
			"key":    func(p *HomePins) { p.Key = v3OtherKey().Public().(ed25519.PublicKey) },
			"ledger": func(p *HomePins) { p.LedgerID = strings.Repeat("11111111", 4) },
			"log":    func(p *HomePins) { p.LaunchLogID = strings.Repeat("22222222", 4) },
		} {
			p := v3Pins()
			mod(&p)
			if r, err := OpenManaged(g.dir, g.opts(), p); !errors.Is(err, ErrForeignHome) {
				if err == nil {
					r.Close()
				}
				t.Fatalf("another %s: %v", name, err)
			}
			wantUntouched(t, g.dir, before, mode)
		}
		// The boot is no part of the header: another boot opens it.
		p := v3Pins()
		p.BootID = v3BootB
		r, err := OpenManaged(g.dir, g.opts(), p)
		if err != nil {
			t.Fatalf("another boot: %v", err)
		}
		r.Close()
		wantUntouched(t, g.dir, before, mode)

		// Another instance's state root.
		_, otherDir, _ := newV3Root(t)
		putJournal(t, otherDir, before)
		if r, err := OpenManaged(otherDir, g.opts(), g.pins); !errors.Is(err, ErrForeignInstance) {
			if err == nil {
				r.Close()
			}
			t.Fatalf("another instance: %v", err)
		}
		wantUntouched(t, otherDir, before, mode)

		// Empty or malformed pins are refused before anything is created.
		for name, mod := range map[string]func(*HomePins){
			"no key":        func(p *HomePins) { p.Key = nil },
			"short key":     func(p *HomePins) { p.Key = p.Key[:31] },
			"no ledger":     func(p *HomePins) { p.LedgerID = "" },
			"ledger upper":  func(p *HomePins) { p.LedgerID = strings.ToUpper(p.LedgerID) },
			"ledger short":  func(p *HomePins) { p.LedgerID = p.LedgerID[:31] },
			"no log":        func(p *HomePins) { p.LaunchLogID = "" },
			"log not hex":   func(p *HomePins) { p.LaunchLogID = strings.Repeat("zz", 16) },
			"no boot":       func(p *HomePins) { p.BootID = "" },
			"boot upper":    func(p *HomePins) { p.BootID = strings.ToUpper(v3BootA) },
			"boot no dash":  func(p *HomePins) { p.BootID = strings.ReplaceAll(v3BootA, "-", "a") },
			"boot too long": func(p *HomePins) { p.BootID = v3BootA + "0" },
		} {
			bad := v3Pins()
			mod(&bad)
			fresh := filepath.Join(t.TempDir(), "state", "registry")
			if _, err := OpenManaged(fresh, g.opts(), bad); !errors.Is(err, ErrInvalid) {
				t.Fatalf("%s: %v", name, err)
			}
			if _, err := os.Stat(filepath.Dir(fresh)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("%s: a folder was created: %v", name, err)
			}
		}

		// A header of version 1 or 2 that carries a member of version 3 is
		// damage, and so is a version 3 header without one or with a bad one.
		hdr := func(mod func(*headerPayload)) []byte {
			p := managedHeader(g.id.Binding, g.pins)
			mod(p)
			line, _, err := encodeLine(genesis, 0, (&fakeClock{}).Now(), kindHeader, leadrole.Role{}, p)
			if err != nil {
				t.Fatal(err)
			}
			return line
		}
		for name, line := range map[string][]byte{
			"version 2 with a key":    hdr(func(p *headerPayload) { p.Version = 2; p.LedgerID, p.LaunchLogID = "", "" }),
			"version 2 with a ledger": hdr(func(p *headerPayload) { p.Version = 2; p.HomeKeyID, p.LaunchLogID = "", "" }),
			"version 2 with a log":    hdr(func(p *headerPayload) { p.Version = 2; p.HomeKeyID, p.LedgerID = "", "" }),
			"version 1 with all":      hdr(func(p *headerPayload) { p.Version = 1; p.Authority, p.Incarnation = "", "" }),
			"version 3 without a key": hdr(func(p *headerPayload) { p.HomeKeyID = "" }),
			"version 3 bad key":       hdr(func(p *headerPayload) { p.HomeKeyID = "SHA256:short" }),
			"version 3 without a log": hdr(func(p *headerPayload) { p.LaunchLogID = "" }),
			"version 3 bad ledger":    hdr(func(p *headerPayload) { p.LedgerID = strings.Repeat("A", 32) }),
		} {
			err := g.tryOpen(line)
			var ce *CorruptError
			if !errors.As(err, &ce) || ce.Line != 1 {
				t.Errorf("%s: %v", name, err)
			}
			if err := openErr(t, line); !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s through Open: %v", name, err)
			}
		}
	})

	v3("ProjectHomeRefused", func(t *testing.T) {
		g := newV3Rig(t)
		role := lead(t, "alpha")
		before, mode := fileState(t, g.dir)
		sameFile := func() {
			t.Helper()
			wantUntouched(t, g.dir, before, mode)
		}
		if err := g.r.SetProjectAssignment("alpha", g.id.Authority, ProjectVersion{}, true); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("SetProjectAssignment: %v", err)
		}
		old := ProjectAssignment{ProjectVersion: ProjectVersion{HomeGeneration: 1, Revision: 1}, HomeAuthority: v3Ledger + v3Ledger,
			Holder: &LeadRef{Authority: v3Ledger + v3Ledger, Role: role}, ExecutingInstance: v3Ledger + v3Ledger}
		if err := g.r.replaceHome(role, old, g.id.Authority); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("replaceHome: %v", err)
		}
		if _, err := g.r.CheckProjectHome(role, nil); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("CheckProjectHome: %v", err)
		}
		if warn := g.r.MissingHomeWarnings([]leadrole.Role{role}); len(warn) != 0 {
			t.Fatalf("a managed registry warns of a missing home: %v", warn)
		}
		sameFile()
		g.r.Close()
		if _, err := EnrollProjectHome(g.root, "self", "alpha", EnrollmentOptions{}); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("EnrollProjectHome: %v", err)
		}
		sameFile()

		// A journal that holds either record is damaged.
		lines := journalLines(before)
		row := &ProjectAssignment{ProjectVersion: ProjectVersion{HomeGeneration: 1, Revision: 1}, HomeAuthority: g.id.Authority,
			Holder: &LeadRef{Authority: g.id.Authority, Role: role}, ExecutingInstance: g.id.Authority}
		replaced := &replaceHomePayload{PreviousHome: v3Ledger + v3Ledger, ProjectAssignment: *row}
		for name, line := range map[string][]byte{
			"project-home":          craftIn(t, true, lines, 1, 1, kindProjectHome, role, row),
			"project-home-replaced": craftIn(t, true, lines, 1, 1, kindReplaceHome, role, replaced),
		} {
			err := g.tryOpen(append(bytes.Clone(before), line...))
			var ce *CorruptError
			if !errors.As(err, &ce) || ce.Line != 2 || !strings.Contains(ce.Reason, "version 3") {
				t.Errorf("%s: %v", name, err)
			}
		}
	})
}

// orderedMembers returns the member names of a JSON object in file order.
func orderedMembers(t testing.TB, raw []byte) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not an object: %v", err)
	}
	var out []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return out
}
