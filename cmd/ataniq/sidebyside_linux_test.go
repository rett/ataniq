package main

import (
	"context"
	"os/exec"
	"strconv"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/localagent"
)

// Step 8 of the end-to-end test: two agents at once, of which one may open every
// website.

// What the stand-in says of a tunnel. The helper answers 502 for a name that it
// cannot find or reach, so 403 is a refusal.
const (
	tunnelOpen    = "tunnel and TLS handshake done"
	tunnelRefused = "the proxy refused with 403"
	tunnelDead    = "the connection was closed without an answer"
)

// pair is the two agents. What plain may reach changes from step to step.
type pair struct {
	*e2e
	web, plain *demo
	policy     sandboxnet.Policy
}

func (e *e2e) sideBySide(t *testing.T) {
	policy, err := sandboxnet.LookupPolicy(sandboxnet.PolicyProviderSocket)
	if err != nil {
		t.Fatal(err)
	}
	p := &pair{
		e2e: e, policy: policy,
		web:   &demo{e2e: e, whole: t, name: e.agent("web")},
		plain: &demo{e2e: e, whole: t, name: e.agent("plain")},
	}
	// The steps after this one damage files that all agents share.
	defer func() {
		if err := e.sys.Stop(agentUnit(p.web.name), egressUnit(p.web.name), agentUnit(p.plain.name), egressUnit(p.plain.name)); err != nil {
			t.Error(err)
		}
	}()
	defer e.diary(t, p.web.name)
	defer e.diary(t, p.plain.name)
	for _, step := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"both run", p.bothRun},
		{"one reaches the web", p.oneReachesTheWeb},
		{"a website for an agent that runs", p.changeWhileRunning},
		{"kill its network helper after the change", p.killHelperAfterChange},
		{"the website after a restart", p.websiteAfterRestart},
		{"without the website, and going on", p.goOnWithoutWebsite},
		{"a search only, and a new conversation", p.searchAndFresh},
		{"the other agent was left alone", p.webLeftAlone},
	} {
		// Each step begins where the one before it ended.
		if !t.Run(step.name, step.run) {
			return
		}
	}
}

func (p *pair) bothRun(t *testing.T) {
	const everything = "may search the web and open every public website."
	has(t, p.ok(t, "new", p.web.name, "--web", "on").out, strconv.Quote(p.web.name)+" "+everything)
	lacks(t, p.ok(t, "new", p.plain.name).out, everything)
	for _, d := range []*demo{p.web, p.plain} {
		d.w = d.open(t, d.whole, d.name)
		d.started(t, 1)
		d.asks(t, question{"a start with no conversation", "arguments", "[]"})
	}
	has(t, p.web.w.said(), "Starting "+strconv.Quote(p.web.name)+", which "+everything)
	has(t, p.plain.w.said(), "Starting "+strconv.Quote(p.plain.name)+". Its sandbox")
	for _, d := range []*demo{p.web, p.plain} {
		if got := p.state(t, d.name); got != stateOpen {
			t.Errorf("the state of %s is %q, want %q", d.name, got, stateOpen)
		}
	}
}

func (p *pair) oneReachesTheWeb(t *testing.T) {
	provider := question{"the provider", "tunnel " + p.policy.TunnelHosts()[0] + ":443", tunnelOpen}
	p.plain.asks(t, question{"a website", "tunnel example.com:443", tunnelRefused})
	p.web.asks(t, question{"a website", "tunnel example.com:443", tunnelOpen})
	p.plain.asks(t, question{"a website that the other agent had", "tunnel example.com:443", tunnelRefused}, provider)
	p.web.asks(t, provider,
		question{"this computer", "tunnel localhost:443", tunnelRefused},
		question{"a private address", "tunnel 192.168.0.1:443", tunnelRefused},
		question{"a name of the local network", "tunnel printer.local:443", tunnelRefused},
		question{"another port", "tunnel example.com:80", tunnelRefused})
}

func (p *pair) changeWhileRunning(t *testing.T) {
	d := p.plain
	different := "It is running, and what it reaches now is different until you restart it:\n" + restart(d.name)
	may := strconv.Quote(d.name) + " may open these websites, by exactly these names: example.com. It cannot search the web.\n"
	has(t, p.ok(t, "access", d.name, "add", "example.com").out, may, "This counts from its next start. "+different)
	d.asks(t, question{"a website that counts from the next start", "tunnel example.com:443", tunnelRefused})
	has(t, p.ok(t, "access", d.name).out, may+different)
	has(t, p.ok(t, "list").out,
		d.name+" may open example.com.\n",
		d.name+" runs with what it was allowed to reach before you changed that. To restart it: ataniq stop "+d.name+", and then ataniq open "+d.name+".\n",
		p.web.name+" may search the web and open every public website.\n")
}

// killHelperAfterChange needs the change of the step before it. Step 5 of the whole
// test shows that a helper comes back when nothing was changed.
func (p *pair) killHelperAfterChange(t *testing.T) {
	d, helper := p.plain, egressUnit(p.plain.name)
	wayOut := "connect unix " + p.policy.ProxySocketDir() + "/" + p.policy.ProxySocketName()
	d.asks(t, question{"the socket of the network helper", wayOut, "connected"})
	d.kill(t, helper)
	restarts := 0
	if !until(t, endLimit, func() bool {
		n, _ := strconv.Atoi(p.property(t, helper, "NRestarts"))
		restarts = max(restarts, n)
		// Not ActiveState, which can be "failed" for a moment between two starts.
		return p.property(t, helper, "LoadState") == "not-found"
	}) {
		t.Errorf("the network helper is %s, and systemd has not given it up", p.property(t, helper, "ActiveState"))
	}
	if restarts == 0 {
		t.Error("systemd did not try to start the network helper again")
	}
	// Its reason is in the journal of the user, which not every system has. So it
	// is started once more, with the arguments that its unit has.
	ctx, cancel := context.WithTimeout(context.Background(), answerLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.path("bin", egressProgram), d.name, localagent.Access{}.Digest())
	cmd.Env = p.env
	out, err := cmd.CombinedOutput()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != exitFail {
		t.Errorf("the network helper ends with %v, want status %d", err, exitFail)
	}
	has(t, string(out), "is not what it was started with")

	d.asks(t,
		question{"the socket of a network helper that is gone", wayOut, "failed: connection refused"},
		question{"the website without a network helper", "tunnel example.com:443", tunnelDead},
		question{"the provider without a network helper", "tunnel " + p.policy.TunnelHosts()[0] + ":443", tunnelDead},
		question{"the agent without a network helper", "id", d.id})
}

func (p *pair) websiteAfterRestart(t *testing.T) {
	d := p.plain
	d.again(t, 2)
	has(t, d.w.said(), "Starting "+strconv.Quote(d.name)+", which may open example.com.")
	d.asks(t,
		question{"its website", "tunnel example.com:443", tunnelOpen},
		question{"another website", "tunnel example.org:443", tunnelRefused},
		question{"a start with no conversation", "arguments", "[]"})
	lacks(t, p.ok(t, "access", d.name).out, "until you restart it")
}

func (p *pair) goOnWithoutWebsite(t *testing.T) {
	d := p.plain
	stored := profile.ConfigInside(profile.Runtime(program(t))) + "/projects/-work"
	d.asks(t,
		question{"a folder for conversations", "folder " + stored, "made"},
		question{"a conversation", "write " + stored + "/one.jsonl {}", "written"})
	has(t, p.ok(t, "access", d.name, "remove", "example.com").out,
		strconv.Quote(d.name)+" reaches its provider and nothing else.", "This counts from its next start.")
	d.again(t, 3)
	has(t, d.w.said(), goesOnLine)
	d.asks(t,
		question{"a website that was taken away", "tunnel example.com:443", tunnelRefused},
		question{"a start with a conversation", "arguments", `["--continue"]`})
}

func (p *pair) searchAndFresh(t *testing.T) {
	d := p.plain
	has(t, p.ok(t, "access", d.name, "web", "search").out,
		strconv.Quote(d.name)+" may search the web: its provider does the search. It cannot open a website itself.")
	d.again(t, 4, "--fresh")
	has(t, d.w.said(), "Starting "+strconv.Quote(d.name)+", which may search the web.")
	lacks(t, d.w.said(), goesOnLine)
	d.asks(t,
		question{"a website with a search only", "tunnel example.com:443", tunnelRefused},
		question{"a new conversation beside an old one", "arguments", "[]"})
}

func (p *pair) webLeftAlone(t *testing.T) {
	d := p.web
	d.asks(t, question{"the agent that nobody stopped", "id", d.id})
	if got := p.starts(t, d.name); len(got) != 1 {
		t.Errorf("the stand-ins %q have run, want one", got)
	}
}

// again stops the agent and opens it, which is its nth start.
func (d *demo) again(t *testing.T, n int, options ...string) {
	t.Helper()
	d.ok(t, "stop", d.name)
	d.gone(t, d.name)
	d.w.closesItself(t, strconv.Quote(d.name)+" was stopped.")
	d.w = d.open(t, d.whole, d.name, options...)
	d.started(t, n)
}

type question struct{ what, ask, want string }

// asks wants each answer to be exactly the words, so that a failure for another
// reason does not pass.
func (d *demo) asks(t *testing.T, questions ...question) {
	t.Helper()
	for _, q := range questions {
		if got := d.w.ask(t, startLimit, q.ask); got != q.want {
			t.Errorf("%s: %s gets %q to %q, want %q", q.what, d.name, got, q.ask, q.want)
		}
	}
}
