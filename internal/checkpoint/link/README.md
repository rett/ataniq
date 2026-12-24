# Checkpoint witness link v2

The witness dials the home over TLS 1.3 with ALPN `ataniq-checkpoint/2`. At the home, construct a `NewEndpoint` with the home TLS identity, independently provisioned witness client certificate (DER), witness Ed25519 public key and expected epoch, the single enrollment slot and the witness source prefixes (`TrustSources`). Mapped IPv4 prefixes use their IPv4 network and IPv6 comparisons ignore the peer's zone. Universal prefixes and mapped prefixes of 96 bits or fewer are refused. On the home firewall, allow inbound connections to this listener only from those witness source prefixes. Run `Endpoint.Serve` on the home's listener. `Endpoint.Connect` takes the exact slot, home private key and process session private key. Its signed grant check can succeed before enrollment.

On the authority host, construct a `NewServer` with the witness TLS identity and signing public key, home address and TLS pin in a `Remote`, and the same enrollment slot. Run `Server.Poll(ctx, witness)` once. Poll and ServeOwner challenge the live disposition signer before the first dial or accept. The evidence backend supplies its immutable `WitnessEpoch`. If verification under the configured witness public key fails, startup returns a `*ConfigError`. Run a separate Server for each home. Each connection carries a poll followed by one signed home request or an idle indication. The witness returns the result on the same connection. Cancellation stops polling. The home admits one ordinary call and serves queued receipt lookups and settlements first at the next poll. The witness gives ordinary work and historical lookups two seconds after handoff. Backend methods must honor their context deadlines. Competing calls receive ErrBusy before handoff.

Implementations check the provisioned key in `CheckHome` under the request context (including cancellation and shutdown), recheck the live grant while taking the read snapshot in `ReadHome`, and verify the signed claim or advance and current write grant as part of the transaction in `RawSubmit`. History exhaustion has the signed disposition `checkpoint.ErrCapacity`. A durable witness serves the home key pinned when its store was created. A successful mutation returns its committed receipt. A backend that loses certainty about commit returns `checkpoint.ErrUnknownOutcome`.

For owner calls, use `ServeOwner` on a private Unix-domain stream listener. Supply the administrative capability, its backend's witness evidence capability, the pinned SPKI fingerprint of the owner's client certificate and the administrator UID. Dial that endpoint with `Remote.Administration` and the matching TLS identity. The authenticated owner can read, settle, enroll, release and retire, and, on a witness that has them, set the reclaim policy, acknowledge reclaims and read the slot status. Enrollment also carries the home's proof of possession. A durable backend also
serves `Status` and `AcknowledgeStorageError` through this listener. Status
signs the caller's fresh challenge, epoch, inhibition reason, directory head
and counts of slots, receipts and fences. It works before enrollment. The
owner checks this evidence and repairs storage before acknowledging. The
acknowledgement names the expected epoch and receives a signed disposition.
After a lost reply, use a new challenged status read to check the outcome.

## Yield, reclaim and the advance hold

These kinds are additive: the numeric kinds, the read, claim and advance
records and their receipts of the earlier link keep their exact bytes, and a
witness built before them refuses the new kinds as invalid frames. Switch the
witness first and the home second. The rules live in `checkpoint.Control` and
are the same in the memory and durable witnesses.

- `yield` and `reclaim` have the layout of `claim` and are home mutations. A
  yield is signed by the home key and the session key it ends. A reclaim is
  signed by the home key and the new session key, as a claim is, and states the
  counter, the boot and its class, the process and what the home vouches for
  locally. Both carry the home's launch-log head, and the witness refuses a head
  below the highest sequence it has seen for that log.
- `session-read` is a read signed by the home key and by a session key named in
  the request. It renews the lease only when that key is the current session;
  with any other key it renews nothing. Its signed reply carries L, the time
  remaining and the slot's bookkeeping (the policy, the hold, the reclaim
  counts, the recorded boot and launch head). `checkpoint.VerifySlotView`
  checks it. The older `read` is unchanged and renews nothing.
- The witness's refusals cross the wire as the signed codes `policy-off`,
  `lease-live`, `cap-reached`, `class-mismatch`, `launch-head-behind`,
  `hold-unacknowledged`, `notice-not-ready` and `reclaims-changed`, beside the
  existing ones. The code `lease-live` carries no delay; the home reads the time
  remaining from a session-read.
- The owner's `policy-set` and `reclaim-ack` are compare-and-swap on the
  control position of a challenged `slot-status` read (a control revision and
  the digest of the latest control receipt). They never change the slot's
  state, so a running home's next advance is not affected: the controls have
  their own revision and receipt chain, and a control receipt is checked with
  `checkpoint.VerifyControlReceipt` or `checkpoint.MatchReceipt`. A reclaim does
  not move the control position, so a `reclaim-ack` also names the reclaims the
  owner's status read showed (the count since the last acknowledgement and the
  digest of the latest reclaim or claim after a yield). The witness refuses it
  with `reclaims-changed` when either differs, and signs both into the receipt
  as what the acknowledgement covered.
  `slot-status` is a signed, challenged read of the bookkeeping. They exist
  only on the owner endpoint.

## Framing and bounds

One connection carries one request. The four-byte unsigned big-endian length covers the entire payload. The payload starts with version byte 2 and a one-byte message kind. Mutation kinds also carry a fresh 32-byte delivery nonce before the fields. Each field has a four-byte unsigned big-endian length followed by its exact bytes. Each kind has a fixed field count. Both sides enforce `checkpoint.MaxFrame` on each frame before allocating the payload. The numeric kinds, field order and decoder live together in [frame.go](internal/frame/frame.go).

Mutation requests carry the canonical bytes from `checkpoint.Intent.Body`. Home writes carry the scoped slot, home public key and detached home and session signatures. Home reads and grant checks sign canonical JSON containing the operation, schema, witness key ID, slot, challenge and receipt ID in the home namespace. Both IDs use 64 lowercase hex digits. An all-zero receipt ID requests current state only.

The witness signs each grant and failure code over its epoch and the SHA-256 digest of the exact length-prefixed request, including the slot, home key and delivery challenge for home operations. The home checks this proof against its independent witness pin. A missing or invalid disposition leaves a delivered mutation unresolved.

A mutation returns one receipt frame. A read returns three ordered frames carrying current state, the fresh signed receipt and the optional historical receipt. Two empty fields in the last frame mean no receipt matched. Each frame fits the same ceiling even when both receipts contain maximum-length identifiers. The client verifies the fresh challenge, slot, guard, epoch and historical evidence before returning the view. A verified inhibited view accompanies `link.ErrInhibited`, which matches `checkpoint.ErrUnavailable` with `errors.Is`.

The home requires proof of possession of the pinned witness P-256 SPKI with client role usage. Certificate validity dates are ignored. Poll retries peer alerts with jittered backoff capped at 30 seconds. The first successful poll resets refusal backoff, including an idle poll. The home reserves four handshake slots for the configured witness source prefixes and permits four others, with a maximum of two per source in each group. Owner admission checks the kernel peer UID before TLS. Platforms without peer credential support refuse owner connections. The first TLS byte must arrive within 500 milliseconds, with five seconds total for the handshake. After authentication the home permits one active poll. The witness reserves two connections per owner listener independently of its serial outbound poll loop. The first frame length must arrive within two seconds. A valid length opens the remainder of the 30-second exchange deadline. Each endpoint charges requests before grant lookup and signature verification. Failure replies pace the next poll with jittered exponential backoff, up to five seconds during repeated refusals. Each endpoint has a rolling limit of 60 calls per minute shared across mutations, current reads and grant checks, plus 60 reads naming IDs in the slot’s committed receipt history. Settlements and signed pending_read requests for the home's retained ID share ten separate credits per rolling minute. Other missing IDs use the ordinary allowance. Before a named historical lookup the witness charges one of 120 index probes per rolling minute and authenticates the caller. It skips the index when both view allowances are exhausted. Budgets survive reconnects. Closing the listener cancels its workers.

## Lost acknowledgements

The client uses jittered reconnect delays capped at one second on transient connection failures before sending, up to the caller's deadline or 30 seconds. A TLS refusal during owner connection establishment ends that attempt. After mutation delivery, a peer alert cannot establish the outcome. A rejected write that transferred zero mutation bytes returns `link.ErrNotSent`. A broken exchange after a mutation write begins, an unrecognized reply or a receipt that fails `checkpoint.MatchReceipt` leaves the outcome unknown.

A read or grant check that the home handed to a poll whose connection then broke without an answer is offered once more to the next poll, with the same bytes and inside the same 30 seconds. A mutation is never offered again, and a refusal, a failure frame or an answer that does not verify is final for a read too.

Keep the original intent. Reconnect and issue a fresh challenged read with its mutation ID in `ReceiptID`. Verify the prior receipt against the saved intent and compare the current state and fence before publication. An authorized retry of the exact latest mutation can recover the original acknowledgement. A superseded receipt is historical evidence. After uncertain delivery the Endpoint retains the mutation ID and canonical intent digest across reconnects. A missing receipt leaves it pending. A different mutation gets ErrNotSent until an exact retry returns its receipt, a verified recovery read finds the matching receipt, or Settle establishes its disposition. Before submitting a mutation, the home journal persists its canonical intent and the PendingMutation record (ID and checkpoint.RequestDigest of the body), scoped to the slot, witness pin and epoch. Endpoint.PendingMutation returns a copy of the retained record for journaling. After a restart, pass the unresolved record to NewEndpointWithPending for that same enrollment and generation before serving calls. Clear the journal entry only after recording a definitive outcome.

Both the write-granted home and owner can call Settle with the configured epoch, slot and mutation ID. The canonical settlement request binds the expected epoch. Under the mutation commit lock the witness checks that epoch before looking up a receipt or installing a fence. It returns its original receipt, including superseded receipts, or permanently fences the ID and returns a signed ErrNotApplied. A persistent backend must commit the tombstone before answering and consult it in every commit transaction, including work continuing after disconnect. A lost Settle reply can be retried.

For qualification, `linktest.Proxy.Forward` relays one exchange between two authenticated streams. Arm `DropNextReply` before the mutation and close both streams when `Forward` returns. The proxy consumes the complete successful receipt before dropping it, so a subsequent read can establish what committed.

## Render-broker anchor kinds

Upgrade the authority witness first, then enable its anchor peer. Version 2
assigns the following kinds after the original 28. An earlier decoder rejects
each new kind as an invalid frame. The existing home and owner operations keep
their wire representation.

| Kind | Fields in wire order |
| --- | --- |
| 29 `AnchorAdvance` | Canonical signed `render-anchor/1` record |
| 30 `AnchorRead` | Raw broker Ed25519 public key, 32-byte challenge, raw Ed25519 signature |
| 31 `OwnerAnchorEnroll` | Expected epoch, raw broker Ed25519 public key |
| 32 `OwnerAnchorStatus` | Expected epoch, slot fingerprint, fresh 32-byte challenge |
| 33 `OwnerAnchorRetire` | Expected epoch, slot fingerprint |
| 34 `AnchorAnswer` | Complete signed anchor receipt, refusal or read answer |
| 35 `AnchorStatus` | Slot status JSON, witness disposition signature |

Epoch fields are eight-byte unsigned big-endian integers. Slot fingerprints
use the OpenSSH SHA256 text form. Advance, enroll and retire carry the usual
32-byte delivery nonce before their fields. All frames use the existing
length prefix, exact field count and `checkpoint.MaxFrame` limit.

The witness dials the separately pinned anchor peer with its service TLS
identity and sends `Poll`. The peer returns `Idle` or one anchor request.
The read signature covers `link.AnchorReadBody`, the ASCII domain
`render-anchor-read-request/1`, one NUL byte, the epoch, the raw witness and
broker signing public keys, and the challenge. The witness looks up the slot
by the fingerprint of the key that signed the read. Each anchor connection
has its own deadline. The serial anchor loop has its own poll interval and an
allowance of 60 requests per rolling minute, independent of home polls.

Verify the single answer with `anchor.VerifyAdvance` or `anchor.VerifyRead`
and check its signed refusal reason. After a lost advance reply, repeat the
exact signed record. The current record returns its original receipt through
a new poll. A lost or malformed reply leaves the outcome unresolved.

The three owner kinds use the existing UID-checked Unix socket and pinned
owner certificate. Enroll and retire receive the usual signed `Granted` or
`Failure` disposition. Status returns the JSON encoding of `anchor.Status`
and a disposition with result `anchor-status`, signed over the epoch and
SHA-256 of the complete length-prefixed request followed by the exact status
JSON. The client checks the proof before exposing the held mark.
