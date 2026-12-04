package leadregistry

import (
	"fmt"

	"ataniq/internal/assignment"
)

// InhibitReason says why the starts of a key are inhibited. The two words are
// the home client's (homeclient.InhibitUnitWithoutRecord and
// homeclient.InhibitRegistryBehind); no other is recorded.
type InhibitReason string

// The reasons of an inhibition.
const (
	// InhibitUnitWithoutRecord: a unit, or a name the launcher consumed, may
	// exist for a launch the registry closed or never held (N1 C7).
	InhibitUnitWithoutRecord InhibitReason = "unit-without-record"
	// InhibitRegistryBehind: the home's launch log is more than one launch
	// ahead of the registry (N1 C9).
	InhibitRegistryBehind InhibitReason = "registry-behind"
)

// MaxInhibitDetailBytes is the longest detail of an inhibition.
const MaxInhibitDetailBytes = 256

// maxInhibitKeyBytes is the longest project or role of an inhibition's key.
const maxInhibitKeyBytes = 128

// Inhibition is a durable refusal of the starts of one assignment key, with
// its reason, a printable detail and, optionally, the launch it was written
// for. Only the owner's disposition lifts one; no call of this package does.
type Inhibition struct {
	Key    assignment.Key
	Reason InhibitReason
	Detail string
	Launch *assignment.LaunchID
}

// clone returns a copy that shares nothing with in.
func (in Inhibition) clone() Inhibition {
	if in.Launch != nil {
		l := *in.Launch
		in.Launch = &l
	}
	return in
}

// same says whether two inhibitions are of one key, reason and launch: the
// detail is a note and does not make another inhibition.
func (in Inhibition) same(o Inhibition) bool {
	if in.Key != o.Key || in.Reason != o.Reason || (in.Launch == nil) != (o.Launch == nil) {
		return false
	}
	return in.Launch == nil || *in.Launch == *o.Launch
}

// inhibitPayload is the payload of an inhibit record, a record of version 3
// only and of no role: the key names the lead.
type inhibitPayload struct {
	Key    assignment.Key       `json:"key"`
	Reason InhibitReason        `json:"reason"`
	Detail string               `json:"detail"`
	Launch *assignment.LaunchID `json:"launch,omitempty"`
}

func (p *inhibitPayload) inhibition() Inhibition {
	return Inhibition{Key: p.Key, Reason: p.Reason, Detail: p.Detail, Launch: p.Launch}.clone()
}

func (p *inhibitPayload) validate() error {
	switch {
	case !validAuthority(p.Key.Home):
		return invalid("inhibition key home is not 64 lower-case hex digits")
	case p.Reason != InhibitUnitWithoutRecord && p.Reason != InhibitRegistryBehind:
		return invalid("inhibition reason is not unit-without-record or registry-behind")
	}
	if err := validText("inhibition key project", p.Key.Project, maxInhibitKeyBytes, true); err != nil {
		return err
	}
	if err := validText("inhibition key role", p.Key.Role, maxInhibitKeyBytes, true); err != nil {
		return err
	}
	if err := validText("inhibition detail", p.Detail, MaxInhibitDetailBytes, false); err != nil {
		return err
	}
	if l := p.Launch; l != nil {
		if l.Epoch == 0 {
			return invalid("inhibition launch epoch 0")
		}
		if err := validIntentID(l.Intent); err != nil {
			return err
		}
	}
	return nil
}

// checkMode: an inhibit record exists in version 3 only, and is damage in a
// journal of version 1 or 2.
func (p *inhibitPayload) checkMode(v3 bool) error {
	if !v3 {
		return fmt.Errorf("an inhibition in a journal of version 1 or 2")
	}
	return nil
}
