package controlcard

// Schema names a control card.
const Schema = "ataniq.control-card/1"

// The kinds of a control card. A card has exactly one kind and the block of
// that kind (see [Card]).
const (
	// KindWindow asks to open a control window.
	KindWindow = "window"
	// KindRenew asks to replace the open window with a new one.
	KindRenew = "renew"
	// KindUnlock asks to unlock a locked desk and bring its brake back.
	KindUnlock = "unlock"
)

// The operations a window may allow, in the one order a card lists them.
const (
	OpStop      = "stop"
	OpStart     = "start"
	OpSend      = "send"
	OpInterrupt = "interrupt"
)

// The words that say what locked a desk.
const (
	LockedByConsole = "console"
	LockedBySeat    = "seat"
)

// The caps of a card.
const (
	// MaxCardBytes caps the canonical bytes of a card.
	MaxCardBytes = 16 << 10
	// MaxTargets caps the targets of a window and the leads of a renewal's
	// queue.
	MaxTargets = 16
	// MaxCount caps a count a card shows: held sends, queued sends,
	// operations, connections, credentials.
	MaxCount = 1 << 20
	// MaxWindowSeconds caps both limits of a window: a day.
	MaxWindowSeconds = 24 * 3600
)

// Card is a control card: what the owner is shown on the seat, and approves
// or denies with a fresh passkey assertion over [Card.Challenge]. It is a
// record of the daemon's own, not a Qargi approval request. Every field is
// under the card's digest and so under the assertion, and every card has its
// own [Card.Code].
//
// The common fields are on every kind. The block of the kind follows: Window
// for a window and a renewal (a renewal adds Renew) and Unlock for an unlock,
// and no other block. Desk.Conn is present on the kinds that come from a desk
// connection and absent on an unlock, which the owner raises with no
// connection.
//
// A Card is a value. The zero Card is no card: [Encode] refuses it.
type Card struct {
	// Schema is [Schema].
	Schema string `json:"schema"`
	// Kind is one of the kinds.
	Kind string `json:"kind"`
	// ID names the card: [ownerwire.ValidControlCardID]. A decision carries
	// it beside the card's digest.
	ID string `json:"id"`
	// Code is the card's short code (see [Coder]): in the digest, so a
	// decision binds the code the owner compared with the console's.
	Code string `json:"code"`
	// Home is the home the card is for.
	Home Home `json:"home"`
	// Desk is the desk principal the card is about.
	Desk Desk `json:"desk"`
	// Requested is when the daemon raised the card.
	Requested string `json:"requested"`
	// SeatKeys is the number of paired credentials on the seat.
	SeatKeys int `json:"seat_keys"`

	// Window is the window block, for a window and a renewal.
	Window *Window `json:"window,omitempty"`
	// Renew is the renewal block, for a renewal.
	Renew *Renew `json:"renew,omitempty"`
	// Unlock is the unlock block, for an unlock.
	Unlock *Unlock `json:"unlock,omitempty"`
}

// Home names the home a card is for, and the gate that raised it.
type Home struct {
	// Name is the home's display name.
	Name string `json:"name"`
	// Gate is the gate's key fingerprint, 64 lower-case hexadecimal digits;
	// the card draws its first 6 and last 2.
	Gate string `json:"gate"`
}

// Desk names the desk principal of a card.
type Desk struct {
	// Account is the Unix account of the desk on the AI host.
	Account string `json:"account"`
	// Principal is the desk principal, such as "desk:owner".
	Principal string `json:"principal"`
	// Conn is the connection the request came on, or nil for an unlock.
	Conn *Conn `json:"conn,omitempty"`
}

// Conn is what a card says of the control connection of its request. The
// daemon reports it; the seat labels it as the AI host's claim.
type Conn struct {
	// Hash is the SHA-256 of the connection id, 64 lower-case hexadecimal
	// digits. The id never goes on the wire in clear.
	Hash string `json:"hash"`
	// Nonce is the request's nonce: 16 to 64 lower-case hexadecimal digits.
	Nonce string `json:"nonce"`
	// Opened is when the desk session opened.
	Opened string `json:"opened"`
	// Count is the number of control connections of the principal.
	Count int `json:"count"`
}

// Launch names one launch of a role: the role epoch and the intent the home
// drew. A card shows it as the epoch and the first 6 digits of the intent
// ([Launch.Short]); the digest holds it whole.
type Launch struct {
	// RoleEpoch is the role epoch, an unsigned decimal.
	RoleEpoch string `json:"role_epoch"`
	// Intent is the launch intent, 32 lower-case hexadecimal digits.
	Intent string `json:"launch_intent"`
}

// Lead names a lead by the home's target: authority, project, role,
// generation and binding id.
type Lead struct {
	// Authority is the 64-digit instance authority of the home.
	Authority string `json:"authority"`
	// Project and Role name the row.
	Project string `json:"project"`
	Role    string `json:"role"`
	// Generation is the head's generation, an unsigned decimal.
	Generation string `json:"generation"`
	// BindingID is the head's binding id.
	BindingID string `json:"binding_id"`
}

// Target is one lead of a window, at the launch the window names.
type Target struct {
	Lead   Lead   `json:"lead"`
	Launch Launch `json:"launch"`
}

// Closed says when the last window of the principal closed, and why.
type Closed struct {
	At string `json:"at"`
	// Reason is a word such as "idle" or "lock".
	Reason string `json:"reason"`
}

// Window is the window block: what a window, or the window a renewal would
// open in place of the current one, allows.
type Window struct {
	// Targets are the leads, each at its launch, 1 to [MaxTargets].
	Targets []Target `json:"targets"`
	// Ops are the operations allowed, in the order of [OpStop] to
	// [OpInterrupt], with none twice.
	Ops []string `json:"ops"`
	// IdleSeconds and AbsoluteSeconds are the two limits: the window closes
	// after IdleSeconds without an operation that changed a lead, and at
	// ClosesBy at the latest.
	IdleSeconds     int    `json:"idle_seconds"`
	AbsoluteSeconds int    `json:"absolute_seconds"`
	ClosesBy        string `json:"closes_by"`
	// OtherWindowOpen says whether another window of the principal is open.
	OtherWindowOpen bool `json:"other_window_open"`
	// LastClosed is the principal's last closed window, or nil for none.
	LastClosed *Closed `json:"last_closed,omitempty"`
	// Held is the number of held sends waiting.
	Held int `json:"held"`
}

// Queued is the number of sends one lead has queued.
type Queued struct {
	Lead  Lead `json:"lead"`
	Count int  `json:"count"`
}

// Renew is the renewal block: the current window it would replace.
type Renew struct {
	// Epoch is the current window epoch the card is bound to.
	Epoch int `json:"epoch"`
	// Opened is when the current window opened.
	Opened string `json:"opened"`
	// Operations is the count of operations, as the AI host reports it.
	Operations int `json:"operations"`
	// Queued are the sends that become held at renewal, by lead.
	Queued []Queued `json:"queued"`
}

// Unlock is the unlock block: why the desk is locked.
type Unlock struct {
	LockedAt string `json:"locked_at"`
	// LockedBy is [LockedByConsole] or [LockedBySeat].
	LockedBy string `json:"locked_by"`
	// Held is the number of held sends waiting.
	Held int `json:"held"`
	// BrakeRestored says that approving brings the brake back. It is true.
	BrakeRestored bool `json:"brake_restored"`
}
