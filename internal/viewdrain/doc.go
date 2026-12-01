// Package viewdrain is the record of a view revocation and the rule for when
// it is complete. CF01 fences a revoked viewer in three places: the daemon's
// own relay (the local senders), the holder (its queues, slots and tickets) and
// the issuer (its held slots). This package holds what the daemon knows of the
// first two. It makes no file, no socket and no clock: the durable sink, the
// local stop and the holders' drain are the caller's.
//
// A [Revocation] names the revoked subject, a revision that rises, and the
// holders ([Target]) with the desk connections to fence at each. A [Record] is
// one entry of the caller's [Sink]: begun, local-stopped, receipt and complete.
// [Replay] rebuilds a [Log] from the durable records and refuses any disorder.
//
// The package imports the standard library only, and neither os, net, syscall
// nor a logger. Every String and GoString of its types leaves the desk
// connection hashes out.
package viewdrain
