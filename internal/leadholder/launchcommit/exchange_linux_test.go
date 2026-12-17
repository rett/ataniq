package launchcommit

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/evidencelink"
)

func probeReport(detail string) []byte {
	report := assert.Report{Version: assert.ReportVersion, Digest: sum([]byte("sandbox plan"))}
	for _, a := range assert.Assertions() {
		if a.HasInside() {
			report.Results = append(report.Results, assert.Result{Number: a.Number, ID: a.ID, Status: assert.StatusOK, Detail: detail})
		}
	}
	return assert.EncodeLine(report)
}

// Only the test probe can substitute synthetic counts for delivery.Verify.
func syntheticReply(bootstrap, request, line []byte) []byte {
	req, probe := sha256.Sum256(request), sha256.Sum256(line)
	frame := binary.BigEndian.AppendUint32(nil, 80)
	frame = append(frame, req[:]...)
	frame = append(frame, probe[:]...)
	for _, n := range []uint32{6, 1, 1, 17} {
		frame = binary.BigEndian.AppendUint32(frame, n)
	}
	mac := hmac.New(sha256.New, bootstrap[len(bootstrap)-32:])
	mac.Write([]byte("ataniq.deliverywire.v1.response\x00"))
	mac.Write(frame)
	return mac.Sum(frame)
}

func prepared(t *testing.T, x trial) *exchangeState {
	t.Helper()
	s, err := prepareExchange(x.c, x.f, x.secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.discard)
	return s
}

func TestDeliveryPreparation(t *testing.T) {
	x := newTrial(t)
	s := prepared(t, x)
	pins, err := deliverywire.PinsDigest(x.derived.Manifest.Identity, x.derived.Binds, x.derived.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	raw := encode(t, deliverywire.Context{
		BindingSHA256: sum(encode(t, x.f.Binding)), WrapperSHA256: sum(x.c.Wrapper),
		ManifestSHA256: sum(x.c.Manifest), SandboxProfileSHA256: x.f.SandboxProfileDigest,
		SpecSHA256: sum(x.c.Payload), HelperSHA256: x.f.HelperSHA256, PinsSHA256: pins,
	})
	clear(x.c.Manifest)
	clear(x.c.Wrapper)
	clear(x.c.Payload)
	for _, d := range x.f.Declaration {
		clear(d)
	}
	if len(s.bootstrap) != len(raw)+32 || !bytes.Equal(raw, s.bootstrap[:len(raw)]) {
		t.Fatal("bootstrap must contain only the seven approved digests and key")
	}
	key := s.bootstrap[len(raw):]
	contextDigest := sha256.Sum256(raw)
	if bytes.Equal(key, x.secret) || bytes.Contains(s.request, key) ||
		!bytes.Equal(s.request[36:68], contextDigest[:]) || sum(s.request[68:len(s.request)-32]) != pins {
		t.Fatal("wrong context, pins or key separation")
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("ataniq.deliverywire.v1.request\x00"))
	mac.Write(s.request[:len(s.request)-32])
	if !hmac.Equal(mac.Sum(nil), s.request[len(s.request)-32:]) {
		t.Fatal("unbound request")
	}

	other := prepared(t, newTrial(t))
	if bytes.Equal(other.bootstrap, s.bootstrap) || bytes.Equal(other.request[4:36], s.request[4:36]) {
		t.Fatal("repeated key or challenge")
	}
	for _, bad := range [][]byte{nil, raw, append(bytes.Clone(raw), make([]byte, 32)...), append([]byte(" "), s.bootstrap...)} {
		if _, err := importWorkload(bad); err == nil {
			t.Fatal("accepted invalid bootstrap")
		}
	}
	if _, err := importWorkload(s.bootstrap); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(s.bootstrap, make([]byte, len(s.bootstrap))) {
		t.Fatal("bootstrap retained after import")
	}
}

func TestDeliveryRefusesBeforeLink(t *testing.T) {
	for name, change := range map[string]func(*trial){
		"binding":        func(x *trial) { x.f.Binding.Holder.Store = "other-store" },
		"wrapper":        func(x *trial) { x.f.ApprovedSHA256 = sum(x.c.Manifest) },
		"manifest":       func(x *trial) { x.c.Manifest = append(x.c.Manifest, ' ') },
		"control secret": func(x *trial) { x.secret[0]++ },
	} {
		t.Run(name, func(t *testing.T) {
			x := newTrial(t)
			change(&x)
			if h, peer, err := NewDeliveryExchange(x.c, x.f, x.secret); err != ErrInvalid || h != nil || peer != nil {
				t.Fatal("created an exchange for an invalid candidate")
			}
		})
	}
}

func TestDeliveryVerification(t *testing.T) {
	line := probeReport("original")
	changed := probeReport("changed")
	// A different holder store leaves the spec and delivery pins intact.
	y := newTrial(t)
	y.f.Binding.Holder.Store = "other-store"
	y.seal(t, y.f.Binding, 0x11, 0x22)
	other := prepared(t, y)
	for _, mode := range []string{"success", "returned line", "signed line", "independent line", "other launch", "replay", "late cancellation", "closed"} {
		t.Run(mode, func(t *testing.T) {
			s := prepared(t, newTrial(t))
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			independent := line
			r := evidencelink.Response{ProbeLine: line, Reply: syntheticReply(s.bootstrap, s.request, line)}
			switch mode {
			case "returned line":
				r.ProbeLine = changed
			case "signed line":
				r.Reply = syntheticReply(s.bootstrap, s.request, changed)
			case "independent line":
				independent = changed
			case "other launch":
				if bytes.Equal(s.request[36:68], other.request[36:68]) {
					t.Fatal("context omitted holder store")
				}
				r.Reply = syntheticReply(s.bootstrap, other.request, line)
			case "replay":
				r.Reply = syntheticReply(other.bootstrap, other.request, line)
			case "late cancellation":
				cancel()
			case "closed":
				s.closed.Store(true)
			}
			got, err := s.verify(ctx, r, independent)
			if mode == "success" {
				if err != nil || got != (delivery.Evidence{Files: 6, Folders: 1, Stores: 1, Bytes: 17}) {
					t.Fatal("lost authenticated counts", err)
				}
				if _, err = s.verify(ctx, r, line); err == nil {
					t.Fatal("accepted replay")
				}
			} else if err == nil || got != (delivery.Evidence{}) {
				t.Fatal("accepted substituted or late evidence")
			}
		})
	}
}
