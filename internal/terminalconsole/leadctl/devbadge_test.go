package leadctl

import (
	"image/color"
	"strings"
	"testing"
	"time"
)

// The DEV badge: while the daemon is in the dev launch mode, every lead of
// the table is marked and the head names the waiver's first two words.

const badgeWords = "acorn almond anchor anvil apple arrow aspen atlas"

var badgeWarn = color.RGBA{R: 0xd0, G: 0x80, B: 0x10, A: 0xff}

func badgeBand() *DevBand {
	return &DevBand{Words: badgeWords, NotAfter: time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)}
}

// threeLeads is a backend whose listing has three running leads of four.
func threeLeads(t *testing.T, band *DevBand) *fakeBackend {
	b := newBackend(t)
	b.listing = Listing{MaxRunning: 4, Running: 3,
		Leads: []Lead{aRunning("alpha"), aRunning("beta"), aRunning("gamma")}, DevBand: band}
	return b
}

func badgeRig(t *testing.T, b *fakeBackend, w, h int) *rig {
	t.Helper()
	r := newRig(t, b, w, h)
	r.m.o.Colors.Warn = badgeWarn
	return r
}

// tableRowsOf returns the drawn rows of the table, the rows after the header.
func tableRowsOf(r *rig, n int) []string {
	return r.rows()[4 : 4+n]
}

func TestDevLaunchBanner(t *testing.T) {
	t.Run("BadgeOnEveryLead", func(t *testing.T) {
		r := badgeRig(t, threeLeads(t, badgeBand()), 140, 30)
		rows := r.rows()
		if rows[0] != " LEAD CONTROL  DEV acorn almond  3 running of 4" {
			t.Fatalf("head %q", rows[0])
		}
		if !strings.HasPrefix(rows[3], "       KEY") {
			t.Fatalf("the column header did not move by the badge: %q", rows[3])
		}
		buf := r.draw()
		for i, key := range []string{"alpha", "beta", "gamma"} {
			row := rows[4+i]
			if !strings.HasPrefix(row[3:], "DEV "+key) {
				t.Fatalf("row %d %q does not start with the badge before %s", i, row, key)
			}
			if strings.Index(rows[3], "STATE") != strings.Index(row, "ready") {
				t.Fatalf("the state is not under its name:\n%s\n%s", rows[3], row)
			}
			for x := 3; x < 6; x++ {
				if c := buf.CellAt(x, 4+i); c == nil || c.Style.Fg != color.Color(badgeWarn) {
					t.Fatalf("row %d cell %d of the badge is not in the warn colour: %+v", i, x, c)
				}
			}
		}
		// The badge of the head is in the warn colour too.
		for x := 15; x < 18; x++ {
			if c := buf.CellAt(x, 0); c == nil || c.Content != string("DEV"[x-15]) || c.Style.Fg != color.Color(badgeWarn) {
				t.Fatalf("head cell %d: %+v", x, c)
			}
		}
	})

	t.Run("NoBadgeWithout", func(t *testing.T) {
		r := badgeRig(t, threeLeads(t, nil), 140, 30)
		rows := r.rows()
		if rows[0] != " LEAD CONTROL  3 running of 4" {
			t.Fatalf("head %q", rows[0])
		}
		if !strings.HasPrefix(rows[3], "   KEY") {
			t.Fatalf("column header %q", rows[3])
		}
		for i, key := range []string{"alpha", "beta", "gamma"} {
			if !strings.HasPrefix(rows[4+i][3:], key) {
				t.Fatalf("row %d %q: the key does not start at column 3", i, rows[4+i])
			}
		}
		r.notSeen("DEV")
	})

	t.Run("BadgeKeptOnListError", func(t *testing.T) {
		b := threeLeads(t, badgeBand())
		r := badgeRig(t, b, 140, 30)
		b.listErr = errLost
		r.key("r")
		r.seen("the list could not be read")
		for i, row := range tableRowsOf(r, 3) {
			if !strings.HasPrefix(row[3:], "DEV ") {
				t.Fatalf("kept row %d lost its badge: %q", i, row)
			}
		}
		if !strings.Contains(r.rows()[0], "DEV acorn almond") {
			t.Fatalf("head %q", r.rows()[0])
		}
		b.listErr = nil
		b.listing.DevBand = nil
		r.key("r")
		r.notSeen("DEV")
	})

	t.Run("AttachCarriesBand", func(t *testing.T) {
		ticket := func(call) (Receipt, error) {
			return Receipt{CommandID: "t1", Op: OpTicket, Status: Done, Epoch: 3, Folder: "/run/x/attach", TicketFile: "/run/x/ticket"}, nil
		}
		for _, band := range []*DevBand{badgeBand(), nil} {
			b := threeLeads(t, band)
			b.answer = ticket
			r := badgeRig(t, b, 150, 30)
			r.key("j")
			r.key("w")
			if len(r.actions) != 1 || r.actions[0].Kind != Attach {
				t.Fatalf("actions %+v", r.actions)
			}
			got := r.actions[0].Attach.DevBand
			switch {
			case band == nil && got != nil:
				t.Fatalf("an attach without a band carries %+v", got)
			case band != nil && (got == nil || *got != *band):
				t.Fatalf("attach band %+v, want %+v", got, band)
			case band != nil && got == r.m.band:
				t.Fatal("the attach shares the view's band, want a copy")
			}
		}
	})

	t.Run("UnreadableWords", func(t *testing.T) {
		for _, words := range []string{
			"Acorn almond anchor anvil apple arrow aspen atlas",
			"acorn almond anchor anvil apple arrow aspen",
			"acorn\x1b[2J almond anchor anvil apple arrow aspen atlas",
			"",
		} {
			band := badgeBand()
			band.Words = words
			r := badgeRig(t, threeLeads(t, band), 140, 30)
			rows := r.rows()
			if rows[0] != " LEAD CONTROL  DEV words unreadable  3 running of 4" {
				t.Fatalf("%q: head %q", words, rows[0])
			}
			for i, row := range rows[4:7] {
				if !strings.HasPrefix(row[3:], "DEV ") {
					t.Fatalf("%q: row %d %q has no badge", words, i, row)
				}
			}
			r.notSeen("acorn", "Acorn")
		}
	})

	t.Run("NarrowKeepsBadge", func(t *testing.T) {
		r := badgeRig(t, threeLeads(t, badgeBand()), 12, 30)
		for i, row := range tableRowsOf(r, 3) {
			if !strings.HasPrefix(row[3:], "DEV") {
				t.Fatalf("row %d %q at 12 columns", i, row)
			}
		}
	})
}
