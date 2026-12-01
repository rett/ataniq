package wire

// crypto/hmac's Equal is crypto/subtle's ConstantTimeCompare; the package's
// import set is fixed (TestPackageImportSet) and already holds crypto/hmac.
import "crypto/hmac"

// DeskConnLen is the length of the desk_conn member of an [AttachBinding]:
// the 32 bytes of the daemon's desk connection hash as lower-case
// hexadecimal text. It is the whole hash, never a short form of it.
const DeskConnLen = 64

// AttachBinding binds a viewer ticket of a managed holder to the desk stream
// that redeemed it and to the launch it is for. The daemon registers a bound
// ticket ([OpTicket] with a binding) and presents the same binding in the
// [Hello] that carries the ticket; the holder compares the two before it
// claims a slot, sends a Welcome or takes a snapshot.
//
// Both members are the daemon's assertion. The holder cannot see the desk's
// TLS, so it compares what the daemon says and cannot verify it: the check
// catches a faulty daemon, not a dishonest one. The channel binding itself is
// the ticket issuer's, in the daemon.
//
// DeskConn is the desk connection hash the daemon asserts for the desk stream
// ([DeskConnLen] lower-case hexadecimal characters, not all zero). Launch is
// the launch the ticket is for, as [LaunchID] names it. A binding refuses a
// writer: only a viewer ticket carries one.
//
// The desk connection hash never goes into a log: [AttachBinding.String] and
// [AttachBinding.GoString] leave it out, and so does every refusal of this
// package.
type AttachBinding struct {
	DeskConn string   `json:"desk_conn" wire:"required"`
	Launch   LaunchID `json:"launch" wire:"required"`
}

func (b *AttachBinding) validate() error {
	if err := checkHex("desk_conn", b.DeskConn, DeskConnLen); err != nil {
		return err
	}
	zero := true
	for i := 0; i < len(b.DeskConn); i++ {
		if b.DeskConn[i] != '0' {
			zero = false
		}
	}
	if zero {
		return invalidf("desk_conn is all zero (unset)")
	}
	return b.Launch.validate()
}

// Validate checks both members of the binding.
func (b AttachBinding) Validate() error { return b.validate() }

// Equal reports whether two bindings are the same: the desk connection hash
// compared in constant time, the launch as a value.
func (b AttachBinding) Equal(o AttachBinding) bool {
	same := hmac.Equal([]byte(b.DeskConn), []byte(o.DeskConn))
	return same && b.Launch == o.Launch
}

// String never prints the desk connection hash or the launch intent, so a %v
// of a binding, or of a request or a Hello that holds one, cannot log them.
func (b AttachBinding) String() string { return "wire.AttachBinding{redacted}" }

// GoString is String, for %#v.
func (b AttachBinding) GoString() string { return b.String() }

// checkBind checks an optional binding member as it was decoded: b is the
// value and present says the member was in the payload. A present null is
// refused: the member is either a whole binding or left out.
func checkBind(b *AttachBinding, present bool) error {
	if b == nil && present {
		return invalidf("bind is null")
	}
	return nil
}
