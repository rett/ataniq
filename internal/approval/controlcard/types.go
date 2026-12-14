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
	// KindStart asks to start one lead, under an open window.
	KindStart = "start"
	// KindUnlock asks to unlock a locked desk and bring its brake back.
	KindUnlock    = "unlock"
	KindKeyRemove = "key-remove"
	KindKeyAdd    = "key-add"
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

// DecisionKindSeatStart is the kind of the decision member of a launch
// record that rests on a start card.
const DecisionKindSeatStart = "seat-start"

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
// for a window and a renewal (a renewal adds Renew), Start for a start and
// Unlock for an unlock. A key change has only AddKey or RemoveKeyID and
// an empty Desk. Only the three kinds from a desk connection have Desk.Conn.
//
// A Card is a value. The zero Card is no card: [Encode] refuses it.
type Card struct {
	// Schema is [Schema].
	Schema string `json:"schema"`
	// Kind is one of the six kinds.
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
	// Start is the start block, for a start.
	Start *Start `json:"start,omitempty"`
	// Unlock is the unlock block, for an unlock.
	Unlock      *Unlock `json:"unlock,omitempty"`
	RemoveKeyID string  `json:"remove_key_id,omitempty"`
	AddKey      *AddKey `json:"add_key,omitempty"`
}

// AddKey binds the proposed credential to its seat principal. The kind,
// AAGUID and backup flags are claims made at registration.
type AddKey struct {
	// An absent principal binds the key to this gate's unbound owner.
	Principal        string   `json:"principal,omitempty"`
	ID               string   `json:"id"`
	CredentialSHA256 string   `json:"credential_sha256"`
	KeySHA256        string   `json:"key_sha256"`
	Words            []string `json:"words"`
	Kind             string   `json:"kind"`
	AAGUID           string   `json:"aaguid"`
	BackupEligible   bool     `json:"backup_eligible"`
	BackupState      bool     `json:"backup_state"`
	Expires          string   `json:"expires"`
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
	// Hash is the connection hash of the connection id, 64 lower-case
	// hexadecimal digits: the SHA-256 of the domain string
	// "ataniq-desk-conn/1" and a zero byte, then the 16 bytes of the id (the
	// daemon's clientapi.ConnID.Hash, which an attach ticket binds, so the
	// card and the ticket name a connection by one value). The id never goes
	// on the wire in clear.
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

// Target is one lead of a window. An absent launch holds the lead at no
// launch. Its first start needs its own card and rebinds the target before a
// stop is possible. The phone shows "no launch yet".
type Target struct {
	Lead   Lead    `json:"lead"`
	Launch *Launch `json:"launch,omitempty"`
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

// Key is the key of a row of the home's registry.
type Key struct {
	Home    string `json:"home"`
	Project string `json:"project"`
	Role    string `json:"role"`
}

// Head is the part of a row's head a start card covers.
type Head struct {
	BindingID  string `json:"binding_id"`
	Generation string `json:"generation"`
}

// Supersedes is the launch a start follows, and how it ended.
type Supersedes struct {
	RoleEpoch string `json:"role_epoch"`
	Intent    string `json:"launch_intent"`
	// Outcome is a word such as "stopped".
	Outcome string `json:"outcome"`
}

// RequestValues are the values of the start card that the bind-launch request
// carries under the same names: key, head.generation, head.binding_id, role,
// supersedes and profile_digest. A nil Supersedes is the request's null (the
// role's first launch, written null by [RequestValues.Bytes]); on the card it
// is absent.
type RequestValues struct {
	Key  Key    `json:"key"`
	Head Head   `json:"head"`
	Role string `json:"role"`
	// The tag leaves a nil one out, as the card does; Bytes writes it null.
	Supersedes    *Supersedes `json:"supersedes,omitempty"`
	ProfileDigest string      `json:"profile_digest"`
}

// Definition is the lead definition the profile digest covers.
type Definition struct {
	Revision string `json:"revision"`
	SHA256   string `json:"sha256"`
}

// Provider is the provider and the launch policy of the start.
type Provider struct {
	Name           string `json:"name"`
	Build          string `json:"build"`
	PermissionMode string `json:"permission_mode"`
	Class          string `json:"class"`
	// The three launch rules of a managed start. A card whose start would
	// break one is not raised, so each must be true.
	RemoteControlOff     bool `json:"remote_control_off"`
	WorkspaceHooksOff    bool `json:"workspace_hooks_off"`
	HookSettingsReadOnly bool `json:"hook_settings_read_only"`
}

// Sandbox is the sandbox profile and the egress policy of the start.
type Sandbox struct {
	Profile        string `json:"profile"`
	Revision       string `json:"revision"`
	Egress         string `json:"egress"`
	EgressRevision string `json:"egress_revision"`
}

// Skills holds the bounded display of the pins in the managed inputs file.
// Definition.SHA256 binds the complete list, including any omitted rows.
type Skills struct {
	InstructionSHA256 string      `json:"instruction_sha256"`
	Packs             []SkillPack `json:"packs"`
	More              int         `json:"more"`
}
type SkillPack struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

const MaxSkillRows = 16

// Start is the start block: one lead to start, under the open window.
type Start struct {
	// WindowOpened and WindowEpoch name the window the start is under.
	WindowOpened string `json:"window_opened"`
	WindowEpoch  int    `json:"window_epoch"`
	// The request values: see [RequestValues].
	Key           Key         `json:"key"`
	Head          Head        `json:"head"`
	Role          string      `json:"role"`
	Supersedes    *Supersedes `json:"supersedes,omitempty"`
	ProfileDigest string      `json:"profile_digest"`
	// The values the profile digest and the launch-policy verdict cover.
	Definition Definition `json:"definition"`
	Provider   Provider   `json:"provider"`
	Sandbox    Sandbox    `json:"sandbox"`
	Workspace  string     `json:"workspace"`
	Budget     string     `json:"budget"`
	Skills     *Skills    `json:"skills,omitempty"`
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

// Decision is the decision member of a launch record that rests on a start
// card (kind [DecisionKindSeatStart]): the card, the digest of what it
// showed, and when the owner decided. The home copies it from the request.
type Decision struct {
	Kind       string `json:"kind"`
	CardID     string `json:"card_id"`
	CardSHA256 string `json:"card_sha256"`
	DecidedAt  string `json:"decided_at"`
}
