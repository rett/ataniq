- The lead sandbox qualification harness checks its own evidence against the
  bubblewrap arguments of the plan. Case G1 has a third result,
  `bind-source-facts-complete`, with the keys `argv_bind_count`,
  `facts_complete`, `omitted_facts`, `unexpected_facts`, `mismatched_facts` and
  `argv_problem` in `bind_sources`; it fails when a bind source has no fact.
  Case S21 has a fourth result, `planted-paths-cover-the-binds`, with the keys
  `argv_mount_points`, `paths_covered`, `unplanted_points`, `unexpected_paths`
  and `argv_problem` in `planted_paths`; it fails when a mount point is not
  planted or a planted path is no mount point. The evidence format stays 3, with
  keys only added.
