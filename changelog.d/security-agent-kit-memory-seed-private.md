- The dev agent kit's `memory-seed` step no longer trusts `OUT` after its check.
  `OUT` belongs to the account that ran the kit, so a link swapped in after the
  check could hand a file of root's to the lead's account. Root now copies the
  list and each listed file into a private folder of root's, compares the list
  with the digest in the step's own text and the files with the list there, and
  hands only these copies to the workload user. It follows no link in the place
  of a file, does not wait on a FIFO, and removes the private folder at the end,
  on every stop and on a signal, also when a second signal comes. The step has two
  commands in place of five.
