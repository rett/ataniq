//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/managedprovision"
)

// First start from an empty registry, via root's command, a desk window and
// the phone's decision. Only the host endpoints and policy verdict are fakes.
func TestManagedFirstStartRealDigests(t *testing.T) {
	r := newControlRig(t)
	x := newMRRun(t, r)
	raw := provisionSample(t, x)
	inputs, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	project := inputs.Project
	f := newStartHarness(t, x)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, project)}
	// Answer the actual wire request with a signed, verifiable fixture record.
	x.home.bindReply = func(body homegate.BindLaunchBody) (homegate.Raw, error) {
		var decision launchrec.Decision
		if err := json.Unmarshal(body.Decision, &decision); err != nil {
			return nil, err
		}
		sent, err := frame.Marshal(body, frame.MaxFrame)
		if err != nil {
			return nil, err
		}
		digest, err := launchrec.RequestDigest(sent)
		if err != nil {
			return nil, err
		}
		line := r.record(project, func(rec *launchrec.Record) {
			rec.ProfileDigest = body.ProfileDigest
			rec.Decision, rec.RequestID, rec.RequestDigest = &decision, body.RequestID, digest
			rec.Session.SessionKeyID, rec.Session.Fence = x.home.session()
			rec.IssuedBoottimeNS = x.cfg.Home.Clock.BoottimeNS()
			rec.NotAfterBoottimeNS = rec.IssuedBoottimeNS + launchrec.StartWindowNS
		})
		return bytes.TrimSuffix(line, []byte("\n")), nil
	}
	f.compose(t)
	// Exercise the actual armed start-handle factory through to the broker.
	f.drive.life, err = managedController(f.m.reg, f.drive.launcherFuncs(f.m.launch), f.home, mrAccept{}, f.clock)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.m.rowsOf(r.owner()); len(got) != 0 {
		t.Fatalf("directory before root define: %+v", got)
	}
	defineSample(t, f.m, "defined")
	f.openWindow(t, project)
	f.home.transport = f.m.home
	id := f.card()
	card, _ := f.pendingStartCard(id)
	want := devStandInRequested().Digest()
	if got := card.Start.ProfileDigest; got != want || got == inputs.ProfileDigest {
		t.Fatalf("card profile digest %s, requested %s, sandbox %s", got, want, inputs.ProfileDigest)
	}
	sum := sha256.Sum256(raw)
	if got := card.Start.Definition.SHA256; got != hex.EncodeToString(sum[:]) {
		t.Fatalf("card definition hash %s, want %x", got, sum)
	}
	f.approve(id)
	// DeskRecheck follows the complete card comparison at each side of Bind.
	var before, after int
	f.m.cfg.DeskRecheck = func(context.Context, StartGrant) error {
		if x.home.binds.Load() == 0 {
			before++
		} else {
			after++
		}
		return nil
	}
	reply := f.start(id, "first-start")
	f.m.startWorkers.Wait()
	if !reply.OK || len(f.home.calls) != 1 || x.home.binds.Load() != 1 || before != 1 || after != 1 {
		t.Fatalf("receipt %+v, lifecycle binds %d, wire binds %d, rechecks %d/%d; %s", reply, len(f.home.calls), x.home.binds.Load(), before, after, x.log.String())
	}
	req := f.bind()
	if req.ProfileDigest != want || x.home.bindBodies[0].ProfileDigest != want {
		t.Fatal("bind digest differs from the card")
	}
	entry, err := f.m.reg.Get(mrRole(t, project))
	if err != nil || entry.Intent == nil {
		t.Fatalf("no bound launch: %v", err)
	}
	signed, err := launchrec.Decode(entry.Intent.Binding)
	if err != nil || signed.ProfileDigest != want || signed.Decision == nil || signed.Decision.CardSHA256 != f.seat.digest(id) {
		t.Fatalf("wrong signed launch: %v", err)
	}
	x.broker.mu.Lock()
	received := bytes.Clone(x.broker.definition)
	x.broker.mu.Unlock()
	digest, err := definition.Verify(received, signed.Decision.CardSHA256)
	if err != nil || digest != managedprovision.Digest(raw) {
		t.Fatalf("broker did not receive the seat-approved definition: %v", err)
	}
}
