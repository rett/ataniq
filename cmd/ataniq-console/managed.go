package main

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"ataniq/internal/consoleclient"
	"ataniq/internal/terminalconsole"
	"ataniq/internal/terminalconsole/leadctl"
)

// The managed view. The desk's console shows the leads of one or more managed
// homes from what consoleclient.ReadManaged read of each home's directory: a
// view that is the console's own read-only picture, with no call to a lead.
// The reading is consoleclient's, the drawing is the console's, and this file,
// like daemon.go, is where the two meet.
//
// Nothing here opens a connection. The reader is given, for each home, a
// function that reads it (a dial and consoleclient.ReadManaged), so that this
// command still imports no network package; the flag that selects the
// managed view and the transport it dials are a later change.
//
// The desk never writes. The only operations the reading asks a home for are
// "hello" and the directory's read-only list (consoleclient.ReadManaged sends
// nothing else, whatever the capabilities say); every control of the leads
// view and of the cockpit is unavailable with a reason that is made from the
// capabilities the home listed for the row, and the adapter's writing methods
// refuse without reading anything.

// managedLabel is what the cockpit's header says with the managed view.
const managedLabel = "the managed directory's view, read-only and provisional"

// maxManagedHomes bounds the homes one console reads.
const maxManagedHomes = 8

// managedReadTimeout bounds one reading of every home when the caller's
// context has no deadline of its own.
const managedReadTimeout = 10 * time.Second

// managedHomeTimeout bounds the reading of one home, inside the caller's
// deadline: a home that has not finished by then is offline.
const managedHomeTimeout = 5 * time.Second

// The operations of a managed target that the console names to say why a
// control is unavailable. They are the control note's operation names (N4
// 2.2), and the console only compares them with what the home listed: it
// never sends one, and a home that lists an operation does not make this
// console carry it out.
const (
	opWindowRequest = "window.request"
	opLeadStart     = "lead.start-request"
	opLeadStop      = "lead.stop"
	opSend          = "instruction.submit"
	opInterrupt     = "turn.interrupt"
)

// readHome reads one managed home, named by its authority string: it opens
// the connection and returns consoleclient.ReadManaged's result, or a result
// without a view when it cannot. It closes what it opens.
type readHome func(ctx context.Context, authority string) consoleclient.Result

// managedSnapshot is what one reading of the homes made: the merged view, and
// the result of the last reading of every home that did not give a view.
type managedSnapshot struct {
	View consoleclient.View
	// Problems holds, by consoleclient.HomeID, the result of the homes whose
	// last reading was not a view. Their rows in View are Stale.
	Problems map[string]consoleclient.Result
}

// managedReader reads a fixed list of homes and keeps the merged view, so
// that a home that cannot be read keeps its last rows, marked stale, and
// never turns into an empty home. Read calls are serialized.
type managedReader struct {
	authorities []string
	read        readHome
	// homeTimeout bounds one home's reading; zero means managedHomeTimeout.
	homeTimeout time.Duration

	mu   sync.Mutex
	last managedSnapshot
}

var errManagedHomes = errors.New("the managed view needs between one and eight different, non-empty homes")

// newManagedReader makes the reader of the homes named by authorities.
func newManagedReader(authorities []string, read readHome) (*managedReader, error) {
	if len(authorities) == 0 || len(authorities) > maxManagedHomes || read == nil {
		return nil, errManagedHomes
	}
	seen := map[string]bool{}
	for _, a := range authorities {
		if a == "" || seen[a] {
			return nil, errManagedHomes
		}
		seen[a] = true
	}
	return &managedReader{authorities: slices.Clone(authorities), read: read}, nil
}

// Read reads every home, at the same time, and returns the merged snapshot.
// Each home has a deadline of its own inside the caller's, so that a home
// that never answers cannot hold the others back or freeze the rows: every
// home that finished is taken in, and a home whose deadline passed before it
// finished is recorded as a failed reading (offline, its rows stale, or no
// rows when it was never read). Only a caller that cancelled the context (the
// console closing) throws the reading away: the snapshot before it is
// returned again. A deadline of the caller's own, such as a refresh's, is
// not a cancel: the homes it cut off are offline.
func (r *managedReader) Read(ctx context.Context) managedSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, managedReadTimeout)
		defer cancel()
	}
	type pending struct {
		ctx  context.Context
		done chan consoleclient.Result
	}
	homeTimeout := r.homeTimeout
	if homeTimeout <= 0 {
		homeTimeout = managedHomeTimeout
	}
	reads := make([]pending, len(r.authorities))
	for i, a := range r.authorities {
		hctx, cancel := context.WithTimeout(ctx, homeTimeout)
		done := make(chan consoleclient.Result, 1)
		reads[i] = pending{hctx, done}
		// The goroutine of a home that never returns outlives the reading;
		// it writes into a channel nobody waits for and ends with its read.
		go func() {
			defer cancel()
			done <- r.read(hctx, a)
		}()
	}
	results := make([]consoleclient.Result, len(r.authorities))
	for i, p := range reads {
		select {
		case results[i] = <-p.done:
		case <-p.ctx.Done():
			select {
			case results[i] = <-p.done:
			default:
				results[i] = consoleclient.Result{State: consoleclient.StateSlow,
					Text: "the home did not answer in time", NextStep: "check the home's daemon, then try again"}
			}
		}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return r.last
	}
	next := managedSnapshot{View: r.last.View, Problems: map[string]consoleclient.Result{}}
	for i, a := range r.authorities {
		id := consoleclient.HomeID(a)
		next.View = next.View.WithHome(id, results[i])
		if slices.Contains(next.View.OfflineHomes, id) {
			next.Problems[id] = results[i]
		}
	}
	r.last = next
	return next
}

// homeLabels names each home of v for the screen: the first characters of its
// ID, as many as it takes (at least 8) to tell it from the others. The label
// is made from the ID alone, never from anything a home sent, and it is the
// identity of the home in the projection and in the leads view, so that a
// row, its stale mark and its selection are matched by it.
func homeLabels(v consoleclient.View) map[string]string {
	out := make(map[string]string, len(v.Homes))
	for _, h := range v.Homes {
		n := 8
		for n < len(h.ID) && slices.ContainsFunc(v.Homes, func(o consoleclient.Home) bool {
			return o.ID != h.ID && strings.HasPrefix(o.ID, h.ID[:n])
		}) {
			n++
		}
		out[h.ID] = h.ID[:min(n, len(h.ID))]
	}
	return out
}

// homeOf returns the home of v with the given ID.
func homeOf(v consoleclient.View, id string) (consoleclient.Home, bool) {
	i := slices.IndexFunc(v.Homes, func(h consoleclient.Home) bool { return h.ID == id })
	if i < 0 {
		return consoleclient.Home{}, false
	}
	return v.Homes[i], true
}

// offlineLabels maps the offline homes of v to their labels.
func offlineLabels(v consoleclient.View, labels map[string]string) []string {
	var out []string
	for _, id := range v.OfflineHomes {
		out = append(out, labels[id])
	}
	return out
}

// reasonFor is the reason code why a control of a lead is not available, made
// from the operations the home listed for the lead's target. Nothing it
// returns offers a control: this console sends no command to a lead of a
// managed home, and the view refuses every key whatever the offer says.
//
//   - Defining and the writer attach are never on the desk.
//   - A managed terminal has no pane in this console yet, listed or not.
//   - Start, stop and message need control operations. A home that lists the
//     operation offers it, and this console does not carry it out yet; a home
//     that lists the request for a control window lets the owner open control
//     on the seat; any other home, or a target with no operation beyond the
//     read-only ones, is a read-only desk.
func reasonFor(ops []string, c leadctl.Control) string {
	var need string
	switch {
	case c.Op == leadctl.OpDefine:
		return leadctl.ReasonDefineAtHome
	case c.Op == leadctl.OpTicket && c.Writer:
		return leadctl.ReasonNoManagedWriter
	case c.Op == leadctl.OpTicket:
		return leadctl.ReasonViewerUnbuilt
	case c.Op == leadctl.OpStart:
		need = opLeadStart
	case c.Op == leadctl.OpStop:
		need = opLeadStop
	case c.Op == leadctl.OpInject:
		need = opSend
	default:
		return leadctl.ReasonDirectoryRow
	}
	return controlReason(ops, need)
}

// controlReason is the reason of a control that needs the operation need.
func controlReason(ops []string, need string) string {
	switch {
	case slices.Contains(ops, need):
		return leadctl.ReasonControlUnbuilt
	case slices.Contains(ops, opWindowRequest):
		return leadctl.ReasonNoControlWindow
	}
	return leadctl.ReasonReadOnlyDesk
}

// viewOps returns the operations every target of v lists, in one set: the
// cockpit's controls are not per lead, so they say what the desk as a whole
// is allowed.
func viewOps(v consoleclient.View) []string {
	var out []string
	for _, h := range v.Homes {
		for _, ops := range h.Capabilities {
			for _, op := range ops {
				if !slices.Contains(out, op) {
					out = append(out, op)
				}
			}
		}
	}
	return out
}

// reasonLine turns the words of a reason code into a sentence for a control
// of the cockpit.
func reasonLine(code string) string {
	w := leadctl.RefusalWords(code)
	return strings.ToUpper(w[:1]) + w[1:] + "."
}

// managedSeatReason is the reason of the cockpit's approve and deny controls:
// whatever a home lists, the desk does not decide.
const managedSeatReason = "Decisions are on the seat."

// managedProjection maps a snapshot onto the console's projection. A row is
// a project with its lead, labelled with its home's label; the rows of a home
// that could not be read are the last good ones, and the home is in
// OfflineHomes, so the console marks them stale. When every home is offline
// and no row is left to show, the projection says why in the words of the
// first home's failed reading.
func managedProjection(s managedSnapshot) terminalconsole.Projection {
	v := s.View
	labels := homeLabels(v)
	ops := viewOps(v)
	p := terminalconsole.Projection{
		OfflineHomes:       offlineLabels(v, labels),
		ControlUnavailable: "The managed view is read-only. " + reasonLine(controlReason(ops, opSend)),
		Gate:               terminalconsole.Gate{State: "None shown: " + strings.TrimSuffix(managedSeatReason, ".")},
		Contract: []terminalconsole.Check{
			{Name: "Managed view", State: "provisional, unqualified"},
			{Name: "Decisions", State: strings.TrimSuffix(managedSeatReason, ".")},
		},
		Controls: []terminalconsole.Control{
			{Name: "Approve pending gate", Key: "Ctrl+K", Reason: managedSeatReason, Approval: true},
			{Name: "Deny pending gate", Key: "Ctrl+K", Reason: managedSeatReason, Approval: true},
			{Name: "Full attach", Key: "a", Reason: reasonLine(leadctl.ReasonNoManagedWriter)},
			{Name: "Send to lead", Key: "Ctrl+K", Reason: reasonLine(controlReason(ops, opSend))},
			{Name: "Interrupt lead", Key: "Ctrl+K", Reason: reasonLine(controlReason(ops, opInterrupt))},
			{Name: "Detach", Key: "Ctrl+K", Reason: "There is no attachment to end."},
		},
	}
	for _, h := range v.Homes {
		state := "read"
		if problem, bad := s.Problems[h.ID]; bad {
			// A home that was never read has no rows to show: it is not
			// reached, and nothing about it is shown as current.
			state = "offline, not reached"
			if slices.ContainsFunc(v.Projects, func(pr consoleclient.Project) bool { return pr.HomeID == h.ID }) {
				state = "offline, showing the last read"
			}
			if problem.Text != "" {
				state += ": " + problem.Text
			}
		}
		p.Facts = append(p.Facts, terminalconsole.Check{Name: "Home " + labels[h.ID], State: state})
	}
	if v.LeftOut > 0 {
		p.Facts = append(p.Facts, terminalconsole.Check{Name: "Entries left out of this view", State: strconv.Itoa(v.LeftOut)})
	}
	for _, pr := range v.Projects {
		lead := terminalconsole.Lead{Name: "no lead listed"}
		if pr.HasLead {
			lead = managedLead(pr.Lead)
		}
		p.Projects = append(p.Projects, terminalconsole.Project{HomeID: labels[pr.HomeID], ID: pr.ID, Name: pr.Name, Leads: []terminalconsole.Lead{lead}})
	}
	if len(v.Homes) == 0 || len(v.OfflineHomes) < len(v.Homes) {
		return p
	}
	// Nothing could be read: say why, in the words of the reading's own.
	p.Offline = true
	for _, h := range v.Homes {
		if problem, bad := s.Problems[h.ID]; bad && problem.Text != "" {
			p.Problem, p.NextStep = problem.Text, problem.NextStep
			break
		}
	}
	if p.Problem == "" {
		p.Problem = "no managed home could be asked"
	}
	return p
}

// managedState is the state a lead of the directory shows: the directory does
// not say whether a launched lead is up, and says that one never launched was
// not.
func managedState(e consoleclient.Entry) string {
	if e.NeverLaunched {
		return "unlaunched"
	}
	return string(e.State)
}

// managedLead maps a lead of the directory. The directory carries no profile,
// no state and no attach, and the text says so.
func managedLead(e consoleclient.Entry) terminalconsole.Lead {
	binding := "directory row, epoch " + strconv.FormatUint(e.Epoch, 10)
	if e.NeverLaunched {
		binding = "directory row, never launched"
	}
	return terminalconsole.Lead{
		ID: e.ID, ConversationID: e.ConversationID, Epoch: e.Epoch,
		Name:  e.Name,
		State: managedState(e),
		Session: terminalconsole.Session{
			Provider:   "unknown: the directory does not say",
			Runtime:    "unknown",
			Authority:  "None (read-only desk)",
			Attachment: "None: the managed view attaches to no session",
			Binding:    binding,
			Execution:  "not reported by the directory",
		},
	}
}

// managedSource is the console's source with the managed view. Snapshot opens
// nothing; Refresh reads the homes, on the console's tick.
type managedSource struct{ r *managedReader }

var _ terminalconsole.Refresher = managedSource{}

// Snapshot returns the view shown until the first reading.
func (managedSource) Snapshot() terminalconsole.Projection {
	p := managedProjection(managedSnapshot{})
	p.Problem = "the managed homes have not been asked yet"
	return p
}

// Refresh reads the homes and maps what was read. It never fails: a home that
// cannot be read is offline in the projection.
func (s managedSource) Refresh(ctx context.Context) (terminalconsole.Projection, error) {
	return managedProjection(s.r.Read(ctx)), nil
}

// managedBackend is the leads view's backend for the managed view. It lists
// the directory's rows and carries out nothing: every method that would
// change something answers a refusal at once, reading nothing and asking no
// home, so that the desk makes no writer call whatever the view is told.
type managedBackend struct{ r *managedReader }

var _ leadctl.Backend = managedBackend{}

// List reads the homes and lists their rows, the stale ones of an offline
// home included.
func (b managedBackend) List() (leadctl.Listing, error) {
	s := b.r.Read(context.Background())
	labels := homeLabels(s.View)
	out := leadctl.Listing{OfflineHomes: offlineLabels(s.View, labels), LeftOut: s.View.LeftOut}
	for _, pr := range s.View.Projects {
		if !pr.HasLead {
			out.LeftOut++
			continue
		}
		var ops []string
		if h, ok := homeOf(s.View, pr.HomeID); ok {
			ops = h.Capabilities[pr.Lead.Target]
		}
		actions := make(map[leadctl.Control]leadctl.Availability, 6)
		for _, c := range [...]leadctl.Control{
			{Op: leadctl.OpDefine}, {Op: leadctl.OpStart}, {Op: leadctl.OpStop},
			{Op: leadctl.OpInject}, {Op: leadctl.OpTicket, Writer: true}, {Op: leadctl.OpTicket},
		} {
			actions[c] = leadctl.Availability{Reason: reasonFor(ops, c)}
		}
		out.Leads = append(out.Leads, leadctl.Lead{
			Actions: actions,
			HomeID:  labels[pr.HomeID], ProjectID: pr.ID, ID: pr.Lead.ID, ConversationID: pr.Lead.ConversationID,
			Offline: pr.Stale,
			Key:     pr.Name, State: managedState(pr.Lead), Epoch: pr.Lead.Epoch,
		})
	}
	return out, nil
}

// refuse is the receipt of every writing method: the desk has no command to
// give a managed lead, and says so in the words of a directory row.
func refuse(op leadctl.Op) (leadctl.Receipt, error) {
	return leadctl.Receipt{Op: op, Status: leadctl.Refused, Code: leadctl.ReasonDirectoryRow}, nil
}

// Define refuses.
func (managedBackend) Define(string) (leadctl.Receipt, error) { return refuse(leadctl.OpDefine) }

// Start refuses.
func (managedBackend) Start(string) (leadctl.Receipt, error) { return refuse(leadctl.OpStart) }

// Stop refuses.
func (managedBackend) Stop(string, uint64) (leadctl.Receipt, error) { return refuse(leadctl.OpStop) }

// Ticket refuses, for a writer and for a viewer.
func (managedBackend) Ticket(string, uint64, bool) (leadctl.Receipt, error) {
	return refuse(leadctl.OpTicket)
}

// Send refuses.
func (managedBackend) Send(string, uint64, string, string) (leadctl.Receipt, error) {
	return refuse(leadctl.OpInject)
}

// managedModel returns the console for the managed view: the cockpit with the
// managed homes as a source it asks again on its tick, and the leads view on
// the directory's rows.
func managedModel(cfg config, r *managedReader) *terminalconsole.Model {
	o := cfg.options
	o.Label = managedLabel
	o.Leads = managedBackend{r}
	return terminalconsole.NewWithOptions(managedSource{r}, o)
}
