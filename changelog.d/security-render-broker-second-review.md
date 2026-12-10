- `ataniq-render key enter` reads the key only from a terminal whose echo it
  turned off or from an input that is clearly not a terminal (a pipe, a
  socket or a regular file); when the terminal settings cannot be read
  otherwise, or the input is another device, it refuses with `refused:
  standard input may be a terminal` and reads nothing. The broker's service
  now asks its transport whether a key is on file, so with no key file a
  launch is refused at admission with `CREDENTIAL_POLICY` instead of being
  admitted and refused at send. A file argument of the operator commands
  that cannot be read is named by its position (`argument 2`), never by the
  value given, which may be a pasted signed URL, and a reply is read by the
  exchange's one time limit, the witness client's too. The operator commands print only the answer
  kinds and codes the specification and the server name, and each other value
  by its own form: an envelope id, an attempt id and a key label print when
  they match the identifier grammar exactly (`[a-z0-9][a-z0-9-]{0,63}`) and
  as `[withheld]` otherwise (a key-shaped value, mixed case, with an
  underscore or over 64 bytes, never prints in one), and a vendor or plan tier
  prints when it is of that grammar or plain bounded text that the credential
  store would not accept as a key. `register` and `lookup` print the envelope
  and the attempt of the operator's own record in preference to the
  broker's. The service-account kit's base
  phase next steps name `key enter LABEL` of the installed render executable
  as the way a provider key enters, in place of saying no command sends one.
  Each request the broker sends to the provider now reads the clock just
  before it goes out and is checked against the witness's clock floor, and
  the submit's time limit and the envelope's validity window are judged at
  that same reading: an envelope that expires while the send-time recheck
  runs is refused at send with `ENVELOPE_EXPIRED`, and nothing is sent.
  Once the broker is down, every write is refused as well: an operation
  whose request was out when the broker went down records no receipt for
  the answer and answers `BROKER_DOWN`, and the next start books the attempt
  `RESTART_OUTCOME_UNKNOWN`. An immediate launch whose submit is refused
  with `CLOCK_ROLLBACK` after its admission committed can be executed once
  the clock recovers, as a deferred one can, instead of answering
  `STALE_OPERATION` until a restart. `ataniq-render key enter` reads the
  terminal's settings back after turning the echo off and, when the echo is
  still on, puts the terminal back and refuses with `refused: the terminal's
  echo is still on after it was turned off`, reading nothing. An interrupted
  key entry stops reading standard input before it returns, so a line typed
  afterwards is no longer taken by the interrupted command. A write the
  broker makes once it is down answers `BROKER_DOWN` first, never
  `CLOCK_ROLLBACK` or another refusal of the write itself. A request to the
  provider is judged against the clock floor the witness has taken, so a
  write still on its way to the witness, or one that failed, no longer gets
  a request refused with `CLOCK_ROLLBACK`. The broker reads the clock for
  each check of the clock floor and for each write only under the lock that
  orders its writes, so a clock moving forward no longer answers
  `CLOCK_ROLLBACK`, or takes the broker down after an accepted job, when
  another envelope's write lands between the reading and its use. The time
  limit a request to the provider carries is measured from the latest clock
  reading of the operation, so a clock corrected back no longer gives a
  request more than the launch's `wall_clock_seconds`. Key entry with
  `ataniq-render key enter` reads standard input without blocking, so an
  interruption ends the entry even when another program took the input it
  was about to read. When it turns the echo back on, it changes only the
  echo settings it turned off, so another change made to the terminal while
  the key was typed stays.
  A status poll that repeats a stored timeout reports `BROKER_DOWN` when
  another envelope's write halted the broker while the poll was out.
  Each request also consumes the operation's remaining time on a monotonic
  clock, including time spent waiting for a paused fetch to resume.
  Key entry opens a private non-blocking input description so overlapping
  readers keep their own settings. It refuses an input it cannot reopen.
  Concurrent completions of one poll handle send one poll. The other
  completion receives `STALE_OPERATION`.
  Key entry retries an interrupted terminal settings query during cleanup
  so it can restore echo on the terminal's current settings.
  The terminal read-back must show both character echo and newline echo
  off before key entry prompts or reads a byte.
  Key entry locks the terminal through echo restoration and refuses entry when echo is already off.
  Requests queued when the broker halts return BROKER_DOWN without issuing a handle or serving receipts.
  A paused completion keeps its handle across a clock rollback before work begins.
  Polls report PROVIDER_TIMEOUT when their budget expires during credential lookup or the provider exchange.
  Key entry reads regular files directly so each read advances the caller's shared file position.
  Key entry refuses a PTY master before reopening standard input.
  Key entry retries an interrupted restore write and discards the key if it cannot restore terminal echo.
  A backwards elapsed-clock reading preserves the remaining budget across polls and a paused fetch.
