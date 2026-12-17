package launchcommit

import (
	"bytes"
	"sync"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/managedprovision"
)

type matchInputs struct {
	binding           wire.LaunchBinding
	approval, profile string
	projection        []byte
	want              wire.LaunchRequirements
}

func (x trial) matchInputs(t *testing.T) matchInputs {
	t.Helper()
	body, _, err := managedprovision.DecodeCommitted(x.c.Wrapper, x.f.ApprovedSHA256)
	if err != nil {
		t.Fatal(err)
	}
	return matchInputs{x.f.Binding, x.f.ApprovedSHA256, x.f.SandboxProfileDigest, body, x.derived.Want}
}

func (m matchInputs) matches(h *DeliveryExchange) bool {
	return h.Matches(m.binding, m.approval, m.projection, m.profile, m.want)
}

func TestDeliveryMatches(t *testing.T) {
	x := newTrial(t)
	m := x.matchInputs(t)
	s := prepared(t, x)
	h := &DeliveryExchange{state: s}
	alias := *h
	clear(x.secret)
	clear(x.c.Wrapper)
	clear(x.c.Manifest)
	clear(x.c.Payload)
	// Matching must work without access to either one-shot buffer.
	clear(s.bootstrap)
	clear(s.request)
	if m.matches(nil) || m.matches(&DeliveryExchange{}) || !m.matches(h) || !m.matches(&alias) {
		t.Fatal("matching requires only a verified, unused snapshot")
	}
	for name, change := range map[string]func(*matchInputs){
		"store":           func(v *matchInputs) { v.binding.Holder.Store = "other-store" },
		"epoch":           func(v *matchInputs) { v.binding.Epoch++ },
		"home":            func(v *matchInputs) { v.binding.Home = sum([]byte("other home")) },
		"invalid binding": func(v *matchInputs) { v.binding.BindingID = "" },
		"wrapper":         func(v *matchInputs) { v.approval = sum(v.projection) },
		"projection": func(v *matchInputs) {
			v.projection = bytes.Replace(v.projection, []byte("sample budget"), []byte("other budget"), 1)
		},
		"LF":          func(v *matchInputs) { v.projection = bytes.TrimSuffix(v.projection, []byte("\n")) },
		"profile":     func(v *matchInputs) { v.profile = x.f.RequestedDigest },
		"spec":        func(v *matchInputs) { v.want.SpecDigest = v.profile },
		"build":       func(v *matchInputs) { v.want.Build.Revision += "2" },
		"modified":    func(v *matchInputs) { v.want.Build.Modified = true },
		"pack":        func(v *matchInputs) { v.want.Pack.Name += "2" },
		"declaration": func(v *matchInputs) { v.want.Pack.DeclarationDigest = v.profile },
		"hook":        func(v *matchInputs) { v.want.HookFrame = 0 },
		"session":     func(v *matchInputs) { v.want.Session = false },
	} {
		t.Run(name, func(t *testing.T) {
			other := m
			change(&other)
			if other.matches(&alias) || !m.matches(h) {
				t.Fatal("mismatch accepted or consumed the attempt")
			}
		})
	}
	alias.Close()
	if m.matches(h) || m.matches(&alias) {
		t.Fatal("closed exchange matched")
	}
}

func TestDeliveryInvalidLineConsumes(t *testing.T) {
	for _, mode := range []string{"empty", "profile", "failed", "unchecked", "CRLF", "space", "missing LF"} {
		t.Run(mode, func(t *testing.T) {
			x := newTrial(t)
			m := x.matchInputs(t)
			s := prepared(t, x)
			h := DeliveryExchange{state: s}
			alias := h
			// No link is installed. Reaching transport would give ErrLink.
			got, err := h.Exchange(t.Context(), processReport(mode))
			if err != deliverywire.ErrRefused || got != (delivery.Evidence{}) || m.matches(&alias) ||
				!s.used.Load() || !bytes.Equal(s.bootstrap, make([]byte, len(s.bootstrap))) ||
				!bytes.Equal(s.request, make([]byte, len(s.request))) {
				t.Fatal("invalid report did not spend and erase the attempt before transport", err)
			}
			if _, err := alias.Exchange(t.Context(), probeReport("original")); err != deliverywire.ErrRefused {
				t.Fatal("copy retried invalid attempt", err)
			}
		})
	}
}

func TestDeliveryMatchesConcurrent(t *testing.T) {
	x := newTrial(t)
	m := x.matchInputs(t)
	h := DeliveryExchange{state: prepared(t, x)}
	var readers sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		alias := h
		readers.Go(func() {
			<-start
			if !m.matches(&alias) {
				t.Error("another observer reserved the exchange")
			}
		})
	}
	close(start)
	readers.Wait()

	// Race readers against consumption and buffer erasure without a socket.
	alias := h
	for range 8 {
		readers.Go(func() { m.matches(&alias) })
	}
	if _, err := h.Exchange(t.Context(), nil); err != deliverywire.ErrRefused {
		t.Error("invalid line reached transport", err)
	}
	readers.Wait()
	if !h.state.used.Load() || m.matches(&alias) {
		t.Fatal("matching restored a consumed exchange")
	}
}
