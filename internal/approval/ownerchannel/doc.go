// Package ownerchannel is the host's side of an approval card: it takes a
// lead's request through building, verification and planning, takes the
// owner's decision, hands it to the door and carries it out, and answers the
// reads of the owner connection.
//
// It is a pure service. It opens no socket, runs no git and reads and writes
// no file but the journal, which the caller opens and hands over. Everything
// else that happens outside it is an interface this package declares, and
// the daemon's adapters satisfy them in Part 2: the door (package door's
// interface), the merge builder ([Merger]), the intake ([Intake]: the review
// and the summary, the fresh values at a use, the ref update, and what the
// mirror shows), the verifier ([Verifier]), the mailbox ([Mailbox]) and the
// clock. The tests of this package use fakes for them, the stand-in door of
// package doortest, and the real journal in a temporary folder.
//
// Nothing here is a command. No program imports this package in Part 1.
// Everything is provisional until the joint contract with the planner's
// project is agreed.
//
// # The flow of a request
//
// [Service.Submit] is owner-channel 4.2, steps 2 to 8. The door admits the
// request; the request waits in the state collected until it has the one
// verification slot of the host; in the state verifying the intake resolves
// the feature and the target, the merge builder writes and pins the merge,
// the verifier runs the suite on it and the intake reviews it; then the door
// plans it into a pending record. Anything but a clean verification refuses
// the request verification-failed and makes no card. A refusal of the intake
// (resolving or reviewing) reaches the lead with its own code when the code is
// one of feature-name, feature-moved, record-too-large, binding-mismatch and
// request-invalid; any other failure of the intake is request-invalid with a
// fixed line. Every refusal is
// answered in the lead's mailbox, undoes the pin, ends the request at the
// door through [RequestEnder] when there is one, and is counted. The count
// from the first card, whether the request would have met the First
// template's terms, is journaled for every request.
//
// # The flow of a decision
//
// [Service.Decide] is steps 9 to 11. A frame is checked in this order: the
// decider (a value the caller passes in [Source]; this package inspects no
// peer), the frame's form, presence, the pending record's state, the binding
// digest, and for an approve that the sign-offs equal the flagged list. A
// refusal the journal has a kind for is journaled as refused with its code.
// An approve past the project's limit for the day is journaled as held and
// comes back as a pending card with the held mark; it is never handed to the
// door. A deny is never held and does not count as a use.
//
// Otherwise the service fills the fields of the decision record that the
// daemon owns, journals the record, hands the same bytes to the door, and
// marks the decision delivered. An approve goes on: the intake reads the
// repository again, the door's Use consumes the approval, the intake applies
// the ref update, the door settles, and the journal keeps the outcome. An
// outcome that is unknown stays and waits for the owner: only [Service.Dispose],
// on his word, moves it on.
//
// # Append first, and a restart
//
// The journal is written before anything acts on its entry: the decision
// before the door sees it. Steps that cannot be journaled first (the door's
// use, the ref update) are followed by the entry, and a restart reads what
// the door and the mirror say. [New] runs the restart, and [Service.Tick] may
// run it again; every step is safe to repeat:
//
//   - a journaled decision that was not delivered is delivered once;
//   - an approval that was delivered and has no outcome continues from the
//     door's state, and one the door already used is settled from what the
//     intake says the mirror shows: applied, not-applied, else unknown. It
//     is never applied again;
//   - a held decision delivers nothing;
//   - a decision the door holds and the journal lacks is refused: an alert
//     is journaled and the approval is never used, while others go on;
//   - a held card whose pending record ran out is closed, and one that
//     ended at the door another way is not listed as pending.
//
// When the journal answers [ownerjournal.ErrUncertain] to a call, the
// service closes it, opens it again through [Config.Reopen] and does the
// restart, and tells the caller [ErrJournalReopened]: it never reports such
// an append as a refusal.
//
// A test stops the service between two steps with [Config.Fault], then
// starts a new service on the same journal and door.
//
// # Time
//
// The service reads the clock through [Config.Now]. A clock that moves back
// by more than a minute refuses uses until a new service starts (owner-channel
// 7.1). A day, for the limit, is a calendar day in the location of the
// clock's times.
//
// # The operations of the owner connection
//
// [Service.List], [Service.Show], [Service.Paths], [Service.Patch],
// [Service.Limit], [Service.LimitSet], [Service.Beat] and [Service.Looked]
// (and the pairing operations below) return the result types of package ownerwire, so that the daemon only has
// to register them. [Service.Decide] takes the frame type of the same
// package.
//
// # The seat's authentication
//
// The authentication of the seat is package seatauth's, a leaf that a command
// which may not import this package can import: the login challenge and the
// login, the store of the outstanding challenges, the check of an assertion
// against a stored key (through package credkind), the memory of the sign
// counters and the pairing, whose seat side is redeemed through package
// seatpair. The service builds one [seatauth.Auth] in [New], from its own
// [Config] and its clock, notice and notice-about callbacks, and calls it for
// the login, for the challenge, the key, the kind policy, the verification and
// the counter of a decision, and for the five pairing operations. What the
// leaf does not hold stays here: the frame of a decision and its checks
// against the pending record, the journal and the door, the authorisation of
// the desk's pairing writes ([Source].Decider and presence), the revocation
// of a key, and the service's lifecycle. The leaf has errors of its own,
// each with the word the gate answers it with; auth.go maps every one to the
// error of this package of the same name, which keeps its identity, text and
// word. Nothing changed for a caller of the service but the prefix of a few
// texts that come from the leaf and have no sentinel of this package: the
// random source's error, the errors of a pairing step that failed for a reason
// of its own, and the notice that a sign counter could not be kept, which now
// begin "seatauth:" where they began "ownerchannel:".
//
// # Pairing a phone and the list of deciding keys
//
// [Service.PairStart], [Service.PairStatus], [Service.PairPresent],
// [Service.PairConfirm], [Service.PairReject], [Service.Keys],
// [Service.KeyRevoke] and [Service.KeysOff] are the pairing operations of the
// owner connection (see package seatpair for the pairing's own steps, which
// the service drives). The one pairing the service holds is in memory: a
// restart abandons it, with its code and its pending credential, and nothing
// of it is journaled but how it ended. The pairing code is in the result of
// [Service.PairStart] and nowhere else: not in the journal, a notice, an error
// or any other answer.
//
// The writes that start, confirm or reject a pairing ask what a decision asks
// of its source: the decider's place and the owner's presence. A revocation
// asks the decider's place only: it only lowers. [Service.PairPresent] is the
// seat app's call and takes a source whose surface is [SurfaceSeat]; the
// daemon decides which connection that is.
//
// A credential that becomes pending has a pending id, 8 random bytes in 16
// lower-case hexadecimal digits that [Service.PairStatus] shows with the eight
// words. [Service.PairConfirm] and [Service.PairReject] take it back
// (ownerwire.PairPendingParams, required) and compare it, under the pairing's
// lock and in constant time, to the credential pending at that moment. The
// owner's word is therefore about the credential whose words he compared: if
// the pairing was replaced, or ran out and another began, the call is refused
// with [ErrPairingChanged] and nothing changes (the daemon's code is
// pairing-changed). A replacement or an expired pairing has a new id.
//
// The ten minutes of a code and of a pending credential are measured with the
// clock's reading as [Config].Now gives it, monotonic part included (a reading
// from time.Now has one), so a wall clock set back does not lengthen them; what
// the service shows and journals is the wall reading. A code or a pending
// credential that has been seen expired stays expired, whatever the clock reads
// afterwards (package seatpair states the exact rule, for clocks without a
// monotonic reading too).
//
// A confirmed credential goes on the list of deciding keys, [KeyStore], in
// [Config].Keys, with its kind: the one package credkind registered it with
// from the registration the seat relayed (the kind its AAGUID claims), with
// the AAGUID, the backup flags and the sign counter, or "unverified" when the
// seat relayed none. A kind is a claim, never a fact, and is shown as one. The
// service owns the store and closes it. The list only grows: a revoked
// credential stays on it, marked, and is never made good again. Without a store, or with one that cannot be
// used, every operation on it is refused with [ErrKeysUnavailable], and a
// list that cannot be read is never taken for an empty one. A confirm and a
// reject write only after they found the list usable, so a credential stays
// pending when the list is down. A reject then drops the credential before it
// writes the journal, because a drop only lowers what anyone may do: if the
// journal write fails, or the file has as many rejected pairings as it keeps
// room for, the call answers that error although the pairing ended, and the
// status says none. A credential that is on the list already, revoked or not,
// is refused when it is presented ([ErrCredentialInvalid], after the code was
// checked) and ends the pairing. The errors of these operations are a
// refusal of the connection ([*record.Error]), one of the package's sentinels
// with a fixed text, or, for the few steps that fail for a reason of their own
// (the random source, an error of seatpair that has no sentinel here), an
// error that wraps the cause: [Service.PairStart], [Service.PairPresent] and
// [Service.PairConfirm] wrap what seatpair returned in such a case, and the
// daemon answers it "failed" with a fixed text and writes the cause to its
// log. A pairing that expired, was burnt by wrong tries, or was replaced leaves
// no record anywhere (the journal and the list hold nothing of it; only a
// rejection is journaled), and it reads as the phase "expired" until the next
// start, with the time it ended: the code's or the credential's deadline, or,
// for a burnt code, the time of the try that burnt it, which is in the past. The
// desk is told of a burnt code by a notice ([Config].Notice) that holds nothing
// of the code or of the tries.
//
// # A login and a decision from the phone
//
// [Service.SeatLoginChallenge], [Service.SeatLogin], [Service.SeatChallenge]
// and [Service.SeatDecide] are the seat gate's four operations, which only the
// gate's handler calls, with a seat source and the gate's own values
// ([Gate]: its key fingerprint, the seat origin and the relying party id).
// Each is a WebAuthn assertion over a challenge the service draws and binds,
// for a decision, to its own pending record (docs/design/seat-gate.md). The
// outstanding challenges are kept in memory, at most 32 for decisions and 16
// for logins, for 5 minutes and one use by the gate session that asked; a
// restart drops them. A decide takes its challenge out of the store in one
// step and burns it before it judges anything of the content; recomputes the
// challenge from the frame and compares it; checks the key and its kind
// against the list and the project's policy ([Config].KindPolicy); verifies
// the assertion with package credkind; and then shares the rest of the
// desk's path ([Service.Decide]): the verified assertion with user
// verification stands in for the presence window and the decider's place,
// for that one decision only. The key is checked again under the lock that
// revocation takes, right before the append. The record is confirmed by
// passkey with a seat block, and the journal keeps the assertion's evidence
// beside it. A deny needs an assertion too; it is never held and uses
// nothing. The verified sign counter is kept on the list ([KeyStore]), and
// one that does not grow is told as a possible clone, not refused.
//
// # Waiting for a change
//
// [Service.WaitPending] is seat.wait: it holds a call until the version of
// the pending set ([ownerwire.PendingVersion]) is not the one the caller
// has, or a hold of [Config].WaitHold ends. The service pokes the waits after
// each write of its journal and its handles and after each tick, looks at the
// door at most once a second however many waits are held, and holds at most
// [Config].WaitMax of them (one more is [ErrWaitFull]). A wait takes no lock
// while it waits; wait.go says which it takes and when.
//
// # Principals
//
// A card belongs to the enrolled control principal its request was collected
// for ([Collected].Principal), and a seat credential to the principal the
// owner confirmed its pairing for ([ownerjournal.StoredKey].Principal). A
// connection names its principal in [Source].Principal, or in the principal a
// read is made as ([Service.ListAs], [Service.ShowAs], [Service.PathsAs],
// [Service.PatchAs], [Service.WaitPendingAs] and [Service.WaitPendingChatAs]);
// the methods without "As" are the scratch owner channel's, which has none.
// principal.go holds the rules: a connection meets the cards and the
// credentials of its own principal, and the scratch owner channel the legacy
// ones that are bound to none, so a managed card shows in none of its rows, its
// counts, its waits or its notices. A card or a credential that is not the
// connection's is answered as one that is not there, with one refusal and one
// detail, and a guess writes nothing a guess of an absent id would not write.
// A card's principal is journaled with its request's count and so survives a
// restart; [Config].PrincipalOf is the host's word for a card whose count was
// never written, and a card the service cannot say that of is shown to no one.
// A service with no PrincipalOf refuses a request that names a principal
// ([ErrNoPrincipalOf]), so that such a card cannot become a legacy one.
// [Config].NoticeFor carries a notice about one principal's card or credential
// to that principal alone. A legacy credential is no principal's: it is moved
// to a principal by pairing the phone again for it, never by a call.
//
// # Concurrency
//
// A [Service] is safe for use by several goroutines and starts none of its
// own. Decisions, uses and restarts run one at a time; one verification runs
// at a time. The lock order is the decisions' lock, then the lock of the
// pairing and the keys: no code that holds the second takes the first.
// [Service.Close] cancels the calls under way, waits for them and
// closes the journal.
package ownerchannel
