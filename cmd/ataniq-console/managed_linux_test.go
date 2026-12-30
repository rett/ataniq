package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"ataniq/internal/clientapi"
	"ataniq/internal/consoleclient"
	"ataniq/internal/terminalconsole"
	"ataniq/internal/terminalconsole/leadctl"
)

// These tests serve fake managed homes with the client protocol's own server
// over net.Pipe, and read them through consoleclient.ReadManaged: no socket.

// fakeHome is a managed home with a fixed directory whose every lead lists
// leadOps.
type fakeHome struct {
	authority string
	rows      []clientapi.DirectoryRow
	leadOps   []string
}

func (f *fakeHome) addLead(project, display string, epoch uint64) {
	id := clientapi.DirectoryTarget{Authority: f.authority, ProjectID: project, LeadRole: project + "/lead",
		Generation: 1, BindingID: "bind-" + project}
	row := clientapi.DirectoryRow{DirectoryTarget: id, Target: id.ID(), DisplayName: display}
	if epoch > 0 {
		// A made-up intent: the console compares the launch, it never reads it.
		row.Launch = &clientapi.DirectoryLaunch{Epoch: epoch, Intent: "5eed0f1a5eed0f1a5eed0f1a5eed0f1a"}
	}
	f.rows = append(f.rows, row)
}

func (f *fakeHome) dir() string {
	h := sha256.New()
	json.NewEncoder(h).Encode(f.rows)
	return "directory/" + f.authority + "/" + hex.EncodeToString(h.Sum(nil))
}

func (f *fakeHome) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	caps := clientapi.TargetCapabilities{f.dir(): {clientapi.OpDirectoryList}}
	for _, r := range f.rows {
		caps[r.Target] = slices.Clone(f.leadOps)
	}
	return caps, nil
}

func (f *fakeHome) HandleManaged(_ context.Context, target, op string, _ json.RawMessage) (any, *clientapi.ErrorBody) {
	if op != clientapi.OpDirectoryList || target != f.dir() {
		return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "no"}
	}
	return clientapi.DirectoryListResult{Rows: slices.Clone(f.rows)}, nil
}

// wireOp is one operation the console wrote, and the home it wrote it to.
type wireOp struct {
	home string
	op   string
}

// requestLog records the operation of every line the console writes, with
// the home of the connection, in the order of the writes over all homes.
type requestLog struct {
	mu  sync.Mutex
	ops []wireOp
}

func (w *requestLog) seen() []wireOp {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.ops)
}

type recordingConn struct {
	net.Conn
	home string
	w    *requestLog
}

func (c recordingConn) Write(b []byte) (int, error) {
	c.w.mu.Lock()
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var r clientapi.Request
		if json.Unmarshal([]byte(line), &r) == nil {
			c.w.ops = append(c.w.ops, wireOp{home: c.home, op: r.Op})
		}
	}
	c.w.mu.Unlock()
	return c.Conn.Write(b)
}

// judgeManagedOps judges the operations the desk sent over all its reads. The
// console does not promise that every hello is followed by a directory
// request: readManagedOnce (internal/consoleclient/managed.go) ends a round
// after a hello that fails or times out, so a lone hello is allowed, and under
// load it happens. What it promises is that a directory request to a home only
// ever follows a hello to that home. So every op is a hello or a directory
// list, for each home at no prefix are there more directory lists than
// hellos, and at least one directory list was sent over all.
func judgeManagedOps(ops []wireOp) error {
	hellos, lists := map[string]int{}, map[string]int{}
	total := 0
	for _, o := range ops {
		switch o.op {
		case clientapi.OpHello:
			hellos[o.home]++
		case clientapi.OpDirectoryList:
			lists[o.home]++
			total++
			if lists[o.home] > hellos[o.home] {
				return fmt.Errorf("a directory request to %s came with no hello to it before: %v", o.home, ops)
			}
		default:
			return fmt.Errorf("the desk sent %q to %s", o.op, o.home)
		}
	}
	if total == 0 {
		return fmt.Errorf("no directory request was sent: %v", ops)
	}
	return nil
}

// homes is a set of fake homes that can be taken down and brought back.
type homes struct {
	t     *testing.T
	wire  requestLog
	mu    sync.Mutex
	home  map[string]*fakeHome
	down  map[string]bool
	hung  map[string]bool
	reads int
}

func newHomes(t *testing.T, hs ...*fakeHome) *homes {
	h := &homes{t: t, home: map[string]*fakeHome{}, down: map[string]bool{}, hung: map[string]bool{}}
	for _, f := range hs {
		h.home[f.authority] = f
	}
	return h
}

func (h *homes) setDown(authority string, down bool) {
	h.mu.Lock()
	h.down[authority] = down
	h.mu.Unlock()
}

// setHung makes a home accept the connection and never read or answer.
func (h *homes) setHung(authority string, hung bool) {
	h.mu.Lock()
	h.hung[authority] = hung
	h.mu.Unlock()
}

// read is the readHome of the tests: a pipe to the home's server, read by
// consoleclient.ReadManaged. A home that is down answers nothing at all.
func (h *homes) read(ctx context.Context, authority string) consoleclient.Result {
	h.mu.Lock()
	f, down, hung := h.home[authority], h.down[authority], h.hung[authority]
	h.reads++
	h.mu.Unlock()
	client, peer := net.Pipe()
	if hung {
		// The peer never reads, so the client's first write never completes.
		defer client.Close()
		defer peer.Close()
		return consoleclient.ReadManaged(ctx, recordingConn{client, authority, &h.wire})
	}
	if down || f == nil {
		peer.Close()
		return consoleclient.ReadManaged(ctx, recordingConn{client, authority, &h.wire})
	}
	server := clientapi.NewManagedServer(f, clientapi.ManagedOptions{
		ResolvePrincipal: func(context.Context, net.Conn) (clientapi.Principal, error) {
			return clientapi.Principal{Issuer: "fixture", ClientID: "desk"}, nil
		},
	})
	done := make(chan struct{})
	go func() { defer close(done); server.ServeConn(ctx, peer) }()
	defer func() { client.Close(); <-done }()
	return consoleclient.ReadManaged(ctx, recordingConn{client, authority, &h.wire})
}

func (h *homes) readCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads
}

func (h *homes) reader(authorities ...string) *managedReader {
	r, err := newManagedReader(authorities, h.read)
	if err != nil {
		h.t.Fatal(err)
	}
	return r
}

func twoHomes() (*fakeHome, *fakeHome) {
	east, west := &fakeHome{authority: "east"}, &fakeHome{authority: "west"}
	east.addLead("alpha", "shared", 3)
	east.addLead("beta", "second", 0)
	west.addLead("alpha", "shared", 5)
	return east, west
}

func ctxFor(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// managedDriver runs the console of the managed view as the command line
// would, with a fast refresh.
func managedDriver(t *testing.T, r *managedReader, mutate func(*terminalconsole.Options)) *viewDriver {
	t.Helper()
	o := terminalconsole.Options{Theme: "dark", Refresh: 5 * time.Millisecond, Label: managedLabel, Leads: managedBackend{r}}
	if mutate != nil {
		mutate(&o)
	}
	d := newViewDriver(t, terminalconsole.NewWithOptions(managedSource{r}, o))
	d.send(tea.WindowSizeMsg{Width: 150, Height: 45})
	return d
}

// countingBackend counts the writing calls that reach it.
type countingBackend struct {
	managedBackend
	mu     sync.Mutex
	writes int
	lists  int
}

func (c *countingBackend) List() (leadctl.Listing, error) {
	c.mu.Lock()
	c.lists++
	c.mu.Unlock()
	return c.managedBackend.List()
}

func (c *countingBackend) write() {
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()
}

func (c *countingBackend) Define(r string) (leadctl.Receipt, error) {
	c.write()
	return c.managedBackend.Define(r)
}
func (c *countingBackend) Start(r string) (leadctl.Receipt, error) {
	c.write()
	return c.managedBackend.Start(r)
}
func (c *countingBackend) Stop(r string, e uint64) (leadctl.Receipt, error) {
	c.write()
	return c.managedBackend.Stop(r, e)
}
func (c *countingBackend) Ticket(r string, e uint64, w bool) (leadctl.Receipt, error) {
	c.write()
	return c.managedBackend.Ticket(r, e, w)
}
func (c *countingBackend) Send(r string, e uint64, id, body string) (leadctl.Receipt, error) {
	c.write()
	return c.managedBackend.Send(r, e, id, body)
}

func (c *countingBackend) counts() (writes, lists int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes, c.lists
}

func key(s string) tea.KeyPressMsg { return tea.KeyPressMsg{Code: []rune(s)[0], Text: s} }

func TestCF02(t *testing.T) {
	// The view of ReadManaged feeds the projection: rows of two homes with
	// equal display names stay two rows, each labelled by its home.
	t.Run("FeedsProjection", func(t *testing.T) {
		east, west := twoHomes()
		hs := newHomes(t, east, west)
		r := hs.reader("east", "west")
		p := managedProjection(r.Read(ctxFor(t)))
		if p.Problem != "" || p.Offline || len(p.OfflineHomes) != 0 || len(p.Projects) != 3 {
			t.Fatalf("%+v", p)
		}
		eastLabel, westLabel := p.Projects[0].HomeID, p.Projects[2].HomeID
		if len(eastLabel) != 8 || len(westLabel) != 8 || eastLabel == westLabel || p.Projects[1].HomeID != eastLabel {
			t.Fatalf("labels %q %q %q", eastLabel, p.Projects[1].HomeID, westLabel)
		}
		if eastLabel != consoleclient.HomeID("east")[:8] || p.Projects[0].Name != "shared" || p.Projects[2].Name != "shared" || p.Projects[0].ID == p.Projects[2].ID {
			t.Fatalf("%+v", p.Projects)
		}
		if l := p.Projects[0].Leads[0]; l.State != "unknown" || l.Epoch != 3 || l.Name != "alpha/lead" || l.Session.Authority != "None (read-only desk)" {
			t.Fatalf("%+v", l)
		}
		if l := p.Projects[1].Leads[0]; l.State != "unlaunched" || l.Epoch != 0 || !strings.Contains(l.Session.Binding, "never launched") {
			t.Fatalf("%+v", l)
		}
		facts := map[string]string{}
		for _, f := range p.Facts {
			facts[f.Name] = f.State
		}
		if facts["Home "+eastLabel] != "read" || facts["Home "+westLabel] != "read" {
			t.Fatalf("%+v", p.Facts)
		}
		// The console of the managed view reads the homes on its tick and
		// draws the label before each name, whatever the names are.
		d := managedDriver(t, hs.reader("east", "west"), nil)
		v := d.until("the rows of both homes", func(v string) bool {
			return strings.Contains(v, westLabel+" / shared") && strings.Contains(v, eastLabel+" / second")
		})
		for _, want := range []string{eastLabel + " / shared", managedLabel} {
			if !strings.Contains(v, want) {
				t.Fatalf("the view does not say %q:\n%s", want, v)
			}
		}
		// The leads view lists the same rows with the same labels.
		l, err := managedBackend{hs.reader("east", "west")}.List()
		if err != nil || len(l.Leads) != 3 || l.Leads[0].HomeID != eastLabel || l.Leads[2].HomeID != westLabel || l.Leads[0].Key != "shared" ||
			l.Leads[1].State != "unlaunched" || l.Leads[0].Offline || len(l.OfflineHomes) != 0 {
			t.Fatalf("%+v %v", l, err)
		}
	})

	t.Run("StaleRowsFromOfflineHomes", func(t *testing.T) {
		east, west := twoHomes()
		hs := newHomes(t, east, west)
		r := hs.reader("east", "west")
		eastLabel, westLabel := consoleclient.HomeID("east")[:8], consoleclient.HomeID("west")[:8]
		// The refresh period is the deadline of one refresh: long enough that a
		// reading of both homes is not cut off, whatever the load of the host.
		d := managedDriver(t, r, func(o *terminalconsole.Options) { o.Refresh = time.Second })
		d.until("both homes, fresh", func(v string) bool {
			return strings.Contains(v, westLabel+" / shared") && strings.Contains(v, eastLabel+" / shared") &&
				strings.Contains(v, eastLabel+" / second") && !strings.Contains(v, "[stale]") && !strings.Contains(v, "not reached")
		})
		hs.setDown("east", true)
		v := d.until("the east rows stale", func(v string) bool { return strings.Contains(v, "[stale] "+eastLabel+" / ") })
		if strings.Contains(v, "[stale] "+westLabel) {
			t.Fatalf("the home that answers is stale:\n%s", v)
		}
		snap := r.Read(ctxFor(t))
		p := managedProjection(snap)
		if !slices.Equal(p.OfflineHomes, []string{eastLabel}) || p.Offline || p.Problem != "" {
			t.Fatalf("%+v", p)
		}
		// The rows of the offline home are the last good read's, still there,
		// and the home says so with the words of the failed reading.
		if len(p.Projects) != 3 || !snap.View.Projects[0].Stale || snap.View.Projects[2].Stale {
			t.Fatalf("%+v", snap.View.Projects)
		}
		var fact string
		for _, f := range p.Facts {
			if f.Name == "Home "+eastLabel {
				fact = f.State
			}
		}
		if !strings.HasPrefix(fact, "offline, showing the last read: ") {
			t.Fatalf("fact %q", fact)
		}
		l, err := managedBackend{r}.List()
		if err != nil || !slices.Equal(l.OfflineHomes, []string{eastLabel}) || !l.Leads[0].Offline || !l.Leads[1].Offline || l.Leads[2].Offline {
			t.Fatalf("%+v %v", l, err)
		}
		// The home comes back: its rows are fresh again.
		hs.setDown("east", false)
		d.until("fresh again", func(v string) bool {
			return strings.Contains(v, eastLabel+" / shared") && !strings.Contains(v, "[stale]")
		})
		snap = r.Read(ctxFor(t))
		if p := managedProjection(snap); len(p.OfflineHomes) != 0 || snap.View.Projects[0].Stale || len(snap.Problems) != 0 {
			t.Fatalf("%+v", p)
		}
		// A home that never answers, after a good reading: its own deadline
		// passes, its rows are the last good ones marked stale, and the home
		// that answers is read fresh and is not held back.
		hung := newHomes(t, east, west)
		hr := hung.reader("east", "west")
		hr.homeTimeout = time.Second
		if snap := hr.Read(ctxFor(t)); len(snap.View.OfflineHomes) != 0 || len(snap.View.Projects) != 3 {
			t.Fatalf("%+v", snap.View)
		}
		west.addLead("gamma", "third", 7)
		hung.setHung("east", true)
		began := time.Now()
		snap = hr.Read(ctxFor(t))
		if took := time.Since(began); took > 5*time.Second {
			t.Fatalf("a hung home held the reading for %v", took)
		}
		p = managedProjection(snap)
		if !slices.Equal(p.OfflineHomes, []string{eastLabel}) || p.Offline || p.Problem != "" || len(p.Projects) != 4 ||
			!snap.View.Projects[0].Stale || !snap.View.Projects[1].Stale || snap.View.Projects[2].Stale || snap.View.Projects[3].Stale {
			t.Fatalf("%+v %+v", p, snap.View.Projects)
		}
		if _, ok := snap.Problems[consoleclient.HomeID("east")]; !ok || len(snap.Problems) != 1 {
			t.Fatalf("%+v", snap.Problems)
		}
		// The caller's own deadline (a refresh's, shorter than the home's own,
		// as the console's is) cuts the home off the same way, after a good
		// reading in which the home was fresh: the home turns offline with its
		// last rows stale, and the row the other home gained shows. Only a
		// cancel throws the reading away.
		dl := newHomes(t, east, west)
		dr := dl.reader("east", "west")
		dr.homeTimeout = time.Minute
		if good := dr.Read(ctxFor(t)); len(good.View.OfflineHomes) != 0 || len(good.View.Projects) != 4 || good.View.Projects[0].Stale {
			t.Fatalf("%+v", good.View)
		}
		west.addLead("delta", "fourth", 9)
		dl.setHung("east", true)
		// A second: far below the home's own minute, so the caller's deadline is
		// what cuts east off, and long enough for the home that answers to be read
		// whatever the load of the host.
		short, stop := context.WithTimeout(context.Background(), time.Second)
		snap = dr.Read(short)
		stop()
		if !slices.Equal(snap.View.OfflineHomes, []string{consoleclient.HomeID("east")}) || len(snap.View.Projects) != 5 ||
			!snap.View.Projects[0].Stale || !snap.View.Projects[1].Stale || snap.View.Projects[2].Stale || snap.View.Projects[4].Stale ||
			snap.View.Projects[4].Name != "fourth" {
			t.Fatalf("the refresh deadline froze the rows: %+v", snap.View)
		}
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		if again := dr.Read(cancelled); !slices.Equal(again.View.OfflineHomes, snap.View.OfflineHomes) || len(again.View.Projects) != 5 {
			t.Fatalf("%+v", again.View)
		}
		// A home whose read ignores its context is cut off too.
		stuck := make(chan struct{})
		defer close(stuck)
		ir, err := newManagedReader([]string{"east", "west"}, func(ctx context.Context, a string) consoleclient.Result {
			if a == "east" {
				<-stuck
			}
			return hung.read(ctx, a)
		})
		if err != nil {
			t.Fatal(err)
		}
		ir.homeTimeout = 200 * time.Millisecond
		snap = ir.Read(ctxFor(t))
		if !slices.Equal(snap.View.OfflineHomes, []string{consoleclient.HomeID("east")}) || len(snap.View.Projects) != 3 {
			t.Fatalf("%+v", snap.View)
		}
		// A hung home at the first reading is a home not reached: offline,
		// with no rows and a fact that says so, while the other home shows.
		first := newHomes(t, east, west)
		first.setHung("east", true)
		fr := first.reader("east", "west")
		fr.homeTimeout = time.Second
		snap = fr.Read(ctxFor(t))
		p = managedProjection(snap)
		if !slices.Equal(p.OfflineHomes, []string{eastLabel}) || p.Offline || len(p.Projects) != 3 || snap.View.Projects[0].HomeID != consoleclient.HomeID("west") || snap.View.Projects[0].Stale {
			t.Fatalf("%+v %+v", p, snap.View.Projects)
		}
		fact = ""
		for _, f := range p.Facts {
			if f.Name == "Home "+eastLabel {
				fact = f.State
			}
		}
		if !strings.HasPrefix(fact, "offline, not reached: ") {
			t.Fatalf("fact %q", fact)
		}
		// Every home hung at the first reading: nothing is shown as current.
		all := newHomes(t, east, west)
		all.setHung("east", true)
		all.setHung("west", true)
		ar := all.reader("east", "west")
		ar.homeTimeout = 200 * time.Millisecond
		if p = managedProjection(ar.Read(ctxFor(t))); !p.Offline || len(p.Projects) != 0 || p.Problem == "" || len(p.OfflineHomes) != 2 {
			t.Fatalf("%+v", p)
		}
		// Every home down at the first reading: no row, a problem and its next step.
		down := newHomes(t, east, west)
		down.setDown("east", true)
		down.setDown("west", true)
		p = managedProjection(down.reader("east", "west").Read(ctxFor(t)))
		if !p.Offline || len(p.Projects) != 0 || p.Problem == "" || p.NextStep == "" || len(p.OfflineHomes) != 2 {
			t.Fatalf("%+v", p)
		}
	})

	t.Run("ReasonsFromCapabilities", func(t *testing.T) {
		const seat = "Decisions are on the seat."
		for _, tc := range []struct {
			name             string
			ops              []string
			start, stop, msg string
			cockpit          string
		}{
			{"ReadOnlyDesk", nil, leadctl.ReasonReadOnlyDesk, leadctl.ReasonReadOnlyDesk, leadctl.ReasonReadOnlyDesk, "Read-only desk."},
			{"ViewOpsOnly", []string{"conversation.read", "view.open"}, leadctl.ReasonReadOnlyDesk, leadctl.ReasonReadOnlyDesk, leadctl.ReasonReadOnlyDesk, "Read-only desk."},
			{"ControlCanBeAsked", []string{"conversation.read", opWindowRequest}, leadctl.ReasonNoControlWindow, leadctl.ReasonNoControlWindow, leadctl.ReasonNoControlWindow, "Open control on the seat."},
			{"StartAndStopListed", []string{opWindowRequest, opLeadStart, opLeadStop}, leadctl.ReasonControlUnbuilt, leadctl.ReasonControlUnbuilt, leadctl.ReasonNoControlWindow, "Open control on the seat."},
			{"EverythingListed", []string{opWindowRequest, opLeadStart, opLeadStop, opSend, opInterrupt}, leadctl.ReasonControlUnbuilt, leadctl.ReasonControlUnbuilt, leadctl.ReasonControlUnbuilt, "This console does not carry out managed control yet."},
		} {
			t.Run(tc.name, func(t *testing.T) {
				east, _ := twoHomes()
				east.leadOps = tc.ops
				hs := newHomes(t, east)
				r := hs.reader("east")
				l, err := managedBackend{r}.List()
				if err != nil || len(l.Leads) != 2 {
					t.Fatalf("%+v %v", l, err)
				}
				want := map[leadctl.Control]string{
					{Op: leadctl.OpDefine}: leadctl.ReasonDefineAtHome, {Op: leadctl.OpStart}: tc.start, {Op: leadctl.OpStop}: tc.stop,
					{Op: leadctl.OpInject}: tc.msg, {Op: leadctl.OpTicket, Writer: true}: leadctl.ReasonNoManagedWriter,
					{Op: leadctl.OpTicket}: leadctl.ReasonViewerUnbuilt,
				}
				for _, lead := range l.Leads {
					for c, reason := range want {
						if a := lead.Actions[c]; a.Offered || a.Reason != reason {
							t.Fatalf("%+v: offer %+v, want reason %q", c, a, reason)
						}
					}
				}
				p := managedProjection(r.Read(ctxFor(t)))
				got := map[string]string{}
				for _, c := range p.Controls {
					got[c.Name] = c.Reason
					if c.Name == "" || c.Key == "" || c.Reason == "" {
						t.Fatalf("%+v", c)
					}
				}
				if got["Approve pending gate"] != seat || got["Deny pending gate"] != seat || !strings.Contains(p.Gate.State, "Decisions are on the seat") {
					t.Fatalf("%+v %+v", got, p.Gate)
				}
				if got["Send to lead"] != tc.cockpit || !strings.Contains(p.ControlUnavailable, tc.cockpit) {
					t.Fatalf("send %q, unavailable %q, want %q", got["Send to lead"], p.ControlUnavailable, tc.cockpit)
				}
				if got["Full attach"] != "A managed lead has no writer attach." {
					t.Fatalf("%+v", got)
				}
				// The leads view of the console draws the row's reasons.
				d := managedDriver(t, r, nil)
				d.until("the rows", func(v string) bool { return strings.Contains(v, "shared") })
				d.send(openLeadsKey())
				d.until("the list", func(v string) bool { return strings.Contains(v, "LEAD CONTROL") && strings.Contains(v, "/shared") })
				d.send(key("j"))
				d.until("the reasons", func(v string) bool {
					return strings.Contains(v, "[s] start ("+leadctl.RefusalWords(tc.start)+")") &&
						strings.Contains(v, "[m] message ("+leadctl.RefusalWords(tc.msg)+")")
				})
			})
		}
		// The reason of a control of the whole desk follows every target of
		// every home: a home that lists the send operation says it for the desk.
		east, west := twoHomes()
		west.leadOps = []string{opWindowRequest, opSend}
		hs := newHomes(t, east, west)
		p := managedProjection(hs.reader("east", "west").Read(ctxFor(t)))
		for _, c := range p.Controls {
			if c.Name == "Send to lead" && c.Reason != "This console does not carry out managed control yet." {
				t.Fatalf("%+v", c)
			}
			if c.Name == "Interrupt lead" && c.Reason != "Open control on the seat." {
				t.Fatalf("%+v", c)
			}
		}
	})

	t.Run("ZeroWriterCalls", func(t *testing.T) {
		east, west := twoHomes()
		east.leadOps = []string{opWindowRequest, opLeadStart, opLeadStop, opSend, opInterrupt, "view.open", "conversation.read"}
		west.leadOps = east.leadOps
		hs := newHomes(t, east, west)
		r := hs.reader("east", "west")
		b := &countingBackend{managedBackend: managedBackend{r}}
		// Every writing method refuses at once and reads nothing.
		reads := hs.readCount()
		for _, call := range []func() (leadctl.Receipt, error){
			func() (leadctl.Receipt, error) { return b.managedBackend.Define("any") },
			func() (leadctl.Receipt, error) { return b.managedBackend.Start("any") },
			func() (leadctl.Receipt, error) { return b.managedBackend.Stop("any", 3) },
			func() (leadctl.Receipt, error) { return b.managedBackend.Ticket("any", 3, true) },
			func() (leadctl.Receipt, error) { return b.managedBackend.Ticket("any", 3, false) },
			func() (leadctl.Receipt, error) { return b.managedBackend.Send("any", 3, "m", "hello") },
		} {
			if got, err := call(); err != nil || got.Status != leadctl.Refused || got.Code != leadctl.ReasonDirectoryRow || got.CommandID != "" {
				t.Fatalf("%+v %v", got, err)
			}
		}
		if hs.readCount() != reads || len(hs.wire.seen()) != 0 {
			t.Fatalf("a refused writer call read a home: %v", hs.wire.seen())
		}
		// The console of the managed view, with every key pressed on every row
		// of the leads view, gives the backend list calls and no other call.
		d := managedDriver(t, r, func(o *terminalconsole.Options) { o.Leads = b })
		d.until("the rows", func(v string) bool { return strings.Contains(v, "shared") })
		d.send(openLeadsKey())
		d.until("the list", func(v string) bool { return strings.Contains(v, "LEAD CONTROL") && strings.Contains(v, "/second") })
		for i := 0; i < 3; i++ {
			d.send(key("j"))
			for _, k := range []string{"d", "s", "x", "y", "m", "w", "v", "y"} {
				d.send(key(k))
			}
			d.send(tea.KeyPressMsg{Code: tea.KeyEnter})
		}
		d.until("a refusal note", func(v string) bool {
			return strings.Contains(v, leadctl.RefusalWords(leadctl.ReasonNoManagedWriter)) ||
				strings.Contains(v, leadctl.RefusalWords(leadctl.ReasonViewerUnbuilt))
		})
		if writes, lists := b.counts(); writes != 0 || lists == 0 {
			t.Fatalf("writer calls %d, list calls %d", writes, lists)
		}
		// Over all the readings above, the desk asked each home for its hello
		// and its directory and for nothing else, whatever the home lists. The
		// recorder keeps the home of each op, and judgeManagedOps judges the
		// order for each home on one snapshot.
		if err := judgeManagedOps(hs.wire.seen()); err != nil {
			t.Fatal(err)
		}
	})
}

// The order hello, directory list is judged for each home: one home's hello
// does not cover a list sent to the other home.
func TestManagedDirectoryNeedsItsHomesHello(t *testing.T) {
	hello, list := clientapi.OpHello, clientapi.OpDirectoryList
	e := func(op string) wireOp { return wireOp{"east", op} }
	w := func(op string) wireOp { return wireOp{"west", op} }
	// overAll is the rule this function replaced: no prefix with more lists
	// than hellos, counted over both homes together.
	overAll := func(ops []wireOp) bool {
		hellos, lists := 0, 0
		for _, o := range ops {
			switch o.op {
			case hello:
				hellos++
			case list:
				lists++
				if lists > hellos {
					return false
				}
			default:
				return false
			}
		}
		return lists > 0
	}
	for _, c := range []struct {
		name string
		ops  []wireOp
		// bad is a part of the error; empty when the order is good.
		bad string
		// oldAllows is whether the count over both homes allowed the order.
		oldAllows bool
	}{
		{"a hello and a list for each home, mixed",
			[]wireOp{e(hello), w(hello), w(list), e(list)}, "", true},
		{"lone hellos with one list elsewhere",
			[]wireOp{e(hello), w(hello), e(hello), w(list)}, "", true},
		{"hello east, list west",
			[]wireOp{e(hello), w(list)}, "to west", true},
		{"hello east twice, list east, list west",
			[]wireOp{e(hello), e(hello), e(list), w(list)}, "to west", true},
		{"a second list after one hello",
			[]wireOp{e(hello), e(list), e(list)}, "to east", false},
		{"another operation",
			[]wireOp{e(hello), e(list), w(hello), w("lead.start")}, `"lead.start" to west`, false},
		{"no list at all",
			[]wireOp{e(hello), w(hello)}, "no directory request", false},
		{"no op at all", nil, "no directory request", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := judgeManagedOps(c.ops)
			switch {
			case c.bad == "" && err != nil:
				t.Fatalf("a good order was refused: %v", err)
			case c.bad != "" && err == nil:
				t.Fatalf("a bad order was allowed: %v", c.ops)
			case c.bad != "" && !strings.Contains(err.Error(), c.bad):
				t.Fatalf("the refusal %q does not hold %q", err, c.bad)
			}
			if got := overAll(c.ops); got != c.oldAllows {
				t.Fatalf("the count over all homes says %v, the case says %v", got, c.oldAllows)
			}
		})
	}
}
