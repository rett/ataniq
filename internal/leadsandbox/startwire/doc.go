// Package startwire holds the wire of the starter's connection on a managed
// holder's start socket: five kinds of frame ("hello", "start", "ready",
// "launch" and "end"), the largest size of each, the base64 member that
// carries the encoded spec, the closed list of codes an "end" frame may
// carry, the one admission byte of the gate connection, and the plain forms
// of the launch tuple and of the start walk that cross the wire.
//
// The package is pure computation over an [io.Reader] and an [io.Writer]. It
// does no I/O of its own: it opens no file, no socket and no process, keeps
// no time, reads ahead of nothing, logs nothing and holds no state a caller
// can change. It imports only the standard library and carries no build
// constraint.
//
// A frame is a 4-byte big-endian length, one kind byte and a body. The length
// counts the kind byte and the body. The body is one JSON object, and the
// reader accepts only the canonical bytes of what it decodes to: the members
// in the order of the types here, no white space, duplicate, unknown member,
// null or trailing byte, standard base64 with padding. The encoder never
// writes a value the decoder would refuse.
//
// Every refusal is an [*Error] that wraps [ErrRefused]. Its Code is one of the
// four wire codes ([CodeStartVersion], [CodeStartMalformed],
// [CodeStartOversize], [CodeStartOrder]), so a starter can put it into its
// "end" frame unchanged, and its Reason is a fixed text of this package. No
// refusal holds a byte the peer sent.
//
// No frame carries a path to open, a program to run, a descriptor or a
// release. The one list of paths is the holder's own folders in "start",
// which the starter writes into the spec and never opens.
//
// The package leaves two things to others: the judgement of every value (it
// only bounds and carries a stem, a tuple, a digest, a step name or a version
// line), and the report line and the release frame of the gate connection,
// of which only the admission byte [GateAdmit] is this package's.
package startwire
