- The dev launch unit proof, `qualification/devlaunch/unitproof.sh`, is the
  lead's root proof, on the scratch machine, of what the managed launch relies
  on: the go-file condition on a transient system unit, the fence, `BindsTo`,
  the ptrace floor, the launch handoff on the holder's standard input, and a
  rehearsal of the managed start's gate and terminal through pasta, the dev
  probe and bubblewrap. It starts only its own transient units and no managed
  lead; any other agent runs only `--dry` and `--self-test`.
