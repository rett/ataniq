// Package brokerwire is the wire of the root launcher's broker socket: the
// request and reply kinds, their canonical bodies and the closed list of
// refusal codes. The daemon's client (internal/launcher/client) and the
// launcher's server (internal/launcher) both speak it; nothing else does.
//
// A message is one frame of internal/homegate/frame (version 1) whose body is
// canonical JSON, at most [frame.MaxFrame] bytes, decoded strictly: an unknown,
// missing or duplicate member, a body that is not its own canonical encoding
// and trailing bytes are all refused. Every request carries a sequence number
// the reply repeats.
//
// What a request can say is small on purpose. A launch request carries the
// signed launch record line exactly as the home wrote it (without its LF).
// The v2 start-holder carries the approved definition envelope (version, 32-byte
// definition digest and the bounded canonical start card), which the launcher
// forwards into the launch folder. The old start kind is refused.
// start-holder also carries the launch's secret ([HolderSecret], 64 lower-case
// hex digits, not all zero), which the daemon drew and which the launcher
// hands only to the launch's holder; no reply ever carries it, every fmt verb
// prints it as "redacted", and start-workload and retire refuse the member as
// unknown. A request about one unit adds the unit name; a signal or an emptiness proof
// adds the signal and the invocation and control group the daemon recorded;
// the consumed-name query carries only a name. No request has a member for an
// executable, an argument vector, a user, a group, a slice, an environment, a
// working directory, a limit, a property, an authority, an incarnation, a home
// key or a log ID: the launcher takes all of them from root's files, so a
// request cannot set the trust root. A request with such a member is not a
// request.
//
// A reply is [OK] or [Refused]. An OK carries the sequence number and at most
// one of a unit state, an emptiness answer and a consumed-name answer. A
// refusal carries the sequence number, one code of the closed list [Codes] and
// a short detail that never holds record bytes, key material or file content.
//
// The package is pure. It imports the standard library and
// internal/homegate/frame and internal/launchhandoff/definition, has no build constraint and does no I/O but the
// reads and writes it is handed.
package brokerwire
