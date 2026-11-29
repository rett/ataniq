- The authority-host witness can hand a home its session back without the
  owner, once the owner turns it on: a home yields its session on a clean stop,
  and a restarted home can reclaim one that has been silent for 7 minutes,
  at most 3 times before the owner acknowledges. Every session obtained this
  way, or by a claim after a yield, may read and launch but cannot advance
  ownership until `ataniq-witness slot-reclaim-ack`. New owner commands
  `slot-policy`, `slot-reclaim-ack` and `slot-status`; the policy cannot be
  turned on until a notice path is ready, which nothing ships yet. The
  owner's controls keep their own revision and receipt chain, so changing the
  policy or acknowledging never stops the running home's next advance. An
  acknowledgement names the reclaims the owner saw and is refused if another
  has landed since: `slot-reclaim-ack` acknowledges only with `--seen-count N
  --seen-digest HEX`, the `seen_count` and `seen_digest` that `slot-status`
  prints; without them it commits nothing and prints what it would cover and
  the command to run. Its receipt records what it covered. The witness
  refuses, as an invalid request, a boot identifier, launch-log identifier or
  invocation identifier in a claim, yield or reclaim that is not 1 to 128
  bytes of printable ASCII without a space, and `slot-status` prints
  `last_launch` in quotes like `boot_id`, so a home's identifier can neither
  end the line the owner reads before acknowledging a reclaim nor carry a
  terminal escape sequence. A reclaim is refused with `notice-not-ready`
  while the witness's notice path is not ready, even when the owner turned the
  policy on earlier, for example before a restart with the path broken; the
  owner relies on the pushed notice to learn of a reclaim, and replaying the
  journal is unaffected. The new
  message kinds are additive, so a home that does not know them keeps working;
  switch the witness first. Nothing here is used until the owner switches the
  authority host.
