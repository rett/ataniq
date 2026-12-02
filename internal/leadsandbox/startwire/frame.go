// The constants of the frame: its version, its kinds and their bounds, the
// bound of a spec, and the admission byte of the gate connection.

package startwire

// Version is the one value of the member v of every body.
const Version = 1

// MaxSpecBytes is the most bytes the member spec of a "ready" body holds
// before base64. It equals assert.MaxSpecBytes; this package may not import
// that one, so it has its own, and the row that imports both holds the two
// equal with a test.
const MaxSpecBytes = 256 << 10

// GateAdmit is the one byte the holder writes on the gate connection, after
// its peer check passed. Nothing else of the gate connection is in this
// package: the report line and the release frame are not framed here.
const GateAdmit byte = 0x06

// Kind is the kind byte of a frame.
type Kind byte

// The five kinds, in the order of the conversation.
const (
	KindHello  Kind = 1
	KindStart  Kind = 2
	KindReady  Kind = 3
	KindLaunch Kind = 4
	KindEnd    Kind = 5
)

// Bound is the largest value of the length field of a frame of the kind: the
// kind byte and the body. It is 0 for a byte that is not a kind.
func Bound(k Kind) int {
	switch k {
	case KindHello:
		return 1 << 10
	case KindStart:
		return 16 << 10
	case KindReady:
		return 520 << 10 // twice the largest spec, plus 8 KiB
	case KindLaunch:
		return 1 << 10
	case KindEnd:
		return 2 << 10
	}
	return 0
}
