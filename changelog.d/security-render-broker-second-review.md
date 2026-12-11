- The broker's service now asks its transport whether a key is on file, so with
  no key file a launch is refused at admission with `CREDENTIAL_POLICY` instead
  of being admitted and refused at send.
- A file argument of the operator commands that cannot be read is named by its
  position (`argument 2`), never by the value given, which may be a pasted
  signed URL, and a reply is read by the exchange's one time limit, the witness
  client's too.
- The operator commands print only the answer kinds and codes the specification
  and the server name, and each other value by its own form: an envelope id, an
  attempt id and a key label print when they match the identifier grammar
  exactly (`[a-z0-9][a-z0-9-]{0,63}`) and as `[withheld]` otherwise (a
  key-shaped value, mixed case, with an underscore or over 64 bytes, never
  prints in one), and a vendor or plan tier prints when it is of that grammar or
  plain bounded text that the credential store would not accept as a key.
  `register` and `lookup` print the envelope and the attempt of the operator's
  own record in preference to the broker's.
- The service-account kit's base phase next steps name `key enter LABEL` of the
  installed render executable as the way a provider key enters, in place of
  saying no command sends one. Root pipes the key to the command, which refuses
  terminal input.
- Each request the broker sends to the provider now reads the clock just before
  it goes out and is checked against the witness's clock floor, and the submit's
  time limit and the envelope's validity window are judged at that same reading:
  an envelope that expires while the send-time recheck runs is refused at send
  with `ENVELOPE_EXPIRED`, and nothing is sent.
- Once the broker is down, every write is refused as well: an operation whose
  request was out when the broker went down records no receipt for the answer
  and answers `BROKER_DOWN`, and the next start books the attempt
  `RESTART_OUTCOME_UNKNOWN`.
- An immediate launch whose submit is refused with `CLOCK_ROLLBACK` after its
  admission committed can be executed once the clock recovers, as a deferred one
  can, instead of answering `STALE_OPERATION` until a restart.
- A write the broker makes once it is down answers `BROKER_DOWN` first, never
  `CLOCK_ROLLBACK` or another refusal of the write itself.
- A request to the provider is judged against the clock floor the witness has
  taken, so a write still on its way to the witness, or one that failed, no
  longer gets a request refused with `CLOCK_ROLLBACK`. The broker reads the
  clock for each check of the clock floor and for each write only under the lock
  that orders its writes, so a clock moving forward no longer answers
  `CLOCK_ROLLBACK`, or takes the broker down after an accepted job, when another
  envelope's write lands between the reading and its use.
- The time limit a request to the provider carries is measured from the latest
  clock reading of the operation, so a clock corrected back no longer gives a
  request more than the launch's `wall_clock_seconds`.
- A status poll that repeats a stored timeout reports `BROKER_DOWN` when another
  envelope's write halted the broker while the poll was out.
- Each request also consumes the operation's remaining time on a monotonic
  clock, including time spent waiting for a paused fetch to resume.
- Concurrent completions of one poll handle send one poll. The other completion
  receives `STALE_OPERATION`.
- Requests queued when the broker halts return BROKER_DOWN without issuing a
  handle or serving receipts.
- A paused completion keeps its handle across a clock rollback before work
  begins.
- Polls report PROVIDER_TIMEOUT when their budget expires during credential
  lookup or the provider exchange.
- A backwards elapsed-clock reading preserves the remaining budget across polls
  and a paused fetch.
- Key entry accepts one complete line from a pipe or regular file and refuses
  terminal input.
- A broker halt fences the first byte of each reply and prevents
  credential-store writes.
- A timely poll keeps its HTTP outcome when closing the response body takes it
  past the deadline.
- A completion refused before sending keeps the time already charged to its
  handle on retry.
- Registration refuses an invalid owner signature before locking either named
  envelope.
- A timely redirect stops the envelope even with an invalid Location or
  unreadable body. Status-only outcomes skip the body.
- Retrying an admission after a pre-send refusal uses its remaining time budget.
- A halt before key rotation returns BROKER_DOWN. A committed rotation can lose
  its acknowledgement. To resolve it, the owner enters the intended key again
  under the same label and waits for ok.
- The IPC reader clears partially received credential frames when a read fails.
- Oversized submit and poll JSON stops the envelope with PROVIDER_MALFORMED and
  keeps the reservation.
- A provider JSON read interrupted before the deadline retains its HTTP status
  and stops the envelope with PROVIDER_MALFORMED.
- A key rotation requires a write deadline before storage and bounds its reply
  prefix to two seconds.
- A pre-send refusal charges both clock readings before attempting its receipt,
  including when the validity window closes.
- Required submit and poll reads that reach their deadline yield
  PROVIDER_TIMEOUT and discard the body.
- The elapsed deadline starts with the first monotonic sample even when the wall
  clock is invalid.
- Complete key frames keep the credential in clearable byte buffers on both
  sides of the operator socket.
- Interrupted reads preserve timely status, media type and overflow evidence
  when judging a provider answer.
- Each provider timeout and the submit validity check include time spent waiting
  for a credential write before dispatch.
- A late delivery after valid ready usage settles with FETCH_FAILED. Receipt
  construction checks each code against its permitted outcome.
- The key splitter clears and refuses a non-string credential field before
  general JSON decoding.
- The broker judges a body timeout by its own clock. A reader reporting a
  deadline early follows the interrupted-read rules.
- The client closes the connection and clears its request if it cannot set the
  exchange deadline.
- A forbidden stored receipt quarantines its envelope at startup. Healthy
  envelopes and successor registration remain available.
- Only headers observed strictly before the deadline can decide a submit, poll
  or fetch by HTTP status.
- Fetches refuse repeated, list-valued or malformed Content-Type fields with
  OUTPUT_TYPE_MISMATCH and withhold the slot.
- The IPC splitter refuses nested key members and clears the whole frame before
  decoding request metadata.
- The broker checks that each receipt declares the envelope state its outcome
  permits.
- The first excess body byte decides a size violation only if it arrives before
  the deadline.
- Fetches enforce HTTP media-type grammar, including parameter quoting and
  whitespace, before publishing a slot.
- History and retired status report the verified stop state after all owner
  decisions.
- Repeated decisions reuse verified receipt chains while checking the witness on
  every gate.
- Provider requests keep their original deadline across a delay between dispatch
  and transport.
- Stop replay requires the unresolved stops to agree with the signed decisions.
