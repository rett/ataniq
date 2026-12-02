//go:build linux

package sandboxstart

import (
	"errors"
	"time"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
)

// ErrAgentDigest is wrapped by a refusal of the agent's file: its SHA-256 is
// not the one root's inputs pin (the holder's later code agent-digest).
var ErrAgentDigest = errors.New("sandboxstart: the agent's file is not its pinned digest")

// HolderHost is the holder's host-only seam of a managed start: what the
// holder can see across the UID line, which is never the workspace. It is not
// System: the holder runs no workspace step, and System does not grow.
type HolderHost interface {
	// CheckSources checks every source the inputs name that is not under the
	// workspace, and every executable: opened by the read rule, owned by the
	// rule's owner and not writable by group or others; the three executables
	// and the agent hashed from the descriptor (an agent whose hash is not
	// agentSHA256 wraps ErrAgentDigest), the managed settings and the seccomp
	// file against their digests.
	CheckSources(in Inputs, agentPath, agentSHA256 string) ([]ExeRecord, error)
	// HostRows gives the real path of each row of the host and which optional
	// rows the host has, for the rows of the host and the symbolic-link rows
	// only, as a scratch start's build step says them.
	HostRows(pin profile.Inputs) (sources map[string]string, present map[string]bool, err error)
	NewCanary() (*assert.Canary, error)
	Assert() assert.System
	Now() time.Time
}
