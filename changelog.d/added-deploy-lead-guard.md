- The dev launch deploy kit's `deploy.sh --run` now asks the scratch machine,
  as the lead's own user and before it copies anything, for its loaded managed
  lead units (`ataniq-m2-*`), and refuses while one is loaded
  (`refused: leads-loaded`) or when the answer cannot be read
  (`refused: leads-unknown`), because the install's restart of the running dev
  daemon ends every running lead. The new `--end-leads` takes that refusal away
  and nothing else: the script itself stops no lead. `--dry` prints the new
  listing step.
