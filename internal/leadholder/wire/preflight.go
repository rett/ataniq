package wire

// PreflightRefused is the generic word for a holder's pre-handoff refusal.
const PreflightRefused = "holder-preflight-refused"

// The position is the code's byte on the launcher's private carrier.
// Append new codes. Zero and unassigned bytes mean a generic refusal.
var preflightCodes = [...]string{
	PreflightRefused, "launch-dir", "activation-off", "activation-invalid", "activation-mismatch",
	"instance-file", "launch-record", "binding-mismatch", "executable", "build-mismatch",
	"projects-file", "sandbox-inputs", "agent-digest", "skills-digest", "hook-folder",
	"state-folder", "managed-not-ready", "launch-handoff",
}

// PreflightCode looks up a refusal at a trust boundary.
func PreflightCode(code string) string {
	if preflightIndex(code) >= 0 {
		return code
	}
	return PreflightRefused
}

// preflightIndex is the code's position in preflightCodes, or -1. A loop
// keeps the package's fixed import set (inject_hold_test.go).
func preflightIndex(code string) int {
	for i, c := range preflightCodes {
		if c == code {
			return i
		}
	}
	return -1
}

// PreflightPacket encodes the holder's final decision before handoff.
// The three bytes distinguish it from the two-byte ready message.
func PreflightPacket(code string) [3]byte {
	index := preflightIndex(code)
	return [3]byte{1, 2, byte(max(index, 0))}
}

// ReadPreflightPacket returns "" unless the whole packet is a refusal.
func ReadPreflightPacket(b []byte) string {
	if len(b) != 3 || b[0] != 1 || b[1] != 2 {
		return ""
	}
	if int(b[2]) >= len(preflightCodes) {
		return PreflightRefused
	}
	return preflightCodes[b[2]]
}
