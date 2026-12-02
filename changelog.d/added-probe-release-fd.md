- `ataniq-probe`'s inside mode takes an optional `--release-fd M`: after a
  report that passes it closes its report descriptor and starts the agent only
  after one complete release frame on M, a read-only pipe or FIFO (the frame is
  `assert.ReleaseFrame`: the spec digest and the SHA-256 of the report line).
  End-of-file, a partial frame or a wrong byte is exit 95 and starts nothing.
  Without the option nothing changes, and nothing passes it yet.
