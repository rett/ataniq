package rbvector

import (
	"errors"
	"fmt"
)

// Broker is a per-case adapter. Restart applies the event's optional restore
// and damage before startup. Rebuild reconstructs from serialized domains.
// Crash discards volatile state at the interruption raised by the fake.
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
	Snapshot(name string) Reply
	Damage(damage Object) Reply
	Restart(params Object) Reply
	Rebuild() Reply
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

// RunBroker drives a parsed broker case with fresh fakes and a fresh instance.
func RunBroker(c *Case, newBroker Factory) error {
	if c.Side != "broker" {
		return fmt.Errorf("%s is not a broker case", c.Name)
	}
	f := &Fakes{Signer: VectorSigner()}
	f.Clock.now = c.Events[0].Now
	b := newBroker(c.Config, c.PackDirs, f)
	for i, e := range c.Events {
		f.begin(e)
		reply := dispatch(b, e)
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
	}
	return nil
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
	case "snapshot":
		return b.Snapshot(get("name"))
	case "damage":
		return b.Damage(e.Params)
	case "restart":
		return b.Restart(e.Params)
	case "rebuild":
		return b.Rebuild()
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
func (nullBroker) Snapshot(name string) Reply                        { return refused() }
func (nullBroker) Damage(damage Object) Reply                        { return refused() }
func (nullBroker) Restart(params Object) Reply                       { return refused() }
func (nullBroker) Rebuild() Reply                                    { return refused() }
func (nullBroker) Release(record Object) Reply                       { return refused() }
func (nullBroker) Crash()                                            {}
