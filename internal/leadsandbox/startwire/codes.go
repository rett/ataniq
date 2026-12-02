// The closed list of codes an "end" frame carries, and the one error type of
// the package.

package startwire

// The codes of an "end" frame, in the order of the design note. The first
// says the child ended; the next four are the wire's own refusals; the others
// are the starter's words for a step that failed. A holder's own reasons for
// giving up (a silent workload, noise on the gate connection) are the
// holder's status and are not codes of this list.
const (
	CodeExited           = "exited"
	CodeStartVersion     = "start-version"
	CodeStartMalformed   = "start-malformed"
	CodeStartOversize    = "start-oversize"
	CodeStartOrder       = "start-order"
	CodeStartPeer        = "start-peer"
	CodeStartLaunch      = "start-launch"
	CodeInputsRefused    = "inputs-refused"
	CodeToolRefused      = "tool-refused"
	CodeWorkspaceBusy    = "workspace-busy"
	CodeWorkspaceRefused = "workspace-refused"
	CodePlanNoRelease    = "plan-no-release"
	CodePlanMismatch     = "plan-mismatch"
	CodeSpecRefused      = "spec-refused"
	CodeCheckFailed      = "check-failed"
	CodeLaunchFailed     = "launch-failed"
	CodeHolderGone       = "holder-gone"
)

// Codes returns the codes of an "end" frame, in the order of the list above.
// Every call returns a new slice, so a caller that changes it changes nothing
// for the next call.
func Codes() []string {
	return []string{
		CodeExited,
		CodeStartVersion,
		CodeStartMalformed,
		CodeStartOversize,
		CodeStartOrder,
		CodeStartPeer,
		CodeStartLaunch,
		CodeInputsRefused,
		CodeToolRefused,
		CodeWorkspaceBusy,
		CodeWorkspaceRefused,
		CodePlanNoRelease,
		CodePlanMismatch,
		CodeSpecRefused,
		CodeCheckFailed,
		CodeLaunchFailed,
		CodeHolderGone,
	}
}

// ValidCode says whether code is one of [Codes], byte for byte.
func ValidCode(code string) bool {
	for _, c := range Codes() {
		if c == code {
			return true
		}
	}
	return false
}

// refusal is the type of [ErrRefused]. A constant of a string type cannot be
// reassigned by a caller, as a variable could.
type refusal string

func (e refusal) Error() string { return string(e) }

// ErrRefused is what every [*Error] wraps: errors.Is(err, ErrRefused) says
// that this package refused a frame, whatever the check.
const ErrRefused = refusal("startwire: frame refused")

// Error is a refusal of a frame, by the reader or by [Write]. Code is one of
// the four wire codes ([CodeStartVersion], [CodeStartMalformed],
// [CodeStartOversize], [CodeStartOrder]). Reason is a fixed text of this
// package, chosen by the check that refused; it holds no byte the peer sent,
// no member name and no value.
type Error struct {
	Code   string
	Reason string
}

func (e *Error) Error() string { return "startwire: " + e.Code + ": " + e.Reason }

// Is makes errors.Is(err, ErrRefused) true for every refusal.
func (e *Error) Is(target error) bool { return target == ErrRefused }

func refuse(code, reason string) *Error { return &Error{Code: code, Reason: reason} }
