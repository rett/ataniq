package clientapi

import (
	"strconv"
	"strings"
)

// OpDirectoryList reads the rows visible to the verified principal. Use the
// target advertising this operation in a v2 hello. If a changed directory
// makes the target stale, obtain a fresh hello.
const OpDirectoryList = "directory.list"

// DirectoryTarget identifies one assigned project lead (target v2): its
// executing authority, project and role, and the generation and binding ID of
// the home's ledger row that assigns it. A relaunch keeps the target; an
// ownership commit, which moves the generation and the binding, changes it.
// The launch is not part of the target: the row carries it.
type DirectoryTarget struct {
	Authority  string `json:"authority"`
	ProjectID  string `json:"project_id"`
	LeadRole   string `json:"lead_role"`
	Generation uint64 `json:"generation"`
	BindingID  string `json:"binding_id"`
}

// ID encodes the five fields in declaration order after "lead2/". Each UTF-8
// field has a decimal byte length, a colon and its bytes. Unsigned integers
// use decimal without leading zeroes. Clients compare the entire opaque ID.
func (t DirectoryTarget) ID() string {
	var b strings.Builder
	b.WriteString("lead2/")
	for _, field := range []string{t.Authority, t.ProjectID, t.LeadRole,
		strconv.FormatUint(t.Generation, 10), t.BindingID} {
		b.WriteString(strconv.Itoa(len(field)))
		b.WriteByte(':')
		b.WriteString(field)
	}
	return b.String()
}

// DirectoryLaunch names one launch of a lead: the role epoch and the 128-bit
// intent the home allocated for it. The epoch alone never names a launch.
type DirectoryLaunch struct {
	Epoch  uint64 `json:"epoch"`
	Intent string `json:"intent"`
}

// Valid reports an epoch of at least 1 and an intent of exactly 32 lower-case
// hex digits.
func (l DirectoryLaunch) Valid() bool {
	if l.Epoch == 0 || len(l.Intent) != 32 {
		return false
	}
	for i := 0; i < len(l.Intent); i++ {
		if c := l.Intent[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ID is the opaque launch ID, "launch/" followed by the decimal epoch, a
// slash and the intent. It is the one form a desk or console client compares
// and passes on as a launch ID; for a valid launch it is printable ASCII with
// no space, at most 60 bytes.
func (l DirectoryLaunch) ID() string {
	return "launch/" + strconv.FormatUint(l.Epoch, 10) + "/" + l.Intent
}

// DirectoryRow carries the opaque target and its qualified identity. The
// display name can repeat. ConversationID stays empty and ConversationAvailable
// false until the home has an authoritative conversation binding.
//
// Launch is the lead's current launch, null for a lead never launched. Stale
// is true when the row was not confirmed by a fresh verified snapshot of the
// home, for instance a row taken from the daemon's registry while the home is
// down; StaleReason then names why, as a short word, and is empty exactly when
// Stale is false.
//
// Removed is true when root's mark names the project as removed and every role
// of it is at rest. The row and its target are unchanged: a client may show the
// row apart but must keep every operation on it.
type DirectoryRow struct {
	DirectoryTarget
	Target                string           `json:"target"`
	Launch                *DirectoryLaunch `json:"launch"`
	Stale                 bool             `json:"stale"`
	StaleReason           string           `json:"stale_reason"`
	DisplayName           string           `json:"display_name"`
	Coordinators          *int             `json:"coordinator_count,omitempty"`
	DialogWaiting         *bool            `json:"dialog_waiting,omitempty"`
	Removed               bool             `json:"removed,omitempty"`
	ConversationID        string           `json:"conversation_id"`
	ConversationAvailable bool             `json:"conversation_available"`
}

// DirectoryListResult contains only this principal's locally assigned leads.
type DirectoryListResult struct {
	Rows []DirectoryRow `json:"rows"`
}
