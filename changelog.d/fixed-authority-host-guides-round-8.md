- The authority host guides (`deploy/authority-host/DEPLOY.md`, the README and
  `docs/outward-keys.md`) match the round-8 `ah-fetch` and no-AI check. The hand
  unit of "The fetch key" is the helper's own line: the fetch folder is given to
  the unit's dynamic user (`chown`, `0700`, never `0777`), `ahafter` takes it back
  to root and refuses an entry the unit's uid does not own, the unit's input is
  `/dev/null` (the key scan included) and its batch a credential, and the network
  rule is checked through `systemctl show` and an IPv6 probe, with what that does
  not prove (a host firewall, the inferred eBPF attachment, the parent slices)
  said plainly. The hand stage checks the fetched folder (entry count, sizes,
  names, file types, link counts) and each bootstrap input to be a regular file
  before any copy, and the verify step gives a command for the counter rule. The
  guides say that a hash printed on the AI host is not independent evidence, and
  give the second builder's rebuild, with the helper's two digests (`SHA256SUMS`
  and the tree digest) and a command for each, as the check for a fresh host's
  bootstrap and for any release whose summary shows a program change. The waiver
  recipe replaces the line for the same reason and path instead of appending a
  second one (which made the whole waiver file malformed), and a waiver is by the
  path a file was reached by, with every link on its way root's. The signer
  fingerprint command works on a namespaced `allowed_signers` line
  (`awk '$1 == "release-signer" {print $3, $4}' ... | ssh-keygen -lf -`). Every
  new helper and no-AI message has a row under "When a step fails".
