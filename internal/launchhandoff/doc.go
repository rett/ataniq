// Package launchhandoff is the codec of the two messages that cross between
// the root launcher and the holder of a managed launch (N7 5.3), and the
// socket pair they cross on.
//
// The carrier is a SOCK_SEQPACKET socket pair that the launcher makes at
// start-holder: it keeps one end and passes the other as the standard input of
// the holder's unit. Nothing is queued on it before the start.
//
// The approved definition reaches the holder before it sends ready. The v2
// broker start request carries it to the root launcher, which copies it into the
// launch folder (see the definition subpackage).
//
// Two messages cross the socket pair, in this order:
//
//  1. Ready, from the holder to the launcher: exactly two bytes, [Version] and
//     [CodeReady], with no descriptor. A holder sends it only after it made
//     itself non-dumpable and read the kernel's ptrace floor itself, so that no
//     sibling of its user can read what comes next.
//  2. The handoff, from the launcher to the holder: [Version] followed by the
//     launch's 32 secret bytes as data, and the pseudo-terminal master of the
//     launch as the one descriptor right.
//
// The launcher sends nothing before a well-formed ready, waits for it at most
// [ReadyTimeout], sends one handoff at most and then closes its end. On
// anything else (a message of another size, version or code, a descriptor with
// the ready, end of file, silence) it sends nothing. The holder waits for the
// handoff at most [HandoffTimeout] and takes it only when it is exactly one
// message of [HandoffSize] bytes with exactly one descriptor, untruncated, and
// the descriptor is a pseudo-terminal master; it closes whatever it received
// otherwise.
//
// Every refusal is one of the package's errors, each wrapping [ErrRefused].
// No error holds a byte of a message or of the secret, and no function keeps
// a copy of the secret. Nothing here reads or writes a file: the package works
// only on the socket it is handed. It imports the standard library and
// golang.org/x/sys/unix, nothing of this module, so that the launcher and the
// holder both import it and neither imports the other.
package launchhandoff
