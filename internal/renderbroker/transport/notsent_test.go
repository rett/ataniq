package transport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// TestRefusalsBeforeTheSendAreNotSent: every refusal the transport makes
// before the first byte of the request is written wraps rbstate.ErrNotSent,
// and the missing key wraps rbstate.ErrNoKey too, so the core can refuse
// and release instead of booking the request as possibly sent. None of them
// reaches the provider.
func TestRefusalsBeforeTheSendAreNotSent(t *testing.T) {
	submit := submitTo("https://" + apiHost + "/v1/flux")
	for _, tc := range []struct {
		name string
		edit func(*Options, *hooks)
		req  func() rbstate.Request
		want error
	}{
		{name: "a request the transport does not send", req: func() rbstate.Request {
			r := submit
			r.Method = http.MethodPut
			return r
		}, want: ErrRequestRefused},
		{name: "a host not pinned", req: func() rbstate.Request {
			return submitTo("https://" + notPinned + "/v1/flux")
		}, want: ErrHostNotPinned},
		{name: "no key under the label", req: func() rbstate.Request {
			r := submit
			r.KeyLabel = "other"
			return r
		}, want: ErrNoCredential},
		{name: "the resolver down", edit: func(_ *Options, h *hooks) {
			h.resolverSocket = filepath.Join(t.TempDir(), "absent.sock")
		}, want: ErrResolver},
		{name: "an address refused", edit: func(_ *Options, h *hooks) { h.global = globalUnicast }, want: ErrAddressRefused},
		{name: "an own address", edit: func(_ *Options, h *hooks) {
			h.ownAddrs = func() ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil }
		}, want: ErrOwnAddress},
		{name: "the dial refused by Control", edit: func(_ *Options, h *hooks) {
			// The address passes the check before the dial and is this
			// host's own by the time the socket connects: Control alone
			// refuses it.
			var reads atomic.Int32
			h.ownAddrs = func() ([]netip.Addr, error) {
				if reads.Add(1) == 1 {
					return nil, nil
				}
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
			}
		}, want: ErrOwnAddress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newProvider(t, ok)
			r := newRig(t, p, tc.edit)
			req := submit
			if tc.req != nil {
				req = tc.req()
			}
			_, err := r.t.Send(req)
			if !errors.Is(err, tc.want) || !errors.Is(err, rbstate.ErrNotSent) {
				t.Fatalf("got %v, want %v, which wraps rbstate.ErrNotSent", err, tc.want)
			}
			if noKey := errors.Is(err, rbstate.ErrNoKey); noKey != (tc.want == ErrNoCredential) {
				t.Fatalf("%v wraps rbstate.ErrNoKey: %v", err, noKey)
			}
			if n := p.connections(); n != 0 {
				t.Errorf("connections %d", n)
			}
		})
	}
}

// TestFailureAfterTheSendIsPossiblySent: a connection the provider drops
// after it read the request is not a refusal before the send.
func TestFailureAfterTheSendIsPossiblySent(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, _ *http.Request) {
		if c, _, err := w.(http.Hijacker).Hijack(); err == nil {
			c.Close()
		}
	})
	r := newRig(t, p, nil)
	_, err := r.t.Send(submitTo("https://" + apiHost + "/v1/flux"))
	if err == nil || errors.Is(err, rbstate.ErrNotSent) {
		t.Fatalf("got %v, want a possibly-sent failure", err)
	}
	if n := len(p.seen()); n != 1 {
		t.Errorf("requests %d, want 1", n)
	}
}

// checkedKeys are credentials that check a label without handing the key
// out, as the credentials store does.
type checkedKeys struct {
	keys
	checked []string
}

func (c *checkedKeys) Check(label string) error {
	c.checked = append(c.checked, label)
	if _, ok := c.keys[label]; !ok {
		return errors.New("no key")
	}
	return nil
}

func (c *checkedKeys) Key(string) (string, bool) {
	panic("HoldsKey read a key")
}

// TestHoldsKey: the transport tells the core whether a key is on file under
// a label, through the credentials' own check when they have one, so the
// key itself is not read.
func TestHoldsKey(t *testing.T) {
	p := newProvider(t, ok)
	var _ rbstate.KeyHolder = newRig(t, p, nil).t
	r := newRig(t, p, nil)
	for label, want := range map[string]bool{"bfl": true, "other": false, "": false} {
		if got := r.t.HoldsKey(label); got != want {
			t.Errorf("HoldsKey(%q) = %v", label, got)
		}
	}
	c := &checkedKeys{keys: keys{"bfl": key}}
	r = newRig(t, p, func(o *Options, _ *hooks) { o.Credentials = c })
	if !r.t.HoldsKey("bfl") || r.t.HoldsKey("other") || len(c.checked) != 2 {
		t.Errorf("checked %v", c.checked)
	}
}

func TestOwnAddressRefusalClassification(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.1")
	tr := Transport{h: hooks{global: func(netip.Addr) bool { return true }, ownAddrs: func() ([]netip.Addr, error) { return []netip.Addr{a}, nil }}}
	precheck := tr.destination(a)
	hook := tr.control("tcp4", netip.AddrPortFrom(a, 443).String(), nil)
	if !errors.Is(precheck, ErrOwnAddress) || !errors.Is(precheck, rbstate.ErrTransportRefused) || !errors.Is(hook, ErrOwnAddress) || !errors.Is(hook, rbstate.ErrTransportRefused) {
		t.Fatalf("precheck %v, control %v", precheck, hook)
	}
}
func TestMultiAddressSubmitRefusal(t *testing.T) {
	addrs := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}
	for _, tc := range []struct {
		name   string
		errors []error
		code   rbrecord.Code
	}{
		{"first hook refuses", []error{ErrOwnAddress}, rbrecord.TransportRefused},
		{"first dial left host, second hook refuses", []error{syscall.ECONNREFUSED, ErrOwnAddress}, rbrecord.ProviderNoAnswer},
		{"both dials left host", []error{syscall.ECONNREFUSED, syscall.ECONNREFUSED}, rbrecord.ProviderNoAnswer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := dialAddresses(t.Context(), addrs, 443, func(_ context.Context, _, address string) (net.Conn, error) {
				if calls >= len(tc.errors) || address != netip.AddrPortFrom(addrs[calls], 443).String() {
					t.Fatalf("unexpected dial %d to %s", calls, address)
				}
				calls++
				return nil, tc.errors[calls-1]
			})
			o, _ := rbstate.JudgeSubmit(rbstate.Response{}, err, rbstate.Exchange{}, nil)
			if calls != len(tc.errors) || o.Code != tc.code || errors.Is(err, rbstate.ErrNotSent) != (tc.code == rbrecord.TransportRefused) {
				t.Fatalf("%d calls, %v: got %s, want %s", calls, err, o.Code, tc.code)
			}
		})
	}
}
