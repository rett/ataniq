- The host layout gains a sandbox inputs folder and an agents folder
  (`/etc/ataniq/sandbox-inputs` and `/usr/lib/ataniq-agents`, and
  `/etc/ataniq-devlaunch/sandbox-inputs` and
  `/usr/lib/ataniq-devlaunch-agents` in a dev launch build). Root writes one
  managed inputs file for each project's lead, `<project>/lead.json`, with a
  lock file and a stamp beside it, readable by every local account but the
  lock. Nothing reads them yet, and no build starts a managed lead. See
  `docs/managed-provisioning.md`.
