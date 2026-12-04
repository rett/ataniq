package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"ataniq/internal/clientapi"
	"ataniq/internal/consoleclient"
	"ataniq/internal/terminalconsole"
)

// The daemon's dev launch member reaches the band and the badge.

const bandWords = "acorn almond anchor anvil apple arrow aspen atlas"

var bandNotAfter = time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC)

// bandMember is a made-up member as the client hands it over.
func bandMember() *clientapi.DevLaunch {
	return &clientapi.DevLaunch{
		WaiverSHA256: strings.Repeat("89abcdef01234567", 4),
		Words:        bandWords,
		NotAfter:     bandNotAfter,
		Epoch:        3,
		Projects:     []string{"alpha", "beta"},
	}
}

func wantBand() terminalconsole.DevBand {
	return terminalconsole.DevBand{Words: bandWords, NotAfter: bandNotAfter}
}

// firstRow is row 0 of the model's view, without its styles.
func firstRow(m *terminalconsole.Model) string {
	first, _, _ := strings.Cut(ansi.Strip(m.View().Content), "\n")
	return first
}

func TestDevLaunchConsole(t *testing.T) {
	t.Run("DaemonProjectionCarriesBand", func(t *testing.T) {
		v := sampleView()
		v.DevBand = bandMember()
		p := daemonProjection(consoleclient.Result{State: consoleclient.StateOK, View: v})
		if p.DevBand == nil || *p.DevBand != wantBand() {
			t.Fatalf("DevBand = %+v, want %+v", p.DevBand, wantBand())
		}
		if p := daemonProjection(consoleclient.Result{State: consoleclient.StateOK, View: sampleView()}); p.DevBand != nil {
			t.Fatalf("a view without the member gave %+v", p.DevBand)
		}
		if p := daemonProjection(consoleclient.Result{State: consoleclient.StateNoDaemon, Text: "no daemon"}); p.DevBand != nil {
			t.Fatalf("a result without a view gave %+v", p.DevBand)
		}
	})

	t.Run("LeadsAdapterCarriesBand", func(t *testing.T) {
		f := &fakeLeads{list: consoleclient.LeadListing{MaxRunning: 2, Leads: []consoleclient.LeadRow{aLead()}, DevBand: bandMember()}}
		a := newLeadsAdapter(f, true)
		out, err := a.List()
		if err != nil || out.DevBand == nil || *out.DevBand != wantBand() {
			t.Fatalf("listing band %+v, %v", out.DevBand, err)
		}
		f.list.DevBand = nil
		if out, err := a.List(); err != nil || out.DevBand != nil {
			t.Fatalf("a listing without the member: %+v, %v", out.DevBand, err)
		}
	})

	t.Run("AttachConsoleCarriesBand", func(t *testing.T) {
		cfg, _, _ := parse([]string{"--daemon", t.TempDir(), "--scratch-writer"}, &bytes.Buffer{})
		band := wantBand()
		req := terminalconsole.AttachRequest{Role: "r", Epoch: 2, Writer: true, Folder: "/run/lead-alpha", TicketFile: "/run/lead-alpha/ticket", DevBand: &band}
		got, err := terminalAttachConfig(cfg, req, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got.options.DevBand == nil || *got.options.DevBand != band || got.options.DevBand == req.DevBand {
			t.Fatalf("options.DevBand = %+v, want a copy of %+v", got.options.DevBand, band)
		}
		got.options.Now = func() time.Time { return time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC) }
		m := attachModel(got)
		defer m.Close()
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		if row := firstRow(m); !strings.HasPrefix(row, "DEV LAUNCH · waiver "+bandWords) {
			t.Fatalf("row 0 of the attach console: %q", row)
		}
		req.DevBand = nil
		if got, err := terminalAttachConfig(cfg, req, nil); err != nil || got.options.DevBand != nil {
			t.Fatalf("an attach without a band: %+v, %v", got.options.DevBand, err)
		}
	})

	t.Run("LoopCarriesBand", func(t *testing.T) {
		l := newLoopRig(t)
		l.rig.cfg.options.Refresh = time.Hour
		v := sampleView()
		v.DevBand = bandMember()
		l.rig.read = func(context.Context, string) consoleclient.Result {
			return consoleclient.Result{State: consoleclient.StateOK, View: v}
		}
		var second string
		l.scripts = []func(d *viewDriver){
			func(d *viewDriver) {
				d.until("the band", func(view string) bool { return strings.HasPrefix(view, "DEV LAUNCH") })
				// The daemon goes away while the owner attaches.
				l.rig.read = func(context.Context, string) consoleclient.Result {
					return consoleclient.Result{State: consoleclient.StateNoDaemon, Text: "no daemon"}
				}
				d.send(tea.KeyPressMsg{Code: 'L', Text: "L"})
				listShown(d)
				d.send(tea.KeyPressMsg{Code: 'w', Text: "w"})
				attachRequested(d)
			},
			func(d *viewDriver) {
				// Before the console has read anything it shows the band of the
				// one that ended.
				second = firstRow(d.m)
				quitLeads(d)
			},
		}
		if code := l.loop(); code != 0 {
			t.Fatalf("exit %d: %s", code, l.errout.String())
		}
		if !strings.HasPrefix(second, "DEV LAUNCH · waiver "+bandWords) {
			t.Fatalf("row 0 of the next console: %q", second)
		}
		if len(l.attached) != 1 || l.attached[0].DevBand != nil {
			// The leads listing of the fake carries no member: the attach has none.
			t.Fatalf("attached %+v", l.attached)
		}
	})
}
