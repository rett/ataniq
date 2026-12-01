- The authority host's push is gone. `deploy/authority-host/deploy.sh`, its
  tests and every guide section about pushing (the deploy key, the deploying
  user, its sudo rule and "Who may switch") are removed: no account takes a
  login from an AI host and no sudo rule names the switch. A release is now
  pulled by the owner, in his own session on the authority host, with
  `sudo ah-fetch --second-builder-digest HEX ID` (see `deploy/authority-host/DEPLOY.md`, rewritten for the
  pull: the read-only export folder on the AI host, the fetch key,
  `known_hosts` and `/etc/authority-host/fetch.conf`, the signing key and
  `allowed_signers`, the one-time hand install of `ah-fetch` and the switch,
  and what the owner types). The release signing key now lives on the
  authority host, not on the laptop (`docs/outward-keys.md`). The README
  documents `ah-switch stage`, `ah-switch netproof`, `--counter-jump`, the
  failure codes `counter-jump`, `signature-brought`, `not-printable`,
  `compare-failed`, `bad-mode`, `empty-folder` and `archive-invalid`, the
  release archive and its limits (255-byte paths, 100-byte names, depth 16),
  the stage folder and the classes of the comparison. The bootstrap is said
  once to be trust on first use, with a second builder's archive digest
  recommended before its first root run. A test fails when the guide and
  `ah-fetch` disagree about an option or a `fetch.conf` key. An older host
  removes its deploying account by the new section "Removing the deploying
  account of an older host".
  The boot unit moved from `bootstrap/` to
  `deploy/authority-host/share/ah-switch-boot.service`, so every release
  carries it, listed in `SHA256SUMS` and covered by the owner's signature;
  the guides install it from the verified live release (its line checked,
  read through `cat -v`), and no step fetches it from the AI host by hand.
  DEPLOY.md and the README say plainly that every pull needs
  `--second-builder-digest HEX` from an independent rebuild of the tag (the
  second builder rebuilds the tag and prints the archive's digest) unless
  the only changes are the fixed ones, and that a first pull (no live
  release) always needs it; the baseline's stage on a new host carries it
  wherever it appears, and its digest is the second builder's, never one the
  AI host sent. No guide asks the owner to read a diff before signing: the
  stage shows none. The failure rows of `first-release-needs-builder` and of
  a `compare-failed` change that needs a second build say to pull again with
  the second builder's digest, and the guide says once that a matching
  digest proves the release is what the tagged source builds, not what that
  source does; the pull qualification's first pull passes the digest of a
  second build of the same inputs.
