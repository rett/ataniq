package main

import (
	"fmt"
	"io"
	"regexp"

	"ataniq/internal/terminalconsole"
)

// agentNameRule is the rule of the command ataniq, which this program may not
// import; a test compares the two.
const agentNameRule = "a name has 1 to 31 of the characters a-z, 0-9 and -. It begins with a letter and does not end with -"

var agentNames = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,29}[a-z0-9])?$`)

func agentName(s string) bool { return agentNames.MatchString(s) }

// sayAgentEnd says what happened to the agent and what to type next, after its
// window has closed, and returns the exit status: 0 when the user closed the
// window or the agent ended in good order.
func sayAgentEnd(name string, r terminalconsole.AgentResult, err error, out, errout io.Writer) int {
	what, next, failed := "", "Start it again with", true
	switch {
	case err != nil:
		what, next = fmt.Sprintf("The window of %q closed after an error (%v). The agent goes on running.", name, err), "Show it again with"
	case r.Outcome == terminalconsole.AgentClosed:
		what, next, failed = fmt.Sprintf("%q goes on running.", name), "Show it again with", false
	case r.Outcome == terminalconsole.AgentLost:
		what, next = fmt.Sprintf("The connection to %q was lost. It may have stopped.", name), "Open it again with"
	case r.Outcome == terminalconsole.AgentNotShown:
		what, next = fmt.Sprintf("%q did not answer, so it cannot be shown.", name), "Try again with"
	case !r.StatusKnown:
		what = fmt.Sprintf("%q has ended, and nothing says why.", name)
	default:
		// Over 128 it is a signal: 128 and its number.
		switch r.Status {
		case 0, 128 + 2: // it left by itself, or at the user's Ctrl+C
			what, failed = fmt.Sprintf("%q has ended.", name), false
		case 128 + 15: // what "ataniq stop" sends
			what, failed = fmt.Sprintf("%q was stopped.", name), false
		case 128 + 9:
			what = fmt.Sprintf("%q was ended by force. The computer may be short of memory.", name)
		default:
			what = fmt.Sprintf("%q ended with an error (status %d).", name, r.Status)
		}
	}
	code := 0
	if failed {
		out, code = errout, 1
	}
	fmt.Fprintf(out, "%s\n%s: ataniq open %s\n", what, next, name)
	return code
}
