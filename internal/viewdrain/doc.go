// Package viewdrain is the record of a view revocation and the rule for when
// it is complete. CF01 fences a revoked viewer in three places: the daemon's
// own relay (the local senders), the holder (its queues, slots and tickets) and
// the issuer (its held slots). This package holds what the daemon knows of the
// first two and decides when the revocation may be called done. It makes no
// file, no socket and no clock: the durable sink, the local stop and the
// holders' drain are the caller's.
//
// # The rule
//
//   - Record before dispatch. [Log.Begin] appends a begun record, which carries
//     the whole revocation (its ID, revision, subject and the targets with the
//     desk connections to fence), through the caller's [Sink] before it calls
//     anything else. A sink error ends the run with nothing dispatched and the
//     log unchanged.
//   - The local stop. The caller's [StopLocal] closes the daemon's own senders
//     of the revoked connections. When it returns nil the log appends
//     local-stopped. A stop error leaves the revocation pending; the drains
//     still run, since a holder that has dropped a viewer is safer than one
//     that has not.
//   - The drains. Each target's holder is sent its drain through a [Drainer],
//     concurrently, each under its own timeout. A receipt is recorded only when
//     it names the revocation's ID and revision and the incarnation of the
//     target that was asked. Anything else is ignored, and the target stays
//     missing.
//   - Complete. The log appends complete only when the local senders have
//     stopped and every target has a recorded receipt for that revision. A hung
//     or absent holder, a stop that failed or a receipt for another revision
//     leaves the revocation pending, and it stays visible in [Log.Pending].
//   - Redo before listen. After a crash [Replay] rebuilds the log from the
//     durable records. [Log.Redo] sends the missing steps again, and
//     [Log.ReadyToListen] is true once every pending revocation has had its
//     steps sent in this process. A revocation that is still pending after that
//     stays pending, and its subject stays refused: [Log.Revoked] is the
//     tombstone the caller checks before it admits or enrolls that subject.
//
// # What a receipt proves
//
// A receipt is the holder's word that it dropped its own queues, slots and
// tickets for the named desk connections and that its senders have returned.
// It does not prove that no byte reached the desk: bytes already sent can
// arrive. The daemon's own stop ends what it relays.
//
// # The sink
//
// The sink is the caller's: the control journal, later, so there is no second
// append-only file here. This package asks only that Append return nil once
// the record is durable. Records carry no desk connection hash except the
// begun record's targets, which a sink must treat as it treats any connection
// hash: never in a log line. Every String and GoString of this package leaves
// the hashes out.
//
// The package imports the standard library only, and neither os, net, syscall
// nor a logger.
package viewdrain
