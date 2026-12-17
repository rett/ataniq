package deliverywire

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"reflect"
	"testing"
	"time"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/evidencelink"
)

func TestBootstrap(t *testing.T) {
	s := fixture(t)
	h, request, key := s.issue(t)
	bootstrap, err := MarshalBootstrap(s.c, key)
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := MarshalBootstrap(s.c, key); err != ErrRefused || retry != nil {
		t.Fatal("serialized the same key twice")
	}
	raw := s.c.canonical()
	for _, bad := range [][]byte{nil, raw, append(bytes.Clone(raw), make([]byte, 32)...), append([]byte(" "), bootstrap...)} {
		if _, err := importWorkload(bad); err != ErrRefused {
			t.Fatal("accepted invalid bootstrap")
		}
		if !bytes.Equal(bad, make([]byte, len(bad))) {
			t.Fatal("retained refused bootstrap")
		}
	}
	w, err := importWorkload(bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bootstrap, make([]byte, len(bootstrap))) {
		t.Fatal("bootstrap retained after import")
	}
	reply, err := w.respond(request, s.line, success)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := h.Verify(reply, s.line); err != nil || got != counts() {
		t.Fatal("wrong evidence after import", err)
	}
}

func TestBootstrapInvalidContext(t *testing.T) {
	s := fixture(t)
	_, _, key := s.issue(t)
	if raw, err := MarshalBootstrap(Context{}, key); err != ErrRefused || raw != nil {
		t.Fatal("serialized invalid context")
	}
	if _, err := key.Take(); err != ErrRefused {
		t.Fatal("failed bootstrap left key available")
	}
}

const childMode = "ATANIQ_TEST_DELIVERY_WIRE_CHILD"

// Only the measurement is synthetic. The independent report goes to stdout
// before the inherited endpoint receives the bootstrap and request.
func TestDeliveryWireChild(t *testing.T) {
	mode := os.Getenv(childMode)
	if mode == "" {
		return
	}
	peer := os.NewFile(3, "measurement")
	defer peer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	s := fixture(t)
	if _, err := os.Stdout.Write(s.line); err != nil {
		t.Fatal(err)
	}
	line := s.line
	if mode == "altered" {
		line = bytes.Replace(line, []byte("test detail"), []byte("changed"), 1)
	}
	calls := 0
	err := serve(ctx, peer, line, func(id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) (delivery.Evidence, error) {
		calls++
		if id != s.e.Identity || !reflect.DeepEqual(b, s.b) || !reflect.DeepEqual(e, s.e) {
			t.Fatal("wrong measurement inputs")
		}
		if mode == "cancel" {
			cancel()
		}
		return counts(), nil
	})
	if _, statErr := peer.Stat(); statErr == nil {
		t.Fatal("peer still open")
	}
	switch mode {
	case "bad request":
		if err != evidencelink.ErrLink || calls != 0 {
			t.Fatal("unauthenticated request reached measurement or succeeded", err)
		}
	case "cancel":
		if err != context.Canceled || calls != 1 {
			t.Fatal("expected cancellation during measurement", err)
		}
	case "success", "altered":
		if err != nil || calls != 1 {
			t.Fatal("expected one authenticated measurement", err)
		}
	default:
		t.Fatal("unknown scenario")
	}
}

func TestDeliveryWireProcess(t *testing.T) {
	for _, mode := range []string{"success", "bad request", "altered", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			s := fixture(t)
			h, request, key := s.issue(t)
			bootstrap, err := MarshalBootstrap(s.c, key)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(bootstrap)
			if mode == "bad request" {
				request[len(request)-1] ^= 1
			}
			link, peer, err := evidencelink.New()
			if err != nil {
				t.Fatal(err)
			}
			defer link.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDeliveryWireChild$")
			cmd.Env = []string{childMode + "=" + mode}
			cmd.ExtraFiles = []*os.File{peer}
			cmd.Stderr = os.Stderr
			report, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := cmd.Wait(); err != nil {
					t.Error(err)
				}
			}()
			line := make([]byte, len(s.line))
			if _, err := io.ReadFull(report, line); err != nil || !bytes.Equal(line, s.line) {
				cancel()
				t.Fatal("missing independent report", err)
			}
			r, err := link.Exchange(ctx, bootstrap, request)
			if mode == "bad request" || mode == "cancel" {
				if err != evidencelink.ErrLink || r.Reply != nil || r.ProbeLine != nil {
					t.Fatal("expected link failure without evidence", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := h.Verify(r.Reply, line)
			if mode == "altered" {
				if bytes.Equal(r.ProbeLine, line) || err != ErrRefused || got != (delivery.Evidence{}) {
					t.Fatal("expected refusal of a reply bound to an altered report")
				}
				return
			}
			if !bytes.Equal(r.ProbeLine, line) || err != nil || got != counts() {
				t.Fatal("expected authenticated original report and counts", err)
			}
			if _, err := h.Verify(r.Reply, line); err != ErrRefused {
				t.Fatal("accepted replay")
			}
		})
	}
}
