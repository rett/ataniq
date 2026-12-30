package launcher

import (
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
)

// A workload refused for the host's own addresses leaves its fixed reason in
// the journal, in one line that names no address and holds nothing of the
// reader's error. Nothing is sent, and the same launch can start later.
func TestHostAddressRefusalIsJournaled(t *testing.T) {
	const planted = "planted-text"
	good := netip.MustParseAddr("203.0.113.7")
	for _, c := range []struct {
		name string
		// addrs is what the host answers. Nil is no reader at all.
		addrs func() ([]netip.Addr, error)
		why   string
	}{
		{"a reader error", func() ([]netip.Addr, error) {
			return []netip.Addr{good}, errors.New(planted + "\n" + good.String())
		}, "the host's addresses cannot be read"},
		{"no reader", nil, "the host's addresses cannot be read"},
		{"no address", hostAddrs(), "the host names no address"},
		{"an address that does not parse", func() ([]netip.Addr, error) {
			return []netip.Addr{good, {}}, nil
		}, "an address of the host does not parse"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			if got := rg.journal.String(); got != "" {
				t.Fatalf("the holder's start wrote %q", got)
			}
			reader := rg.srv.cfg.HostAddrs
			if c.addrs == nil {
				rg.srv.cfg.HostAddrs = nil
			} else {
				rg.setAddrs(c.addrs)
			}
			before, kinds := rg.snap(), rg.recordKinds()

			ok, ref := rg.startWorkload(l.line)
			rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
			if ref.Detail != c.why {
				t.Errorf("detail %q, want %q", ref.Detail, c.why)
			}
			line := "ataniq-launcher: start refused: unit " + l.workload + ": " + c.why + "\n"
			if got := rg.journal.String(); got != line {
				t.Errorf("journal %q, want %q", got, line)
			}
			for _, text := range []string{ref.Detail, rg.journal.String()} {
				if strings.Contains(text, good.String()) || strings.Contains(text, planted) {
					t.Errorf("%q holds an address of the host or the reader's error", text)
				}
			}
			if got := rg.snap(); got != before {
				t.Errorf("starts and records %+v, were %+v", got, before)
			}
			if got := rg.recordKinds(); !reflect.DeepEqual(got, kinds) {
				t.Errorf("records %q, were %q", got, kinds)
			}
			if g := rg.goFiles(); len(g) != 0 {
				t.Errorf("go-files %v", g)
			}
			if got := rg.proofCalls(); len(got) != 0 {
				t.Errorf("a refused start was proven: %+v", got)
			}

			rg.srv.cfg.HostAddrs = reader
			rg.setAddrs(hostAddrs(tHostAddr))
			rg.mustOK(rg.startWorkload(l.line))
			rg.mustBeSent(l.workload)
			if got, want := rg.journal.String(), line+provenLine(l.workload, 0); got != want {
				t.Errorf("the journal after the later start\n got  %q\n want %q", got, want)
			}
		})
	}
}
