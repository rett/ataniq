# Dev profile for Claude Code 2.1.351

These are the fixed managed settings and the guard hook of the first real
provider lead on a scratch machine. Nothing installs or embeds them yet.

| File | Path in the lead's sandbox |
| --- | --- |
| `managed-settings.json` | `/etc/claude-code/managed-settings.json` |
| `guard-hook` | `/ataniq/qargi/guard-hook`, executable |

The settings follow [the pack's template](../../2.1.332.tmpl) without its hook
rows, because a managed lead has no hook port. `TestDevSettings` in
[the pack's tests](../../../dev_settings_test.go) lists every other difference,
so a change to the template shows up there.

## What the lead may do without asking

Nobody can type to this lead, so a call that would ask is denied
(`permissions.denyInsteadOfPrompting`).

The mode `acceptEdits` accepts more than the `allow` list shows. The agent may
also edit files and run `mkdir`, `touch`, `rm`, `rmdir`, `mv`, `cp` and `sed` in
its work tree without asking. The provider's built-in read-only commands, such
as `ls`, `cat` and `grep`, run without asking too.

**The allow list is no security boundary.** The agent can edit `./check.sh` and
then run it, so it can run any program the sandbox holds. The `deny` rules cover
the provider's own tools and the commands it recognizes. A script can still open
the login file. The boundaries are the sandbox, the separate user and the
network rule.

## The guard hook

The hook shows that hooks run. It denies a call that holds the word
`ataniqguardprobe`, for example `echo ataniqguardprobe`, and input it cannot
read. It guards nothing else. `onFailure` is `block`, so a hook that is missing,
fails or runs out of time blocks the call.
