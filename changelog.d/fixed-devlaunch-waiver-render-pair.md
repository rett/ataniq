- The dev launch configuration kit's `waiver.draft.json` now pins the render
  pair, `ataniq-render` and `ataniq-render-witness`, when the launcher's digests
  file pins both, and neither when it pins neither. Before, it left the pair out
  and a waiver installed as drafted blocked the render broker until the next
  deploy. The kit skips the draft, with its reason, when the file pins only one
  of the pair, one of them twice or one with a digest that is not 64 lower-case
  hex digits.
