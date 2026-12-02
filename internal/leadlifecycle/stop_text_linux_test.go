package leadlifecycle

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// heldMarker stands for the text of a held send: an error of the quiesce port
// or of the launcher may carry it, and neither the stop's error nor the
// registry's files may.
const heldMarker = "HELD-SEND-TEXT-7f3a"

// journalHolds reports whether any file under the registry's folder holds s.
func journalHolds(t *testing.T, dir, s string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), s) {
			t.Errorf("%s holds %q", p, s)
			found = true
		}
		return nil
	})
	noErr(t, err)
	return found
}

func TestManagedStopKeepsErrorTextOut(t *testing.T) {
	t.Run("a quiesce error of a stop that succeeds", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		d.started(role)
		d.quiet.err = errors.New("delivery side timed out: " + heldMarker)
		e, err := d.stop(role)
		noErr(t, err)
		wantStopped(t, e)
		if len(d.quiet.epochs) != 1 {
			t.Fatalf("quiesce asked %v", d.quiet.epochs)
		}
		if !strings.Contains(e.Shown.Reason.Detail, "quiesce failed") {
			t.Fatalf("the detail does not record the failure: %q", e.Shown.Reason.Detail)
		}
		if strings.Contains(e.Shown.Reason.Detail, heldMarker) {
			t.Fatalf("detail %q holds the marker", e.Shown.Reason.Detail)
		}
		journalHolds(t, d.dir, heldMarker)
	})

	for _, tc := range []struct {
		name, op string
		prepare  func(d *dRig, role leadrole.Role)
	}{
		{"the launcher is not asked", "consumed", func(d *dRig, role leadrole.Role) { d.request(d.bind(role), unitid.Holder) }},
		{"the unit cannot be inspected", "inspect", func(d *dRig, role leadrole.Role) { d.started(role) }},
		{"the control group cannot be proven empty", "empty", func(d *dRig, role leadrole.Role) { d.started(role) }},
		{"the unit cannot be fenced", "fence", func(d *dRig, role leadrole.Role) {
			l := d.bind(role)
			d.run(l, sendLostReply)
		}},
	} {
		t.Run("a launcher error: "+tc.name, func(t *testing.T) {
			d := newDRig(t)
			role := dRole(t, "alpha", "")
			d.define(role)
			tc.prepare(d, role)
			cause := &fs.PathError{Op: "open", Path: "/run/" + heldMarker, Err: errors.New("launcher said: " + heldMarker)}
			d.fl.setFailure(tc.op, cause)
			e, err := d.stop(role)
			isErr(t, err, ErrStopUnproven)
			wantUnknown(t, e, "stop-unproven")
			// The cause itself is not reachable: errors.As would hand a caller
			// the held text in its fields. Only the kinds the stop classifies by
			// are.
			var pe *fs.PathError
			if errors.As(err, &pe) {
				t.Fatalf("the returned error reaches the launcher's own error: %v", pe.Path)
			}
			if errors.Is(err, cause) {
				t.Fatal("the returned error matches the launcher's own error")
			}
			if strings.Contains(err.Error(), heldMarker) {
				t.Fatalf("the returned error holds the marker: %v", err)
			}
			if strings.Contains(e.Shown.Reason.Detail, heldMarker) {
				t.Fatalf("detail %q holds the marker", e.Shown.Reason.Detail)
			}
			journalHolds(t, d.dir, heldMarker)
		})
	}

	t.Run("a refusal that carries the text", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		d.started(role)
		cause := errors.New(heldMarker)
		d.fl.setFailure("inspect", errors.Join(leadunit.ErrUnbound, cause))
		e, err := d.stop(role)
		isErr(t, err, ErrStopUnproven)
		isErr(t, err, leadunit.ErrUnbound)
		if errors.Is(err, cause) {
			t.Fatal("the returned error matches the launcher's own error")
		}
		wantUnknown(t, e, codeUnbound)
		if strings.Contains(err.Error(), heldMarker) {
			t.Fatalf("the returned error holds the marker: %v", err)
		}
		journalHolds(t, d.dir, heldMarker)
	})
}
