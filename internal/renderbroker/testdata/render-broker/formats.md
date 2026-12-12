# Render broker formats: DRAFT revision 19

Status: **DRAFT for review by both sides. Neither side commits it yet.**

The normative set is this file plus `vectors/`, pinned together by `MANIFEST.sha256`. `tools/` is a non-normative reference implementation outside that set; `README.md` and `CHANGES.md` are notes. Open questions are marked **[Qn]** and listed in `README.md`.

MUST, MUST NOT and MAY have their usual meaning.

## 1. Parties, keys and deployment

| Party | Holds | Signs |
|---|---|---|
| Owner | an SSH key (hardware key or ssh-agent), pinned as one principal and one fingerprint | `render-envelope/1`, `render-qualify/1`, `render-reconcile/1`, `render-release/1`, `render-job-lookup/1` (all SSHSIG) |
| qargi | its gate key (Ed25519), named in each envelope | `render-launch/1`, `render-status/1`, `render-receipts/1`, `render-output/1`, `render-stop/1` |
| Ataniq (the broker) | its instance key (Ed25519), pinned by qargi; the provider API key | `render-receipt/1`, `render-registration/1` |

qargi decides the work, journals each render intent before its first launch, and audits every receipt. Ataniq derives the units, meters them, enforces the caps, makes the provider calls and keeps the outputs. There is one meter, and it lives in the broker; qargi keeps an intent journal, not a second meter.

Deployment requirements:

- The broker, its store and its credential store MUST run under a dedicated system account. It is not the owner's account, qargi's account, or any member's account.
- The provider credential is an API key that the owner enters into the broker. It is never relayed.
- The broker MUST have **one authoritative writable store** per instance key. The store's transactions are atomic and serialised per envelope.
- The head witness (below) has **one writer**, the broker instance, as the store has. **Its integrity is a deployment requirement (owner decision D2):** it is kept on an append-only medium under the dedicated account, and nothing else writes it. The format detects a store that disagrees with the witness; nothing detects a witness that was lowered or rolled back, alone or together with its store (section 7.4). A defence is a tracked follow-up (section 14).
- Beside the store, the broker keeps a **head witness**: a separate, append-only durable record kept per envelope id. Each entry holds:
  - the envelope digest;
  - the receipt head;
  - the three counters;
  - the unresolved stops, as (sequence, code);
  - whether the entry is **prepared** or **committed**;
  - the owner pin that accepted the envelope, fixed at registration.

  A state change runs in three steps:
  1. A **prepared** entry is written before each store commit that admits an attempt, appends a receipt, or applies a release.
  2. The store commits.
  3. The entry is marked **committed**.

  The broker takes no external action, such as a submission, until the entry is committed. A release follows the same discipline: its witness entry is a **pending release** until the store has committed it (section 7.4). The witness keeps the entry before the current one. The witness also records each envelope's **quarantine** and its clearance, its **retirement**, and the broker's **instance generation**. A copy of the store includes none of these, so restoring a store can never lift a quarantine or reuse a generation.

  The two durable domains are the **store** and the **witness**. The witness's serialized form is `{"version", "generation", "last_time", "policy": {"config", "qualifications"}, "audit", "envelopes": {id: entry}}`, and `version` is the integer 2. A new process is built from the two serialized domains and nothing else (vector 24h). A document that is not version 2 is refused on load (section 7.4).

  **The witness is the authority; the store is only a copy that must match it (normative).** The witnessed summary of an envelope is:
  - its digest, receipt head, counters and unresolved stops;
  - its acknowledged notification bindings (notification digest to receipt sequence);
  - the digests of its committed release plans;
  - `entry`: the sha256 of the canonical store entry without `quarantined`, `retired`, `counters` and `stopped`, with the entry's store key added as member `key`. It commits every other field of the entry, every attempt field included, and the slot the entry is filed under.

  Beside the summary, the witness holds the envelope's quarantine, its pending release, the successor it is retired to and the owner pin that accepted it (`owner_pin`). Globally it holds the instance generation, the clock floor `last_time`, and `policy`: the digest of the configuration (key entries, owner pin, limits, installed packs) and the stored qualification records keyed by digest.

  **The witness holds its own pin (owner ruling 2026-12-11).** At registration the witness takes the pin from the witnessed configuration (`policy.config`) and records it in the new entry; no later write changes it, a rotation included. An entry the witness creates when startup quarantines a stored id it does not hold (section 7.4, step 3) has no summary and a null pin. The pin is never read from the store entry and never set later, so a null pin stays null (vector 60d). The store's `owner_pin` is a copy, committed through `entry`. The broker's own checks read the copy (section 7.4 step 1, section 7.5 step 6); the witness's own checks of owner records read its own pin (below). The copy equals the witness's pin while the envelope agrees. A copy that differs is a disagreement: the envelope freezes, and the copy is never rewritten from the witness (vector 73h).

  **The witness verifies owner-signed changes (owner rulings A and B, 2026-12-11).** This is a rule of the format, binding on every implementation; section 14 says how an implementation shows it (the vector member `request_check`, vectors 75a to 75d). The broker's own check of an owner record stays and runs first (sections 5, 7.4, 7.5 and 9); the witness checks every owner-signed change again, itself, so a fault in the broker's check cannot move the meter, lift a stop, clear a quarantine or bind a retirement.

  Every prepare gives the witness the receipts it appends, in order, and a settlement's prepare also the receipt its record names (step 5 below). The witness checks that they link the witnessed head to the new head by sequence and `previous_sha256`, under the witnessed digest, and that the new summary names that head; otherwise `STORE_STALE`. It decides from those receipts and from the two summaries, never from what the broker calls the operation. A receipt of kind `reconcile` or `release`, a stop that the witnessed `stops` hold and the new ones do not, a pending release and a cleared quarantine each need the owner record that authorises them, supplied in the same prepare. A prepare with one of these effects and no such record is refused with `OWNER_SIGNATURE`. A refused prepare writes nothing in either domain, the clock floor included, and the operation answers the unsigned code; only what the operation committed before an external action stands.

  For each supplied owner record the witness checks the following, in this order, before it writes the prepared entry or the pending release. The first failure decides:
  1. The SSHSIG, by the eight steps of section 3 in their order, under the entry's own `owner_pin` and in the namespace of the record's format (vectors 74a, 74b, 74d, 74e). An entry with a null pin accepts no owner record: `QUARANTINED` for a reconciliation, `RELEASE_STALE` for a release (vector 74g). This comes first, before the receipts and summaries of the prepare are judged, so such an entry answers these codes, never `STORE_STALE`, even when a faulty broker reaches the witness with a store that disagrees.
  2. The witness's own state: a bound successor answers `RETIRED` (vector 66g).
  3. The binding: the record's envelope id and digest are the entry's, at its witnessed digest. Otherwise `ENVELOPE_DIGEST_MISMATCH`, unsigned, and no stop is appended (vector 74c).
  4. The witness's own state again. For a reconciliation, a quarantine answers `QUARANTINED`. For a release, no quarantine answers `RELEASE_NOT_QUARANTINED` (vector 68b), then a pending release answers `RELEASE_PENDING`.
  5. A reconciliation's `head` equals the witnessed head, and its `reopen_stop`, when set, names a stop the witnessed `stops` hold (`RECONCILE_STALE`). The prepare then holds exactly what the record authorises: one reconcile receipt whose `owner_record_sha256` is the record's digest, either `OWNER_RECONCILED` for the signed attempt, settling exactly `charged_units`, or `OWNER_REOPENED` with the counters unchanged; and a new stop set that lifts the named stop and no other. For a settlement the witness derives the new counters itself, from the signed record and its own counters: the prepare also gives it the receipt that the record's `attempt.prior_receipt` names, which must have that sequence, at or before the witnessed head, and that digest, name the signed attempt and carry `units`. It must also be the attempt's latest receipt: the witness verifies the chain from the witnessed head back to it by `previous_sha256` (a chain that does not verify answers `STORE_STALE`), and refuses when a receipt after it carries the signed attempt, as one does once the attempt is settled, so a record naming an older receipt of an attempt already settled never frees a reservation the attempt no longer holds (vector 74i). `calls` stays, `settled` grows by exactly `charged_units`, and `reserved_open` drops by exactly that receipt's `units.reserved`, never by a figure the broker writes on the receipt being checked, so settling one attempt never frees another attempt's reservation (vectors 63 and 59f: two uncertain attempts, one settled, the other's unit stays reserved). Otherwise `OWNER_SIGNATURE`.
  6. A release's signed `head` equals the head of the witness's own current summary (`RELEASE_STALE`), and its signed `counters` equal that summary's counters (`RELEASE_COUNTERS_MISMATCH`). They are not compared with the pending release's `frozen` state, which carries the store's counters: vectors 59b, 59f and 71c release after a counter fault. The record digest equals the pending release's `owner_record` and the `owner_record_sha256` of the planned release receipt. That receipt is the first planned receipt after an optional terminal stop; the planned receipts after it are recovery receipts of kind `attempt`; and the final stops are exactly the witnessed stops plus every stop the planned receipts append: the terminal stop when one is planned, and each recovery receipt that stops. A release lifts no stop and drops none it appends, so a release at the receipt cap keeps `RECEIPT_CAP_REACHED` (vector 59f). Otherwise `OWNER_SIGNATURE`.

  One receipt may precede the owner receipt in the same prepare: the terminal stop (kind `stop`, code `RECEIPT_CAP_REACHED`, `stop_detail.by` `broker`) at the witnessed head plus one. It is allowed only before a reopening that names no attempt and before a release (section 9; vectors 63b and 59f). The signed head is the head before it, and the new stops gain it. A settlement uses its attempt's reserved slot and is never preceded by it.

  At registration the witness is given the signed envelope and the configuration. It checks that the configuration hashes to the witnessed `policy.config` (`STORE_STALE`), takes `owner_pin` from that configuration, and checks the envelope under it (section 3, namespace `render-envelope`) and against the entry's `digest`. The new summary has no head, no stops and zero counters, and the predecessor the broker binds is the one the envelope names: a successor binds its predecessor as retired by the new id, and any other envelope binds none. Otherwise `STORE_STALE`. A successor is checked the same way, under the current pin, before its predecessor is bound as retired (vector 74f). The witness then judges the predecessor from its own entries, in the order of section 7.5: a predecessor with no summary answers `SUCCESSOR_UNVERIFIABLE`; a bound successor that the witness's own entry does not show stranded (section 7.5, step 2) answers `SUCCESSOR_CONFLICT`, so a successor that is live or has spent is never replaced (vectors 66f event 7, 66i); a pending release answers `RELEASE_PENDING`; no quarantine answers `SUCCESSOR_NOT_FROZEN`; and a `predecessor.sha256` other than the witnessed digest, or a `predecessor.spent` other than the counters of the predecessor's last committed summary, answers `SUCCESSOR_MISMATCH`. The predecessor keeps its own pin. A pending release that a startup completes commits the final summary the witness checked at the prepare; no owner record is given again. A reconciliation that crashes after its prepare leaves a prepared entry whose store commit never happened: the startup rolls it back (section 7.4, step 4), and the owner sends the record again (vector 74h).

  The witness verifies the supplied bytes only. That the store keeps those same signed bytes is checked by full verification (section 7.4, item 3) at release and at startup, not at the prepare.

  **Store slots.** Every path that looks up a store entry by its key (gate requests, deferred execution and completion, import, owner records, registration, the successor's predecessor) refuses the entry with `STORE_STALE` when the entry's own envelope id is not that key, and changes nothing (vector 69). The successor path answers `SUCCESSOR_UNVERIFIABLE` instead.

  **The clock floor is the witness's `last_time` alone, and it is monotone.** The store's `last_time` is a copy that decides nothing. No event lowers the floor. Every witnessed write raises it to the event's time, including the release of an expired reservation (vector 69h), a prepared admission, a qualification, an operator change and a job lookup's audit write. A release raises it to its staged clock in its prepare phase, before the store commit (vector 69i). Every path that writes, the policy exits included, first refuses a clock behind the floor with `CLOCK_ROLLBACK`, so a receipt's time is never behind the floor (vector 69p). Every reading an operation takes before it writes is checked against the floor, the submission's own reading included: an operation that committed T-admit and then finds its submit reading behind the floor sends nothing and answers `admitted CLOCK_ROLLBACK` (section 6.1 P4, vector 67d). A reading behind the floor after the send is tracked as backlog row R17-2 (section 14). **While running, the floor in force is never lower than any value this process has read or written (owner decision D2):** the broker never adopts a lower durable value, and its next witnessed write stores the floor in force. A broker that re-read the witness and followed it down would time a receipt behind an earlier one. At a restart the witness is taken as found (section 7.4).

  Every decision that appends, admits, retires or serves MUST first find the store equal to the witness and MUST take the quarantine, the pending release, the retirement and the clock floor from the witness, never from the store. A store that verifies internally but disagrees with the witness is refused, never trusted. That includes an authentic older snapshot. At startup such a store is quarantined (`STORE_STALE`). At run time an operation that finds a disagreement answers the unsigned `STORE_STALE`, or `OUTPUT_DAMAGED` for an output read, and changes nothing. A read of signed receipts needs a chain that verifies and ends at the witnessed head of the witnessed digest. A read of outputs or of a job id also needs the store entry to equal the witnessed `entry` (vectors 37k, 37y, 37z, 61c).

  The store's `quarantined`, `retired` and `fenced` are copies of the witness and decide nothing: quarantine, release and successor eligibility, startup and fencing read the witness alone. At run time, a copy that differs from the witness is a disagreement like any other (vectors 68, 68b). Startup rewrites the copies from the witness before it compares a store with the witness, so a damaged copy alone does not freeze the envelope (vector 69g). The retirement copy has one shape, `{"by": successor id}`.

  **A policy disagreement** is not per envelope. At startup it is reported as `recovered` with code `STORE_STALE`. The per-envelope startup checks (section 7.4, steps 1 to 5) and recovery are deferred: an unwitnessed configuration never decides a quarantine. Only witnessed quarantines stay in force until the policy agrees again (vector 70c). Every other decision answers `STORE_STALE` until the store's policy equals the witnessed one again. While the policy disagrees, only two steps toward the witness are accepted, and neither changes the witness:
  - a qualification whose complete signed bytes equal a witnessed record (vector 72c). Its bytes are the witnessed bytes, so it is accepted on those bytes and its schema, before the owner-pin and pack checks (vectors 69b, 69c);
  - an operator change whose resulting configuration equals the witnessed configuration. An operator event carries `key_entries`, or a whole `config` for the owner pin, limits and installed packs (vectors 38b-key-policy-restore, 69d).

  The witness holds the signed qualification records themselves (`policy.qualifications`, keyed by digest). The operator step therefore restores the store's qualifications to exactly the witnessed records: it removes any outside the set, and puts back any the restore lost, with no bytes needed from the owner (vectors 38c, 69l, 69o, 70e). Any other qualification or operator change is refused with `STORE_STALE`, and leaves the witness unchanged (vector 69r). When a step restores agreement, the broker runs the deferred startup checks and then the skipped recovery, in that same operation, after the clock check (vectors 69d, 69p, 70c). Stored qualifications are re-verified against the owner's signature and the installed packs at every use.

  **Invariant: every qualification in the witnessed set verifies under the witnessed configuration** (owner pin and installed pack). An operator change made while the policy agrees prunes, from the store and the witness together and in the same witnessed step, every stored qualification that no longer verifies under the new configuration (vector 69n). The checker asserts the invariant whenever the policy agrees.

  **Order rule for rotations.** A pin rotation or a pack removal prunes, so a qualification under the old pin or pack never survives the step. **A pin rotation never disturbs a live envelope (owner decision):** each envelope's witness entry holds the pin that accepted it (`owner_pin`), the store keeps a copy committed through `entry`, and every verification of that envelope and of its owner records uses that pin forever. That covers startup, re-registration, successor checks, candidate verification, stops rebuilt from records, release, reconciliation and lookup (vectors 70, 69l, 71, 71b, 71c). **A pack removal never disturbs an attempt already sent (owner decision D1):** the pruned qualification stops new spend only; an attempt admitted under it finishes under the rules and the qualification digest recorded at its admission (section 6.2).

  **Rotation is not revocation (owner decision).** An old pin keeps its authority over the envelopes it accepted until they expire: it can still reconcile, release, look up and reopen them (vector 71c). A revocation record is a tracked follow-up, outside this revision (section 14). After a restore, the exit is always the operator change to the witnessed configuration. That step accepts no store qualification outside the witnessed set. It may come before or after re-sending the in-set qualifications; out-of-set ones are refused either way (vectors 69l, operator first, and 69m, qualifications first).

  **Reads refuse under a policy disagreement.** History, output and the owner job lookup answer `STORE_STALE` while the policy disagrees (vector 69t). The job lookup's audit sequence is the witnessed `audit` head, so a restore never repeats one (vector 69u).

  Each witness write covers the store write it accompanies: the broker writes the witness before any external action, before each crash boundary and at the end of each operation. An operator change and a qualification write the store and `policy` together, and only while the policy agrees. Registration never overwrites an existing witness entry.

  **Durable fields (normative).** Every durable field is listed below. A field is *witnessed* (the witness holds it, or commits to it through `entry`), *derived* (recomputed from witnessed data, as stated) or *audit-only* (never decides an outcome). Every field that decides an outcome is witnessed or derived. The witness's own fields are the *authority*. The checker (section 14) asserts this table after every event of every vector while the broker is up, with nothing skipped:
- each witnessed key is present in the witness, and no other durable field exists;
- the store's quarantine and retirement copies equal the witness, for every envelope;
- every envelope, and the policy, equals its witnessed values, computed by the checker from this table. The exceptions are an envelope that the witness freezes (quarantined, retired or pending a release); the injected-damage event that caused a disagreement, and any refused event after it; and an accepted event that leaves the disagreeing envelope's store and witness entries untouched;
- nested fields are walked too: stops, release plans, stored outputs, and the witness's `policy`, `previous` and `pending_release`. A stop's `by` equals the signed receipt's attribution;
- the witness keys named by the store rows are exactly the witness's global keys, its summary keys and the entry's own `owner_pin`;
- after a startup, `fenced` holds every witnessed id that has no store entry;
- **a frozen envelope's store** (without its witness copies) changes only through an accepted release of that envelope. A startup writes nothing to an envelope it leaves frozen, beyond the copies (vector 69k).
- a terminal attempt with no publication pending holds no reserved slot, and an attempt refused at send holds neither a reserved slot nor a pending publication (vectors 63c, 70f-b).

<!-- durable-fields:begin -->
| Field | Domain | Class | Witnessed as | Role |
|---|---|---|---|---|
| `config` | store | witnessed | `policy` | Owner pin, key entries (kind, prepaid, automatic top-up, terms), limits, installed packs. An operator change writes the store and the witness together. |
| `qualifications` | store | witnessed | `policy` | Stored qualification records. |
| `last_time` | store | audit-only | — | A copy of the last write time. The clock floor is the witness's `last_time` alone. |
| `fenced` | store | derived | — | A cache of the witnessed ids with no store entry, recomputed at every startup and never holding any other id. Every decision reads the witness instead (vector 68). |
| `audit` | store | audit-only | — | The job-lookup audit log. It never decides an outcome. |
| `envelopes` | store | witnessed | `envelopes` | One entry per envelope id; its fields follow. |
| `envelopes.*.envelope` | store | witnessed | `current.entry` | The signed envelope record. |
| `envelopes.*.owner_pin` | store | witnessed | `current.entry`, `owner_pin` | The store copy of the owner pin that accepted the envelope (principal and key id). The broker's own checks read it; every later verification of the envelope and its owner records uses it, whatever the current pin (section 7.4 step 1). The witness holds its own (`envelopes.*.owner_pin`, below), equal to this copy while the envelope agrees; a copy that differs is a disagreement, never rewritten from the witness. |
| `envelopes.*.digest` | store | witnessed | `current.digest`, `current.entry` | Its record digest. |
| `envelopes.*.registered_at` | store | witnessed | `current.entry` | Registration time. |
| `envelopes.*.receipts` | store | witnessed | `current.head`, `current.entry` | The signed chain; the witness holds its head. |
| `envelopes.*.stopped` | store | witnessed | `current.stops` | Unresolved stops as (sequence, code); `by` is derived from the signed receipt at that sequence. |
| `envelopes.*.stopped[].code` | store | witnessed | `current.stops` | Stop code. |
| `envelopes.*.stopped[].sequence` | store | witnessed | `current.stops` | Sequence of the stopping receipt. |
| `envelopes.*.stopped[].by` | store | derived | — | `stop_detail.by` of the signed stop receipt at that sequence, or `broker` for a stopping attempt receipt. |
| `envelopes.*.counters` | store | witnessed | `current.counters` | The meter (calls, open reservations, settled units). |
| `envelopes.*.stop_notices` | store | witnessed | `current.notices`, `current.entry` | Acknowledged notification bindings. |
| `envelopes.*.release_plans` | store | witnessed | `current.plans`, `current.entry` | Committed release plans and their digests. |
| `envelopes.*.release_plans.*.owner_record` | store | witnessed | `current.entry` | Plan member. |
| `envelopes.*.release_plans.*.attempts` | store | witnessed | `current.entry` | Plan member. |
| `envelopes.*.release_plans.*.release` | store | witnessed | `current.entry` | Plan member. |
| `envelopes.*.release_plans.*.receipts` | store | witnessed | `current.entry` | Plan member. |
| `envelopes.*.release_plans.*.digest` | store | witnessed | `current.entry` | Plan member. |
| `envelopes.*.owner_records` | store | witnessed | `current.entry` | Stored owner records. |
| `envelopes.*.reconciles` | store | witnessed | `current.entry` | Owner-record index (record digest to sequence). |
| `envelopes.*.conflicts` | store | witnessed | `current.entry` | Attempt-conflict index. |
| `envelopes.*.intents` | store | witnessed | `current.entry` | Intent index. |
| `envelopes.*.terminal` | store | witnessed | `current.entry` | Whether the terminal stop was appended. |
| `envelopes.*.owner_slot_used` | store | witnessed | `current.entry` | Whether the owner slot was used. |
| `envelopes.*.evidence_bytes` | store | witnessed | `current.entry` | Evidence budget used. |
| `envelopes.*.output_bytes` | store | witnessed | `current.entry` | Output budget used. |
| `envelopes.*.bucket` | store | witnessed | `current.entry` | The decision rate bucket. |
| `envelopes.*.attempts` | store | witnessed | `current.entry` | Per-attempt fields follow. |
| `envelopes.*.quarantined` | store | derived | — | Equals the witnessed `quarantine`. Decides nothing (vector 68b). |
| `envelopes.*.retired` | store | derived | — | `{"by": id}` for the witnessed `retired` binding, otherwise null. Decides nothing. |
| `envelopes.*.attempts.*.attempt_id` | store | witnessed | `current.entry` | Attempt id. |
| `envelopes.*.attempts.*.intent_id` | store | witnessed | `current.entry` | Intent id. |
| `envelopes.*.attempts.*.launch_sha256` | store | witnessed | `current.entry` | Launch digest. |
| `envelopes.*.attempts.*.request` | store | witnessed | `current.entry` | Request digests. |
| `envelopes.*.attempts.*.packs` | store | witnessed | `current.entry` | Packs named by the launch. |
| `envelopes.*.attempts.*.model` | store | witnessed | `current.entry` | Model. |
| `envelopes.*.attempts.*.slots` | store | witnessed | `current.entry` | Output slots. |
| `envelopes.*.attempts.*.slot_types` | store | witnessed | `current.entry` | Allowed media types per slot. |
| `envelopes.*.attempts.*.declared` | store | witnessed | `current.entry` | Declared worst case. |
| `envelopes.*.attempts.*.derived` | store | witnessed | `current.entry` | Derived units. |
| `envelopes.*.attempts.*.reserved` | store | witnessed | `current.entry` | Open reservation. |
| `envelopes.*.attempts.*.called` | store | witnessed | `current.entry` | Possibly sent. |
| `envelopes.*.attempts.*.origin` | store | witnessed | `current.entry` | Submission origin. |
| `envelopes.*.attempts.*.body_b64` | store | witnessed | `current.entry` | Request body. |
| `envelopes.*.attempts.*.shape` | store | witnessed | `current.entry` | Derived request shape. |
| `envelopes.*.attempts.*.qualification` | store | witnessed | `current.entry` | Qualification digest at admission. |
| `envelopes.*.attempts.*.snapshot` | store | witnessed | `current.entry` | Credential attribution at admission: key label and terms. |
| `envelopes.*.attempts.*.epoch` | store | witnessed | `current.entry` | Instance generation of the admission. |
| `envelopes.*.attempts.*.phase` | store | witnessed | `current.entry` | Phase; `accepted` is T-accept and `ready` is T-ready. |
| `envelopes.*.attempts.*.rev` | store | witnessed | `current.entry` | Revision, advanced by every transition. |
| `envelopes.*.attempts.*.job_id` | store | witnessed | `current.entry` | Provider job id, durable from T-accept. |
| `envelopes.*.attempts.*.http_status` | store | witnessed | `current.entry` | The provider status carried by the attempt's latest receipt: written only together with a receipt, null after a submit or poll that got no status line (section 7.2). |
| `envelopes.*.attempts.*.ready_at` | store | witnessed | `current.entry` | Ready time, durable from T-ready. |
| `envelopes.*.attempts.*.result_urls` | store | witnessed | `current.entry` | Result addresses, durable from T-ready. |
| `envelopes.*.attempts.*.readings` | store | witnessed | `current.entry` | Usage readings. |
| `envelopes.*.attempts.*.evidence_exhausted` | store | witnessed | `current.entry` | Evidence-budget latch. |
| `envelopes.*.attempts.*.outputs` | store | witnessed | `current.entry` | Stored output bytes with the digest and size taken at fetch. |
| `envelopes.*.attempts.*.outputs.*.sha256` | store | witnessed | `current.entry` | Stored output member. |
| `envelopes.*.attempts.*.outputs.*.media_type` | store | witnessed | `current.entry` | Stored output member. |
| `envelopes.*.attempts.*.outputs.*.size` | store | witnessed | `current.entry` | Stored output member. |
| `envelopes.*.attempts.*.outputs.*.body_b64` | store | witnessed | `current.entry` | Stored output member. |
| `envelopes.*.attempts.*.receipts` | store | witnessed | `current.entry` | The attempt's receipt sequences. |
| `envelopes.*.attempts.*.slots_left` | store | witnessed | `current.entry` | Reserved completion and publication slots. |
| `envelopes.*.attempts.*.pub_pending` | store | witnessed | `current.entry` | A publication slot reserved by a refetch. Once the result has expired, the reservation counts for nothing (derived from `ready_at`, the pack's result lifetime and the witnessed clock), whichever operation comes first. |
| `envelopes.*.attempts.*.repeat_intent` | store | witnessed | `current.entry` | Owner permission to repeat the intent. |
| `version` | witness | authority | — | The integer 2. A document without it, or with another value, is refused on load (section 7.4). |
| `generation` | witness | authority | — | Instance generation; one per process start. |
| `last_time` | witness | authority | — | Witnessed clock floor. |
| `audit` | witness | authority | — | The job-lookup audit head: the last audit sequence issued. A restore never repeats a sequence. |
| `policy` | witness | authority | — | `{config, qualifications}`: the digest of `config` and the stored qualification records keyed by digest. |
| `policy.config` | witness | authority | — | Digest of `config`. |
| `policy.qualifications` | witness | authority | — | The stored qualification records, keyed by digest: the signed bytes themselves, so the broker can restore them. |
| `envelopes` | witness | authority | — | One entry per envelope id. |
| `envelopes.*.current` | witness | authority | — | The witnessed summary, with `committed`. |
| `envelopes.*.current.digest` | witness | authority | — | Envelope digest. |
| `envelopes.*.current.head` | witness | authority | — | Receipt head (sequence and receipt digest). |
| `envelopes.*.current.counters` | witness | authority | — | Meter. |
| `envelopes.*.current.stops` | witness | authority | — | Unresolved stops as (sequence, code). |
| `envelopes.*.current.notices` | witness | authority | — | Notification bindings. |
| `envelopes.*.current.plans` | witness | authority | — | Committed plan digests. |
| `envelopes.*.current.entry` | witness | authority | — | sha256 of the canonical store entry without `quarantined`, `retired`, `counters` and `stopped`, with its slot key added as `key`. |
| `envelopes.*.current.committed` | witness | authority | — | Prepared or committed. |
| `envelopes.*.previous` | witness | authority | — | The summary before the current one. |
| `envelopes.*.previous.digest` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.head` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.counters` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.stops` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.notices` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.plans` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.entry` | witness | authority | — | As in `current`. |
| `envelopes.*.previous.committed` | witness | authority | — | As in `current`. |
| `envelopes.*.quarantine` | witness | authority | — | The quarantine; a restore never lifts it. A startup also sets it, to `STORE_MISSING_ENVELOPE`, on an entry the store lacks (section 7.4). |
| `envelopes.*.pending_release` | witness | authority | — | A release being committed: frozen and final states and the plan digest. |
| `envelopes.*.pending_release.owner_record` | witness | authority | — | The release record digest. |
| `envelopes.*.pending_release.plan_digest` | witness | authority | — | The plan digest. |
| `envelopes.*.pending_release.final` | witness | authority | — | The final rich state. |
| `envelopes.*.pending_release.frozen` | witness | authority | — | The frozen rich state. |
| `envelopes.*.retired` | witness | authority | — | The one live successor bound to a retired envelope. |
| `envelopes.*.owner_pin` | witness | authority | — | Null, or `{principal, key_id}`: the pin that accepted the envelope, taken by the witness from the witnessed configuration at registration and never changed. Null exactly when the entry has no summary. The witness's own checks of owner records read it. |
<!-- durable-fields:end -->

  **Unchanged unless it changes something (normative).** An answer that appends no receipt leaves both serialized domains byte-identical. The exceptions, which may change durable state, are:
  - `ack`, `qualified`, `admitted`, `polling`, `ok` and `crash`;
  - `lookup`, which appends an audit entry;
  - `stored` from `render-stop/1`, which indexes a notification binding;
  - `stored` with code `RESULT_EXPIRED`, which releases an expired reservation.

  `admitted` includes `admitted CLOCK_ROLLBACK`, a launch that committed T-admit and sent nothing (section 6.1 P4, vector 67d): an unsigned error after that commit would break this rule. Every other such answer is covered: every unsigned error, `pending`, `history`, `output`, and `stored` replays such as `ATTEMPT_REPLAY`, `RETIRED` and a release replay. Within the exceptions, only a `lookup` writes the audit log, and the re-registration `ack` of an identical existing envelope changes nothing. Every answer that appends no receipt (exceptions included) never lowers an envelope's meters (`output_bytes`, `evidence_bytes`, calls, settled units, open reservations), never drops an attempt, an intent entry, a conflict or an owner-record index key, never changes `repeat_intent`, never drops an unresolved stop, never clears `terminal` or `owner_slot_used`, never raises `slots_left`, and never refills the rate bucket beyond the elapsed time (one decision is consumed by an admitting launch) (vectors 69s, 70b, 70d). A `stored` stop answer writes only a new notification binding. A `stored RESULT_EXPIRED` that writes needs a pending reservation and writes only that reservation. A refused startup (`CLOCK_ROLLBACK`) changes only the instance generation, and loads the restored copy, with any injected damage, when one was given (vectors 67c, 69j). A witness document refused on load changes nothing at all (section 7.4). The checker asserts these rules for every event, and rejects brokers that break them (section 14).

  **Damage only freezes (owner decision).** The broker must survive crashes, restores of real snapshots and clock faults. Any damage it detects freezes the envelope. The format refuses damage and never repairs it. A frozen envelope leaves quarantine only through a release whose whole state re-verifies from signed records (section 7.4). Otherwise it stays frozen for good. If its signed record is still stored, the owner retires it in favour of a successor (section 7.5). If its store entry is lost, its caps cannot be authenticated and it cannot be retired: its remaining budget stays frozen, and the owner signs an unrelated new envelope. A successor lost before its first use is replaced by another successor of the same predecessor (section 7.5). When a restored or rolled-back store disagrees with the witness, the envelope is quarantined or fenced (section 7.4).

## 2. Encoding

### 2.1 Wire parsing

Every record is a JSON object. A receiver MUST parse the raw bytes strictly. It answers `MALFORMED` if any of the following holds:

- the bytes start with a byte order mark, or are not valid UTF-8;
- a string holds a lone surrogate, written literally or escaped;
- one object holds a duplicate member name, compared after unescaping (`"a"` and `"a"` are the same name);
- a member name is not ASCII;
- a number has a fraction or an exponent (`1.0`, `1e3`), is `-0`, or lies outside ±(2^53−1);
- the literal `NaN` or `Infinity` appears.

Member names are case-sensitive. Whitespace, member order and string escaping on the wire are free.

### 2.2 Canonical bytes

Canonical bytes are UTF-8 with these rules:

- members are sorted by name, compared as bytes;
- there is no whitespace;
- integers are written in shortest form;
- strings escape only `"` as `\"`, `\` as `\\`, and the controls below U+0020. U+0008, U+0009, U+000A, U+000C and U+000D become `\b \t \n \f \r`; the other controls become `\u00XX` with lowercase hex;
- every other code point is literal UTF-8, including U+007F, `/`, `<`, `>`, `&`, U+2028 and U+2029.

For the data allowed here this is RFC 8785. An encoder that escapes HTML characters or U+2028/U+2029 MUST be replaced, not post-processed: a text pass cannot tell the code point U+2028 from the six characters ` `. `vectors/common/canonical-json.json` pins both cases, and every refusal of 2.1 as raw bytes.

### 2.3 Digests

| Digest | Preimage |
|---|---|
| **Record digest.** Used for every record kind (owner, gate and broker records alike): `envelope.sha256`, `launch_sha256`, `previous_sha256`, `prior_receipt`, `known_head`, `head`, `owner_record_sha256` and conflict digests; the key of a stored qualification (`policy.qualifications`) and the qualification digest an attempt records at admission; the digest of a stop notification (`stop_notices`); the request digest in the lookup's audit entry; and the `evidence_sha256` of `ENVELOPE_DIGEST_MISMATCH` and `REGISTRATION_CONFLICT` stops. | The canonical bytes of the record **without its top-level `signature` member**. A nested member named `signature` stays. |
| **Body digest.** Used for `request.sha256`. | The canonical bytes of the **whole** body. Nothing is removed, not even a member named `signature`. |
| **Byte digest.** Used for outputs, references, evidence and job references. | The raw bytes. |

These are **not** record digests: the body and byte digests above; the pack hash (section 2.4); the witness's `entry`, `policy.config` and the release plan digests, which are over the canonical bytes of stored structures, embedded signatures included; and the `LEDGER_BINDING_MISMATCH` evidence, over the canonical bytes of the presented receipt array, signatures included.

A record digest leaves the signature out on purpose: an SSHSIG may hash with sha256 or sha512 (section 3) and a hardware key signs differently each time, so one decision must not appear under two digests. Equal record digests therefore do not mean equal bytes. Where bytes matter they are compared in full: a qualification accepted under a policy disagreement must be the complete signed bytes of a witnessed record (section 1). A record stored under a digest keeps its first stored bytes: a re-sent record with the same digest returns the stored result and never replaces or re-witnesses them (envelopes, stop notices, reconciliations; qualifications, vector 72e).

Each digest is written as `"sha256:"` followed by 64 lowercase hex digits. `canonical-json.json` gives one preimage of each kind, including a body that contains a `signature` member.

### 2.4 `skill-manifest/1`: the pack hash (owner decision Q2)

A pack is a directory. Its hash is `sha256` over its manifest bytes. The manifest has one line per regular file, in this form:

```
<path> TAB <lowercase sha256 hex of the file bytes> TAB <exec: 0|1> LF
```

Rules:

- **Order.** Lines are sorted by path bytes, and every line ends in LF.
- **Exec bit.** `exec` is the stored owner-execute mode bit (`mode & 0o100`). It is not whether the reader can execute the file. A group-only or other-only execute bit gives `0`.
- **No-follow walk.** The walk does not follow links. The root spelling must be non-empty and contain no `..` component (`ROOT_INVALID`). The root is acquired component by component, from `/` or from the working directory: each component is checked with a no-follow stat and opened `O_NOFOLLOW`, so a link anywhere in the root path is refused (`LINK`). Empty components and trailing slashes are ignored. Every directory and file is opened with `O_NOFOLLOW`, and the open handle is checked with `fstat`, including that a file's device and inode match its listing. A symbolic link anywhere, the root included, is refused (`LINK`). A FIFO, socket, device or other non-regular file is refused (`SPECIAL_FILE`).
- **Directories.** Directory names, empty directories included, take part in the depth, file/directory and case-folding rules. They do not appear as lines.
- **Allowed characters.** A path is printable ASCII 0x20–0x7e, excluding `" \ < > &`. It is relative, uses `/` as its separator, and has no empty, `.` or `..` component. That excludes every path that normalisation would change: `a//b`, `./a`, `a/`, `/a`. A path containing LF or TAB is refused (`PATH_INVALID`).
- **Depth.** A path has at most **32** segments (`PATH_TOO_DEEP`).
- **File/directory clash.** No path may be both a file and a directory prefix of another path. `a` together with `a/b` is refused (`FILE_DIRECTORY_CLASH`).
- **Case folding.** No two paths, and no two directory prefixes, may be equal under ASCII case folding, and a file may not fold-equal a directory prefix. `Docs/a` with `docs/b` collides, as does the file `A` with `a/x` (`CASE_COLLISION`).
- **Duplicates and empty packs.** Duplicate paths are refused (`DUPLICATE_PATH`). A pack with no regular file is refused (`EMPTY_PACK`).

`vectors/common/skill-manifest.json` pins the accepted examples and each refusal. The accepted examples include a mode change, owner-only and group-only execute bits, and depth 32. The refusals include a root link and an empty directory whose name case-folds onto a file. It also pins manifest texts that a reader MUST refuse, and the digest of every fixture pack directory.

### 2.5 Common types

| Type | Rule |
|---|---|
| Identifier (envelope id, work item, attempt id, intent id, slot, key label) | `[a-z0-9][a-z0-9-]{0,63}` |
| Time | RFC 3339 in UTC, with seconds and `Z` |
| Hostname | an exact lowercase DNS name |
| Code | `[A-Z_]{3,40}` |
| Decimal string | `[0-9]{1,9}(\.[0-9]{1,9})?` |

Every pattern MUST match the **whole** string. A trailing LF is not tolerated.

## 3. Signatures

**Gate and broker records** carry a raw Ed25519 signature over the canonical bytes of the record without `signature`:

```json
"signature": {"alg": "ed25519", "key_id": "SHA256:<43 base64>", "value": "<base64 of 64 bytes>"}
```

`key_id` is the OpenSSH SHA256 fingerprint of the public key. The verifier compares it with the pinned key, or with the gate key the envelope names, before it checks `value`.

**Owner records** carry an SSHSIG, as `ssh-keygen -Y sign` makes it, over the same bytes:

```json
"signature": {"alg": "sshsig", "namespace": "…", "principal": "…", "key_id": "SHA256:…", "value": "-----BEGIN SSH SIGNATURE-----\n…"}
```

| Format | Fixed namespace |
|---|---|
| `render-envelope/1` | `render-envelope` (owner decision Q1) |
| `render-reconcile/1` | `render-reconcile` (owner decision Q15) |
| `render-qualify/1` | `render-qualify` (confirmed) |
| `render-job-lookup/1` | `render-lookup` (confirmed) |
| `render-release/1` | `render-release` (owner decision Q18) |

The broker pins one owner principal and one fingerprint, the equivalent of one `allowed_signers` line that lists the five namespaces. It checks the following in order, and the first failure decides the code:

1. `alg` is `sshsig`. Otherwise `OWNER_SIGNATURE`.
2. The stated namespace is the format's namespace. Otherwise `OWNER_NAMESPACE`.
3. `principal` is the pinned principal. Otherwise `OWNER_PRINCIPAL`.
4. `key_id` is the pinned fingerprint. Otherwise `OWNER_KEY`.
5. The SSHSIG armour and blob parse. Otherwise `OWNER_SIGNATURE`.
6. The namespace inside the blob is the format's namespace. Otherwise `OWNER_NAMESPACE`.
7. The fingerprint of the key embedded in the blob is the pinned one. Otherwise `OWNER_KEY`.
8. The hash is `sha512` or `sha256`, and the signature verifies. Otherwise `OWNER_SIGNATURE`.

`ssh-keygen -Y verify -f allowed_signers -I <principal> -n <namespace>` MUST accept exactly the records this procedure accepts. `signatures.json` pins valid records. It also pins each owner record checked in another format's namespace, in both directions, as `OWNER_NAMESPACE`.

The draft's vectors cover `ssh-ed25519` keys only.

**Hardware-key fixture (owner decision Q16).** A test-only `sk-ssh-ed25519@openssh.com` fixture will be captured later at an attended sitting. It will hold no key handle and no personal identifiers, and it will include:

- the public key and its fingerprint;
- the exact message bytes;
- the SSHSIG and its namespace;
- the user-presence and verification policy.

`vectors/common/sk-fixture-placeholder.json` documents this. No vector depends on it. Hardware-key conformance is claimed only once both verifiers pass the same positive and negative cases.

The test keys:

- **Owner.** The fake owner key was generated with `ssh-keygen` and is unencrypted on purpose (`vectors/common/owner-ssh/`).
- **Gate, broker and rogue.** These keys are derived from public strings (`keys.json`).
- **Reference signer.** It is pure-Python Ed25519 built on the standard library. It is checked against RFC 8032 test 1, and its SSHSIG output is byte-identical to `ssh-keygen -Y sign`.

## 4. Records

Every record follows a **closed** schema. A member that is unknown, missing or of the wrong type is `MALFORMED`, and so is a null where null is not listed. This includes nested values (owner decision Q14, finding 9).

Notation in the tables below:

| Shorthand | Meaning |
|---|---|
| id | an identifier (section 2.5) |
| digest | a `sha256:` digest (section 2.3) |
| `sig-ed`, `sig-ssh` | the two signature objects of section 3 |
| `head` | `{"sequence": int ≥ 1, "sha256": digest}`; `head?` means it may also be null |

### 4.1 `render-envelope/1` (owner, `sig-ssh`)

| Member | Type |
|---|---|
| `format` | `"render-envelope/1"` |
| `id`, `work_item` | id |
| `purpose` | `"ordinary"` or `"qualification-trial"` (section 5) |
| `generator` | `{"pack": id, "pack_sha256": digest, "model": string, "operation": "submit-poll-fetch/1"}` |
| `unit` | the enforced unit of the pack, for example `"image"` |
| `caps` | `{"per_call_units", "aggregate_units", "max_calls"}`, each int ≥ 1 |
| `bounds` | `{"max_images_per_call": int ≥ 1, "max_mp_tier": int ≥ 1, "max_reference_images": int ≥ 0, "output_formats": 1–2 unique of "jpeg", "png"}` |
| `hosts` | `{"submit", "poll", "download"}`, each 1–8 unique hostnames |
| `not_before`, `expires_at` | time |
| `credential` | `{"kind": "api-key", "label": id, "prepaid": {"declared": bool, "auto_top_up": bool, "source": "owner-declared"}}` |
| `ceiling` | `{"kind": "prepaid-balance"}` |
| `estimate` | `{"currency", "per_unit": decimal string, "as_of": date, "estimate_only": true}` |
| `gate_key` | `{"alg": "ed25519", "key_id", "public": base64 of 32 bytes}` |
| `predecessor` | null, or `{"id", "sha256", "spent": {"calls", "reserved_open", "settled"}}`: the retired envelope this one succeeds (section 7.5). **[owner]** The draft carries the successor as this field of `render-envelope/1`, signed in the `render-envelope` namespace, rather than as a separate `render-successor/1` record. |
| `broker_key_id` | key id |
| `issued_at` | time |
| `signature` | `sig-ssh`, namespace `render-envelope` |

### 4.2 `render-qualify/1` (owner, `sig-ssh`): the qualification record (owner decision Q9)

The record is separate from the pack, because a pack cannot vouch for its own billing guarantee.

| Member | Type |
|---|---|
| `format` | `"render-qualify/1"` |
| `pack` | `{"name": id, "sha256": the skill-manifest/1 digest}` |
| `model` | string |
| `origins` | `{"submit", "poll", "download"}`: the hosts that were verified |
| `terms` | `{"url", "plan_tier", "declared_on": date}`: the provider terms that were in force |
| `facts` | unique values from `model-id`, `request-schema`, `billing-rule`, `references-billing`, `tiers`, `response-mapping`, `zero-charge-outcomes`, `recovery-non-billable` and `origins` |
| `evidence` | 1–16 of `{"kind": "provider-statement", "trial-receipt" or "documentation", "reference", "sha256", "dated": date}` |
| `issued_at` | time |
| `signature` | `sig-ssh`, namespace `render-qualify` |

A fact that needs a paid call is established only by a **qualification-trial** envelope (section 5). Such an envelope runs under an owner-capped prepaid key, and its receipts are cited as `trial-receipt` evidence. A zero-charge outcome that has not been qualified stays uncertain.

### 4.3 `render-registration/1` (broker, `sig-ed`)

`format`, `envelope {id, sha256}`, `owner {principal, key_id}`, `broker_key_id`, `pack {name, sha256}`, `head?` (the current ledger head), `envelope_state`, `registered_at` (time of first registration), `time`, `signature`.

### 4.4 `render-launch/1` (gate, `sig-ed`)

| Member | Type |
|---|---|
| `format` | `"render-launch/1"` |
| `attempt_id` | id: the idempotency key of the attempt |
| `intent_id` | id: a stable render intent, journaled before its first launch |
| `envelope` | `{"id", "sha256"}` |
| `generator` | `{"pack", "pack_sha256", "model"}` |
| `operation` | `{"kind": string, "wall_clock_seconds": 1–3600}`: the bound of each operation on the attempt, from that operation's start (section 7.1) |
| `endpoint` | `{"origin": "https://<host>", "path"}` |
| `request` | `{"media_type": "application/json", "body": object, "sha256": body digest}` |
| `declared` | `{"unit", "worst_case_units": int ≥ 1}` |
| `output_slots` | 1–16 of `{"slot": id, "media_types": 1–2 unique of "image/png", "image/jpeg"}`; **slot names unique** (a schema rule, so P1) |
| `medium` | `{"name", "sha256", "spec_sha256"}` |
| `prior_receipt` | `head?` |
| `issued_at` | time |
| `signature` | `sig-ed` |

**Body representation (owner decision Q4).** This version accepts canonical JSON object bodies only. The broker derives units from the validated object, stores its canonical UTF-8 bytes at admission, and submits exactly those stored bytes. Their digest is the `request.sha256` it checked. A provider that needs byte-sensitive input would get a separately versioned representation later, with an explicit media type, a raw-byte digest and units derived from those same bytes.

### 4.5 Gate requests that read, settle or stop (each `sig-ed`)

Each carries `format`, `envelope {id, sha256}`, `issued_at` and `signature`, plus:

| Format | Further members |
|---|---|
| `render-status/1` | `attempt_id`, `known_head` (`head?`; **null means genesis**) |
| `render-receipts/1` | `from_sequence`: int ≥ 1 |
| `render-output/1` | `attempt_id`, `slot` |
| `render-stop/1` | `code`, `at_sequence`: int or null, `evidence_sha256`: digest or null |

### 4.6 Owner requests: reconciliation, job lookup and release (each `sig-ssh`)

**`render-reconcile/1`** (namespace `render-reconcile`) binds the format, the envelope, the attempt, the evidence, the decision and the head:

| Member | Type |
|---|---|
| `envelope` | `{"id", "sha256"}` |
| `head` | `head`: the envelope's receipt head when the owner signed |
| `attempt` | null, or `{"attempt_id", "prior_receipt": head}`, naming the attempt's latest receipt |
| `evidence` | `{"kind": "provider-statement" or "owner-review", "reference", "sha256"}` |
| `decision` | `{"charged_units": int ≥ 0 or null, "reopen_stop": null or {"code", "sequence"}, "repeat_intent": bool}` |
| `issued_at` | time |

**`render-job-lookup/1`** (namespace `render-lookup`; owner decision Q17) holds `envelope {id, sha256}`, `attempt_id`, `job_ref` (digest or null) and `issued_at`.

**`render-release/1`** (namespace `render-release`; owner decision Q18) releases a quarantined envelope. It holds:

| Member | Type |
|---|---|
| `envelope` | `{"id", "sha256"}` |
| `head` | `head?`: the verified receipt head the envelope resumes from |
| `counters` | `{"calls", "reserved_open", "settled"}`: the meter it resumes from |
| `evidence` | `{"kind": "owner-review" or "provider-statement", "reference", "sha256"}` |
| `issued_at` | time |

### 4.7 `render-receipt/1` (broker, `sig-ed`)

| Member | Type and meaning |
|---|---|
| `format` | `"render-receipt/1"` |
| `kind` | `attempt`, `stop`, `reconcile` or `release` |
| `envelope` | `{"id", "sha256"}`, as bound at registration |
| `attempt_id`, `intent_id` | id or null |
| `sequence` | 1, 2, 3 … with no gaps |
| `previous_sha256` | digest, or null at sequence 1 |
| `request` | null, or `{"sha256": as computed by the broker, "declared_sha256": as stated in the launch, "launch_sha256"}` |
| `packs` | null, or `{"generator": {"name", "sha256"}, "medium": {"name", "sha256", "spec_sha256"}}` |
| `model` | string or null |
| `output_slots` | slot names |
| `status` | `settled`, `uncertain`, `refused`, `unsupported`, or null |
| `code` | a code from section 10, or null |
| `stop_detail` | null, or `{"by": "broker", "qargi" or "owner", "code", "at_sequence", "evidence_sha256", "conflict": null or {"attempt_id", "original_launch_sha256", "conflicting_launch_sha256"}}` |
| `owner_record_sha256` | the digest of the applied `render-reconcile/1` or `render-release/1`, or null |
| `envelope_state` | `open` or `stopped`, after this receipt |
| `provider` | null, or `{"job_ref": "sha256:" + sha256(UTF-8 job id) or null, "http_status": int or null}` |
| `units` | null, or `{"unit", "declared", "derived", "reserved" (still open after this receipt), "settled" (by this receipt), "overrun"}` |
| `usage` | `{"source": "provider-reported", "derived" or "none", "readings": 0–8 of reading}` |
| `cost` | the authoritative cost reading, or null |
| `delivery` | `complete`, `partial`, `none`, or null |
| `cumulative` | `{"calls", "reserved_open", "settled"}` after this receipt |
| `outputs` | `[{"slot", "sha256", "media_type", "size"}]`: the bytes this receipt publishes |
| `terms` | null, or `{"url", "plan_tier", "source": "owner-declared", "declared_on"}`, snapshotted at admission |
| `key_label` | the key label snapshotted at admission, or null |
| `broker_version` | string |
| `time` | time |
| `signature` | `sig-ed` |

**Reading.** A reading is `{"path", "unit", "value", "valid", "phase"}`:

- `value` is the raw text of the field, at most 64 characters, for example `3.0`, `1.2e1` or `"12"`.
- `valid` is true only for a JSON number token that matches the decimal grammar and is no longer than 64 characters.
- `phase` is `submit` or `ready`. Pending poll answers record no readings, which bounds the list.
- A field that is absent records no reading.

**Usage source.**

- `provider-reported`: there is a ready-phase reading.
- `derived`: the attempt was admitted (and so possibly sent), but there is no ready-phase reading.
- `none`: the attempt was refused before admission.

**Invariants by kind and status.** Both sides MUST check these. A receipt that breaks one, including a receipt that is validly signed, is `RECEIPT_MALFORMED` for qargi. The check never raises: a required nested object that is null or of the wrong type is a malformation like any other (vector q13).

| Kind / status | Required |
|---|---|
| `stop` | All of `attempt_id`, `intent_id`, `request`, `packs`, `model`, `status`, `units`, `provider`, `cost`, `delivery` and `owner_record_sha256` are null. `stop_detail` and `code` are set. `envelope_state` is `stopped`. `outputs` is empty, and usage source is `none`. |
| `attempt`, any status | `attempt_id`, `intent_id`, `request`, `packs`, `model`, `status` and `units` are set. `stop_detail` and `owner_record_sha256` are null. |
| … `refused` / `unsupported` | reserved = settled = 0; no outputs; `delivery` null; `code` set. If `provider` is null, usage source is `none`. |
| … `uncertain` | reserved = derived > 0; settled = 0; `code` set; `provider` set. `delivery` is set **if and only if** the code is `USAGE_UNREADABLE`; otherwise there are no outputs. |
| … `settled` | `provider` set; `delivery` set; reserved = 0. |
| `reconcile` with an attempt | `status` is `settled`, `code` is `OWNER_RECONCILED`, reserved = 0, `delivery` is set, `owner_record_sha256` is set. |
| `reconcile` without an attempt | `status` and `units` are null, `code` is `OWNER_REOPENED`, `owner_record_sha256` is set. |
| any kind | `OWNER_RECONCILED` and `OWNER_REOPENED` appear only on `reconcile` receipts and `OWNER_RELEASED` only on `release` receipts. `RECEIPT_CAP_REACHED` appears only on a `stop` receipt. An `attempt` receipt carrying any of these is malformed. |
| `release` | All attempt fields, `status`, `units`, `provider`, `cost`, `delivery` and `stop_detail` are null. `code` is `OWNER_RELEASED`, `owner_record_sha256` is set, and there are no outputs. |
| every receipt that names an attempt | `request`, `packs`, `model`, `intent_id`, `status` and `units` are non-null objects of the stated types. |

Polling URLs, result URLs and credentials never leave the broker. The plain job id is shown only through the owner lookup in section 9.

## 5. Qualification and registration

**Qualification** (`qualify`). The broker checks the record in this order. Every failure is an unsigned error.

1. The schema matches.
2. The owner SSHSIG is valid (namespace `render-qualify`).
3. The pack is installed under that name and digest (`PACK_NOT_INSTALLED`).
4. The pack is supported (`PACK_UNSUPPORTED`, section 8).
5. The policy equals the witnessed `policy` (`STORE_STALE`).
6. The model and origins lie within the pack (`QUALIFICATION_EXCEEDS_PACK`).

The broker then stores the record under its digest and writes the new `policy` to the witness. A record whose digest is already stored is idempotent: the answer is `qualified`, the first stored bytes are kept, and nothing is written (vector 72e).

**Registration.** The broker checks the following in order. Every failure is an unsigned error, except a conflict in step 4.

1. The schema matches (`MALFORMED`).
2. Decided from the witness first: if the witness binds the id as retired, the answer is `RETIRED` (section 7.5, vector 71b); if the id is fenced because the witness holds it while the store has no entry, the answer is `QUARANTINED`, and the witness entry is never overwritten (vector 68). For a new id, the policy must equal the witnessed policy first, before any signature check: otherwise `STORE_STALE`, so an unwitnessed pin never judges a new id (vector 72b). Then the owner signature is valid in namespace `render-envelope` (`OWNER_*`) under **the accepting pin of the existing entry** when the id is stored, and under the current pin for a new id. After a rotation, a record for an existing id signed under any other key, the current one included, answers `OWNER_PRINCIPAL` or `OWNER_KEY` in the order of section 3 (vector 71: same principal, so `OWNER_KEY`). Before it records a new id, the witness checks the envelope again under the pin of the witnessed configuration and records that pin (section 1).
3. The clock has not moved back (`CLOCK_ROLLBACK`).
4. The envelope id is new.
   - If the id is quarantined, the answer is `QUARANTINED`.
   - If its store entry or the policy disagrees with the witness, the answer is the unsigned `STORE_STALE`: nothing is acknowledged or appended (vector r11).
   - If it exists with the same digest, the registration is idempotent: a fresh acknowledgement with the current head, and the ledger is unchanged.
   - If it exists with a different digest, the broker appends a stop receipt `REGISTRATION_CONFLICT` to the existing ledger. An exact retransmission of a conflicting record whose stop is still unresolved returns that stop and appends nothing (vector 72d).
   - The conflict stop is a **general** receipt and takes the capacity path of section 9 like any other. When no general slot is left and the terminal stop is not yet in the ledger, the registration appends the terminal stop `RECEIPT_CAP_REACHED` instead and answers it; once the terminal stop is there, it answers the unsigned `RECEIPT_LIMIT` and changes nothing. The conflict itself is then not recorded, so a retransmission answers the same way; the envelope is stopped either way (vector 63f).
5. The policy (configuration, key entries and qualifications) equals the witnessed `policy` (`STORE_STALE`).
6. `broker_key_id` is this instance (`BROKER_MISMATCH`).
7. `gate_key.key_id` is the fingerprint of `gate_key.public` (`GATE_KEY_MISMATCH`).
8. **The signed prepaid declaration holds:** `prepaid.declared` is true and `prepaid.auto_top_up` is false. Otherwise `PREPAID_POLICY` (finding 1).
9. **The key on file holds.** It exists under exactly the label (`CREDENTIAL_LABEL_UNKNOWN`). Its kind is `api-key` (`CREDENTIAL_KIND`). Its own record says prepaid with auto top-up off (`CREDENTIAL_POLICY`). Admission checks this again, so a key replaced under the same label is caught (section 6).
10. The pack is installed with that skill-manifest/1 digest (`PACK_NOT_INSTALLED`), and is supported under its rules version and every rule kind (`PACK_UNSUPPORTED`).
11. The envelope lies within the pack: model, operation, unit, bounds, and hosts (submit and poll within `service.hosts`, download within `service.download_hosts`). Otherwise `ENVELOPE_EXCEEDS_PACK`.
12. **Qualification.**
    - An `ordinary` envelope needs a stored qualification record that **covers** it (section 6.2, A8): it names this pack digest and model, lists every fact, and covers each host list, and its terms URL and plan tier equal those of the key on file. Otherwise `PACK_NOT_QUALIFIED`.
    - A `qualification-trial` envelope needs no record, but `aggregate_units` ≤ 4 and `max_calls` ≤ 4 (`TRIAL_CAP`). It still passes steps 8 and 9.
13. The lifetime holds: `0 < expires_at − not_before ≤ 7 days`, and `now < expires_at` (`ENVELOPE_LIFETIME`).
14. For a successor, the checks of section 7.5.

On success, the ledger is bound to the owner key, the broker key, the envelope id and the envelope digest. The head witness entry is created, and the broker answers with `render-registration/1`.

## 6. Admission

### 6.1 Before authentication: unsigned error, no receipt

| Step | Check | Code |
|---|---|---|
| P1 | Full structural validation: the wire rules (2.1) and the closed schema (4.4), including unique slot names. This runs before any lookup, so a record that is malformed for any reason gets this answer whatever the signer or state | `MALFORMED` |
| P2 | The envelope id is registered | `ENVELOPE_UNKNOWN` |
| P3 | The signature verifies with the envelope's gate key | `BAD_SIGNATURE` |
| P4 | In this order: the witness binds no successor to the envelope; the clock is not behind the witnessed floor; the witnessed quarantine is clear; the store entry and the policy equal the witness. Deferred execution and completion run the same checks before any provider call (vector 67b). **Every submission**, immediate or deferred, then runs the **send-time recheck** just before anything is sent, at **the submit's own clock reading**, taken before the dial. The four checks above are judged first, at that same reading. The recheck items, in this order: unresolved stops (A4, `ENVELOPE_STOPPED`), the validity window (A7, `ENVELOPE_EXPIRED`; vectors 70f-c, 70f-e, 70f-f), the key entry (A8: label, kind, `auto_top_up`, `prepaid`; `CREDENTIAL_POLICY`), the installed pack (`PACK_NOT_INSTALLED`, as at admission, checked before the qualification; vector 70f), the attempt's own qualification and attributed terms: the qualification recorded at admission must still be stored, verify under the current configuration and cover the envelope under the current terms (the covering predicate of A8, every fact included), and the key entry's terms must equal the terms the admission attributed (`QUALIFICATION_MISSING`; vector 70f-d); and **last the operation's wall clock** (section 7.1): a deadline already passed at that reading answers `WALL_CLOCK_SPENT` (section 6.2; vectors 17l, 17m, 70f-g). The first failure wins, so a stop and a spent wall clock together answer `ENVELOPE_STOPPED`. Freshness (A6) is **not** re-judged: it is a check on the launch record at admission, and vector 69 executes an admission 360 s old and settles. A9, A10 and the operator limits (output and evidence budgets, receipt and rate limits) are not re-judged either: the admission itself holds the call, the units and the slots. On the first recheck failure nothing is sent: the reservation is released, and the attempt is closed with a signed refusal receipt, timed at the submit's reading, that discharges it (no reserved slot stays held); the call stays consumed (owner decision, vectors 70f, 70f-b, 70f-c, 70f-e, 63c). **After T-admit.** An operation that committed T-admit answers `admitted` when one of the four checks fails at its submit reading: it sends nothing and writes nothing more, and the answer carries the check's code. An operation that wrote nothing answers the unsigned error (vector 67b). The case the vectors reach is an immediate launch whose submit reading is behind the clock floor: `admitted CLOCK_ROLLBACK`, the call consumed, the units reserved, no receipt (vector 67d). **A deferred admission** is defined by state, not by cause: an admitted attempt with no receipt whose submission this process has **not started**, whether the launch deferred it or the clock did. Execute runs one: the four checks, the recheck, then one send (vector 67d). Execute MUST NOT run an attempt whose submission has started: that attempt is possibly sent and is never submitted again, so an execute of it answers `pending ATTEMPT_IN_FLIGHT` and sends nothing; it ends through its own operation, or at a restart. After a restart such an attempt is recovered as `RESTART_OUTCOME_UNKNOWN`, and an execute of it answers `STALE_OPERATION` (vector 67e) | `RETIRED`, `CLOCK_ROLLBACK`, `QUARANTINED`, `STORE_STALE` (after T-admit: `admitted` with the code) |

### 6.2 After authentication: mixed-fault precedence (finding 10)

| Step | Check | Code | Receipt | Stop |
|---|---|---|---|---|
| A1 | The envelope digest matches the binding. This runs **before** any attempt lookup | `ENVELOPE_DIGEST_MISMATCH` | a stop receipt | yes |
| A2 | The attempt id is new. See the list after this table | `ATTEMPT_REPLAY`, `ATTEMPT_IN_FLIGHT`, `ATTEMPT_CONFLICT` | see below | conflict: yes |
| A3 | `prior_receipt` equals the head | `RECEIPT_SEQUENCE_GAP` | refused | yes |
| A4 | The envelope is not stopped | `ENVELOPE_STOPPED` | refused | – |
| A5 | **Contradictions, in this order:** the pack, model and operation; the request digest; the endpoint (the origin host must be in **both** `hosts.submit` and `hosts.poll`, because polling uses the same origin, and the path must be the pack's); the typed body; bounds (images, tier, references, format); slots; unit; per-call cap; declared below derived | `PACK_MISMATCH`, `MODEL_NOT_ALLOWED`, `OPERATION_MISMATCH`, `REQUEST_DIGEST_MISMATCH`, `HOST_NOT_ALLOWED`, `BODY_*`, `BOUND_*`, `OUTPUT_SLOTS_MISMATCH`, `UNIT_MISMATCH`, `CAP_PER_CALL`, `DECLARED_BELOW_DERIVED` | refused | **yes** |
| R | The rate and receipt limits allow another decision (section 9) | `RATE_LIMITED`, `RECEIPT_LIMIT` | unsigned | no |
| A6 | `now − 300 s ≤ issued_at ≤ now + 60 s` | `STALE_REQUEST` | refused | no |
| A7 | `not_before ≤ now < expires_at` | `ENVELOPE_EXPIRED` | refused | no |
| A8 | The key on file is still an api-key, prepaid, with auto top-up off. The envelope's pack is installed with its digest, for every purpose, trials included (vector 72); the send-time recheck answers the same code (P4, vector 70f). For an `ordinary` envelope, a stored qualification also **covers** the envelope: it names the pack digest and model, lists **every fact** of section 4.2, covers each host list, and states the key entry's **current** terms URL and plan tier. This one covering predicate decides registration (section 5 step 12), admission and the send-time recheck (P4); a record that omits any fact covers nothing (vector 38d) | `CREDENTIAL_POLICY`, `PACK_NOT_INSTALLED`, `QUALIFICATION_MISSING` | unsupported | no |
| A9 | Taken from the attempts themselves, not from the intent index: every other attempt of the intent is terminal, and none was closed by reconciliation without `repeat_intent` | `INTENT_OPEN`, `INTENT_CLOSED` | refused | no |
| A10 | `calls + 1 ≤ max_calls`; `reserved_open + settled + derived ≤ aggregate_units`; the output byte budget allows the reservation | `CAP_CALLS`, `CAP_AGGREGATE`, `OUTPUT_BUDGET` | refused | no |

How A2 is answered:

- **The identical launch digest, with a receipt** answers `ATTEMPT_REPLAY` and returns the attempt's latest stored receipt bytes.
- **The identical launch digest, with no receipt yet** answers `pending` with `ATTEMPT_IN_FLIGHT`. The attempt is admitted but not yet answered. There is no call and no receipt.
- **A different digest** appends a **stop** receipt `ATTEMPT_CONFLICT`. Its `stop_detail.conflict` binds the attempt id and both launch digests. The original attempt is untouched. Sending the same conflicting launch again returns that stored stop receipt, so the decision is not duplicated.

A provable contradiction of the signed rules stops the envelope, whatever else is wrong with the launch. Expiry, exhaustion, freshness or an open intent each give only their ordinary refusal, and only when the launch has no contradiction (Q10, vectors 56 and 57).

**T-admit.** Steps A1–A10 and the following writes form **one durable, serialised transaction**:

- claim the attempt id and record the launch digest;
- bind the attempt to its intent;
- store the validated origin and the canonical body bytes;
- reserve the **derived** units;
- reserve **three receipt slots** for the attempt's completion obligations: its first outcome, its outcome at T-ready, and a final owner reconciliation;
- consume one call;
- count the output budget;
- snapshot the key label and terms;
- update the head witness: first prepared, then committed after the store commit.

Admission is refused with `RECEIPT_LIMIT` unless the ledger can hold the new attempt's three slots, every other attempt's remaining slots, and the tail (section 9).

The admission records the covering qualification's digest on the attempt (null for a trial). Every later billing decision for the attempt uses that record. A terms rotation therefore leaves attempts already sent unaffected, refuses new ones until a new qualification covers the new terms (vector 38b-rotation-new-launch), and refuses a deferred admission not yet sent at send: it is bound to its own qualification and its attributed terms, and a newer qualification never rescues it (P4, vector 70f-d).

**Uninstalling a pack (owner decision D1).** An uninstall stops **new spend only**. Qualification, registration, admission and an unsent deferred admission (P4) answer `PACK_NOT_INSTALLED`. Attempts already admitted finish under the rules and the qualification recorded at their admission, even when the uninstall prunes that qualification from the store: recovery polls and refetches (section 9), reconciliation, release, the owner lookup and the reads keep working (vectors 14d, 61d). The broker keeps a pack's rules by skill-manifest/1 digest, apart from the configuration, until no open attempt names them; a lookup after an uninstall is served (section 9). The reservation never drops without a receipt, so the caps hold. A routine pack update is an uninstall of the old digest.

**Trial rule.** A `qualification-trial` envelope has no qualification, so every billing fact is unknown and a fixed conservative rule applies:
- no zero-charge release: a matching 4xx stays uncertain, with the units kept (vector r15b);
- no recovery poll or refetch through `render-status/1` (`TRIAL_RECOVERY_UNQUALIFIED`, vector r15c);
- an uncertain trial attempt is closed only by an owner reconciliation;
- a trial settles only on its first operation, at `max(derived, implied)`, as in section 8.

From this commit onward the attempt is **possibly sent**. Its call is never given back. Its units are released only by qualified zero-charge evidence (section 7.2), by an owner reconciliation, by a send-time refusal of a submission that was never sent (P4, immediate or deferred, a spent wall clock included: `WALL_CLOCK_SPENT`, below), or by a transport refusal before any connection (`TRANSPORT_REFUSED`, below), trials included. Each refusal keeps the possibly-sent receipt shape on purpose (`provider` with null job and status, usage `derived`), because the call stays consumed.

**Transport refusal before any connection (`TRANSPORT_REFUSED`).** The submission's transport may refuse before any connection is established and before any byte is written. Exactly four cases qualify:
- the host is not pinned;
- name resolution fails;
- the resolved address fails the global-unicast check;
- the socket control hook refuses the dial.

Such a refusal is booked like a P4 send-time refusal: a signed receipt with status `refused` and code `TRANSPORT_REFUSED`, the reservation's units released, the call consumed, and the attempt discharged (no reserved slot stays held). No further attempt is made: nothing is retried, and the attempt is never sent (vectors 17g to 17j). For the provider, "provably received nothing" means **no connection was made**; that claim cannot be proved once a connection exists. Any failure after the connection is established (a TLS error, a write error, a timeout) therefore stays uncertain as `PROVIDER_NO_ANSWER` with the units kept, as in revision 16 (vector 17k). A dial that fails for any other reason before a connection is established (the peer refuses the connection, or the connect times out) is not one of the four cases either: it is the no-answer row of section 7.2, `PROVIDER_NO_ANSWER` with the units kept. The code applies to the submission only: a poll or fetch refused before any connection is the no-answer row of section 7.2 (`POLL_FAILED`, `FETCH_FAILED`), since its units were already committed at T-accept or T-ready.

**Wall clock spent before the dial (`WALL_CLOCK_SPENT`, a lead decision).** The last item of the send-time recheck (P4). It qualifies only when the broker's reading is taken **before the dial starts** and finds the operation's deadline (section 7.1) passed: the broker then asks the transport for nothing. It is booked like every P4 refusal: a signed receipt with status `refused` and code `WALL_CLOCK_SPENT`, the reservation's units released, the call consumed, the attempt discharged (no reserved slot stays held), nothing retried and no stop; trials included, as for `TRANSPORT_REFUSED` (vectors 17l, 17m, 70f-g). The proof that the provider received nothing is at least as strong as for `TRANSPORT_REFUSED`: no connection was even asked for. Once the dial has started, a deadline that fires at any point (during the connect, the handshake, the write or the wait) is `PROVIDER_NO_ANSWER` with the units kept (section 7.2). The code is not a fifth `TRANSPORT_REFUSED` case: that list stays closed at four, and the remedy differs (a larger `wall_clock_seconds` or a faster broker, not the network).

## 7. The provider operation

### 7.1 Transport (finding 6)

| Step | Method | URL | Authentication | Recorded outbound |
|---|---|---|---|---|
| submit | `POST` | the attempt's **stored launch origin** + the pack's submit path | API key header | `content_type: application/json`; `body_sha256` = the body digest of the bytes actually sent, which MUST equal `request.sha256` |
| poll | `GET` | the same origin + the pack's poll path + `?` + `query_name` + `=` + the job id encoded by `rfc3986-query-value/1` | API key header | |
| fetch | `GET` | each result address; its host MUST be in `hosts.download` and in the pack's `download_hosts` | **none** | |

`rfc3986-query-value/1` keeps `A–Z a–z 0–9 - . _ ~` as they are and writes every other UTF-8 byte as `%XX` in uppercase hex. The provider's polling address must equal that exact URL, or the outcome is `POLL_URL_MISMATCH`.

No redirect is followed: a 3xx is `REDIRECT_REFUSED`, and the envelope stops. There are no client retries, no cookies and no proxy credentials. Vectors record each outbound request (`op`, `method`, `url`, `auth_header`, `content_type`, `body_sha256`), and a fake transport MUST assert all six.

**The wall clock (`operation.wall_clock_seconds`).** It bounds one operation, never the attempt's whole life. Each operation (a launch, an execute of a deferred admission, a status) has its own **deadline**: the operation's first clock reading plus the launch's `wall_clock_seconds`. A continuation of the same operation (the completion of a held operation) carries its deadline forward; a recovery operation gets its own. Each request's timeout is the deadline minus that request's reading, capped at `wall_clock_seconds`, so a backward clock correction never extends it. The deadline is judged at the readings the operation takes before a request: before the submit's dial (section 6.1 P4: `WALL_CLOCK_SPENT`, nothing sent) and before each poll request (section 7.2: `PROVIDER_TIMEOUT`, nothing sent). A request already in flight when the deadline passes is an ordinary transport failure of its step (section 7.2: `PROVIDER_NO_ANSWER` for a submit, `POLL_FAILED` for a poll). Vector 69 relies on the deadline being per operation: an execute 360 s after its admission, under a 300 s wall clock, sends and settles.

### 7.2 Outcomes

**Precedence.** The status class decides first. Then, only where this table says the body is interpreted, the body must be strict JSON before any rule reads it. That excludes `NaN` and `Infinity` anywhere. An interpreted body that is not strict JSON is `PROVIDER_MALFORMED`, keeps the reservation and stops the envelope. A body that is not interpreted is never read, whatever it contains.

**Submit** (one row per status class):

| Submit answer | Body interpreted | Status | Code | Reservation | Stop |
|---|---|---|---|---|---|
| the submit's reading, taken before the dial, finds the operation's wall clock spent (the last send-time recheck item, section 6.1 P4): nothing is dialled | – | refused | `WALL_CLOCK_SPENT` (vectors 17l, 17m, 70f-g) | **units** released, the call stays consumed | no |
| refused by the transport before any connection is established and before any byte is written (section 6.2: host not pinned, name resolution, global-unicast check, dial hook) | – | refused | `TRANSPORT_REFUSED` (vectors 17g to 17j) | **units** released, the call stays consumed | no |
| every other submission that gets no complete HTTP answer: a dial that fails outside the four cases (the peer refuses the connection, the connect times out), a TLS error, a write error or a timeout, a deadline that fires once the dial has started, a connection lost after the send, or an answer cut off | – | uncertain | `PROVIDER_NO_ANSWER`, `http_status` null (vectors 18, 17f, 17k) | kept | no |
| 3xx | no | uncertain | `REDIRECT_REFUSED` | kept | yes |
| 5xx, 1xx, or 2xx other than 200 | no | uncertain | `PROVIDER_NO_ANSWER` (vector 17e: a 503 carrying NaN) | kept | no |
| 4xx, body not strict JSON | yes | uncertain | `PROVIDER_MALFORMED` (vector 17d: a 402 carrying NaN) | kept | yes |
| 4xx, matching a `zero_charge` rule (status and body field), attempt under a qualification | yes | refused | `PROVIDER_NO_CREDIT` (402) / `PROVIDER_REJECTED` | **units** released, the call stays consumed | no |
| any other 4xx | yes | uncertain | `PROVIDER_REJECTED_BILLING_UNKNOWN` | kept | no |
| 200, body not strict JSON, or a job id that is missing, not a string, outside 1–256 characters or not encodable as UTF-8 | yes | uncertain | `PROVIDER_MALFORMED`; the invalid id is never stored | kept | yes |
| 200 with a valid job id: stored (**T-accept**); the polling address is then checked | yes | uncertain if wrong | `POLL_URL_MISMATCH` | kept | yes |

**Poll:**

| Poll answer | Body interpreted | Status | Code | Reservation | Stop |
|---|---|---|---|---|---|
| the wall clock runs out between polls: the deadline passed before the next poll request is sent (no request) | – | uncertain | `PROVIDER_TIMEOUT`; `http_status` is the last status received (vectors 14, 14e, 14f) | kept, with the job | no |
| no complete HTTP answer: no status line, a reset, an answer cut off in transit, or a deadline that passes while the request is in flight | – | uncertain | `POLL_FAILED`, `http_status` null (vector 32d) | kept, with the job | no |
| 3xx | no | uncertain | `REDIRECT_REFUSED`, with the status | kept | yes |
| any other status except 200, 4xx and 5xx included | no | uncertain | `POLL_FAILED`, with the status (vectors 32b, 32c: a 402 and a 503 carrying NaN) | kept | no |
| 200, body not strict JSON, or a job id that is missing, not a string or not encodable | yes | uncertain | `PROVIDER_MALFORMED` | kept | yes |
| 200 with a valid job id that differs from the stored one | yes | uncertain | `JOB_MISMATCH` | kept | yes |
| 200, a state that is not a JSON string (for example the number `1`) | yes | uncertain | `PROVIDER_MALFORMED` (vector 34f) | kept | yes |
| 200, pending state | yes | (polling continues) | – | kept | no |
| 200, a failed state | yes | uncertain | `PROVIDER_FAILED_BILLING_UNKNOWN` | kept | no |
| 200, ready (**T-ready**, conditional on the revision the operation observed) | yes | settlement (section 8) | | | |
| any answer after the attempt's **revision** changed | – | (no receipt) | the winner's durable outcome, as below | unchanged | no |
| an outcome identical to the attempt's latest uncertain receipt | – | (no receipt; the stored receipt is returned) | – | unchanged | no |

**Transport failures.** A request that gets no complete HTTP answer is a transport failure, never `PROVIDER_MALFORMED`. That includes an answer cut off in transit: its partial bytes are never interpreted, stored or published. Submit, poll and fetch each have one row for it (the fetch rule below). The "provably not sent" codes are `TRANSPORT_REFUSED`, for a submission refused before any connection, and `WALL_CLOCK_SPENT`, for a submission never dialled because its deadline had passed (section 6.2); once the dial has started the attempt may reach the provider, so no later transport failure releases units.

**`provider.http_status`.** The attempt records the status line of the submit or poll step that decided its latest outcome, and every later receipt of the attempt carries it until the next one (a fetch status is never recorded; a refetch or a reconciliation carries the recorded status). A submit or poll with no status line records null. The wall clock running out sends nothing, so it records the last status received: the last one this operation received (vector 14e), or else the one already recorded (vector 14f). The status is written only together with a receipt: an outcome that appends nothing (an identical outcome, or no general slot, section 9) leaves the attempt exactly as it was, `http_status` included (vectors 32d, 63e).

A **stopping** outcome counts as identical only while its stop, identified by that receipt's (sequence, code), is still unresolved. After an owner decision lifts it, the same contradiction appends a new stop (vector 34e).

**Fetch**, per slot (**T-fetched**): the bytes are stored, but they are published only by a receipt. Every undelivered slot is attempted **on its own**, in slot order, and one slot's failure never skips another, with two exceptions: no request goes to a host that is not allowed (`DOWNLOAD_HOST_NOT_ALLOWED`), and none is made once the result has expired (`RESULT_EXPIRED`). For each request, a 3xx is `REDIRECT_REFUSED`; no complete HTTP answer, or any status other than 200, is `FETCH_FAILED` and stores nothing; a 200 is checked for the slot's media types (`OUTPUT_TYPE_MISMATCH`) and the size bound (`OUTPUT_TOO_LARGE`) before its bytes are stored. A result address count that differs from the slots is `OUTPUT_COUNT_MISMATCH`, found before any slot; the slots that have an address are still attempted.

`OUTPUT_COUNT_MISMATCH`, `DOWNLOAD_HOST_NOT_ALLOWED`, `REDIRECT_REFUSED`, `OUTPUT_TYPE_MISMATCH` and `OUTPUT_TOO_LARGE` stop the envelope; `FETCH_FAILED` and `RESULT_EXPIRED` do not. The receipt's code is the **first stopping finding** (the count mismatch first, then slot order), or else the first finding, and any stopping finding stops the envelope: a download failure never hides a contradiction of the signed rules (Q10). The units are settled at T-ready either way, and every slot that was delivered is published by the same receipt (vectors 35b, 35c, 35d, 37aa). Restart recovery recomputes these findings from the stored result addresses (section 7.3), so the same evidence gives the same code live and after a crash (vector 35d).

**Revisions.** Every attempt has a revision number. It increases on each of its receipts and on each phase change: T-accept, T-ready, and settlement or reconciliation. A poll records the revision it observed when it starts, and applies its result only if that revision is unchanged. A completion that finds a changed revision has lost a race, even when the phase is still `uncertain` (vector 24f). It reports the winning operation's durable outcome and never creates its own:
- `ALREADY_SETTLED` when an accounting settlement or reconciliation exists;
- `pending ATTEMPT_IN_FLIGHT` while the winner is inside T-ready (vector 24e);
- `SUPERSEDED`, with the latest receipt, when the winner left the attempt uncertain or unreadable with its reservation open (vector 24d).

Settlement, the counter changes and the receipt append happen in one transaction. That transaction is conditional on the attempt's current phase. An attempt therefore has one submission and at most one accounting settlement, whether the competitor is two overlapping polls (vector 24b) or a poll and a reconciliation (vector 24c).

### 7.3 Recovery after a crash (finding 2, finding 8)

At restart the broker resolves each attempt from durable evidence only.

| Durable phase | Recovery receipt |
|---|---|
| admitted, with no receipt (the witness entry is committed) | uncertain, `RESTART_OUTCOME_UNKNOWN`; never submitted again |
| accepted (the job id is stored) | uncertain, `RESTART_AFTER_ACCEPT`, with the job |
| ready, with no receipt | settled from the store, with delivery from the stored bytes. The ready-evidence findings are recomputed from the durable result addresses, so a known count mismatch or disallowed host still stops the envelope (vector 36b). `FETCH_INTERRUPTED` applies only when there is no such finding and delivery is incomplete. |
| settled, with stored bytes that no receipt has published (a refetch crashed) | settled, units settled 0, publishing those slots exactly once |

The two possibly-sent histories, a crash before the send and a crash after it, produce **identical** receipt fields. In both, `provider` is `{"job_ref": null, "http_status": null}` and the usage source is `derived`, because admission already made the attempt possibly sent (vectors 25 and 26).

Output lookup returns only bytes that a receipt has published (vector 37b).

### 7.4 Store integrity, quarantine and release (finding 3 of R2, finding 1 of R3; owner decision Q18)

At restart the broker examines the **union** of the envelope ids in the witness and in the store.

**Store lacks a witnessed id.** The id is **fenced**: registration answers `QUARANTINED`, and no launch can name it (vector 60c). The same holds at run time, before any restart. The answer is decided by the request's class:
- A request that is authenticated against the stored entry (with the gate key in the stored envelope, or under the envelope's accepting pin) cannot be authenticated when the entry is gone. It answers `ENVELOPE_UNKNOWN`, before any signature check: every gate request (launch, status, history, output, stop), every owner record (reconciliation, job lookup, release) and an import (vectors 68, 68c, 66n).
- A continuation the broker itself holds was authenticated when it was admitted, and the witness holds its id, so the loss is a store that disagrees with the witness: deferred execution and completion answer `STORE_STALE` (vectors 68, 68c). So does such a continuation whose attempt is missing from a present entry. `STALE_OPERATION` is only for a handle or a deferred admission of another process.
- Registration is decided from the witness: `QUARANTINED`, or `RETIRED` (section 5 step 2).

Every one of these answers is unsigned and changes nothing, no provider call follows, and the witness entry is never overwritten, so the fenced budget stays frozen. At startup the witness also records the loss itself: an entry the store lacks that holds no quarantine is quarantined `STORE_MISSING_ENVELOPE` in the witness. Like every witnessed quarantine it survives any later restore, one that brings the genuine entry back included: the envelope then answers `QUARANTINED` until the owner's release, which returns it to service (vector 76a). It is what lets the witness tell an unused, frozen successor from a live or used one (section 7.5, step 2).

**Witness records a quarantine.** The envelope stays quarantined, whatever store copy was restored (vector 59c).

**Store holds an id.** Otherwise the broker checks, in order:
1. The signed envelope still verifies under the pin that accepted it (the store copy of `owner_pin`, committed through `entry`; never the current pin), and its digest is the bound one. Otherwise `BINDING_INVALID`. A pin rotation therefore never quarantines an envelope accepted before it (vector 70). A copy that differs from the witness's pin fails here, so the envelope freezes; startup never rewrites the copy from the witness (vector 73h).
2. The receipt chain verifies against the binding. Otherwise `LEDGER_BINDING_MISMATCH`.
3. A witness entry exists. Otherwise `STORE_UNWITNESSED` (vector 60d).
4. The store's full summary (digest, head, counters, unresolved stops, notification bindings, plan digests and `entry`) equals the witness's current entry. If it does, a prepared entry is marked committed. An admission's prepared entry carries the full post-admission summary, so a crash after the store commit and before the committed mark is marked committed, never frozen (vector 69q). Otherwise:
   - The current entry is only **prepared** and the store equals the **previous** entry: the store commit never happened, so nothing external happened either. The witness rolls back and nothing is quarantined (vector 60b).
   - Any other mismatch is `STORE_STALE`. That includes a store missing a **committed** admission: it may have been sent, so it is never forgotten or resubmitted (vector 60f, from the same snapshot as 60b).
5. The store is consistent with its own records. Otherwise `STORE_INCONSISTENT`. Consistency means three things:
   - The counters equal the meter recomputed from durable records, with each transition counted once: calls are the admitted attempts; the open reservation is the sum of per-attempt reservations; the settled count is the sum of `units.settled` over all receipts.
   - Each attempt's reservation agrees with its latest receipt. An admission that a later receipt already reflects is therefore never counted twice (vector 23r).
   - The **set** of unresolved stops, compared by (sequence, code), equals the set rebuilt from the signed records. Every stop receipt and every stopping attempt receipt adds its stop. Every reconcile receipt whose stored, verified owner record names a stop removes it (vectors 39g, 39h).

A quarantine is written to the witness as well as the store.

A quarantined envelope refuses **every** operation that would append (`QUARANTINED`), import included (vector 59d). Reads still work.

It leaves quarantine only through **`render-release/1`**. A release is **one transaction**. It reads the live store once, works on a private copy, and changes the store and the witness only at its commit.

**Full verification.** Release, replay and startup completion all rest on one verification of the store against its signed records and the witness. Every digest is recomputed; no summary comparison is accepted. The verification checks:
1. The stored envelope record is well-formed, its signature verifies under the envelope's accepting pin, its digest is the bound one, and that digest equals the witnessed digest (vector 59r). Stored owner records verify under the same pin.
2. The whole receipt chain verifies, signatures included (vectors 59j, 59w).
3. Every owner record that a `reconcile` or `release` receipt names is stored and verifies in its own namespace (vector 59q). The owner-record index points each record at its own receipt (vector 59v).
4. Each release's stored plan re-hashes to its digest, names its own release receipt by sequence and digest, and links every planned sequence to the digest of the receipt now at that sequence (vector 59x).
5. Each attempt's receipt list is exactly its receipts in the signed chain. Its recorded phase is legal for its latest signed receipt, and its reservation agrees with that receipt (vectors 59p, 59u, 59y). The legal phases are:

   | Latest signed receipt | Legal phase |
   |---|---|
   | settled | `settled` |
   | a reconciliation | `reconciled` |
   | refused | `refused-pre` when no call was made, otherwise `refused` |
   | uncertain with `USAGE_UNREADABLE` | `unreadable` |
   | any other uncertain receipt | `uncertain`, or `ready` while a status poll is settling |
   | none | admitted, accepted or ready, with the full derived reservation |

   A signed settlement therefore rules out a second T-ready settlement.
6. Every published output's stored bytes still hash to the signed digest and size, and every stored output, published or not, hashes to the digest and size recorded at its fetch (vectors 37g, 37h, 37n).
7. The stop set rebuilt from signed records equals the witnessed stops.
8. Each phase has its evidence. `admitted` has no job id and revision 0. `accepted` has a valid job id and revision ≥ 1. `ready` has a valid job id, a ready time, result addresses and revision ≥ 2 (vector 59ac).
9. The intent index lists exactly the admitted attempts of each intent (vector 07b). Owner-record index values are strict JSON integers; `true` is refused (vector 59aa).
10. The store equals the witnessed summary, `entry` included, as the authority rule of section 1 requires. Every attempt field is therefore witnessed: a forged attempt that is internally consistent (job id, revision, ready time and result address) disagrees with the witness (vector 59af).

A pending release's frozen and final states also commit each attempt's credential attribution (key label and terms), its qualification, job id and ready time (vector 59ad). Before a release commits, its planned final state must itself pass full verification.

Startup runs the same verification for every stored envelope. Any failure is `STORE_INCONSISTENT`, and the envelope freezes. Nothing in the broker raises an exception on damaged durable evidence: every such failure becomes a defined refusal or a quarantine.

**Replay.** An identical release whose plan digest the witness records as committed is a replay, on an envelope that is not quarantined. The replay requires the store to equal the witnessed summary (head, counters, stops, notification bindings and plan digests) and to pass full verification. It then returns the release receipt that the plan itself names. A replay whose index or plan has gone answers `RELEASE_STALE` (vectors 59z, 59ab). It never trusts the index alone, never runs recovery and never touches live work started after the release (vector 59l). On failure it answers `RELEASE_STALE` and changes nothing. On a quarantined envelope an identical record is handled as a new release. While a pending release is still unresolved, a release answers `RELEASE_PENDING`.

**Stage 1: re-verify.** The checks run in this order, whatever the original quarantine reason was:
1. The owner SSHSIG, in namespace `render-release`; the witness binds no successor (`RETIRED`); the clock is not behind the witnessed floor (`CLOCK_ROLLBACK`, vector 67b); the policy equals the witness (`STORE_STALE`); and the record's envelope binding (`ENVELOPE_DIGEST_MISMATCH`, unsigned, no stop; vector 74c). Replay is decided after these.
2. The envelope is quarantined. Otherwise `RELEASE_NOT_QUARANTINED`.
3. Full verification, as above. Otherwise `RELEASE_STALE`.
4. The store holds the witnessed head and the full witnessed meter, admissions included, and `head` names that head (vectors 60e, 60g). Otherwise `RELEASE_STALE`.
5. `counters` equals the meter recomputed from durable records. Otherwise `RELEASE_COUNTERS_MISMATCH`.

A refusal at any stage leaves both durable domains byte-identical. The checker asserts this for every unsigned refusal in the vector set (section 1).

**Stage 2: capture the obligations, then plan on a private candidate.** The release captures, once, every obligation it will discharge. That is each attempt to recover, with the revision and phase it was in, including any settled attempt with stored but unpublished outputs. It then works on a copy of the store:
- it installs the repaired counters and stop set;
- it plans any terminal stop the owner-slot rule requires;
- it plans the `release` receipt `OWNER_RELEASED`;
- it plans the captured recovery receipts.

If a captured attempt's revision or phase no longer matches, the release is refused. Each planned receipt is signed with the repaired meter and the stops in force at its own sequence (vector 59f).

If **any** step fails, the candidate is discarded and neither the store nor the witness changes. That covers a refusal, an exception or invalid durable evidence, which answers `RELEASE_STALE` (vector 59s: an error while building a recovery receipt). It also covers a required recovery receipt that has no slot, which answers `RECEIPT_LIMIT`. Vector 59g is the case where the owner slot is already spent: the release answers `RECEIPT_LIMIT` and the envelope stays frozen exactly as it was. Its open reservations then stay reserved in this ledger, and the owner retires the envelope and settles them against the provider statement outside it.

All fallible preparation happens on the candidate before either domain changes. That includes both witness states and the store clock, which is staged with the candidate and committed only with it.

A refetch reserves its publication slot before it fetches (section 9). A publication that a crash left pending therefore always fits the release plan (vector 37d).

**Stage 3: commit in two phases.**
1. The witness checks the release record under its own pin and the plan against it (section 1, "The witness verifies owner-signed changes"); a refusal writes nothing. It then records a **pending release** with the quarantine still in force, and raises its clock floor to the release's staged clock (vector 69i). The pending entry holds the owner-record digest, the plan digest, the **frozen** state the release was planned from, and the planned **final** state. Each state commits the witness summary and, for every attempt, its revision, phase, reservation and slots, its receipt links (sequence to receipt digest) and the digests recomputed from its stored output bytes.
2. The store commits the candidate: the planned receipts, the captured plan and the cleared quarantine.
3. The witness commits: the final state is recorded and the quarantine is cleared.

**Startup with a pending release.** The pending release is resolved in one of three ways:
- **Completed:** the store's recomputed state equals the planned final state, the plan's recomputed digest equals both its stored digest and the pending digest, and full verification passes. The witness commit is then finished.
- **Dropped:** the store's recomputed state equals the frozen state and verifies, so the release never reached the store.
- **Kept:** in any other case, on every startup, the pending evidence is kept and the envelope stays frozen (`RELEASE_PENDING`).
  - Restoring the genuine committed store later completes the release (vector 59m).
  - A damaged release signature (59n), a partial store (59o), a truncated plan (59x), a reset attempt (59y) and changed output bytes (37h) all stay frozen.
  - So does an earlier real snapshot restored after a crash at prepare, across repeated startups (59t).

A crash after phase 1 leaves the envelope frozen, and replaying the release applies it (vector 59h). A crash after phase 2 completes at restart, and the recovered receipts are pinned byte for byte through a history read (vector 59i).

The rebuilt stop set means a release never opens a stopped envelope (vectors 39g, 39h). Recovery that the quarantine interrupted is part of the plan (vector 59e). An identical release later returns its receipt (vector 59b). Without a release, the envelope stays frozen.

**Startup and instance identity.** A restart serves nothing until its own recovery is complete. If the clock is behind the clock floor (the witness's `last_time`, so a restored store cannot lower it: vector 67), the broker answers `CLOCK_ROLLBACK` and stays **down**: every request gets `BROKER_DOWN` until a restart with a sound clock completes recovery (vector 59k). A prepare the witness refuses during startup recovery (section 1) refuses the startup the same way: the broker answers the witness's unsigned code and stays down, the store stays as loaded and the witness as it was apart from the new generation, which is the checker's refused-startup rule. No vector reaches it: the reference's own recovery prepares are never refused.

**The witness is taken as found (owner decision D2).** A new process takes the witness as it finds it: the witness is the authority, and nothing stands above it. A lowered `last_time`, or a whole witness rolled back together with its store, is outside what the format detects. The startup check above defends the floor against the clock and the store, never against a change to the witness by another hand; the witness's integrity is a deployment requirement (section 1), and a defence is a tracked follow-up (section 14).

**A witness document that is not version 2 is refused on load (owner ruling 2026-12-11).** A new process loads the witness document before anything else. It is refused when its bytes do not parse as wire JSON or the document is not an object; when it lacks one of its top-level members (`version`, `generation`, `last_time`, `policy`, `audit`, `envelopes`); when `envelopes` is not an object, or an entry in it is not an object or lacks `current`; when its `version` is absent or is anything but the integer 2 (the string `"2"` included), or when an entry's `owner_pin` is absent, is neither null nor `{principal, key_id}`, or is not null exactly when the entry has no summary. The broker then stays **down**: every request, a later restart included, answers `BROKER_DOWN`, and it writes nothing, the document and its generation included (vectors 73a to 73g). There is no migration. Starting over means a new witness, a new store and a new instance key, and the owner signs new envelopes for them. Taking the witness as found (above) applies to a document that loads.

Every process start takes a new, non-repeating instance **generation** from the witness domain. Every deferred-operation handle is the string `i<generation>-op<n>`, returned in the answer's `handle` field. A handle from another process is refused as `STALE_OPERATION` before any lookup, so it can never consume the new process's work (vector 24h). Deferred work from before a restart is refused the same way (vector 24g). A deferred settlement also re-checks the revision and the `ready` phase it saw before it fetches or settles.

A ledger presented for import that contains a foreign receipt stops the envelope (vector 30).

### 7.5 Retirement hand-over (owner decision: damage only freezes)

A frozen envelope that cannot be released is **retired**. The owner signs a **successor**: an ordinary `render-envelope/1` whose `predecessor` names the retired envelope's id and digest, and its spent counters. The broker accepts the successor only after every ordinary registration check, plus these, in order. Each failure is an unsigned error, and the predecessor is not retired:
1. The predecessor is witnessed. Otherwise `SUCCESSOR_UNVERIFIABLE`.
2. The witness binds no live successor to it. Otherwise `SUCCESSOR_CONFLICT` (vector 66i). The binding survives every restore of the store. A bound successor is not live only when it is **stranded**: its last committed witnessed summary has no receipt head and zero counters (a prepared, never committed entry is not use, vector 66m), the store has no entry for it, it is neither retired nor pending a release, and the witness holds a quarantine for it, as a startup records a lost store entry (section 7.4). The witness repeats this test from its own entry, all but the store's lack of an entry, which it cannot see: for the witness, stranded means unused and frozen, not lost. So a fault in the broker's test cannot bind a second successor beside a live or used one (vector 66f, event 7); at most it replaces an unused successor that is still stored and frozen for another reason, which is then bound as retired and answers `RETIRED`, with no budget lost or handed out twice, since its committed counters are zero. The witness records a loss only at a startup (section 7.4), so a successor lost from the store at run time is not stranded before a restart: a new successor answers `SUCCESSOR_CONFLICT` until one, and the owner's exit below opens after it (vector 76c). A stranded successor whose store entry is restored is stored again and so not stranded either: it keeps its quarantine until the owner's release returns it to service (vector 76b). Until then the broker's own test refuses a new successor (`SUCCESSOR_CONFLICT`), since the store holds the entry; after the release the witness refuses one as well, since the successor is no longer quarantined. That happens when a store copy from before its registration is restored, and it is the owner's exit: a new successor naming the same predecessor takes over the binding, and the stranded one is itself bound as retired, so it answers `RETIRED` for good (vector 66f).
3. The witness holds no pending release for it. Otherwise `RELEASE_PENDING` (vector 66j). The pending release must complete, or stay frozen, first; retirement never cancels it.
4. It is stored and frozen. If it is not stored, `SUCCESSOR_UNVERIFIABLE`; if it is not frozen, `SUCCESSOR_NOT_FROZEN`. An envelope whose store entry is lost therefore cannot be retired (section 1).
5. `predecessor.sha256` is the witnessed digest (vector 66c). Otherwise `SUCCESSOR_MISMATCH`.
6. The predecessor's stored envelope record is well-formed, names that id and verifies against the witnessed digest under the store copy of the predecessor's accepting pin (`owner_pin`, committed through `entry`); the successor itself is verified under the current pin (vector 71b). Otherwise `SUCCESSOR_UNVERIFIABLE`. Its caps, work item and generator are taken only from that authenticated record (vectors 66e, 66h). A damaged store copy of the predecessor's `owner_pin` therefore answers `SUCCESSOR_UNVERIFIABLE`, and the predecessor stays frozen for good (vector 73h).
7. `predecessor.spent` equals the spent counters (vectors 66c, 66d, 59ah). The counters are recomputed from signed records **only when** the store passes full verification, equals the witness (`entry` included) and is internally consistent (counters, reservations and stops equal their recomputation); otherwise they are the counters of the last **committed** witnessed summary, reservations included; a prepared, never committed entry is never counted (vector 66l). Otherwise `SUCCESSOR_MISMATCH`. The witness compares `predecessor.spent` with the counters of its own last committed summary; the two readings agree whenever the store equals the witness. Because the successor carries the owner's signature, this refusal also discloses to the owner, in the answer's `lookup` member, the spend the broker will accept and the last committed witnessed head, counters and stops, even when the store disagrees: `{"predecessor": {id, sha256}, "spent", "witnessed": {head, counters, stops}}`. A successor built from that disclosure is accepted (vector 66d).
8. The successor has the same work item and generator. Otherwise `SUCCESSOR_MISMATCH`.
9. The successor carries over **at most the remaining budget** (vector 66b). Otherwise `SUCCESSOR_EXCEEDS_REMAINING`. The limits are:
   - `aggregate_units` ≤ predecessor `aggregate_units` − settled − reserved_open, so an unresolved uncertain attempt counts as fully spent;
   - `max_calls` ≤ predecessor `max_calls` − calls;
   - `per_call_units` ≤ predecessor `per_call_units`.

On success the broker commits the witness first and the store after it, so nothing is ever half-registered. The witness checks the successor under the pin of the witnessed configuration before it binds the predecessor as retired (section 1, vector 74f). The witness binds exactly one live successor to the predecessor and keeps that binding through every later transition. From then on (vectors 66, 66g):
- Every operation on the retired id that could admit, append, release or reopen answers `RETIRED`: a launch, an owner release, a reconciliation, an import, or a re-registration of the retired id. `RETIRED` takes precedence over `QUARANTINED`, and a retired envelope never reopens.
- History reads still work.
- If a later restore loses the retired envelope's store entry, a launch and an import on its id answer `ENVELOPE_UNKNOWN`, since there is no stored record to authenticate them against, and a re-registration answers `RETIRED` (vector 66n).
- Status returns the stored receipts, read-only, with code `RETIRED`. Like every read, it needs a chain that ends at the witnessed head; damaged links answer `STORE_STALE` (vector 66k).

The retired ledger stays as it was, for audit. Its open reservations are never discharged in it: the owner settles them against the provider statement. An in-place `render-release/1` (section 7.4) remains the path for an envelope whose history is intact and verifiable.

## 8. Pack rules `generator-rules/1` and the FLUX 3.1 settlement (owner decision Q14)

`generator.json` follows a closed, versioned schema. The broker supports `rules: "generator-rules/1"` and exactly these kinds:

| Rule | Kind |
|---|---|
| `units.derivation` | `per-image-tier/1` |
| `request` | `json-object/1`, whose fields are typed `string`, `integer`, `enum` or `references`, each with its own closed parameter set |
| `usage` | `fields-at-phase/1`, with roles `cost` and `output-megapixels`, authoritative in phase `ready` |
| `operation` | `submit-poll-fetch/1`, with `job_id_encoding: rfc3986-query-value/1` and `failed_billing: unknown` |
| `zero_charge` | `status-and-field/1` |
| `transport` | `POST` to submit, `GET` to poll and fetch, `redirects: refuse`, `client_retries: 0`, no authentication on fetch |

An unknown version, rule kind or parameter is `PACK_UNSUPPORTED` at qualification and at registration (vector r14). So is a rule that cannot run (vector r14b). The required parameters are:

| Field type | Required parameters |
|---|---|
| `string` | `min_length` ≤ `max_length` |
| `integer` | `minimum` ≤ `maximum`; `multiple_of` ≥ 1 is optional |
| `enum` | a non-empty list of unique strings in `values` |
| `references` | `max_items` ≥ 0; `max_item_bytes` ≥ 1; `media_types` maps a media type to 1–16 bytes of hex magic |

The fields the rules refer to must also fit:
- the derivation's count, width and height fields are required integers with `minimum` ≥ 1;
- the count field's `maximum` is at most `units.max_per_request`;
- `format_field` is a required enum whose values lie within `limits.output_formats`;
- each `reference_fields` entry is a `references` field;
- usage roles and paths are unique.

Support also requires:
- every integer domain to have at least one member (`minimum` rounded up to a multiple of `multiple_of` ≤ `maximum`);
- every `references` field to appear exactly once in `reference_fields`, so that it counts toward the bound;
- the ready value to be absent from the pending values, so that the ready state is reachable (vector r14d);
- the largest derivable figure, `count maximum × ceil(width maximum × height maximum / tier_pixels)`, and the largest pixel product, to stay within 2^53−1, so that every derivation has a representable receipt (vector r14c).

`sync` is not part of this version.

- **Units:** `units = Σ over the images of ceil(width × height / tier_pixels)`, computed in checked integer arithmetic, with `tier_pixels = 1,048,576`. References are counted only against their bound and are not billed separately, per the price card. A typed reference is `{"media_type", "data_b64", "sha256"}`: every member must be a string, `data_b64` must be strict base64 within `max_item_bytes`, the decoded bytes must match the digest, and they must start with the media type's magic bytes. Any other shape is `BODY_INVALID` (vector 62).
- **Settlement from the ready answer (finding 5):** each usage field is **absent**, **valid** or **present but invalid**. Present but invalid covers a string, an exponent, a negative value, an overflow, or more than 64 characters.
  - If any ready-phase reading is invalid, the outcome is `USAGE_UNREADABLE`: status `uncertain`, the reservation kept, the outputs fetched and published, and the envelope stopped for owner accounting (vectors 19c and 19d).
  - If `cost` is valid, `implied = cost / credits_per_unit` exactly. When `implied ≠ derived`, the receipt settles `max(derived, ceil(implied))`, records the overrun, and stops the envelope with `USAGE_DISAGREEMENT` (vectors 19 and 19b).
  - If `output_mp` is valid, it must equal `round_half_up(images × width × height / output_mp_pixels, output_mp_decimals)`. Any difference is `USAGE_DISAGREEMENT`.
  - If a field is absent, the derived figure stands, unless the attempt's evidence latch is set (next item).
  - If a settlement would take the settled count past 2^53−1, it is treated as unreadable. Every signed integer stays within ±(2^53−1) (section 2.1). An owner reconciliation that would overflow is refused with `RECONCILE_OUT_OF_RANGE` **before** anything changes (vector 43b).
  - When the evidence budget is exhausted, a reading is recorded as `[evidence-budget]` with `valid: false`, and the attempt's **evidence latch** is set. This can happen in any phase, submit included. A latched attempt always ends its T-ready as `USAGE_UNREADABLE`, with its reservation kept, even when the ready answer reports no usage at all (vectors 64, 64b). Absent usage leaves the derived figure standing only for an attempt whose evidence was never cut short.
  - A malformed answer is `PROVIDER_MALFORMED`. It always produces a durable receipt.
- **Qualification** (section 4.2): only an owner-signed record establishes the facts. That includes that recovery polls and fetches add no paid work: a recovery poll or refetch is allowed only for an attempt admitted under a covering qualification, which therefore lists the fact `recovery-non-billable` (section 6.2, A8). A qualification with some facts missing covers nothing.

## 9. Reads, stops, reconciliation, lookup and limits

**`render-status/1`.** The broker first runs authentication and A1. `known_head` null means genesis; otherwise it must match the broker's receipt at that sequence, or the broker appends a stop receipt `RECEIPT_FORK`. The answer always returns up to 100 receipts after `known_head` (catch-up), with `next_sequence` set when more remain. It also returns the operation's own stored or new receipt. On every status path, the sequences in `returned` are deduplicated and in sequence order. An unchanged outcome with a current `known_head` therefore still returns its receipt (vector 14c), and status for an older attempt returns its receipt in order (vector 51b). A fork at a full ledger is refused by the capacity rule (`RECEIPT_LIMIT`), never by an exception. Then:

- **An admitted attempt with no receipt** answers `pending ATTEMPT_IN_FLIGHT`, also after a launch answered `admitted CLOCK_ROLLBACK` (vector 67d).
- **An uncertain attempt with a job** is polled. This is allowed after expiry, a reached cap, a stop, or an uninstall of its pack (owner decision D1, vector 14d), but only for an attempt admitted under a covering qualification, which lists the fact `recovery-non-billable`. A trial attempt answers `TRIAL_RECOVERY_UNQUALIFIED`.
- **A settled attempt that is not fully delivered** is refetched within the result lifetime. The publication's capacity is checked **before** the fetch; without it, nothing is fetched or stored (vector 37c). With it, the refetch reserves one completion slot for its publication before fetching, so bytes that are stored and then interrupted by a crash can always be published, by restart recovery or by a release (vector 37d). A reservation left by a refetch interrupted **before its first byte** is reused by the next status, which publishes without needing another slot (vectors 37e and 37f). If the result has expired by then, nothing is fetched and the answer is `stored` with code `RESULT_EXPIRED`, whether or not a reservation was pending; a pending reservation is released, which is a durable write and raises the clock floor (vector 37o; control 37p; vector 69h). An expired reservation already counts for nothing in every capacity check, whichever operation comes first, so a notice that arrives before any status gets an ordinary stop (vector 37w). The reservation is a witnessed field, so restoring a store copy taken before its release freezes the envelope (vector 37x).
- **Anything else** returns the stored receipts.

**`render-receipts/1`.** Returns a page of up to 100 receipts from `from_sequence`, with `next_sequence`. It is a read and never appends. It serves only a chain that verifies and ends at the witnessed head of the witnessed digest; otherwise, and for any damaged field, it answers `STORE_STALE` and never raises (vectors 37t, 37u, 37v, 59ae).

**`render-output/1`.** Returns the bytes of a published slot only. It is idempotent. The receipt itself is verified first: its signature and chain, ending at the witnessed head of the witnessed digest. The store entry must equal the witnessed `entry`, and the receipt must be the requested attempt's own (`attempt_id`). The slot is then resolved through that receipt. The stored bytes must decode strictly and match the receipt's digest and size, and the answer carries the receipt's metadata, never the stored metadata. A receipt forged together with the bytes, missing bytes, invalid base64, a damaged receipt link or field, or any mismatch answers `OUTPUT_DAMAGED` and never raises (vectors 37j–37m, 37q–37v, 37y, 37z). A restored copy that disagrees with the witnessed entry therefore serves no output (vectors 37k, 59t).

Both reads answer a wrong envelope digest with the unsigned `ENVELOPE_DIGEST_MISMATCH` and append nothing. Both remain available while the envelope is quarantined (vector 46b).

**`render-stop/1`.** This is how a stop seen only by qargi reaches the broker. The broker appends a stop receipt `QARGI_STOP`. An exact retransmission of the same signed notification, by record digest, returns the stored receipt. A new notification with the same detail as a stop that is **still unresolved** also returns that receipt, and its own digest is indexed before it is acknowledged, so a later redelivery of it is recognised even after the stop is lifted and the broker restarts (vector 44c). Notification bindings are part of the witnessed summary. A restored store that lacks an acknowledged binding is therefore quarantined, and a redelivery can never append a new stop (vector 44d). Once the owner has lifted the stop, a genuinely new notification creates a new stop (vector 44b). Both sides alert the owner.

**`render-reconcile/1`** (finding 4). The broker checks in this order, and every failure is unsigned:

1. The schema and the owner SSHSIG (namespace `render-reconcile`) are valid, and the witness binds no successor (`RETIRED`).
2. The envelope binding holds: the record's `envelope.sha256` is the bound digest (`ENVELOPE_DIGEST_MISMATCH`, unsigned; no stop is appended; vector 74c). Then the clock is not behind the witnessed floor (`CLOCK_ROLLBACK`, vector 67b), the witnessed quarantine is clear (`QUARANTINED`) and the store and policy equal the witness (`STORE_STALE`).
3. The decision has a valid shape. With an attempt it needs `charged_units`. Without one it needs `reopen_stop`, with `charged_units` null and `repeat_intent` false. Otherwise `MALFORMED`.
4. **`head` equals the envelope's current head** (`RECONCILE_STALE`). Any later receipt, including a newer stop, makes an older decision stale.
5. `reopen_stop` names one of the envelope's **unresolved** stops, by code and by the sequence of the receipt that stopped it (`RECONCILE_STALE`). The broker tracks every unresolved stop by its identity. A decision lifts only the stop it names; the envelope opens only when none remains (vector 39f).
6. The attempt is uncertain or unreadable (`RECONCILE_NOT_OPEN`), and `prior_receipt` is its latest receipt (`RECONCILE_STALE`).
7. `charged_units` can be added to the settled count without passing 2^53−1. Otherwise `RECONCILE_OUT_OF_RANGE`.

The broker then applies the decision once:

- The reservation is released, and `charged_units` is settled with any overrun recorded. `delivery` reflects the published outputs, so it is `none` when nothing was fetched.
- When `reopen_stop` is set, the stop is lifted.
- `repeat_intent` decides whether the intent may be attempted again. Without it the intent is closed (`INTENT_CLOSED`, vector 39b).

The broker appends a reconcile receipt: `OWNER_RECONCILED`, or `OWNER_REOPENED` when no attempt is named (vector 39d). The decision's writes form one prepare, which the witness checks under its own pin before it writes anything (section 1, "The witness verifies owner-signed changes"). An identical record later returns the stored receipt. Vector 39c shows a stale reopening that leaves the newer stop in force.

**`render-job-lookup/1`** (owner decision Q17). This is an owner-only interface of the broker, with namespace `render-lookup` (confirmed). It is keyed by envelope digest, attempt and `job_ref`. The broker:

- checks the owner signature, the retirement (`RETIRED`), the binding and the clock floor (`CLOCK_ROLLBACK`);
- reads the job id only from a store whose chain ends at the witnessed head, whose entry equals the witnessed `entry` and whose policy equals the witness, before it writes any audit entry; otherwise, and for a damaged job id, it answers `STORE_STALE` and never raises (vector 61c);
- checks that the stored plain job id hashes to `job_ref`, or that both are null (`JOB_REF_MISMATCH`);
- reads everything its answer needs (the job id, the key label and terms recorded at admission, and the vendor from the pack's rules) **before** it writes anything. After an uninstall the lookup is served from the rules the broker keeps by digest (owner decision D1, vector 61d). Rules that are not available to the process answer the unsigned `PACK_NOT_INSTALLED` and write nothing: no audit entry and no witnessed audit head;
- appends an audit entry (time, envelope digest, attempt, `job_ref`, signer, request digest) to its audit log;
- answers with `job_id` (or `recorded: false`), the vendor, the key label, the owner-declared terms and the audit sequence.

It never answers with a polling URL, a result URL or a credential (vector 61), and it never raises.

**Limits** (owner decision Q11: initial values, open to revision after observation):

| Limit | Value |
|---|---|
| New launch decisions | 60 per minute per envelope, burst 10 (token bucket) |
| Receipts per envelope | 4,096, under one invariant: receipts + reserved completion slots + tail ≤ cap. Each admitted attempt reserves 3 slots: its first outcome, its T-ready outcome, and a final owner reconciliation. A slot is consumed when that receipt is appended, and the unused slots are freed when the attempt is discharged (settled, refused, reconciled, or refused at send under P4, a spent wall clock included; a refusal already signed stays discharged across restarts, vectors 70f-b, 63c, 70f-g). A deferred admission not executed before a restart is possibly sent: it is recovered as `RESTART_OUTCOME_UNKNOWN` whatever stop or expiry is in force, and closes only by an owner reconciliation. The tail is the terminal stop plus one owner slot. New launch decisions also stop at 4,096 − 64. A **general** receipt (a stop, a registration conflict, a refusal, an intermediate outcome or a refetch update) needs a free slot beyond the invariant. The terminal stop `RECEIPT_CAP_REACHED` is appended **exactly once**, by the first operation that needs a general slot and finds none: that operation appends the terminal stop instead of its own receipt and answers `receipt RECEIPT_CAP_REACHED` (vectors 63, 37c, 63e, 63f). After the terminal stop, a general receipt is never appended: the operation answers the unsigned `RECEIPT_LIMIT`, or, for a status, `stored RECEIPT_LIMIT` with the attempt's latest receipt (vectors 37c, 63e), and the entry is unchanged. In both cases the attempt keeps its latest receipt, reservation, phase and `http_status`; the outcome's own code is not recorded, and the envelope is stopped either way. After the terminal stop, only obligation receipts using their reserved slots and **one** owner record (a release or a reopening, in the owner slot) can be appended. An owner record that arrives when no general slot is left gets the terminal stop first and then the owner slot, so it never bypasses the terminal stop (vector 63b); it takes the owner slot once, with no second terminal stop, and after that an owner record also answers `RECEIPT_LIMIT`. Only a reopening that names no attempt and a release take the owner slot; the record's signed head is the head before the terminal stop. A settlement never takes the owner slot: it uses its attempt's reserved slot and is never preceded by the terminal stop (section 1; vector 63 settles two uncertain attempts after the terminal stop). A deferred admission executed after the terminal stop is refused at send and uses its own reserved slot, never the owner slot (vector 63c). Every uncertain attempt can therefore still be reconciled at a full ledger (vector 63). Anything else answers `RECEIPT_LIMIT`, while exact replay and reads keep working. Unchanged poll outcomes and identical stops append nothing. |
| History page | 100 |
| Output bytes | budgeted separately: admission reserves `images × max_output_bytes` against 256 MiB per envelope |
| Evidence bytes | budgeted separately: 1 MiB per envelope. Readings are capped at 8 per receipt and 64 characters each |

At saturation, a limited decision answers `RATE_LIMITED` or `RECEIPT_LIMIT`, unsigned and without a sequence number. These still go through:

- an exact replay;
- history and output reads;
- status settlement of existing reservations;
- owner records;
- qargi stops;
- a contradiction that stops an open envelope (vector 58).

## 10. Codes

| Code | Answer | Stop |
|---|---|---|
| `MALFORMED`, `ENVELOPE_UNKNOWN`, `BAD_SIGNATURE`, `CLOCK_ROLLBACK`, `QUARANTINED`, `STALE_OPERATION`, `RELEASE_PENDING`, `RETIRED`, `OUTPUT_DAMAGED`, `ATTEMPT_UNKNOWN`, `OUTPUT_UNKNOWN`, `RATE_LIMITED`, `RECEIPT_LIMIT` (`stored`, with the attempt's latest receipt, for a status after the terminal stop), `BROKER_DOWN`, `JOB_REF_MISMATCH`, `TRIAL_RECOVERY_UNQUALIFIED`, `ENVELOPE_DIGEST_MISMATCH` (on a read or an owner record) | unsigned error | no |
| `STORE_STALE` (at run time: the store or the policy disagrees with the witness, or a read finds damaged links) | unsigned error | no |
| `SUCCESSOR_UNVERIFIABLE`, `SUCCESSOR_CONFLICT`, `SUCCESSOR_NOT_FROZEN`, `SUCCESSOR_MISMATCH`, `SUCCESSOR_EXCEEDS_REMAINING` | unsigned error (registration of a successor) | no |
| `OWNER_SIGNATURE`, `OWNER_NAMESPACE`, `OWNER_PRINCIPAL`, `OWNER_KEY`, `BROKER_MISMATCH`, `GATE_KEY_MISMATCH`, `PREPAID_POLICY`, `CREDENTIAL_LABEL_UNKNOWN`, `CREDENTIAL_KIND`, `CREDENTIAL_POLICY`, `PACK_NOT_INSTALLED`, `PACK_UNSUPPORTED`, `PACK_NOT_QUALIFIED`, `QUALIFICATION_EXCEEDS_PACK`, `TRIAL_CAP`, `ENVELOPE_EXCEEDS_PACK`, `ENVELOPE_LIFETIME` | unsigned error (qualification, registration; `PACK_NOT_INSTALLED` also for a job lookup whose rules are not available to the process) | no |
| `RECONCILE_STALE`, `RECONCILE_NOT_OPEN`, `RECONCILE_OUT_OF_RANGE`, `RELEASE_NOT_QUARANTINED`, `RELEASE_STALE`, `RELEASE_COUNTERS_MISMATCH` | unsigned error | no |
| `ATTEMPT_REPLAY`, `ALREADY_SETTLED`, `SUPERSEDED` | stored receipt | no |
| `ATTEMPT_IN_FLIGHT` | pending | no |
| `CLOCK_ROLLBACK` (a launch that committed T-admit and found its submit reading behind the floor; section 6.1 P4) | admitted, no receipt | no |
| `REGISTRATION_CONFLICT`, `ENVELOPE_DIGEST_MISMATCH`, `ATTEMPT_CONFLICT`, `RECEIPT_FORK`, `LEDGER_BINDING_MISMATCH`, `QARGI_STOP`, `RECEIPT_CAP_REACHED` | stop receipt | yes |
| `RECEIPT_SEQUENCE_GAP`, `PACK_MISMATCH`, `MODEL_NOT_ALLOWED`, `OPERATION_MISMATCH`, `REQUEST_DIGEST_MISMATCH`, `HOST_NOT_ALLOWED`, `BODY_FIELD_NOT_ALLOWED`, `BODY_INVALID`, `BOUND_IMAGES`, `BOUND_SIZE`, `BOUND_REFERENCES`, `BOUND_FORMAT`, `OUTPUT_SLOTS_MISMATCH`, `UNIT_MISMATCH`, `CAP_PER_CALL`, `DECLARED_BELOW_DERIVED` | refused | **yes** |
| `ENVELOPE_STOPPED`, `STALE_REQUEST`, `ENVELOPE_EXPIRED`, `INTENT_OPEN`, `INTENT_CLOSED`, `CAP_CALLS`, `CAP_AGGREGATE`, `OUTPUT_BUDGET` | refused | no |
| `CREDENTIAL_POLICY`, `PACK_NOT_INSTALLED`, `QUALIFICATION_MISSING` (at admission and at send) | unsupported | no |
| `PROVIDER_NO_CREDIT`, `PROVIDER_REJECTED`, `TRANSPORT_REFUSED` (submission refused before any connection), `WALL_CLOCK_SPENT` (submission never dialled: its wall clock was spent at the submit's reading) | refused, units released | no |
| `PROVIDER_NO_ANSWER`, `PROVIDER_REJECTED_BILLING_UNKNOWN`, `PROVIDER_TIMEOUT`, `POLL_FAILED`, `PROVIDER_FAILED_BILLING_UNKNOWN`, `RESTART_OUTCOME_UNKNOWN`, `RESTART_AFTER_ACCEPT` | uncertain, reservation kept | no |
| `REDIRECT_REFUSED`, `POLL_URL_MISMATCH`, `JOB_MISMATCH`, `PROVIDER_MALFORMED`, `USAGE_UNREADABLE` | uncertain (or settled, for a fetch redirect) | **yes** |
| `DOWNLOAD_HOST_NOT_ALLOWED`, `OUTPUT_COUNT_MISMATCH`, `OUTPUT_TYPE_MISMATCH`, `OUTPUT_TOO_LARGE`, `USAGE_DISAGREEMENT` | settled | **yes** |
| `FETCH_FAILED`, `RESULT_EXPIRED`, `FETCH_INTERRUPTED` | settled | no |
| `OWNER_RECONCILED`, `OWNER_REOPENED` | reconcile receipt | lifts only the stop the decision names |
| `OWNER_RELEASED` | release receipt | clears quarantine; stops are unchanged |

## 11. Rules that bind both sides (owner decisions)

1. The broker derives the units from the body under the pack rule. A declared figure below the derived one is refused and stops the envelope.
2. A disagreement, or a receipt sequence gap on launch, stops the envelope and goes to the owner. A gap found while reading status or history is catch-up. A fork is a disagreement. qargi MUST catch up before it launches.
3. When Ataniq is down, renders wait. There is no fallback key. Later, qargi retransmits the identical signed launch.
4. Submit, poll and fetch form one operation, and it is never resubmitted.
5. Hosts are exact, for submit, poll and download.
6. The credential is an API key only, prepaid, with auto top-up off. Both the signed declaration and the key on file must say so, and this is checked at registration and at admission.
7. Expiry or a reached cap stops new reservations only. A contradiction stops the envelope.
8. The owner signs envelopes, qualifications, reconciliations, releases and lookups with SSHSIG. Ataniq's instance key signs receipts.

## 12. qargi's checks

qargi journals each first launch, recording `launch_sha256`, the declared body digest, the intent id and the pack hash. For each receipt it receives, it checks the following in order:

1. **Signature.** Verified against the pinned broker key: `RECEIPT_BAD_SIGNATURE`.
2. **Schema and invariants** (section 4.7): `RECEIPT_MALFORMED`.
3. **Envelope binding**: `ENVELOPE_DIGEST_MISMATCH`.
4. **Sequence.**
   - A held sequence with the same digest is an idempotent read. With a different digest it is `RECEIPT_FORK`.
   - The next sequence must link to the previous receipt, or it is `RECEIPT_FORK`.
   - A later sequence triggers `render-receipts/1` paging. Each history entry is checked to be an object with an integer sequence **before** anything uses it for ordering or diagnostics; otherwise the result is `RECEIPT_MALFORMED` (vector q14). **Every** entry on every returned page then goes through these same steps. That includes the sequence that triggered the read, any suffix beyond it, and overlap with receipts already held. Copies of one sequence from history and from live delivery are compared, so a fork at the end of a page is caught (vector q12). A gap the history cannot fill is `RECEIPT_SEQUENCE_GAP`.
5. **Journal.** Every receipt that names an attempt is compared with the journal. The launch digest, the **declared** body digest, the intent and the pack hash must all match, or the result is `INTENT_MISMATCH`. A conflict is a stop receipt, so it never needs a journal entry.
6. **Delivered bytes.** They rehash to the latest receipt's output for that slot: `OUTPUT_MISMATCH`.

On any failure qargi sends `render-stop/1` and alerts the owner. Its `at_sequence` is the offending receipt's sequence **only if** that is a valid positive wire integer. Otherwise it is null, in live delivery and in history alike, so the stop is always acceptable to the broker (vectors q15, 65).

qargi takes the envelope's current state from the **latest verified receipt**. This means it recognises a legitimate owner reopening (vector q11).

Every broker vector's receipts, including those returned by history reads, also pass this verifier. The reference checker enforces that composition across all broker cases.

## 13. Fields the draft generator pack and schema need

The fixtures `vectors/flux-3-1/pack-fixture/generator.json` and `pack-unsupported/generator.json` show `generator-rules/1` in full. The draft schema 1 lacks most of these fields:

- `rules`;
- `service.download_hosts`;
- `units.max_per_request` and `units.derivation`;
- typed `request.fields` with closed `params`;
- `usage`, with roles, the authoritative phase, `credits_per_unit` and the `output_mp` definition;
- `operation`, including `job_id_encoding`;
- `zero_charge`;
- `transport`;
- `limits.media_types`, `limits.max_mp_tier` and `limits.max_output_bytes`;
- `credential.kind`.

The pack carries no qualification state (section 4.2).

## 14. Vector format (`render-broker-vector/19`)

`inputs.broker` is the broker configuration: the owner pin, the installed packs by name and skill-manifest/1 digest, and the key entries with their kind, `prepaid`, `auto_top_up` and terms. It also carries the limits of section 9 and the version.

`inputs.pack_dirs` lists the pack directories. Their digests are computed with a no-follow walk.

`inputs.events` is ordered. Each event has a `now` and one of these kinds:

| Kind | Members |
|---|---|
| `qualify`, `register`, `status`, `receipts`, `output`, `stop`, `reconcile`, `lookup` | `record`; on `register` and `reconcile`, optional `request_check` (below); on `reconcile`, optional `crash`: `after-prepare` (new in version 19): the witness checks the record and records the prepared entry, and the store commit never happens (vector 74h) |
| `launch` | `record`, `provider`, optional `defer`: admission only; optional `send_now` |
| `execute` | `envelope_id`, `attempt_id`, `provider`: runs a deferred admission; optional `send_now` |
| `status` with `defer` | starts a poll; `complete` (`op_id`, `provider`) finishes it later, which models overlap |
| `import` | `envelope_id`, `receipts` |
| `operator` | `key_entries`, or `config`: a whole configuration |
| `snapshot` | `name`: copy the store, not the witness |
| `damage` | the same injected-damage members as `restart`, applied to the running store without a restart (vectors 37q, 37v, 66k, r11) |
| `restart` | optional `restore`: a snapshot name; optional `corrupt`: `{envelope_id, counter, delta}`; optional `corrupt_signature`: `{envelope_id, sequence}`; optional `drop_stop`: `{envelope_id, sequence}`; optional `truncate_receipts`: `{envelope_id, keep}`; optional `swap_reserved`: `{envelope_id, a, b}`; optional `drop_owner_record`: `{envelope_id, sha256}`; optional `drop_envelope_signature`: an envelope id; optional `drop_witness`: an envelope id. Injected damage, which must be refused and never repaired: `set_phase`, `reset_attempt`, `set_index`, `duplicate_receipt`, `truncate_plan`, `change_output`, `set_envelope_cap`, `empty_plan`, `set_label`, `drop_intent`, `set_output`, `drop_store_digest`, `drop_envelope_field`, `drop_attempt`, `set_attempt`, `set_receipt_output`, `drop_receipt_field`, `drop_envelope` (an envelope id), `set_store_quarantine`, `set_job_id`, `add_qualification` (a record), `misfile_envelope` (`{from, to}`: copy an entry into another slot), `set_owner_pin` (`{envelope_id, pin}`: replace the store copy of the accepting pin; new in version 19) |
| `release` | `record`, optional `crash`: `after-prepare` or `after-store`; optional `request_check` (below) |
| `complete` | `op_id`: a handle string `i<generation>-op<n>`, `provider` |
| `rebuild` | the process exits; a new process is built from the serialized store and witness only, then starts up. Optional `witness_edit` (new in version 19): a list of `{"path": [member, ...], "value": v}` or `{"path": [...], "drop": true}`, applied in order to the serialized witness document before the new process loads it: the document as another hand left it (vectors 73a to 73g) |

`provider` holds the simulated provider steps. A step is a `response`, or an `event` with no response: `{"op": "submit" | "poll" | "fetch", "event": "no-answer"}` (new in version 17) means the request was made, so it is recorded as outbound, and no complete HTTP answer came back: a refused or reset connection, no status line, or an answer cut off in transit. `{"op": "submit", "event": "connection-lost-after-send"}` is the same for a submit. `{"op": "submit", "event": "refused-before-connect", "reason": ...}` (new in version 17) means the transport refused before any connection, so nothing is recorded as outbound; `reason` is one of `host-not-pinned`, `name-resolution-failed`, `address-not-global-unicast` and `dial-hook-refused`, and is informational. A `no-answer` step may also carry an informational `reason`. `{"op": "poll", "event": "wall-clock-exceeded"}` means the operation's wall clock ran out before the poll was made: nothing is sent. `{"op": "submit", "event": "wall-clock-exceeded"}` (new in version 18) means the submit's reading, taken before the dial, found the operation's deadline passed: nothing is dialled and nothing is recorded as outbound. The step is taken by the send-time recheck, whichever recheck item decides. A fake transport MUST support all five. It may contain `{"op": "crash"}`, or a step with `"crash": "after-send"` or `"crash": "after-record"`. A launch may also carry `{"op": "crash", "at": "prepare"}` as its first step: the witness entry is then prepared, but the store commit never happens. With `"at": "after-store"`, the store commits the admission and the crash comes before the witness entry is marked committed. It may also contain `{"op": "suspend"}`, which pauses an operation inside T-ready, just before its fetch. The pause gets an `op_id`, and a later `complete` resumes it.

`send_now` (new in version 18, on `launch` and `execute`) is the broker's clock reading just before the send; absent, it is the event's `now`. The four P4 checks and the send-time recheck are judged at it, and every receipt the operation appends from then on is timed at it (vectors 67d, 67e, 70f-e, 70f-f). `now` stays the operation's first reading: the admission of a launch, the P4 checks of an execute. `send_now` never decides the wall clock by itself: the harness states a spent deadline with the submit step above.

`request_check` (new in version 19, on `reconcile`, `release` and `register`) is a member of the test harness only, like `crash` and the injected damage: it is never a member of a request on the wire, and a broker never honours it outside its test harness. `false` turns off, for that event only, the broker's own checks of the owner record that section 1 gives the witness to repeat, so that the answer is the witness's. The broker then prepares the change the record asks for and gives the witness the record with it. What is turned off, and what stays:
- a reconciliation: the signature, the retirement, the quarantine, the binding, the head and the named stop are off. The clock floor, the store's agreement with the witness and the attempt's own checks (`RECONCILE_NOT_OPEN`, its latest receipt, `RECONCILE_OUT_OF_RANGE`) stay;
- a release: the signature, the retirement, the binding, the quarantine, the pending release, the head and the counters are off, and the full verification of the planned state does not verify the new record's own signature. The clock floor, the policy, the full verification of the stored state and its equality with the witness stay;
- a registration: the signature of a new id is off, and for a successor the bound successor, the pending release, the freeze, the digest and the spent counters (section 7.5, steps 2, 3, 5 and 7, and the freeze of step 4). The predecessor's witnessed summary, its stored and authenticated record, the work item and generator and the remaining budget stay. A re-registration of an existing id keeps all its checks.

**Showing the witness's own check (owner ruling A).** The rule that the witness verifies owner-signed changes binds every implementation, but while the broker's own check runs first, a broker whose witness checks nothing gives the same answers. An implementation shows the rule by honouring `request_check`. Vectors 75a to 75d carry `request_check: false` on every owner event they refuse, and their expected answers are the witness's: the steps of section 3 for both record types, the binding, a stale head, other counters and a stop the witness does not hold; `QUARANTINED`, `RELEASE_NOT_QUARANTINED`, `RELEASE_PENDING` and `RETIRED`; and for a successor `SUCCESSOR_NOT_FROZEN`, `SUCCESSOR_MISMATCH` for the digest and for the spend, `RELEASE_PENDING`, `OWNER_KEY`, and `SUCCESSOR_CONFLICT` for a live and for a used successor. A broker with no witness check of owner records answers otherwise there, so it fails these vectors. An implementation may also run the whole vector set with the member forced to `false` on every reconciliation, release and registration: every refusal must then stay a refusal, as the self-test's brokers show for the reference (below).

Vectors may override `inputs.broker.limits`. For example, vector 63 sets a receipt cap of 10, vectors 63b to 63f, 59f, 59g, 37c and 37d set a cap of 8, vector 64 an evidence budget of 14 bytes and vector 64b one of 1 byte.

`expected.answers[i]` is the answer to event `i`:

```
{"answer": qualified | ack | admitted | pending | polling | receipt | stored | history | output | lookup | error | crash | recovered | ok | restored,
 "handle": the deferred-operation handle (polling answers), "history": the receipts a history read returned,
 "code", "receipts": [new signed receipts], "returned": [sequences of stored receipts returned], "next_sequence",
 "ack", "output", "lookup" (also the owner-only disclosure of a SUCCESSOR_MISMATCH), "outbound": [{"op", "method", "url", "auth_header", "content_type", "body_sha256"}],
 "envelope_state"}
```

An implementation conforms if it produces the same answers byte for byte after canonicalisation. The checker also asserts the rules of section 1 after every event: the unchanged rule, the refused-startup rule and the durable-field table, with nothing skipped while the broker is up. It also asserts the witness document's own rules: `version` is the integer 2; every entry's `owner_pin` is present, never changes, and is null exactly when the entry has no summary; it equals the store copy while the envelope agrees, a differing copy counting as a disagreement; and a startup on a document that is not version 2 answers `BROKER_DOWN` and writes nothing. Every owner effect the witness records (a reconcile or release receipt, a lifted stop, a pending or committed release, a cleared quarantine, a new entry's pin, a retirement) must rest on the event's owner record, verified under the entry's own pin, with the effect that record authorises (a new entry's summary has that envelope's digest, and an acknowledged successor leaves the predecessor it names retired by its id; a settlement names its attempt's latest receipt and frees exactly that receipt's reservation; a release's final stops are the witnessed ones plus every stop it appends), or on a startup that completes a pending release with its checked final summary. A mutation self-test runs the vector set against fifty-seven brokers, and requires the checker to reject each one. Most are rejected under the section-1 rule they break: StoreMutant, WitnessMutant, ReadMutant, ReplayMutant, FloorMutant, StartupFloorDrop, DriftMutant, FrozenStoreDrift, FrozenAnyDrift, NestedStop, StopBy, PrevDrift, QualAdopt, OutputBytesReset, FencedJunk, StopStoredFenced, AdmittedBucketRefill, PollBucketRefill, PollSlotsBump, StopDrop, SlotsLeak, SlotsLeakRestart and SlotsLeakPending (a send-time refusal that keeps reserved slots, gets them back at a startup, or hides them behind a pending publication; rejected by the rule that a terminal attempt with no publication pending holds no reserved slot). The revision 19 mutants PinFollowsRotation (the entry's pin follows the configuration at each write: the never-changes rule, at 69l), NoVersion (a document without `version`), PinFromStore (a startup entry takes its pin from the store: the null-exactly rule, at 60d) and LoadAnyDocument (a document of another version is served: the load rule, at 73a) run without the expected answers, so the rule itself must reject them. UncertainStatusWrite (an outcome that appends nothing still records the step's HTTP status) is rejected by the unchanged rule, and so is RollbackErrorAfterAdmit (an unsigned `CLOCK_ROLLBACK` after T-admit committed; the self-test runs it without the expected answers, so the rule itself must reject it, at 67d). Sixteen are rejected only by the expected answers, or by the provider steps the vector scripts: RelMut, RecMut and ClockSkipQualOp; the revision 17 mutants FetchStopFirst (35b), UncertainLimitLabel (63e), ExecuteStaleOp (68c), AdmitWithoutFacts (38d) and QualOverwrite (72e); and the revision 18 mutants NoImmediateRecheck (the recheck for deferred execution only: a spent wall clock reaches the dial at 17l, and 70f-e sends), RecheckAtStart (the recheck at the operation's first reading: 70f-e and 70f-f send), WallClockNoAnswer (a spent wall clock booked as `PROVIDER_NO_ANSWER` with the units kept: 17l), ExecuteDeferredOnly (execute refuses an admission the clock forced to wait: 67d), TimeoutStatusNull (`http_status` null at a wall-clock timeout: 14 and the vectors that follow it) and TimeoutStatusRecorded (the recorded status, not the last one this operation received: 14e); and the revision 19 mutant PinCopyRewritten (startup rewrites a differing store copy of the pin from the witness, so nothing freezes: 73h); and EitherPinRelRec (a reconciliation or a release verifies under the envelope's pin or the current one: 73h, 74d). Eleven control brokers of revision 19 are rejected by the owner-effect rule, run without the expected answers: NoReconcileChecks, NoReleaseChecks and NoRegisterChecks (neither the broker's request check nor the witness's check on that record type: 39c, 59b, 74f), and ForgeLiftUnwitnessed, ForgeSettlementUnwitnessed, ForgeExtraLiftUnwitnessed, ForgeReservationUnwitnessed, ForgeSettleAgainUnwitnessed, ForgeDropTerminalUnwitnessed, ForgeNoRetireUnwitnessed and StrandedAlwaysUnwitnessed (the forging and faulty brokers below with no witness check). ClearsOnReturn (a startup clears the `STORE_MISSING_ENVELOPE` quarantine when the store entry comes back) runs without the expected answers and is rejected by the owner-effect rule at 76a: a quarantine cleared with no release.

The self-test also runs fourteen brokers that must **pass**, because their witness alone decides (owner ruling A). NoReconcileRequestCheck, NoReleaseRequestCheck and NoRegisterRequestCheck lack the broker's own check of that record type on every event, as `request_check: false` turns it off for one; NoReconcileStoreCheck also lacks the store's agreement with the witness on a reconciliation; and StrandedAlways takes every bound successor for stranded. For these every refusal of the vectors must stay a refusal, and every other answer must be the expected one. ForgeLift (a new stop silently lifts the oldest unresolved one), ForgeSettlement (a reconciliation settles one unit more than signed), ForgeExtraLift (a reconciliation lifts one stop more than named), ForgeReservation (a settlement frees the reservation of every open attempt: 63, 59f), ForgeSettleAgain (a faulty open-attempt test takes an attempt already settled as open again at an older receipt the record names: 74i) ForgeDropTerminal (a release at the cap drops the terminal stop it plans: 59f) and ForgeNoRetire (a successor is registered and its predecessor is not bound as retired: the successor vectors) forge an owner effect; ForgeOverwrite (a qargi stop overwrites the latest receipt instead of following it: the stop vectors) forges the chain, and ForgeRegisterCredit (a new envelope's summary starts with one unit credited) a new entry. For these the first answer that differs must be a refusal the witness makes, unsigned and with nothing written (`OWNER_SIGNATURE` for an owner effect, `STORE_STALE` for the chain, a new summary or a predecessor the broker does not bind), and at least one forged prepare must reach the witness. Each of the witness's checks of an owner record must, in at least one vector, be the check that refuses, with the expected code (or the forged prepare's `OWNER_SIGNATURE`): the owner record an effect needs; for both record types the signature, the retirement, the binding, the head and the effect, and for a reconciliation also the null pin (74g, reached by NoReconcileStoreCheck), the quarantine, the named stop, the latest receipt (74i), and for a release also the missing quarantine, the pending release and the counters; a registration's signature, its new summary (ForgeRegisterCredit) and the predecessor the broker binds (ForgeNoRetire); the chain from the witnessed head (ForgeOverwrite); and a successor's live or used bound successor (66f event 7, 66i), pending release, freeze, digest and spend. So deleting any of them fails the self-test. The reference names each check it makes (`WITNESS_STEPS`), and the checker lists the few that no broker reaches, and the self-test requires that none of its brokers reaches them, each a guard behind a check the broker makes first for its own reasons with the same or an earlier code: the record's schema and the decision's shape (`MALFORMED`), the policy and the store's agreement (`STORE_STALE`), a release on an entry with no summary (`RELEASE_STALE`), and a predecessor with no witnessed or committed summary (`SUCCESSOR_UNVERIFIABLE`). The rules the checker does not yet assert are listed in the conformance backlog below.

### Conformance backlog (normative list)

The bar since revision 14 is: fix the protocol, track the checker. Every finding reachable by supported events is fixed in the broker and pinned. The checker-strictness gaps below are tracked, not blocking. Until an item is closed, an implementation that passes `tools/check_vectors.py` is not yet proven right in that area. Each item names the mutant that passes today and what closing it would take.

<!-- backlog:begin -->
| Item | Mutant(s) not yet rejected | What it would take |
|---|---|---|
| R13-2, conflict keys | ConflictForget, PollConflictForget | The rule exists (no exempt answer drops a `conflicts` or `reconciles` key), but no vector reaches it: add a vector with a recorded attempt conflict before a `polling` answer. |
| R13-4, witness-side effects | LiftOnOperator, LiftOnAck | A rule that a witnessed `quarantine`, `retired` or `pending_release` never clears except by an accepted release or a startup, and that an envelope's `current` changes only on an event that names it. Add a vector: crash, restore, operator `ok`, relaunch answered QUARANTINED. |
| R13-6, startups and crashes | StartupMeterReset, CrashMeterReset | Apply the monotone effect conditions to startups (against the loaded store, allowing recovery receipts and the copies) and to crashing events (against the state before the event). Adopt R12-Low-7 for non-frozen envelopes too. |
| R13-8, clock floor on register, stop, import, lookup | Clk_register, Clk_stop, Clk_import, Clk_lookup, ClockSkipAll | Assert, for every non-error event that writes, that `now` is not behind the floor before the event, and that every new receipt and audit time is at or after it. Add behind-floor CLOCK_ROLLBACK vectors for the four kinds. RelMut, RecMut and ClockSkipQualOp are then caught by that rule, not only by the answers. |
| R13-9, stale operator re-witness | StaleOperatorRewitness, OperatorAdopt | A vector with the operator step taken while an in-set qualification is missing from the store, together with both mutants. |
| R13-11, reads with only qualifications disagreeing | ReadConfigOnly | A 69t variant in which the configuration agrees and only the qualification records differ. |
| R13-12, bindings and presence | NoticesDropC, EnvDelete | Rules that an existing `stop_notices` binding is never removed or changed and that an envelope present before stays present in both domains, applied to crash answers too. |
| R13-13, qualify/operator excuse | OpNoWitness | Excuse a policy disagreement on qualify or operator only when the policy was already stale before the event. |
| R13-14, prune precision | PruneWholeConfigSamePin | PruneNone is rejected by the invariant rule and PruneAll by the expected answers. Assert that an accepted agreeing operator change leaves exactly the qualifications that verify under the new configuration; add a limits-only whole-configuration vector. |
| R12-Low-6, startup agreement | RestoreHealthyDrift | A rule that a successful startup leaves every non-frozen envelope agreeing with the witness. |
| R12-Low-7, frozen rule on crashes | CrashFrozenDrift | Apply the frozen-store rule to crashing events. |
| R12-Low-8, row-to-key mapping | RowKeySwap | Build the checker's expected summary from the table rows themselves, so that swapping two rows' witness keys is rejected. |
| R12-Low-9, hooked refused startup | HookedRefusedStartupDrift | A vector with a refused startup that also carries injected damage, so the whole-store comparison is exercised. |
| R12-Low-10, misfiled predecessor slot | NoSlotBind | A successor vector through a misfiled predecessor slot (SUCCESSOR_UNVERIFIABLE). |
| R12-Low-11, agreeing frozen envelope | AgreeingFrozenDrift | A vector with a frozen envelope whose store agrees with the witness, then other operations. |
| R14-4, bucket on answers with receipts | SettledBucketRefill | Apply the bucket bound (`tokens <= min(burst, refill) - decisions`) to every non-harness answer, receipts included, or add a vector with a burst of settling launches. |
| R14-10, send-time recheck scope and order | CredOnlyTopUp, NoTermsRecheck, ExpiryBeforeStop, CredBeforeExpiry, WallClockFirst, NoImmediateStopRecheck | NoCredRecheck, NoStopRecheck, NoExpiryRecheck and AnyQualAtSend are rejected by the expected answers (70f-b, 63c, 70f-c, 70f-d). Closing the row needs 70f-b variants for a removed label, kind subscription and `prepaid` false, one vector with a stop and an expiry together (expect ENVELOPE_STOPPED), and one with a stop and a spent wall clock together (expect ENVELOPE_STOPPED; WallClockFirst answers WALL_CLOCK_SPENT). R17-3: a stop or an operator change that lands between an immediate launch's T-admit commit and its send needs overlapping events, which the format has only for polls; NoImmediateStopRecheck (the immediate recheck judges stops at admission only) passes until a harness member can inject one there. |
| R14-12, no-receipt whitelist | PollAttemptReset | Allow, on a `polling` answer, only the polled attempt's phase, revision, status, readings, job id, ready time and result addresses; ship the mutant. |
| R14-13, runnable backlog mutants | (every mutant named in this table) | Ship them as runnable code in the checker. Until then the checker prints this table's mutant names as its known-passing list, so a row is closed only by moving its mutant into the self-test. |
| R14-11, bucket time on no-receipt answers | BucketRewindStatus | Require `bucket.time` before ≤ after ≤ the event time on every no-receipt answer, and byte-identity of an envelope the event does not name; ship the mutant. |
| R15-14b, fenced re-registration after a rotation | FencedAfterSig | A fenced re-registration after a rotation (expect QUARANTINED before any signature check). |
| R17-2, a reading behind the floor after the send | LateReadingBehindFloor | Rule to adopt: every reading an operation uses is checked against the floor; a reading behind it after the send writes nothing more and makes no further provider call, and the attempt is recovered by a later status or at a restart. Needs a vector format with a reading per step (a `now` on each provider step), a vector for each step kind, and the mutant (it appends the outcome receipt timed behind the floor). Until then the vectors have one reading per event after `send_now`, so the case cannot be reached. |
| R17-4, a witness edited under a running broker | FloorFollowsWitness | A harness member that lowers the witness's `last_time` while the broker runs; a vector after it in which a write behind the true floor answers CLOCK_ROLLBACK and the next witnessed write stores the floor in force (section 1, owner decision D2). Its expected state depends on whether an implementation keeps the floor in memory, so the member must say what the process has read. FloorFollowsWitness re-reads the witness and follows it down. |
| R16-5, a lookup without its rules | LookupAuditFirst | A harness member that removes a pack's rules from the process while the configuration and the store keep them, and a lookup vector after it that expects the unsigned PACK_NOT_INSTALLED with both domains unchanged (no audit entry, no witnessed audit head). Until then no vector reaches a lookup whose rules are missing, so a broker that writes the audit entry first passes. |
<!-- backlog:end -->

Wording items, not checker gaps:
- R12-Low-12: `_rich_state` reads the store's quarantine copy for a pending release's states; drop it or say so in section 1.

### Tracked follow-up outside this revision

- **Pin revocation (owner decision: state it now, build it later).** An owner-signed revocation record, signed with the current key, that freezes every envelope accepted by the revoked pin, so that the owner continues through successors. Until it exists, rotation is not revocation (section 1).
- **Witness integrity (owner decision D2: state the limit now, build a defence later).** The witness is taken as found at a restart, and its integrity is a deployment requirement (sections 1 and 7.4). Candidate defences, for a later revision: a startup cross-check that the floor is never behind the time of a receipt that verifies at a witnessed head (partial: it misses a witness and store rolled back together), or a second durable root for the floor and the heads that the broker's account cannot rewrite.
- **The wall clock of an execute.** A deadline is per operation (section 7.1), so an execute of a deferred admission needs the launch's `wall_clock_seconds`, but the attempt does not record it and section 1's table admits no other durable field. A later revision either adds it to the attempt (a witnessed field, so `entry` commits it) or fixes the execute's bound another way. The vectors state a spent deadline with the submit step (vector 70f-g), so none depends on it.
