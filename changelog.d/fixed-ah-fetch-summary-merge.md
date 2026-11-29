- `ah-fetch`'s summary of what differs from the live release no longer takes a
  scan of a whole table for each changed `MANIFEST` key, mode or path (a
  manifest of 4 MiB or a tree of 20000 entries was a quadratic loop in the
  root-side step after the unit had ended): each comparison is one merge of two
  sorted lists. Every producer and every write of a comparison file is checked,
  and when one fails the helper stops before the digests and the signing prompt
  with a message that names what failed, instead of showing a summary that is
  missing a change and offering to sign.
