# Dev profile for Claude Code 2.1.351

These are the fixed managed settings and the guard hook of the first real
provider lead on a scratch machine. The
[dev agent kit](../../../../../qualification/devlaunch/README.md#the-agent-kit)
copies both files as they are and prints the steps that install them. Nothing
embeds them.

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

Artifacts are off (`enableArtifact`). Publishing one is a way out of the sandbox
through the account. From 2.1.337 the built-in `claude-artifacts` server loads
without an allow entry, so the empty `allowedMcpServers` list does not stop it.

## What can still prompt

`denyInsteadOfPrompting` covers tool calls. It does not cover the workspace
trust dialog or the approval of a project's MCP servers, and nobody can answer
either one.

- The trust entry for the work tree must be in the lead's `.claude.json` before
  the first unattended start. The agent kit's `trust` step writes it.
- The first start uses a tree without a `.mcp.json`. Nobody has checked yet
  whether one prompts under these settings.

## The guard hook

The hook shows that hooks run. It denies a call that holds the word
`ataniqguardprobe`, for example `echo ataniqguardprobe`, and input it cannot
read. It guards nothing else. `onFailure` is `block`, so a hook that is missing,
fails or runs out of time blocks the call.
