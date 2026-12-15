package rbvector

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbstate"
)

// watched records the code and operation of the last answer the core
// returned. A call that crashes returns nothing, so it leaves both empty.
type watched struct {
	Broker
	last *[2]string
}

func (w watched) see(op string, r Reply) Reply {
	w.last[0], w.last[1] = op, deref(r.Code)
	return r
}

func (w watched) start() { *w.last = [2]string{} }

func (w watched) Qualify(r Object) Reply  { w.start(); return w.see("qualify", w.Broker.Qualify(r)) }
func (w watched) Register(r Object) Reply { w.start(); return w.see("register", w.Broker.Register(r)) }
func (w watched) Launch(r Object, d bool) Reply {
	w.start()
	return w.see("launch", w.Broker.Launch(r, d))
}
func (w watched) Execute(e, a string) Reply {
	w.start()
	return w.see("execute", w.Broker.Execute(e, a))
}
func (w watched) Status(r Object, d bool) Reply {
	w.start()
	return w.see("status", w.Broker.Status(r, d))
}
func (w watched) Complete(op string) Reply {
	w.start()
	return w.see("complete", w.Broker.Complete(op))
}
func (w watched) Receipts(r Object) Reply { w.start(); return w.see("receipts", w.Broker.Receipts(r)) }
func (w watched) Output(r Object) Reply   { w.start(); return w.see("output", w.Broker.Output(r)) }
func (w watched) Stop(r Object) Reply     { w.start(); return w.see("stop", w.Broker.Stop(r)) }
func (w watched) Reconcile(r Object) Reply {
	w.start()
	return w.see("reconcile", w.Broker.Reconcile(r))
}
func (w watched) Lookup(r Object) Reply   { w.start(); return w.see("lookup", w.Broker.Lookup(r)) }
func (w watched) Operator(c Object) Reply { w.start(); return w.see("operator", w.Broker.Operator(c)) }
func (w watched) Restart() Reply          { w.start(); return w.see("restart", w.Broker.Restart()) }
func (w watched) Release(r Object) Reply  { w.start(); return w.see("release", w.Broker.Release(r)) }
func (w watched) Import(e string, rs []Object) Reply {
	w.start()
	return w.see("import", w.Broker.Import(e, rs))
}

// Every broker case runs against the core up to its first operation a later
// row builds: each answer before it, the qualifications, operator changes and
// startups included, matches the vector and passes the after-event checks.
// A case that fails must fail on an answer NOT_IMPLEMENTED, never earlier.
func TestVectorsUpToUnbuilt(t *testing.T) {
	files := catalog(t)
	blocked := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		c := loadCase(t, name, files[name])
		if c.Side != "broker" {
			continue
		}
		last := &[2]string{}
		err := RunBroker(c, func(config Object, dirs []string, f *Fakes) Broker {
			return watched{newStateBroker(config, dirs, f), last}
		})
		switch {
		case err == nil:
		case last[1] != string(rbstate.NotImplemented):
			t.Errorf("%s: fails before an unbuilt operation: %v", name, err)
		default:
			blocked[last[0]] = append(blocked[last[0]], name)
		}
	}
	for _, op := range slices.Sorted(maps.Keys(blocked)) {
		t.Logf("waiting on %s: %d cases: %s", op, len(blocked[op]), strings.Join(blocked[op], " "))
	}
}
