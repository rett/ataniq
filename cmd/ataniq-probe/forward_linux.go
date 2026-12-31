//go:build linux

package main

import (
	"io"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/sandboxforward"
)

// runForwarder is sandboxforward.Run. Only tests replace it, to listen on a
// free port in place of the policy's fixed one.
var runForwarder = sandboxforward.Run

// forwardPlace is the port the forwarder listens on and the socket it connects
// to, both the values of the spec's network policy. ok is false for a policy
// with a network device, whose agent runs without a forwarder. An unknown
// policy does not get here: assert.DecodeSpec refuses it.
func forwardPlace(spec assert.Spec) (port int, socket string, ok bool) {
	p, err := profile.Inputs{Network: spec.NetworkPolicy}.NetworkPolicy()
	if err != nil || !p.NoDevice() {
		return 0, "", false
	}
	return int(p.ProxyNSPort()), p.ProxySocketDir() + "/" + p.ProxySocketName(), true
}

// launchForwarded is launchAgent with the forwarder as the parent of the
// agent: the probe takes the session and the terminal, and the agent runs in
// the probe's process group, so the terminal's keys and size changes reach it
// directly. It returns the agent's exit status, or 128 plus the signal number
// when a signal ended it. The report and the release descriptor must be closed.
//
// A probe that leads a process group is refused. Only a child could take a new
// session then, and the forwarder has to stay the parent of the agent. The
// launch plan never starts the probe like that.
func launchForwarded(port int, socket string, agent []string, stderr io.Writer) int {
	return inSession(stderr, func() int {
		status, err := runForwarder(port, socket, agent)
		if err != nil {
			return fail(stderr, exitSetup, "cannot run the agent %s under the forwarder: %v", quote(agent[0]), err)
		}
		return status
	}, func() int {
		return fail(stderr, exitSetup, "cannot start a new session for the forwarder and the agent: the probe leads a process group")
	})
}
