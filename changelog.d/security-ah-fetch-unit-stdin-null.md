- `ah-fetch` starts its fetch unit with its input from `/dev/null`. The batch of
  the client is now a credential of the unit (`LoadCredential=batch:`, read with
  `sftp -b`), not a pipe on its stdin, and `systemd-run --pipe` (which passes
  its own stdin to the unit) is started with `</dev/null`, so no terminal, pipe
  or other descriptor of the owner's session reaches the unit or the client.
  `--self-test` prints the new line.
