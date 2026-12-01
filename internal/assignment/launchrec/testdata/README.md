# Launch record vectors

`home-key.seed` is a throwaway Ed25519 test seed (32 bytes, hex). It is a test
value nobody uses. `allowed_signers` pins its OpenSSH public key for the
identity `fixture`.

`launches.v1.jsonl` is a launch log: the header line and three records, each
one canonical JSON line ending in LF. All values are made up.

1. Sequence 1: the lead `demo/lead`, role epoch 1, with a `seat-start`
   decision, `parent` and `supersedes` null.
2. Sequence 2: the coordinator `demo/coord/feature-x` under that lead launch
   (`parent` names it), `decision` null.
3. Sequence 3: the lead relaunched, role epoch 2, superseding sequence 1 with
   outcome `failed`.

Each record's signature is an SSHSIG in the namespace
`ataniq.assignment.launch.v1` over that namespace, a NUL byte and the record's
canonical bytes without the `signature` member. Ed25519 is deterministic, so
the Go test builds the same bytes from the fixture values and compares them
with the file. `go test ./internal/assignment/launchrec/ -run
TestLaunchRecord/GoldenHeaderAndRecords -update` rewrites the file and
`allowed_signers`; the constants in `golden_test.go` are then checked again by
hand as below, and a changed byte fails the test until they are.

## How each constant was checked outside Go

- The header hash is the SHA-256 of the header line without its LF, with no
  domain prefix:
  `head -n1 launches.v1.jsonl | tr -d '\n' | sha256sum`
- Each chain hash is the SHA-256 of `ataniq.launch.chain.v1`, a NUL byte and
  the record line without its LF (the line number is 2, 3 or 4):
  `{ printf 'ataniq.launch.chain.v1\000'; sed -n 2p launches.v1.jsonl | tr -d '\n'; } | sha256sum`
- Each tuple digest, holder unit name and workload unit name: run
  `python3 -I internal/assignment/launchrec/testdata/check_golden.py` from the
  repository root. It builds the canonical tuple bytes from their written
  layout with `hashlib` and `struct` alone (no Go code), prints the constants
  and asserts that each record's `unit` is the same.
- The request digest's own vector (`768ca668...` in `digest_test.go`) is
  `printf '%s' '{"a":"x","b":2}' | sha256sum`: the canonical body of
  `{"seq":"4","b":2,"a":"x"}` without `seq`.
- `ssh-keygen -Y verify -f allowed_signers -I fixture -n ataniq.assignment.launch.v1 -s SIG < MSG`
  accepts each record (SIG is its `signature` member, MSG the namespace, a NUL
  byte and the canonical bytes without the member, as the `OpenSSHVerifiesGolden`
  case writes them) and refuses the same signature in the namespace
  `ataniq.assignment.event.v1`.
