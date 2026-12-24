// Package desk provides the fixed words of the managed broker's controls and
// the draft editor of a message to a lead (Draft, in compose.go). It has no
// backend and reaches no lead: the broker sends a confirmed draft as one
// lead.send request, which the daemon gives to the lead's holder. A message
// cannot answer a prompt of the lead or approve anything.
package desk

import (
	"fmt"
	"strings"
	"time"
)

// Selection binds a confirmation to everything the operator reviewed. Role
// is the qualified directory role, Launch the opaque full launch ID.
type Selection struct {
	Target, Role, Launch string
	Epoch                uint64
	Count                int // -1 when the daemon supplied no count
	CardID               string
}

// Confirmation is keyboard-owned state. A refreshed selection must match
// before the broker can submit the operation.
type Confirmation struct {
	Selection
	Op string
}

// launchLabel abbreviates only the displayed intent. Selection retains the
// entire directory launch ID for revalidation and submission.
func launchLabel(id string) string {
	epoch, intent, ok := strings.Cut(strings.TrimPrefix(id, "launch/"), "/")
	if !ok || len(intent) < 6 {
		return ""
	}
	return "launch " + epoch + "·" + intent[:6]
}

func (c Confirmation) Line() string {
	switch c.Op {
	case "window.close":
		return "Close this desk's window or withdraw its request?"
	case "desk.lock":
		return "Lock this desk? Only the seat or root can unlock it."
	case "lead.stop", "lead.brake-stop":
		if c.Count < 0 || c.Launch == "" {
			return ""
		}
		verb := "Stop"
		if c.Op == "lead.brake-stop" {
			verb = "Brake-stop"
		}
		unit := "coordinators"
		if c.Count == 1 {
			unit = "coordinator"
		}
		return fmt.Sprintf("%s %s (%s), %d %s?", verb, c.Role, launchLabel(c.Launch), c.Count, unit)
	case "lead.start":
		if c.Epoch == 0 || c.CardID == "" {
			return ""
		}
		if c.Launch == "" {
			return "Start " + c.Role + " (first launch) with its seat card?"
		}
		return "Start " + c.Role + " after " + launchLabel(c.Launch) + " with its seat card?"
	case "lead.send":
		// The text of the message is shown above the line, header first.
		label := launchLabel(c.Launch)
		if c.Epoch == 0 || label == "" {
			return ""
		}
		return "Send the message above to " + c.Role + " (" + label + ")?"
	case "lead.interrupt":
		label := launchLabel(c.Launch)
		if c.Epoch == 0 || label == "" {
			return ""
		}
		return "Interrupt " + c.Role + " (" + label + ")? It keeps running."
	}
	return ""
}

func CardLine(code string, expires, now time.Time) string {
	if code == "" || !now.Before(expires) {
		return ""
	}
	return "Approve on your phone only if the card shows " + code
}
