package rbvector

import (
	"errors"
	"fmt"
	"maps"
)

// Broker is a per-process adapter. Its durable store and witness live only in
// Fakes.Domains: the broker reads them there at the start of every operation
// and publishes a domain by assigning a new Store or Witness, so a damage
// event applied between operations is what the next operation finds. The
// driver handles snapshot, damage, a restart's restore and damage, and
// rebuild (section 14); Restart then starts up from the domains as they are.
// Crash discards volatile state at the interruption raised by the fake.
// After every event the driver also runs the after-event checks (checks.go).
type Broker interface {
	Qualify(record Object) Reply
	Register(record Object) Reply
	Launch(record Object, deferred bool) Reply
	Execute(envelopeID, attemptID string) Reply
	Status(record Object, deferred bool) Reply
	Complete(opID string) Reply
	Receipts(record Object) Reply
	Output(record Object) Reply
	Stop(record Object) Reply
	Reconcile(record Object) Reply
	Lookup(record Object) Reply
	Import(envelopeID string, receipts []Object) Reply
	Operator(change Object) Reply
	Restart() Reply
	Release(record Object) Reply
	Crash()
}

type Factory func(config Object, packDirs []string, f *Fakes) Broker

// Reply contains the broker's answer. The driver adds outbound exclusively
// from the transport. For an unsigned answer receipts and returned are [].
type Reply struct {
	Answer        string   `json:"answer"`
	Handle        *string  `json:"handle"`
	Code          *string  `json:"code"`
	EnvelopeState *string  `json:"envelope_state"`
	Ack           Object   `json:"ack"`
	Receipts      []Object `json:"receipts"`
	Returned      []int64  `json:"returned"`
	NextSequence  *int64   `json:"next_sequence"`
	History       []Object `json:"history"`
	Output        Object   `json:"output"`
	Lookup        Object   `json:"lookup"`
}

func emptyReply(kind string) Reply {
	return Reply{Answer: kind, Receipts: []Object{}, Returned: []int64{}}
}

// ErrHarness marks a vector the driver cannot apply: an unknown snapshot, a
// damage target that is not present or domains a broker left unreadable. It
// is never an expected conformance failure.
var ErrHarness = errors.New("harness error")

// RunBroker drives a parsed broker case with fresh fakes and a fresh instance
// on the domains of a broker that has written nothing yet.
func RunBroker(c *Case, newBroker Factory) error {
	if c.Side != "broker" {
		return fmt.Errorf("%s is not a broker case", c.Name)
	}
	domains, err := NewDomains(c.Config)
	if err != nil {
		return fmt.Errorf("%w: initial domains: %w", ErrHarness, err)
	}
	snapshots := Snapshots{}
	f := &Fakes{Signer: VectorSigner(), Domains: &domains}
	f.Clock.now = c.Events[0].Now
	b := newBroker(c.Config, c.PackDirs, f)
	up := true
	for i, e := range c.Events {
		f.begin(e)
		before := *f.Domains
		var reply Reply
		switch e.Kind {
		case "snapshot", "damage", "restart", "rebuild":
			var answered *Reply
			b, f, answered, err = domainEvent(c, e, b, f, snapshots, newBroker)
			if err != nil {
				return fmt.Errorf("event %d %s: %w: %w", i, e.Kind, ErrHarness, err)
			}
			if answered != nil {
				reply = *answered
				break
			}
			// A startup is judged against the domains it loaded.
			before = *f.Domains
			reply = dispatch(b, e)
		default:
			reply = dispatch(b, e)
		}
		if f.omitOwnerCheck && !f.witnessJudged {
			return fmt.Errorf("%w: event %d %s did not reach the witness prepare", ErrHarness, i, e.Kind)
		}
		if err := f.Transport.fault; err != nil {
			return fmt.Errorf("event %d %s: %w", i, e.Kind, err)
		}
		answer := struct {
			Reply
			Outbound []Outbound `json:"outbound"`
		}{reply, f.Transport.outbound}
		if err := compareObjects(c.Answers[i], answer); err != nil {
			return fmt.Errorf("event %d %s: %w", i, e.Kind, err)
		}
		t := Transition{Event: e, Answer: reply, Before: before, After: *f.Domains, WasUp: up}
		up = t.Up()
		if err := CheckAfter(t); err != nil {
			return fmt.Errorf("event %d %s: %w", i, e.Kind, err)
		}
	}
	return nil
}

// domainEvent runs the driver's part of the section 14 events that act on
// the durable domains. A snapshot copies the store, never the witness. A
// damage event changes the running broker's domains. A restart loads a
// restored copy or the current store, with the current witness, and applies
// its damage. A rebuild ends the process: a new one is built from the
// serialized store and witness alone, its configuration read from the store.
// Snapshots outlive both. The driver answers a snapshot and a damage event;
// for a restart or a rebuild the answer is nil and the caller starts the
// broker up on the domains loaded.
func domainEvent(c *Case, e Event, b Broker, f *Fakes, snapshots Snapshots, newBroker Factory) (Broker, *Fakes, *Reply, error) {
	// Every domain event reads the domains as serialized, so it also checks
	// what the broker wrote.
	d, err := f.Domains.reload()
	if err != nil {
		return b, f, nil, fmt.Errorf("domains as written: %w", err)
	}
	done := emptyReply("ok")
	switch e.Kind {
	case "snapshot":
		snapshots.Save(e.Params["name"].(string), d)
		return b, f, &done, nil
	case "rebuild":
		if edits, ok := e.Params["witness_edit"].([]any); ok {
			d.Witness, err = d.Witness.edit(edits)
			if err != nil {
				return b, f, nil, err
			}
		}
		f = &Fakes{Signer: VectorSigner(), Domains: &d}
		f.begin(e)
		b = newBroker(d.Store.Config(), c.PackDirs, f)
		return b, f, nil, nil
	}
	params := maps.Clone(e.Params)
	if name, ok := params["restore"]; ok {
		delete(params, "restore")
		if d, err = snapshots.Restore(name.(string), d); err != nil {
			return b, f, nil, err
		}
	}
	if d, err = ApplyDamage(d, params); err != nil {
		return b, f, nil, err
	}
	*f.Domains = d
	if e.Kind == "damage" {
		return b, f, &done, nil
	}
	return b, f, nil, nil
}

func dispatch(b Broker, e Event) (reply Reply) {
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(providerCrash); !ok {
				panic(r)
			}
			b.Crash()
			reply = emptyReply("crash")
		}
	}()
	rec, _ := e.Params["record"].(Object)
	deferred, _ := e.Params["defer"].(bool)
	get := func(k string) string { return e.Params[k].(string) }
	switch e.Kind {
	case "qualify":
		return b.Qualify(rec)
	case "register":
		return b.Register(rec)
	case "launch":
		return b.Launch(rec, deferred)
	case "execute":
		return b.Execute(get("envelope_id"), get("attempt_id"))
	case "status":
		return b.Status(rec, deferred)
	case "complete":
		return b.Complete(get("op_id"))
	case "receipts":
		return b.Receipts(rec)
	case "output":
		return b.Output(rec)
	case "stop":
		return b.Stop(rec)
	case "reconcile":
		return b.Reconcile(rec)
	case "lookup":
		return b.Lookup(rec)
	case "import":
		items := e.Params["receipts"].([]any)
		receipts := make([]Object, 0, len(items))
		for _, r := range items {
			receipts = append(receipts, r.(Object))
		}
		return b.Import(get("envelope_id"), receipts)
	case "operator":
		return b.Operator(e.Params)
	case "restart", "rebuild":
		return b.Restart()
	case "release":
		return b.Release(rec)
	default:
		panic("unparsed event kind: " + e.Kind)
	}
}

// RunQargi drives all checks in a qargi case, including every malformed
// receipt in a verifier set. The implementation belongs to the A16 test port.
func RunQargi(c *Case, check func(side string, input Object) Object) error {
	var errs []error
	side := c.Side
	if side == "broker" {
		return fmt.Errorf("%s is not a qargi case", c.Name)
	}
	if side == "qargi-verifier-set" {
		side = "qargi-verifier"
	}
	for _, q := range c.Qargi {
		if err := compareObjects(q.Expected, check(side, q.Input)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", q.Name, err))
		}
	}
	return errors.Join(errs...)
}

type nullBroker struct{}

func refused() Reply {
	r := emptyReply("error")
	code := "BROKER_DOWN"
	r.Code = &code
	return r
}

func (nullBroker) Qualify(record Object) Reply                       { return refused() }
func (nullBroker) Register(record Object) Reply                      { return refused() }
func (nullBroker) Launch(record Object, deferred bool) Reply         { return refused() }
func (nullBroker) Execute(envelopeID, attemptID string) Reply        { return refused() }
func (nullBroker) Status(record Object, deferred bool) Reply         { return refused() }
func (nullBroker) Complete(opID string) Reply                        { return refused() }
func (nullBroker) Receipts(record Object) Reply                      { return refused() }
func (nullBroker) Output(record Object) Reply                        { return refused() }
func (nullBroker) Stop(record Object) Reply                          { return refused() }
func (nullBroker) Reconcile(record Object) Reply                     { return refused() }
func (nullBroker) Lookup(record Object) Reply                        { return refused() }
func (nullBroker) Import(envelopeID string, receipts []Object) Reply { return refused() }
func (nullBroker) Operator(change Object) Reply                      { return refused() }
func (nullBroker) Restart() Reply                                    { return refused() }
func (nullBroker) Release(record Object) Reply                       { return refused() }
func (nullBroker) Crash()                                            {}
