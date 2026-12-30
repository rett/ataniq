# Dev profile for Claude Code 2.1.351

These are the fixed managed settings and the guard hook of the first real
provider lead on a scratch machine. The
[dev agent kit](../../../../../qualification/devlaunch/README.md#the-agent-kit)
copies both files as they are and prints the steps that install them. Nothing
embeds them. A second settings file, `work/managed-settings.json`, is for a lead
that does real work: see [The work settings](#the-work-settings). The rest of this
page is about both files, except where it speaks of the `allow` list.

| File | Path in the lead's sandbox |
| --- | --- |
| `managed-settings.json` | `/etc/claude-code/managed-settings.json` |
| `guard-hook` | `/ataniq/qargi/guard-hook`, executable |

The settings follow [the pack's template](../../2.1.332.tmpl) without its hook
rows, because a managed lead has no hook port. `TestDevSettings` in
[the pack's tests](../../../dev_settings_test.go) lists every other difference,
so a change to the template shows up there.

## What the lead may do without asking

Nobody answers this lead's prompts, and a desk message approves nothing, so a
call that would ask is denied (`permissions.denyInsteadOfPrompting`).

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

## The work settings

A lead that works on a real repository needs its build tools and tests, and no
short list of commands holds them. So
[`work/managed-settings.json`](work/managed-settings.json) lets the lead run every
shell command. It is `managed-settings.json` with these differences, and
`TestDevWorkSettings` holds that there is no other:

- `permissions.allow` holds `Bash`, and `Read` and `Edit` for one folder,
  `/home/lead/.cache/qargi-runs`. The `deny` list, the mode `acceptEdits` and every
  switch are the same.
- `env` also holds `CLAUDE_CODE_DISABLE_CLAUDE_MDS` and
  `CLAUDE_CODE_DISABLE_POLICY_SKILLS`, both `"0"`, so that no setting of the lead's
  own project can switch off the managed instructions or skills with them.
- `env` also holds `QARGI_RUN_TMP`, so that Qargi puts the temporary folders of its
  agents into the same folder as their runs, and an empty `LD_AUDIT`, so that user
  settings cannot load a library into the hook that way.
- The guard hook may take 20 seconds instead of 10. Qargi's guard may need up to 5
  seconds for its sandbox checks and 5 for the command. A hook that runs out of time
  blocks the call, so a short limit would refuse proper calls without a reason.

The guard hook is the same file. There is no copy of it in `work/`. The agent kit
installs these settings with `--settings work`, and the test lead's without it.

The folder is where Qargi keeps the runs of the lead's agents: each task, clone and
report. It lies outside the work tree, so without the two rules the client refuses an
agent the file with its own task. The shell can read and write there anyway. An
`Edit` rule covers the tool that writes a whole file too.

This was measured with the pinned client in a closed box, without a login, for the
lead's calls and an agent's. With the rules both could read, write and edit in the
folder. Still refused were another folder in the home directory, the login file, a
link from the folder to either of them, and a settings file of the client inside a
clone. Without the rules every one of these calls was refused.

What this means:

- **The walls are the sandbox, the lead's own account and the network limit.** The
  owner decided this. They are the test lead's walls too, which can run any program
  through `./check.sh`.
- **A shell can read the login file.** The `deny` rule for
  `.credentials.json` stops only the provider's own tools and the shell commands
  that the client recognizes as reading that file. Any other program reads it. What
  keeps the login in is the network limit: a program reaches only the provider's
  listed hosts. It does not stop a misled lead from passing the login to one of
  those hosts.
- **Hooks in the files of the lead's own agents are not run.** The switch
  `allowManagedHooksOnly` turns them off too, and the client gives no warning. This
  was measured with the pinned client in a closed box, without a login. With the
  switch off, the same hook ran. So [the guard hook](#the-guard-hook) passes the
  calls of agents on to Qargi's guard.
- **Such a lead takes no message from the desk yet.** The
  [send table](../../../../../docs/lead-injection.md#the-send-table) has no row for
  this file. A row needs an attended check of its own.

## No question and no plan approval

A dialog that waits for an answer must never be open in a managed lead: nobody
is at its screen, and a message typed into the lead and ended with Enter could
answer the dialog instead. Three of the provider's tools open such a dialog: `AskUserQuestion`
asks the user a question, and `EnterPlanMode` and `ExitPlanMode` enter plan mode
and ask for the plan's approval.

Two settings keep them out:

- The provider's settings reference says that `denyInsteadOfPrompting` makes the
  client leave these three tools out.
- The `deny` list also names all three. This second barrier does not depend on
  that side effect of `denyInsteadOfPrompting`.

What was observed: in the first attended run no prompt and no dialog appeared.
Nobody has yet observed a call of one of the three tools being refused, so
neither barrier has been seen to work on its own.

The `deny` list does not cover:

- a request by an MCP server for an answer. The profile allows no MCP server.
- notices the client opens by itself, such as an update notice, a usage-limit
  notice, a trust screen or a login screen.
- any tool or dialog that a newer client version adds. The settings pin the
  build to 2.1.351, and a new build needs this list checked again.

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
read. Of the lead's own calls it guards nothing else. `onFailure` is `block`, so a
hook that is missing, fails or runs out of time blocks the call.

Either key, `agent_id` or `agent_type`, marks a call of an agent. Only agents
the client itself started are known this way. A client the lead starts as a
separate process through the shell counts as the lead.

User settings can change the hook's environment. On an agent's call it refuses
`BASH_ENV`, `ENV` and `CDPATH` unless empty, and changed home, config or project
folders. It refuses these names as soon as they are set: `QARGI_HOME`,
`QARGI_CONF`, `QARGI_STATE`, `QARGI_MEMBER_RUN`, `QARGI_AUTH`,
`CHECK_RECORD_KEY`, `GATE_LEDGER`, `CLAUDE_ENV_FILE`, `CODEX_HOME` and
`XDG_RUNTIME_DIR`. Its first line starts bash with `-p`, which ignores planted
shell options and functions, so the host needs `/usr/bin/bash`. It starts the
guard with a clean environment.

These limits are known. Other planted names, such as `PATH`, still reach the agent's
own shell, where they can change what a judged command runs. The settings pin
`LD_PRELOAD` and `LD_LIBRARY_PATH` to empty, but only the work settings pin
`LD_AUDIT`. With the test settings, user settings that name a library there can end the hook with status 0 before its first line,
and no hook can refuse that. The same holds for anyone who can start the client
with `LD_PRELOAD`.

The hook gives an agent's call to `/ataniq/qargi/bin/qargi __guard --managed`.
It drops empty lines and ends the text with a newline. The JSON value stays
the same. Status 0 leaves the call to the permission rules. On any other
status the hook denies it, also when
the program is missing. So the agents of a lead without a Qargi install can use no
tool at all. Qargi's guard refuses every kind of agent that is not a Qargi member,
the client's own kinds included. This confines members, not the lead: the lead can
write the records in which the guard looks the member up.
