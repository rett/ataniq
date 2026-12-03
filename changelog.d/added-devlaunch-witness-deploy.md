- The dev launch deploy kit (`qualification/devlaunch/deploy.sh` and its root
  helper `deploy-root.sh`) builds and installs the dev witness,
  `ataniq-witness-devlaunch`, with the other executables: nine in the stage and
  the manifest, into `/usr/lib/ataniq-devlaunch/` with the same mode and owner,
  and its hash in the launcher's digests and the summary. It has no unit yet,
  so no unit is queried, restarted, enabled or started for it, and it is not in
  the waiver's `builds`; its keys, slot and certificate are the owner's. A stage
  or manifest of the earlier eight executables is refused.
