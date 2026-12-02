package launchrec_test

import (
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
)

func init() {
	launchRecord("HeaderCodec", func(t *testing.T) {
		h := fxHeader(t)
		line, err := launchrec.EncodeHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if line[len(line)-1] != '\n' || strings.Count(string(line), "\n") != 1 {
			t.Fatal("a header line has exactly one LF, at its end")
		}
		got, err := launchrec.DecodeHeader(line)
		if err != nil || got != h {
			t.Fatalf("the header does not round trip: %+v, %v", got, err)
		}
		// Each member's rule.
		for name, change := range map[string]func(*launchrec.Header){
			"authority":   func(h *launchrec.Header) { h.Authority = h.Authority[:63] },
			"format":      func(h *launchrec.Header) { h.Format = "other" },
			"incarnation": func(h *launchrec.Header) { h.Incarnation = strings.ToUpper(h.Incarnation) + "" },
			"key_id":      func(h *launchrec.Header) { h.KeyID = "SHA256:short" },
			"ledger_id":   func(h *launchrec.Header) { h.LedgerID = h.LedgerID + "0" },
			"log_id":      func(h *launchrec.Header) { h.LogID = "" },
			"schema":      func(h *launchrec.Header) { h.Schema = 2 },
			"store":       func(h *launchrec.Header) { h.Store = "" },
		} {
			c := h
			change(&c)
			if name == "incarnation" {
				c.Incarnation = c.Incarnation[:31] + "G"
			}
			_, err := launchrec.EncodeHeader(c)
			refused(t, err, launchrec.ReasonMalformed, name)
		}
		for _, store := range []string{"a\x00b", "tab\there", "café", strings.Repeat("s", 163)} {
			c := h
			c.Store = store
			_, err := launchrec.EncodeHeader(c)
			refused(t, err, launchrec.ReasonMalformed, "store")
		}
		c := h
		c.Store = " a store with spaces and ~ "
		if _, err := launchrec.EncodeHeader(c); err != nil {
			t.Errorf("printable ASCII with spaces is refused: %v", err)
		}
		// The header names the ledger it serves.
		l := fxLedgerHeader(t)
		if err := h.MatchLedger(l); err != nil {
			t.Fatal(err)
		}
		for name, change := range map[string]func(*launchrec.Header){
			"authority":   func(h *launchrec.Header) { h.Authority = strings.Repeat("11", 32) },
			"store":       func(h *launchrec.Header) { h.Store = "another-store" },
			"incarnation": func(h *launchrec.Header) { h.Incarnation = strings.Repeat("11", 16) },
			"ledger_id":   func(h *launchrec.Header) { h.LedgerID = strings.Repeat("11", 16) },
			"key_id":      func(h *launchrec.Header) { h.KeyID = fxSessionKeyID() },
		} {
			c := h
			change(&c)
			err := c.MatchLedger(l)
			refused(t, err, launchrec.ReasonForeignLedger, name)
			if !errors.Is(err, launchrec.ErrForeignLedger) || errors.Is(err, launchrec.ErrCorrupt) {
				t.Errorf("%s: the sentinels do not match: %v", name, err)
			}
		}
		// The log_id is the log's own: it is not part of the ledger's header.
		c = h
		c.LogID = strings.Repeat("11", 16)
		if err := c.MatchLedger(l); err != nil {
			t.Errorf("the log_id must not matter to the ledger: %v", err)
		}
		// HeaderHash covers the line without its LF and has no domain.
		if launchrec.HeaderHash(line) != launchrec.HeaderHash(line[:len(line)-1]) {
			t.Error("HeaderHash depends on the LF")
		}
		if launchrec.HeaderHash(line) == launchrec.ChainHash(line) {
			t.Error("the header hash has the chain domain")
		}
		if launchrec.ChainHash(line) != launchrec.ChainHash(line[:len(line)-1]) {
			t.Error("ChainHash depends on the LF")
		}
	})
}
