- The managed settings of the pack's dev profile for Claude Code 2.1.351 deny
  `AskUserQuestion`, `EnterPlanMode` and `ExitPlanMode`, the tools that open a
  question or a plan approval that nobody at a managed lead can answer. The
  deny entries are a second barrier beside `denyInsteadOfPrompting`. The
  settings' SHA-256 changes, and with it the dev agent kit's Claude profile
  digest and its goldens.
