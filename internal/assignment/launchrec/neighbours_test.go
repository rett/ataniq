package launchrec_test

import (
	"encoding/json"
	"go/build"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homeproject"
	"ataniq/internal/leadregistry"
	"ataniq/internal/pidfd"
	"ataniq/internal/unitid"
)

// startCard is a sample start card with fixed values.
func startCard() controlcard.Card {
	home := strings.Repeat("0f0e0d0c", 8)
	return controlcard.Card{
		Schema: controlcard.Schema, Kind: controlcard.KindStart, ID: "cc-20261128-0003", Code: "R2D-9XK",
		Home: controlcard.Home{Name: "tools home", Gate: "3f9a1c00112233445566778899aabbccddeeff00112233445566778899e2e2e2"},
		Desk: controlcard.Desk{Account: "ataniq-desk-owner", Principal: "desk:owner", Conn: &controlcard.Conn{
			Hash: strings.Repeat("ab", 32), Nonce: strings.Repeat("5c", 16), Opened: "2026-11-28T10:41:55Z", Count: 1,
		}},
		Requested: "2026-11-28T10:44:30Z",
		SeatKeys:  1,
		Start: &controlcard.Start{
			WindowOpened: "2026-11-28T10:43:00Z",
			WindowEpoch:  3,
			Key:          controlcard.Key{Home: home, Project: "tools", Role: "lead"},
			Head:         controlcard.Head{BindingID: "bd-tools-5e21", Generation: "4"},
			Role:         "lead",
			Supersedes: &controlcard.Supersedes{
				RoleEpoch: "12", Intent: "a3f09c" + strings.Repeat("0", 26), Outcome: "stopped",
			},
			ProfileDigest: strings.Repeat("d1", 32),
			Definition:    controlcard.Definition{Revision: "7", SHA256: strings.Repeat("5d", 32)},
			Provider: controlcard.Provider{Name: "example", Build: "pinned build 1", PermissionMode: "default", Class: "ask",
				RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
			Sandbox:   controlcard.Sandbox{Profile: "lead-default", Revision: "4", Egress: "provider-only", EgressRevision: "2"},
			Workspace: "tools/workspace",
			Budget:    "provider budget, 40 percent left",
		},
	}
}

func init() {
	launchRecord("MatchesNeighbours", func(t *testing.T) {
		// The decision member the control card produces is the one this package
		// accepts and reproduces.
		d, err := startCard().SeatStartDecision(time.Date(2026, 11, 28, 10, 45, 1, 999, time.UTC))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var decision launchrec.Decision
		if err := json.Unmarshal(raw, &decision); err != nil {
			t.Fatal(err)
		}
		r := fxBase()
		r.Decision = &decision
		line := signRaw(t, fxKey(t), r)
		got, err := launchrec.Decode(line)
		if err != nil {
			t.Fatalf("a control card's decision is refused: %v", err)
		}
		if *got.Decision != decision || got.Decision.DecidedAt != "2026-11-28T10:45:01Z" || got.Decision.Kind != controlcard.DecisionKindSeatStart {
			t.Errorf("the decision came back as %+v", got.Decision)
		}
		if again, err := launchrec.Encode(got); err != nil || string(again) != string(line) {
			t.Errorf("the record does not encode back: %v", err)
		}
		if launchrec.DecisionKindSeatStart != controlcard.DecisionKindSeatStart {
			t.Error("the decision kinds differ")
		}

		if launchrec.DaemonStore != homeproject.DaemonStore {
			t.Errorf("DaemonStore is %q, homeproject's is %q", launchrec.DaemonStore, homeproject.DaemonStore)
		}
		if !pidfd.ValidBoot(fxBoot) {
			t.Error("the fixture boot id is not a boot identity")
		}
		for _, bad := range []string{"", strings.ToUpper(fxBoot), fxBoot[:35], strings.ReplaceAll(fxBoot, "-", "0"), "0f8e7d6c5-b4a-4938-8271-605f4e3d2c1b"} {
			r := fxBase()
			r.BootID = bad
			if _, err := launchrec.SigningBytes(r); err == nil {
				t.Errorf("boot id %q is accepted", bad)
			}
			if pidfd.ValidBoot(bad) {
				t.Errorf("pidfd accepts %q", bad)
			}
		}
		for i, rec := range fxRecords() {
			if _, _, err := unitid.ParseName(rec.Unit.Name); err != nil {
				t.Errorf("record %d: %v", i+1, err)
			}
			w, err := rec.WorkloadName()
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := unitid.ParseName(w); err != nil {
				t.Errorf("record %d: %v", i+1, err)
			}
		}
	})

	launchRecord("SupersededOutcomesAreRegistryWords", func(t *testing.T) {
		// The registry's closed set of outcomes, without pending: a word the
		// home signs in supersedes is one the registry takes back.
		registry := []leadregistry.Outcome{leadregistry.OutcomeLaunched, leadregistry.OutcomeAdopted,
			leadregistry.OutcomeFailed, leadregistry.OutcomeAbandoned, leadregistry.OutcomeExpiredUnsent}
		var want []string
		for _, o := range registry {
			want = append(want, string(o))
		}
		got := launchrec.SupersededOutcomes()
		slices.Sort(want)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("superseded outcomes %v, the registry's %v", got, want)
		}
		for _, w := range want {
			if !launchrec.SupersededOutcome(w) {
				t.Errorf("%q refused", w)
			}
		}
		for _, w := range []string{string(leadregistry.OutcomePending), "", "unrecognized", "stopped", "Launched", "launched "} {
			if launchrec.SupersededOutcome(w) {
				t.Errorf("%q accepted", w)
			}
		}
	})

	launchRecord("ImportsLeaf", func(t *testing.T) {
		allowed := []string{"ataniq/internal/assignment", "ataniq/internal/assignment/wire", "ataniq/internal/unitid"}
		forbidden := []string{"os", "os/exec", "net", "plugin", "syscall", "unsafe", "C"}
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		var checked int
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			checked++
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(src), "\n") {
				l := strings.TrimSpace(line)
				if strings.HasPrefix(l, "//go:build") || strings.HasPrefix(l, "// +build") {
					t.Errorf("%s carries a build constraint: %s", name, l)
				}
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(p, "/")
				switch {
				case slices.Contains(forbidden, p) || strings.HasPrefix(p, "net/"):
					t.Errorf("%s imports %q, which does I/O or is unsafe", name, p)
				case strings.Contains(first, ".") || first == "ataniq":
					if !slices.Contains(allowed, p) {
						t.Errorf("%s imports %q, which is outside the list", name, p)
					}
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
		// No file name carries an implicit constraint either: every non-test
		// file is in the build for any system.
		for _, goos := range []string{"linux", "windows", "darwin"} {
			ctx := build.Default
			ctx.GOOS = goos
			ctx.CgoEnabled = false
			pkg, err := ctx.ImportDir(".", 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(pkg.IgnoredGoFiles) != 0 || len(pkg.GoFiles) != checked {
				t.Errorf("%s: %d of %d files are in the build, ignored %v", goos, len(pkg.GoFiles), checked, pkg.IgnoredGoFiles)
			}
		}
	})
}
