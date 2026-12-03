//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"os"
	"os/user"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

func preflightState(authority, incarnation, project string) activation.State {
	st := devPK4Act("assertion-10", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder")
	r := &st.Verified.Record
	r.Instance = activation.Instance{Authority: authority, Incarnation: incarnation}
	r.Phase = 1
	r.Scope = []activation.Scope{{Home: authority, Project: project}}
	return st
}

type preflightAccount struct {
	group bool
	name  string
}

func preflightAccounts() []preflightAccount {
	l := hostlayout.Current()
	return []preflightAccount{{false, l.DaemonUser}, {false, l.HomeUser}, {true, l.LaunchGroup}, {true, l.HomeGateGroup}}
}

func setPreflightLookup(t *testing.T, lookup func(bool, string) (uint32, error)) {
	t.Helper()
	old := devAccountID
	devAccountID = lookup
	t.Cleanup(func() { devAccountID = old })
}

type preflightFixture struct {
	m       managedDaemon
	drive   *managedDrive
	role    leadrole.Role
	entry   leadregistry.Entry
	state   activation.State
	log     strings.Builder
	reads   int
	lookups []preflightAccount
	grants  []StartGrant
	lookup  func(bool, string) (uint32, error)
	recheck error
}

func newPreflightFixture(t *testing.T) *preflightFixture {
	t.Helper()
	role := mrRole(t, "alpha")
	authority, incarnation := strings.Repeat("ab", 32), strings.Repeat("cd", 16)
	key := assignment.Key{Home: authority, Project: role.Project(), Role: "lead"}
	entry := leadregistry.Entry{Role: role, Manager: leadregistry.ManagerAtaniq,
		Assignment: &leadregistry.Assignment{Head: assignment.Head{Key: key}}}
	f := &preflightFixture{role: role, entry: entry, drive: &managedDrive{},
		state: preflightState(authority, incarnation, role.Project())}
	f.m.cfg.Instance.Authority, f.m.cfg.Instance.Incarnation = authority, incarnation
	f.m.log, f.m.EUID = &f.log, os.Geteuid
	f.drive.readActivation = func() activation.State { f.reads++; return f.state }
	f.m.cfg.DeskRecheck = func(ctx context.Context, g StartGrant) error {
		f.grants = append(f.grants, g)
		if err := ctx.Err(); err != nil {
			return err
		}
		return f.recheck
	}
	f.lookup = func(bool, string) (uint32, error) { return uint32(os.Geteuid()), nil }
	setPreflightLookup(t, func(group bool, name string) (uint32, error) {
		f.lookups = append(f.lookups, preflightAccount{group, name})
		return f.lookup(group, name)
	})
	return f
}

func (f *preflightFixture) check(t *testing.T, ctx context.Context, code preflightCode, reads, lookups, rechecks int) {
	t.Helper()
	err := f.m.lifecyclePreflight(f.drive).Check(ctx, f.role, f.entry)
	if code == "" {
		if err != nil || f.log.Len() != 0 {
			t.Fatalf("passing check: error %v, log %q", err, f.log.String())
		}
	} else {
		var refusal *devPreflightError
		if !errors.As(err, &refusal) || err.Error() != "dev preflight: "+string(code) {
			t.Fatalf("got %v, want dev preflight: %s", err, code)
		}
		want := "ataniqd: managed start of " + SafeText(f.role.String()) + ": lifecycle preflight refused: " + string(code) + "\n"
		if got := f.log.String(); got != want {
			t.Fatalf("log = %q, want %q", got, want)
		}
	}
	if f.reads != reads || !slices.Equal(f.lookups, preflightAccounts()[:lookups]) || len(f.grants) != rechecks {
		t.Fatalf("reads %d, lookups %v, rechecks %d; want %d, %v, %d", f.reads, f.lookups, len(f.grants), reads, preflightAccounts()[:lookups], rechecks)
	}
}

func TestDevLifecyclePreflight(t *testing.T) {
	bg := context.Background()
	t.Run("PassesAConsistentStart", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.check(t, bg, "", 1, 4, 1)
		key := f.entry.Assignment.Head.Key
		want := StartGrant{Project: f.role.Project(), Role: "lead"}
		want.Start.Key.Home, want.Start.Key.Project, want.Start.Key.Role = key.Home, key.Project, key.Role
		if f.grants[0] != want {
			t.Fatalf("recheck got %+v, want %+v", f.grants[0], want)
		}
	})

	t.Run("CheckOrder", func(t *testing.T) { preflightRefusals(t, true) })
	t.Run("RefusalNamesNoValue", func(t *testing.T) { preflightRefusals(t, false) })

	t.Run("NotComposedRefused", func(t *testing.T) {
		for _, edit := range []func(*preflightFixture){
			func(f *preflightFixture) { f.drive = nil },
			func(f *preflightFixture) { f.drive.readActivation = nil },
			func(f *preflightFixture) { f.m.cfg.DeskRecheck = nil },
			func(f *preflightFixture) { f.m.EUID = nil },
			func(f *preflightFixture) { f.m.cfg.Instance.Authority = "" },
			func(f *preflightFixture) { f.m.cfg.Instance.Incarnation = "" },
		} {
			f := newPreflightFixture(t)
			edit(f)
			f.check(t, bg, preflightNotComposed, 0, 0, 0)
		}
	})

	t.Run("RoleNotALeadRefused", func(t *testing.T) {
		coord, err := leadrole.Coordinator("alpha", "feature")
		if err != nil {
			t.Fatal(err)
		}
		for _, role := range []leadrole.Role{coord, leadrole.Supervisor(), mrRole(t, "throwaway-test"), mrRole(t, "scratch-test"), {}} {
			f := newPreflightFixture(t)
			f.role = role
			f.check(t, bg, preflightRole, 0, 0, 0)
		}
	})

	t.Run("EntryMismatchRefused", func(t *testing.T) {
		for _, edit := range []func(*leadregistry.Entry){
			func(e *leadregistry.Entry) { e.Role = mrRole(t, "beta") },
			func(e *leadregistry.Entry) { e.Manager = leadregistry.ManagerTmux },
			func(e *leadregistry.Entry) { e.Assignment = nil },
			func(e *leadregistry.Entry) { e.Assignment.Head.Key.Home = "other" },
			func(e *leadregistry.Entry) { e.Assignment.Head.Key.Project = "other" },
			func(e *leadregistry.Entry) { e.Assignment.Head.Key.Role = "other" },
		} {
			f := newPreflightFixture(t)
			edit(&f.entry)
			f.check(t, bg, preflightEntry, 0, 0, 0)
		}
	})

	t.Run("WaiverUnavailableRefused", func(t *testing.T) {
		for _, status := range []activation.Status{activation.Off, activation.Invalid, activation.Valid} {
			f := newPreflightFixture(t)
			f.state = activation.State{Status: status}
			f.check(t, bg, preflightUnavailable, 1, 0, 0)
		}
	})

	t.Run("WaiverWithoutAnExcusedCheckRefused", func(t *testing.T) {
		for _, word := range devPreflightExcused {
			f := newPreflightFixture(t)
			w := &f.state.Verified.Record.Waiver
			w.AbsentChecks = slices.DeleteFunc(w.AbsentChecks, func(s string) bool { return s == word })
			f.check(t, bg, preflightMissingWord, 1, 0, 0)
		}
		f := newPreflightFixture(t)
		f.state.Verified.Record.Waiver.AbsentChecks = slices.Clone(devPreflightExcused)
		f.check(t, bg, "", 1, 4, 1)
	})

	t.Run("WaiverInstancePhaseScopeRefused", func(t *testing.T) {
		for _, tc := range []struct {
			edit func(*activation.Record)
			code preflightCode
		}{
			{func(r *activation.Record) { r.Instance.Authority = "other" }, preflightInstance},
			{func(r *activation.Record) { r.Instance.Incarnation = "other" }, preflightInstance},
			{func(r *activation.Record) { r.Phase = 0 }, preflightPhase},
			{func(r *activation.Record) { r.Phase = 2 }, preflightPhase},
			{func(r *activation.Record) { r.Scope[0].Project = "other" }, preflightScope},
			{func(r *activation.Record) { r.Scope[0].Home = "other" }, preflightScope},
		} {
			f := newPreflightFixture(t)
			tc.edit(&f.state.Verified.Record)
			f.check(t, bg, tc.code, 1, 0, 0)
		}
	})

	t.Run("AccountsRefused", func(t *testing.T) {
		for i, account := range preflightAccounts() {
			f := newPreflightFixture(t)
			f.lookup = func(group bool, name string) (uint32, error) {
				if name == account.name {
					if group {
						return 0, user.UnknownGroupError(name)
					}
					return 0, user.UnknownUserError(name)
				}
				return uint32(os.Geteuid()), nil
			}
			f.check(t, bg, preflightMissing, 1, i+1, 0)
		}
		for _, id := range []string{"test-id", "4294967296"} {
			f := newPreflightFixture(t)
			f.lookup = func(bool, string) (uint32, error) {
				return devNumericAccountID(id)
			}
			f.check(t, bg, preflightUnknown, 1, 1, 0)
		}
		f := newPreflightFixture(t)
		f.lookup = func(bool, string) (uint32, error) { return 0, errors.New("lookup failed") }
		f.check(t, bg, preflightUnknown, 1, 1, 0)
		f = newPreflightFixture(t)
		f.m.EUID = func() int { return os.Geteuid() + 1 }
		f.check(t, bg, preflightDaemon, 1, 1, 0)
	})

	t.Run("DevRecheckRefused", func(t *testing.T) {
		f := newPreflightFixture(t)
		f.recheck = errors.New("recheck error")
		f.check(t, bg, preflightRecheck, 1, 4, 1)
		ctx, cancel := context.WithCancel(bg)
		cancel()
		newPreflightFixture(t).check(t, ctx, preflightRecheck, 1, 4, 1)
	})

	t.Run("ExcusedWordsAreTheProfiles", func(t *testing.T) {
		if !slices.Equal(devPreflightExcused, []string{"assertion-10", "s3-provider-facts", "s6-qualification"}) {
			t.Fatalf("excused checks = %v", devPreflightExcused)
		}
		b, err := os.ReadFile("../activation/testdata/waiver.json")
		if err != nil {
			t.Fatal(err)
		}
		r, err := activation.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range devPreflightExcused {
			if !slices.Contains(r.Waiver.AbsentChecks, word) {
				t.Errorf("profile lacks %s", word)
			}
		}
	})
}

// Inject failures from the end backwards. Each row must report only the
// earliest refusal, even when later checks carry data unsuitable for the log.
func preflightRefusals(t *testing.T, failLater bool) {
	rows := []struct {
		code                     preflightCode
		breakStep                func(*preflightFixture)
		reads, lookups, rechecks int
	}{
		{preflightNotComposed, func(f *preflightFixture) { f.m.EUID = nil }, 0, 0, 0},
		{preflightRole, func(f *preflightFixture) { f.role = leadrole.Supervisor() }, 0, 0, 0},
		{preflightEntry, func(f *preflightFixture) { f.entry.Assignment.Head.Key.Project = "project-marker" }, 0, 0, 0},
		{preflightUnavailable, func(f *preflightFixture) { f.state.Status = activation.Invalid }, 1, 0, 0},
		{preflightMissingWord, func(f *preflightFixture) { f.state.Verified.Record.Waiver.AbsentChecks = nil }, 1, 0, 0},
		{preflightInstance, func(f *preflightFixture) { f.state.Verified.Record.Instance.Authority = "" }, 1, 0, 0},
		{preflightPhase, func(f *preflightFixture) { f.state.Verified.Record.Phase = 2 }, 1, 0, 0},
		{preflightScope, func(f *preflightFixture) { f.state.Verified.Record.Scope[0].Project = "project-marker" }, 1, 0, 0},
		{preflightMissing, func(f *preflightFixture) {
			f.lookup = func(bool, string) (uint32, error) { return 0, user.UnknownUserError("lookup-marker") }
		}, 1, 1, 0},
		{preflightUnknown, func(f *preflightFixture) {
			f.lookup = func(bool, string) (uint32, error) { return 0, errors.New("lookup-marker") }
		}, 1, 1, 0},
		{preflightDaemon, func(f *preflightFixture) { f.m.EUID = func() int { return os.Geteuid() + 1 } }, 1, 1, 0},
		{preflightRecheck, func(f *preflightFixture) { f.recheck = errors.New("recheck-marker") }, 1, 4, 1},
	}
	for i, tc := range rows {
		t.Run(string(tc.code), func(t *testing.T) {
			f := newPreflightFixture(t)
			f.state.Verified.Record.Waiver.Reason = "waiver-marker"
			if failLater {
				for j := len(rows) - 1; j > i; j-- {
					rows[j].breakStep(f)
				}
			}
			tc.breakStep(f)
			f.check(t, context.Background(), tc.code, tc.reads, tc.lookups, tc.rechecks)
		})
	}
}
