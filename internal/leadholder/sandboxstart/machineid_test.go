//go:build linux

package sandboxstart

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
)

// badHostIDs are what a host without a usable machine id has in its place.
var badHostIDs = map[string]struct {
	content string
	err     error
}{
	"missing":       {err: fs.ErrNotExist},
	"a link":        {err: assert.ErrNotRegular},
	"unreadable":    {err: fs.ErrPermission},
	"too long":      {err: assert.ErrTooLarge},
	"empty":         {},
	"not set yet":   {content: "uninitialized\n"},
	"all zero":      {content: strings.Repeat("0", 32) + "\n"},
	"malformed":     {content: strings.ToUpper(fakeHostID) + "\n"},
	"one digit off": {content: fakeHostID[1:] + "\n"},
}

// noHostID fails when a text holds the host's id or what stood in its place.
func noHostID(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		for _, id := range []string{fakeHostID, fakeHostID[1:]} {
			if strings.Contains(strings.ToLower(s), id) {
				t.Errorf("the host's machine id is in %q", s)
			}
		}
	}
}

// A scratch start of the user identity on a host without a usable machine id is
// refused before any step, with nothing made and no word of what was read. The
// root identity does not ask.
func TestRunRefusesABadHostMachineID(t *testing.T) {
	for name, bad := range badHostIDs {
		w := newWorld(t)
		w.in.Identity = string(profile.IdentityUser)
		w.sys.hostID, w.sys.hostIDErr = bad.content, bad.err
		_, err := w.run_()
		var se *StepError
		if !errors.Is(err, profile.ErrHostMachineID) || errors.As(err, &se) {
			t.Errorf("%s: error %v, want the refusal of the host's machine id before any step", name, err)
			continue
		}
		noHostID(t, err.Error())
		if !strings.Contains(err.Error(), "(/etc/machine-id) is missing, a link, unreadable, malformed, all zero or not yet set") {
			t.Errorf("%s: the refusal %q does not name every cause", name, err)
		}
		if calls := w.sys.callList(); len(calls) != 0 || w.lch.launches() != 0 {
			t.Errorf("%s: the refused start did %q", name, calls)
		}

		w = newWorld(t)
		w.sys.hostID, w.sys.hostIDErr = bad.content, bad.err
		if _, err := w.run_(); err != nil {
			t.Errorf("%s: a start of the root identity: %v", name, err)
		}
	}
}

// Both halves of a managed start refuse such a host: the holder before any
// connection, the starter before it takes the lock or makes its folder.
func TestManagedRefusesABadHostMachineID(t *testing.T) {
	for name, bad := range badHostIDs {
		h := newHRigWith(t, asUser(t))
		h.hh.sys.hostID, h.hh.sys.hostIDErr = bad.content, bad.err
		h.noStarter = true
		_, err := h.run()
		h.refusedWith(err, wire.StartNotQualified, false)
		if !errors.Is(err, profile.ErrHostMachineID) || slices.Contains(h.phases(), wire.StartPreparing) {
			t.Errorf("%s: the holder gave %v, phases %v", name, err, h.phases())
		}
		noHostID(t, err.Error())
		w := newWRig(t, asUser(t))
		w.host.hostID, w.host.hostIDErr = bad.content, bad.err
		if res := w.run(); res.Code != startwire.CodeInputsRefused || res.Step != StepValidate {
			t.Errorf("%s: the starter ended with %+v", name, res)
		}
		if len(w.host.bounds) != 0 {
			t.Errorf("%s: the refused starter made its folder", name)
		}
	}
}

// Two starts of one workspace give one id, another workspace another, and what
// a start gives back or writes never holds the host's.
func TestMachineIDOverStarts(t *testing.T) {
	id := func(in Inputs, workspace string) string {
		t.Helper()
		w := newWorld(t)
		got, err := in.leadMachineID(workspace, w.sys.Assert())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	in := Inputs{Identity: "user", Project: "demo", LayoutRole: "lead"}
	first := id(in, "/srv/work/one")
	if id(in, "/srv/work/one") != first {
		t.Error("a second start has another machine id")
	}
	if id(in, "/srv/work/two") == first {
		t.Error("two workspaces have one machine id")
	}
	for _, identity := range []string{"", "root", "owner"} {
		in.Identity = identity
		if got := id(in, "/srv/work/one"); got != "" {
			t.Errorf("the identity %q has a machine id", identity)
		}
	}

	w := newWorld(t)
	w.in.Identity = string(profile.IdentityUser)
	st, err := w.run_()
	if err != nil {
		t.Fatal(err)
	}
	noHostID(t, fmt.Sprintf("%+v", st), string(w.sys.bounds[0].spec), string(w.sys.bounds[0].machineID))
}

// The holder refuses a starter whose spec holds another machine id than the one
// the holder works out itself, or another place of the Qargi records than its pin:
// the probe would let something else lie in /var or /run.
func TestCheckReadyHoldsTheMachineID(t *testing.T) {
	r := newHRigWith(t, asUser(t))
	pin, err := r.pin()
	if err != nil {
		t.Fatal(err)
	}
	canary := &assert.Canary{TCP: "127.0.0.1:40123", Abstract: "sample"}
	h := &holder{cfg: r.hcfg, pin: pin, pl: r.expected(), canary: canary, machineID: r.machineID(), holderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, "", pin)}
	start := startwire.Start{HolderFacts: startwire.HolderFacts{Canary: startwire.Canary{TCP: canary.TCP, Abstract: canary.Abstract}}}
	h.ready = r.honestReady(start)
	if err := h.checkReady(); err != nil {
		t.Fatalf("the honest pair: %v", err)
	}
	for name, edit := range map[string]func(*assert.Spec){
		"another id": func(s *assert.Spec) { s.MachineID = trialMachineID },
		"none":       func(s *assert.Spec) { s.MachineID = "" },
		"the host's": func(s *assert.Spec) { s.MachineID = fakeHostID },

		"another place of the records": func(s *assert.Spec) { s.QargiRecords = "/run/other" },
	} {
		h.ready = r.honestReady(start)
		editSpecUnchecked(t, edit)(&h.ready)
		var re *refusal
		if err := h.checkReady(); !errors.As(err, &re) || re.reason != wire.StartSpecRefused {
			t.Errorf("%s: %v", name, err)
		} else {
			noHostID(t, err.Error())
		}
	}
}
