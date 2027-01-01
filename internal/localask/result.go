package localask

import "encoding/json"

// Result is how a question ended. The zero value is NoDecision.
type Result int

const (
	// NoDecision leaves the question to the client itself: it was withdrawn,
	// or the queue closed.
	NoDecision Result = iota
	Allowed
	// Refused means that the user said no.
	Refused
	// TimedOut means that nobody answered in time.
	TimedOut
	// TooLong means that the question could not be shown in full, and that the
	// user said no or nobody answered in time.
	TooLong
	// TooMany means that the agent, or all agents, had too many open questions.
	TooMany
)

// Message is the sentence that tells the agent why the answer is no. It is
// empty for Allowed and NoDecision.
func (r Result) Message() string {
	switch r {
	case Refused:
		return "The user said no."
	case TimedOut:
		return "Nobody answered in time, so the answer is no."
	case TooLong:
		return "The text was too long to be shown, so the answer is no. You can do it in smaller parts."
	case TooMany:
		return "There are too many questions, so the answer is no."
	}
	return ""
}

// JSON is the answer for the client's permission hook. It never holds a word
// of the question, a changed input or a new permission.
func (r Result) JSON() []byte {
	type decision struct {
		Behavior string `json:"behavior"`
		Message  string `json:"message,omitempty"`
	}
	type output struct {
		Event    string   `json:"hookEventName"`
		Decision decision `json:"decision"`
	}
	d := decision{Behavior: "deny", Message: r.Message()}
	if r == Allowed {
		d.Behavior = "allow"
	} else if d.Message == "" {
		return []byte("{}")
	}
	// Three fixed strings always marshal.
	b, _ := json.Marshal(struct {
		Output output `json:"hookSpecificOutput"`
	}{output{"PermissionRequest", d}})
	return b
}
