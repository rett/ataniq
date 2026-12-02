//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/leadholder/wire"
)

// The dev build's proof without a launch spec, against the same fake holder as
// the PK-4 client's tests, over net.Pipe connections: no socket, no file but
// the one activation fixture, no sleep.

const (
	devPK4Marker = "zqmarkerzq"
	// devPK4RevMarker is a marker for the build's revision, which is hex only.
	devPK4RevMarker = "fadedcafe"
)

// devPK4Draws counts the nonce draws and reads crypto/rand.
type devPK4Draws struct{ n atomic.Int32 }

func (d *devPK4Draws) Read(p []byte) (int, error) {
	d.n.Add(1)
	return rand.Read(p)
}

var _ io.Reader = (*devPK4Draws)(nil)

// devPK4Act is a valid activation state whose waiver lists the checks.
func devPK4Act(checks ...string) activation.State {
	return activation.State{
		Status: activation.Valid,
		Verified: &activation.Verified{Record: activation.Record{
			Waiver: activation.Waiver{AbsentChecks: checks},
		}},
	}
}

func devPK4Holder(t *testing.T, dial func(context.Context) (net.Conn, error), d *devPK4Draws) *pk4Holder {
	t.Helper()
	c := pk4Config0(dial)
	c.Nonce = d
	return pk4MustHolder(t, c)
}

func devPK4Start(p wire.StartPhase, r wire.StartReason) *wire.StartStatus {
	return &wire.StartStatus{Phase: p, Reason: r}
}

var devPK4Collected = &pk4Errs{}

func TestDevPK4Waived(t *testing.T) {
	devPK4Collected = &pk4Errs{}
	t.Run("OfferProofAndOneStatusRequest", devPK4TestOfferProofAndOneStatusRequest)
	t.Run("WaiverWithoutPK4ClientIsSpecMissing", devPK4TestWaiverWithoutPK4Client)
	t.Run("ActivationNotValidIsSpecMissing", devPK4TestActivationNotValid)
	t.Run("ImpostorGetsNoStatusRequest", devPK4TestImpostor)
	t.Run("HolderRefusalsMapped", devPK4TestHolderRefusalsMapped)
	t.Run("StatusWithoutStartRefused", devPK4TestStatusWithoutStart)
	t.Run("PhaseOtherThanWaitingRefused", devPK4TestPhaseOtherThanWaiting)
	t.Run("RefusedStartCarriesItsReason", devPK4TestRefusedStart)
	t.Run("NoPeerTextInTheResult", devPK4TestNoPeerText)
	t.Run("NoSecretNonceOrMACInAnError", devPK4TestNoSecretInErrors)
	t.Run("CheckWordIsTheProfiles", devPK4TestCheckWord)
}

func devPK4TestOfferProofAndOneStatusRequest(t *testing.T) {
	f := pk4NewFake(t)
	f.status.Start = devPK4Start(wire.StartWaiting, "")
	n := pk4NewNet(f.peer)
	d := &devPK4Draws{}
	h := devPK4Holder(t, n.dial, d)
	st, err := h.pk4ProveWaived(context.Background(), devPK4Act(pk4WaiverCheck))
	if err != nil {
		t.Fatal(err)
	}
	if st != (wire.StartStatus{Phase: wire.StartWaiting}) {
		t.Fatalf("status %+v, want waiting", st)
	}
	seen := n.wait(t)
	if n.calls.Load() != 1 || len(seen) != 1 {
		t.Fatalf("%d dials, %d connections, want one", n.calls.Load(), len(seen))
	}
	s := seen[0]
	if !s.proved {
		t.Fatal("the holder did not verify the proof")
	}
	if len(s.frames) != 3 || s.end != io.EOF {
		t.Fatalf("the holder read %d frames and ended with %v; want offer, proof, request, then EOF", len(s.frames), s.end)
	}
	if _, err := wire.DecodeLaunchAuthOffer(s.frames[0]); err != nil {
		t.Fatalf("frame 1: %v", err)
	}
	if _, err := wire.DecodeLaunchAuthProof(s.frames[1]); err != nil {
		t.Fatalf("frame 2: %v", err)
	}
	req, err := wire.DecodeRequest(s.frames[2])
	if err != nil || req.Op != wire.OpStatus || req.Epoch != pk4TestBinding().Epoch {
		t.Fatalf("frame 3 is no status request of the binding's epoch: %+v %v", req, err)
	}
	devPK4Collected.addSeen(seen)
}

// devPK4NothingDrawn checks that a refusal drew no nonce and dialled nothing.
func devPK4NothingDrawn(t *testing.T, err error, st wire.StartStatus, c *pk4Counted, d *devPK4Draws) {
	t.Helper()
	if !errors.Is(err, errPK4SpecMissing) {
		t.Fatalf("err %v, want errPK4SpecMissing", err)
	}
	if st != (wire.StartStatus{}) {
		t.Fatalf("status %+v, want zero", st)
	}
	if c.calls.Load() != 0 || d.n.Load() != 0 {
		t.Fatalf("%d dials and %d draws, want none", c.calls.Load(), d.n.Load())
	}
	devPK4Collected.add(err)
}

func devPK4TestWaiverWithoutPK4Client(t *testing.T) {
	for name, act := range map[string]activation.State{
		"empty":        devPK4Act(),
		"every other":  devPK4Act("assertion-10", "g12-go", "s3-provider-facts", "s6-qualification", "sb2-holder"),
		"a near word":  devPK4Act("pk4-clients", "PK4-CLIENT", "pk4-client "),
		"nil list":     devPK4Act(nil...),
		"only a blank": devPK4Act(""),
	} {
		t.Run(name, func(t *testing.T) {
			c := &pk4Counted{}
			d := &devPK4Draws{}
			h := devPK4Holder(t, c.dial, d)
			st, err := h.pk4ProveWaived(context.Background(), act)
			devPK4NothingDrawn(t, err, st, c, d)
		})
	}
}

func devPK4TestActivationNotValid(t *testing.T) {
	listed := devPK4Act(pk4WaiverCheck)
	for name, act := range map[string]activation.State{
		"off":          {Status: activation.Off},
		"invalid":      {Status: activation.Invalid, Verified: listed.Verified},
		"nil verified": {Status: activation.Valid},
		"zero":         {},
	} {
		t.Run(name, func(t *testing.T) {
			c := &pk4Counted{}
			d := &devPK4Draws{}
			h := devPK4Holder(t, c.dial, d)
			st, err := h.pk4ProveWaived(context.Background(), act)
			devPK4NothingDrawn(t, err, st, c, d)
		})
	}
}

func devPK4TestImpostor(t *testing.T) {
	f := pk4NewFake(t)
	f.secret = pk4OtherSecret
	f.status.Start = devPK4Start(wire.StartWaiting, "")
	n := pk4NewNet(f.peer)
	h := devPK4Holder(t, n.dial, &devPK4Draws{})
	st, err := h.pk4ProveWaived(context.Background(), devPK4Act(pk4WaiverCheck))
	var he *pk4HelloError
	if !errors.As(err, &he) {
		t.Fatalf("err %v (%T), want a hello error", err, err)
	}
	if st != (wire.StartStatus{}) {
		t.Fatalf("status %+v, want zero", st)
	}
	seen := n.wait(t)
	pk4OnlyOffer(t, seen[0])
	devPK4Collected.add(err)
	devPK4Collected.addSeen(seen)
}

func devPK4TestHolderRefusalsMapped(t *testing.T) {
	for _, code := range []string{"launch-auth-unavailable", "bad-request", "launch-binding-mismatch", "launch-auth-failed", "some-other-code"} {
		t.Run(code, func(t *testing.T) {
			p, err := wire.EncodeResponse(wire.Response{Code: code, Text: devPK4Marker})
			if err != nil {
				t.Fatal(err)
			}
			n := pk4NewNet(pk4Answer(p))
			h := devPK4Holder(t, n.dial, &devPK4Draws{})
			st, err := h.pk4ProveWaived(context.Background(), devPK4Act(pk4WaiverCheck))
			if st != (wire.StartStatus{}) {
				t.Fatalf("status %+v, want zero", st)
			}
			switch code {
			case "launch-auth-unavailable", "bad-request":
				var ue *pk4UnauthenticatedError
				if !errors.As(err, &ue) || ue.Code != code {
					t.Fatalf("err %v, want the unauthenticated kind with %s", err, code)
				}
			case "some-other-code":
				var re *pk4RefusalError
				if !errors.As(err, &re) || re.Code != pk4UnknownRefusal {
					t.Fatalf("err %v, want a refusal with %s", err, pk4UnknownRefusal)
				}
			default:
				if !errors.Is(err, wire.NegotiationRefusal(code)) {
					t.Fatalf("err %v, want the negotiation refusal %s", err, code)
				}
			}
			if strings.Contains(err.Error(), devPK4Marker) || (code == "some-other-code" && strings.Contains(err.Error(), code)) {
				t.Fatalf("err %q holds the holder's own text", err)
			}
			seen := n.wait(t)
			pk4OnlyOffer(t, seen[0])
			devPK4Collected.add(err)
			devPK4Collected.addSeen(seen)
		})
	}
	t.Run("wrong-epoch after the proof", func(t *testing.T) {
		f := pk4NewFake(t)
		f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
			p, err := wire.EncodeResponse(wire.Response{Code: wire.CodeWrongEpoch, Text: devPK4Marker})
			if err != nil {
				panic(err)
			}
			return p
		}
		n := pk4NewNet(f.peer)
		h := devPK4Holder(t, n.dial, &devPK4Draws{})
		st, err := h.pk4ProveWaived(context.Background(), devPK4Act(pk4WaiverCheck))
		if !errors.Is(err, pk4ErrWrongEpoch) {
			t.Fatalf("err %v, want pk4ErrWrongEpoch", err)
		}
		if st != (wire.StartStatus{}) || strings.Contains(err.Error(), devPK4Marker) {
			t.Fatalf("status %+v, err %q", st, err)
		}
		seen := n.wait(t)
		if !seen[0].proved || len(seen[0].frames) != 3 {
			t.Fatalf("proved %v, %d frames", seen[0].proved, len(seen[0].frames))
		}
		devPK4Collected.add(err)
		devPK4Collected.addSeen(seen)
	})
}

// devPK4Run asks one fake holder for the waived proof and checks that it made
// one connection.
func devPK4Run(t *testing.T, f *pk4Fake) (wire.StartStatus, error) {
	t.Helper()
	n := pk4NewNet(f.peer)
	h := devPK4Holder(t, n.dial, &devPK4Draws{})
	st, err := h.pk4ProveWaived(context.Background(), devPK4Act(pk4WaiverCheck))
	seen := n.wait(t)
	if len(seen) != 1 || !seen[0].proved {
		t.Fatalf("%d connections, proved %v", len(seen), len(seen) == 1 && seen[0].proved)
	}
	devPK4Collected.add(err)
	devPK4Collected.addSeen(seen)
	return st, err
}

func devPK4TestStatusWithoutStart(t *testing.T) {
	f := pk4NewFake(t)
	f.status.Start = nil
	st, err := devPK4Run(t, f)
	var pe *pk4ProtocolError
	if !errors.As(err, &pe) || pe.Step != "response" {
		t.Fatalf("err %v (%T), want a protocol error at response", err, err)
	}
	if st != (wire.StartStatus{}) {
		t.Fatalf("status %+v, want zero", st)
	}
}

func devPK4TestPhaseOtherThanWaiting(t *testing.T) {
	phases := []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased}
	for _, p := range phases {
		t.Run(string(p), func(t *testing.T) {
			f := pk4NewFake(t)
			f.status.Start = devPK4Start(p, "")
			st, err := devPK4Run(t, f)
			var pe *pk4ProtocolError
			if !errors.As(err, &pe) || pe.Step != "response" {
				t.Fatalf("err %v (%T), want a protocol error at response", err, err)
			}
			if st != (wire.StartStatus{}) {
				t.Fatalf("status %+v, want zero", st)
			}
			for _, w := range phases {
				if strings.Contains(err.Error(), string(w)) {
					t.Fatalf("err %q names the phase %s", err, w)
				}
			}
		})
	}
}

func devPK4TestRefusedStart(t *testing.T) {
	f := pk4NewFake(t)
	f.status.Start = devPK4Start(wire.StartRefused, wire.StartWorkloadSilent)
	st, err := devPK4Run(t, f)
	if !errors.Is(err, errPK4StartRefused) {
		t.Fatalf("err %v, want errPK4StartRefused", err)
	}
	if st != (wire.StartStatus{Phase: wire.StartRefused, Reason: wire.StartWorkloadSilent}) {
		t.Fatalf("status %+v", st)
	}
}

func devPK4TestNoPeerText(t *testing.T) {
	for name, start := range map[string]*wire.StartStatus{
		"waiting": devPK4Start(wire.StartWaiting, ""),
		"judged":  devPK4Start(wire.StartJudged, ""),
		"refused": devPK4Start(wire.StartRefused, wire.StartGateNoise),
	} {
		t.Run(name, func(t *testing.T) {
			f := pk4NewFake(t)
			f.hello.Build = wire.HolderBuild{Module: devPK4Marker, Version: devPK4Marker, Revision: devPK4RevMarker}
			f.hello.Packs = []wire.PackIdentity{{Name: devPK4Marker + "@1.0.0+r1", DeclarationDigest: strings.Repeat("b", 64)}}
			f.status.Title = devPK4Marker
			f.status.Runtime = devPK4Marker
			f.status.Start = start
			st, err := devPK4Run(t, f)
			texts := []string{fmt.Sprintf("%v %+v %#v", st, st, st)}
			if err != nil {
				texts = append(texts, err.Error())
			}
			for _, text := range texts {
				if strings.Contains(text, devPK4Marker) || strings.Contains(text, devPK4RevMarker) {
					t.Fatalf("a result holds the holder's text: %q", text)
				}
			}
		})
	}
}

func devPK4TestNoSecretInErrors(t *testing.T) {
	e := devPK4Collected
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.values) < 12 || len(e.taboo) == 0 {
		t.Fatalf("only %d errors and %d nonces or MACs were collected", len(e.values), len(e.taboo))
	}
	taboo := []string{
		hex.EncodeToString(pk4Secret), hex.EncodeToString(pk4OtherSecret),
		string(pk4Secret), string(pk4OtherSecret),
		fmt.Sprint(pk4Secret), fmt.Sprint(pk4OtherSecret),
	}
	for _, bad := range e.taboo {
		taboo = append(taboo, bad)
		if raw, err := hex.DecodeString(bad); err == nil {
			taboo = append(taboo, base64.StdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw))
		}
	}
	for i, v := range e.values {
		err, _ := v.(error)
		if err == nil {
			continue
		}
		for _, text := range []string{err.Error(), fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
			for _, bad := range taboo {
				if bad != "" && strings.Contains(strings.ToLower(text), strings.ToLower(bad)) {
					t.Fatalf("error %d (%T) holds a secret, a nonce or a MAC: %q", i, err, text)
				}
			}
		}
	}
}

func devPK4TestCheckWord(t *testing.T) {
	if pk4WaiverCheck != "pk4-client" {
		t.Fatalf("pk4WaiverCheck is %q", pk4WaiverCheck)
	}
	file, err := os.ReadFile("../activation/testdata/waiver.json")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := activation.Decode(file)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rec.Waiver.AbsentChecks, pk4WaiverCheck) {
		t.Fatalf("the fixture's absent_checks %v do not list %s", rec.Waiver.AbsentChecks, pk4WaiverCheck)
	}
}
