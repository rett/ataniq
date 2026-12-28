# Lead intake: the exchange mirror and the reviewed intake

This guide is for the owner and for contributors. It describes how work leaves
a managed lead and enters the owner's upstream branches, and what the command
`ataniq-intake` does at each step. It describes what is built on this branch
and nothing else.

## What this is, and its status

A managed lead works in its own clone, inside a sandbox. What the lead writes
is untrusted. The owner's design decision R18 says how it comes out:

- The exchange mirror is the only way out of a lead. It is a bare git
  repository that Ataniq keeps in its state folder.
- The lead's branches in the mirror are untrusted.
- Work enters an upstream branch only by a reviewed intake. The intake is
  fast-forward only. The owner signs off the execution-config paths one by
  one, and the gates run in a sandbox.

`ataniq-intake` is the command for this. On the scratch machine the coordinating
lead runs the installed one: `init` and `branches`, and with `--policy`
`fetch --remote`, `review`, `verify`, `integrate --ordinary` and `classify`.
None of these moves develop, master or a release branch. `integrate` with typed
paths is the owner's. Everywhere else it is the owner's command.

It has eleven subcommands. Six of them make the intake: `init`, `fetch`,
`branches`, `review`, `verify` and `integrate`. Two, `connect` and `serve`, are
the two halves of a fetch from a lead whose clone you cannot see, and you do not
type them: git starts `connect` as the launcher that a sandbox template names,
and a unit starts `serve` on the lead's side for each connection. The ninth,
`classify`, lists the changed paths of a merge that come to the owner under a
policy (see [the merge listing](#the-merge-listing)). The last two, `deliver` and
`mail-serve`, bring nothing out: they put one file into a lead's mailbox (see
[the mailbox guide](lead-mailbox.md)). Only `connect`, `serve`, `classify` and
`mail-serve` read standard input: for the first two it carries git's stream,
`classify` reads from it the changes that git listed, and for `mail-serve` it is
the connection. The command never asks a question. The sign-off is made of
arguments that are typed.

**Status: provisional.** Read these limits before you rely on it.

- No sandbox is shipped or qualified here. `fetch` and `verify` run commands
  from a template file that you write (see [The sandbox template](#the-sandbox-template)).
  Without a usable template they refuse and run nothing. The command does not
  check that the template confines anything.
- The holder, the daemon and the lead's own sandbox are separate work, and
  none of them calls this command: see [the lead holder guide](lead-holder.md),
  [the lead daemon guide](lead-daemon.md) and
  [the lead sandbox guide](lead-sandbox.md). Nothing here starts a lead. In a
  build with the `ataniq_canary` tag, under `--canary`, the daemon starts a
  throwaway lead whose commit the owner takes in with this command by hand,
  with a template of its own (see [the canary slice guide](canary-slice.md)).
- Qualification of a sandbox is separate. See
  [the lead mirror qualification manual](qualification-lead-mirror.md).
- This command sends nothing to GitHub. Another program can send a collected
  commit there after its own checks: see [the push guide](push-request.md).

The code is in `cmd/ataniq-intake` and in these packages: `internal/mirror`
(the mirror and the fetch), `internal/intake` (review, sign-off, records and
integration), `internal/intake/verify` (the gates),
`internal/intake/execconfig` (the execution-config set),
`internal/intake/policy` (the project's policy file, and its verdict whether
a change is ordinary or comes to the owner first),
`internal/intake/screen` (the screen of what a remote fetch brought) and
`internal/exchange` (git environment, sandbox plan, safe file access, text
escaping, bounded processes, the two halves of a remote fetch with the words
they exchange, and the same for the mailbox). Each package has a package comment that is the exact
specification.

## The layout

Everything is under one state root, `STATE`, for example `/srv/ataniq-state`.
`STATE` must be a real folder that you own, and neither its group nor others
may write it. It has one of two forms: for you alone, which is the usual one,
or for a group of readers, which `init --readers` needs. For the second, root
prepares `STATE` before `init`: it belongs to you, its group is the group of the
readers, of which you are a member, and its mode is 02750. `init --readers`
refuses a `STATE` of any other mode, such as one without the setgid bit or one
that gives others anything, and makes nothing. A reader does not own `STATE` and
names its owner instead (see
[Reading with another account](#reading-with-another-account)).

```text
STATE/
  mirrors/
    myproject.git/            the exchange mirror (bare repository)
    myproject.git.lock        lock file of the fetch, beside the mirror
    myproject.git.staging-*   staging repository of a running fetch
  leads/
    coder/
      tree/                   the clone of the lead "coder"
```

- `mirrors` has mode 0700. `init` creates it, and the mirror inside it, also
  with mode 0700. The mirror holds a marker file, `ataniq-mirror`, that says
  which project it belongs to.
- With `init --readers`, `mirrors` and every folder of the mirror have mode
  02750, and the files of the mirror give the group read access only. A
  `mirrors` folder that exists with another mode, or with another group than
  `STATE`, is refused and stays as it is. A caller who is not in the group is
  refused too: the kernel then drops the setgid bit without an error, and `init`
  finds that and removes the folder that it made. No subcommand changes an
  existing mirror from one form into the other; a mirror for readers is made
  anew.
- `leads/<role>/tree` is the lead's clone. The lead writes all of it, `.git`
  included. Owner-side code never runs git in it.
- The lock file and the staging folders sit beside the mirror, not inside it,
  and are yours alone in both forms (modes 0600 and 0700).
  A staging folder exists only while a fetch runs, or after a crash (see
  [What a refused fetch and a crash leave](#what-a-refused-fetch-and-a-crash-leave)).

The mirror has two ref namespaces:

| Namespace | Who writes it | Meaning |
| --- | --- | --- |
| `refs/heads/*` and `refs/tags/*` | The mirror's owner only: a push, a plain `git fetch` from a repository of its own, or `integrate` | The upstream branches and tags. |
| `refs/leads/<role>/heads/*` | `fetch`, from the lead's branches | The lead's branches. Untrusted. |

A lead's branch `develop` is `refs/leads/coder/heads/develop`. It is a
different ref from the upstream `refs/heads/develop`. Lead tags are not
carried: a lead can never replace an upstream tag.

The records folder and the work folder of `verify` are not in the state root.
You give them as options. They must exist, be absolute, be real folders that
you own with mode 0700, and not be the state root or inside it. For `verify`,
the records folder and the work folder must also not be the same folder or lie
inside each other, with symbolic links resolved. A records folder that a group
may read is the one exception to the mode, and to the owner for the subcommands
that only read it (see [the shared records](#the-shared-records)).

## The fetch, step by step

`ataniq-intake fetch` brings the branches of one lead from `STATE/leads/<role>/tree`
into the mirror, under `refs/leads/<role>/heads/`. It fetches branches only
and no tag. The steps below follow `Mirror.Fetch` in `internal/mirror`.

1. **Lock.** The fetch takes an exclusive lock on the lock file. A second
   fetch into the same mirror stops with "busy". A staging folder left by a
   crashed fetch is removed.
2. **Check the clone as the owner.** Starting from the state root, without
   following any symlink, the fetch checks that `leads`, `leads/<role>`,
   `leads/<role>/tree`, `.git` and `.git/objects` are real folders. It refuses
   the clone ("hostile tree") when `.git` is a file or a symlink, when
   `.git/objects/info/alternates` or `http-alternates` exists, when
   `.git/commondir`, `.git/gitdir` or `.git/shallow` exists, or when a
   check cannot be made. This is a way to refuse the obvious cases early. A
   running lead can change the clone right after the check, so the owner
   relies on the sandbox and on step 7, not on this check.
3. **Ask for the sandbox plan.** The template gives the command that runs
   `git-upload-pack` on the clone, and the command that measures the clone's
   object store. With no template, or a template without a `serve` section,
   the fetch stops here. Nothing has run. The fetch gives the owner's git the
   plan's repository path (`serve.repository`) as a `file://` URL. git reads a
   git bundle file itself, as the owner, only when its source is a path to a
   file; for a `file://` URL it starts the sandboxed command, whatever is at the
   path on the host, a bundle that appears later included. As a second layer the
   path is then checked on the host. It is refused ("the template's repository path
   exists on the host") when anything is there: a regular file, a symlink (also
   a dangling one, found without following it), a folder of any kind (a bare
   repository, a mirror, a clone), or a file of another kind. It is also
   refused when its state cannot be told (a permission error, a file where a
   folder should be on the way), so the rule fails closed. Two things pass: a
   path that does not exist on the host, which is a path inside the sandbox
   and the case the template is for, and the lead's own clone path
   (`STATE/leads/<role>/tree`), which is looked at again without following a
   symlink and must be a real folder, which no bundle can be. A clone that is
   by then a symlink, a file or missing is refused as a hostile tree, as step 2
   refuses it. When this check refuses the path nothing has run. The check of
   step 6 can refuse it too, when it appeared or changed in between: then the
   measure of step 4 has run and the staging repository of step 5 was made and
   is removed, and the mirror is as it was.
4. **Measure.** The measure command runs in the sandbox. Its number is the
   lead side's own statement, a first check. More than the source limit is a
   limit error. The owner also measures the mirror: a mirror already at its
   limit stops the fetch.
5. **Staging repository.** A fresh bare repository is made beside the mirror.
   It has the mirror's objects as its only alternate, so git does not fetch
   again what the mirror has. The mirror's refs are noted.
6. **Receive.** The repository path is checked again, right before git starts,
   to keep the window of a path that appears in between small. Git runs as the
   owner, in the staging repository, with the source as a `file://` URL (a `%`
   in the path is written `%25`, so the sandboxed command gets the path as the
   template has it; a path with `@[` in it is the one thing that cannot be
   passed this way, as git changes it in a URL, so the template is refused, see
   [the sandbox template](#the-sandbox-template)). The serving half is the
   sandboxed command, named with git's `--upload-pack` option. Only the
   receiving half runs as the owner. A watchdog stops the fetch when the
   staging repository passes its size limit or its entry limit, and the whole
   fetch has a time limit.
7. **Check what arrived**, in the staging repository, before the mirror is
   touched: the sizes, the number of refs, and every ref. Every ref must be in
   the lead's namespace, have a name this code accepts, and point at a commit.
   A ref that fails refuses the whole fetch. The error gives the count and
   never the names. The staging repository must still be what this code made.
8. **Move, in two parts.** First the objects the mirror lacks are fetched from
   the staging repository by object id, so that no ref is written. Then the
   lead's namespace, and only it, is changed to what the staging repository
   holds, in two compare-and-swap transactions of `git update-ref`: first
   every delete, then every create and update. Two are needed because a lead's
   rename of a branch across a `/` (`a/b` to `a`) cannot be done in one. A
   failure of the second puts back what the first deleted. From this step on
   the fetch is not cancelled by its time limit, nor by an interrupt,
   terminate or hang-up signal, so that refs are not left half moved.
9. **Prove that other namespaces did not change.** The mirror's refs are listed
   again. The move names only the lead's namespace, so it cannot write
   anything else. A ref outside it that holds a tip this fetch staged can only
   be a bug or an attack. That, or an alternates file in the mirror, is an
   error, and the lead's namespace is put back as it was. A ref outside the
   namespace that differs for another reason (an intake or a push by the
   owner while the fetch ran) is only printed as a note.
10. **Clean up.** The staging repository is deleted, also after an error or a
    panic, and the mirror is measured again.

The command prints the four sizes (the lead's object store, the mirror
before, what the fetch added and the mirror after), the duration, each ref
update and any note from step 9. Lead text in it is escaped (see
[How lead text is shown](#how-lead-text-is-shown)).

### The limits

A zero or missing limit means the default. The command has an option for the
first four. Sizes are in bytes and each option must be positive.

| Limit | Option | Default |
| --- | --- | --- |
| Time for the whole fetch | `--timeout` (a duration such as `10m`) | 10 minutes |
| Size of the lead's object store, as the sandbox measures it | `--max-source` | 2 GiB |
| What one fetch adds | `--max-staged` | 1 GiB |
| Size of the mirror | `--max-mirror` | 8 GiB |
| Files and folders in any measure | none | 2 000 000 |
| Branches of one lead | none | 2 000 (never more than 20 000) |

The size of the mirror after the move is a check and not a quota. When the
mirror is over its limit after the move, the refs have already moved. The
command prints the report and exits with status 1.

### The git environment

Every git run by the owner on content a lead wrote goes through the `gitenv`
package. The environment is complete and nothing is inherited from the calling
process. The git executable is an absolute path and `$PATH` is never searched.
No system or global configuration is read, no attributes outside the
repository and no credentials. Hooks, file system monitors, pagers, editors,
askpass programs, credential helpers, external diff programs and submodule
recursion are off. Every transport is refused except the one the call names,
which is `file`. Object checking (fsck) is on for transfers. No option is
accepted before the subcommand. After it, up to the first `--` or
`--end-of-options`, every option must be written `--name=value` or be one of a
short list of flags that take no value. Options that name a program to run are
refused in every form, abbreviated too; the one upload-pack command of the
fetch is set by the package itself, not as an option the caller writes. The
subcommand `log` is refused, because it converts a message from the charset
that a commit's own `encoding` header names and runs the textconv program of a
diff driver for a patch; commits are read as raw objects, as
"How the commits are read" below says. The package does not make git safe in a repository an attacker controls, and does
not confine the process. Owner-side code runs git only on bare repositories
that Ataniq made, with an explicit `--git-dir`. The package comment of
`internal/exchange/gitenv` has the details.

### What a refused fetch and a crash leave

- **A failure before step 8** leaves the refs and the objects of the mirror as
  they were. This includes a refused clone, a missing template, a limit, a
  time-out and a refused ref. The staging repository is deleted. The lock file
  stays; it is an empty file.
- **A move that fails** leaves no ref changed. The objects it brought stay in
  the mirror with no ref that reaches them. They are harmless. The owner's
  garbage collection removes them, and nothing here runs it.
- **A crash** of the owner process is another matter. An interrupt, terminate
  or hang-up signal is not a crash: before step 8 the command cancels like a
  time-out and leaves the mirror as it was, and from step 8 on the signal
  cancels nothing and the fetch runs to its end. An interrupt or a hang-up
  that was ignored when the command started (under `nohup`, for example)
  changes nothing at any step. A kill that cannot be caught or a power loss is
  a crash. The namespace is changed in two git runs, and nothing makes them one
  step. A crash between the two leaves the lead's namespace half changed. The
  next fetch takes the namespace as it finds it and brings it to the lead's
  branches as they are then. It does not repair or notice the half-done state,
  and its report is relative to what it found, so a report can miss changes.
  A crash can also leave a staging folder, which the next fetch removes. A git
  killed in the middle of a transaction can leave a stale `<ref>.lock` file in
  the mirror. Every later move that writes that ref then fails until you
  remove the file by hand.

## The sandbox template

The template is a JSON file that you write. It says which commands run, and
the command trusts it. It is not checked to be a sandbox: the package fills in
the argument lists and does nothing more. You vouch for it. The file must not
be in the state root, which is kept for the host's records and journal and free
of configuration (a lead's sandbox cannot write the host's folders), is read through a safe open (a
symlink is refused) and is at most 64 KiB.

Both sections are optional. A step whose section is absent refuses and runs
nothing. This is the whole format, version 1:

```text
{
  "version": 1,
  "serve":  { "upload_pack", "repository", "measure", "measure_env" },
  "verify": { "prefix", "env", "mirror", "scratch", "home" }
}
```

- `serve.upload_pack` is the argument list that runs `git-upload-pack`
  sandboxed, with no network and the clone read-only. Git appends the
  repository path as one more argument. Git starts this command, through
  `sh`, with the environment of the process that fetches, which may hold
  owner credentials. The plan has no environment for it, so the list itself
  must clear the environment (for example `bwrap --clearenv`, or `env -i`).
- `serve.repository` is the path of the clone as the sandbox sees it. The
  owner's git is given this path as the source of the fetch, as a `file://`
  URL, so it starts `upload_pack` and never reads a git bundle file at the path
  on the host itself. Choose a path that does not exist on the host, such as
  `/work/{project}`, and never one where a sandbox could put a file. The fetch
  also refuses a path that exists there, whatever it is (see step 3 of
  [the fetch](#the-fetch-step-by-step)); a path that does not exist is the
  expected case. A file that appears after the check is not read as a bundle
  either, and keeping every folder on the way to the path out of the reach of
  any sandbox is still the better choice.
  The path must not hold `@[`: git cuts the brackets and what they enclose
  out of the path of a `file://` URL, and no encoding prevents it, so the
  sandbox would be asked for another path. The template is refused when it
  names such a path, before anything runs.
- `serve.measure` and `serve.measure_env` are the command and the
  environment that print the size of the clone's object store. The first
  token of the first output line must be a decimal byte count.
- `verify.prefix` and `verify.env` are the argument list and the environment
  that run an inner command in the verification sandbox. The command appends
  `/bin/sh -c SCRIPT`. The sandbox needs a shell and git.
- `verify.mirror`, `verify.scratch` and `verify.home` are the paths of the
  mirror (read-only), the scratch clone and the home folder as the inner
  command sees them.

Rules for what a string may hold:

- The first element of every argument list is the launcher. It runs as the
  owner. It must be an absolute, clean path written out in full, with no
  placeholder.
- In `serve`, the placeholders are `{role}`, `{project}` and `{tree}`. In
  `verify` they are `{project}`, `{mirror}`, `{scratch}` and `{home}`. Any
  other brace is refused, so a literal brace cannot be written.
- `{role}` and `{project}` stand for a name. A name has no slash and no dot, so
  they may be used inside a longer string.
- `{tree}`, `{mirror}`, `{scratch}` and `{home}` each stand for a root folder
  that the caller vouches for. Each must be a **whole element** of an argument
  list: the element is exactly the placeholder, with nothing before or
  after it. A template can then never name a path below a root or around
  it. A path placeholder is refused in `measure_env`, in `env` and in the
  fields `repository`, `mirror`, `scratch` and `home`. Those fields are paths
  as the sandbox sees them and hold only names and fixed text.
- Unknown fields, a field name that differs in case, a field written twice, a
  version other than 1 and trailing data are refused.

What you vouch for:

- The launcher confines what it says. Nothing here checks it.
- No sandbox can write any folder on the way to the clone, to the mirror or
  to the verification folders, except the content of the clone, the scratch
  folder and the home folder, which sandboxed code writes. The clone is never
  under a folder a lead can write.
- Fixed text in the template can still spell out any host path. Do not name a
  path below a folder a sandbox can write, other than through a whole-element
  placeholder.

The example below uses `bubblewrap` arguments. It is an illustration only. No
one has qualified it, it has not been run against a hostile clone, and the
exact arguments that a host needs (library folders, user mapping, and git's
ownership check inside a user namespace) depend on the host. Do not take it as
a safe default. The paths `/work`, `/work/home` and `/ataniq/mirror` exist
only inside the sandbox.

```json
{
  "version": 1,
  "serve": {
    "upload_pack": [
      "/usr/bin/bwrap", "--unshare-all", "--clearenv", "--die-with-parent",
      "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
      "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
      "--proc", "/proc", "--dev", "/dev",
      "--ro-bind", "{tree}", "/work/{project}",
      "/usr/bin/git-upload-pack"
    ],
    "repository": "/work/{project}",
    "measure": [
      "/usr/bin/bwrap", "--unshare-all", "--clearenv", "--die-with-parent",
      "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
      "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
      "--proc", "/proc", "--dev", "/dev",
      "--ro-bind", "{tree}", "/work/{project}",
      "/usr/bin/du", "-s", "-B1", "/work/{project}/.git/objects"
    ],
    "measure_env": ["PATH=/usr/bin:/bin"]
  },
  "verify": {
    "prefix": [
      "/usr/bin/bwrap", "--unshare-all", "--clearenv", "--die-with-parent",
      "--ro-bind", "/usr", "/usr", "--symlink", "usr/bin", "/bin",
      "--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
      "--proc", "/proc", "--dev", "/dev",
      "--ro-bind", "{mirror}", "/ataniq/mirror/{project}.git",
      "--bind", "{scratch}", "/work/verify",
      "--bind", "{home}", "/work/home",
      "--setenv", "PATH", "/usr/bin:/bin",
      "--setenv", "HOME", "/work/home"
    ],
    "env": ["PATH=/usr/bin:/bin"],
    "mirror": "/ataniq/mirror/{project}.git",
    "scratch": "/work/verify",
    "home": "/work/home"
  }
}
```

The command accepts this file as a template. That shows only that it parses.

## A remote source

A managed lead's clone belongs to the lead's account, and the account that
collects its work cannot see it. The collecting account is the one that the
coordinating lead already works under.
Its fetch is `fetch --remote --policy FILE`.
The two flags go only together; either alone is a usage error. The work moves
through a socket between the two halves of the command, which you do not
type. On the lead's side a unit listens on the socket and, for each
connection, starts `ataniq-intake serve` as the lead's account inside a
bubblewrap view that shows the clone read-only at `/ataniq/clone/PROJECT`. On
the collecting side the template's `serve` section names `ataniq-intake
connect` as the launcher in place of `git-upload-pack`, so your git starts it.
The dev server's template for this is
`qualification/exchange/exchange-intake.json`; it names no `{tree}`.
`connect` checks that root owns the socket's folder and that root listens on
it before it sends the project and the role.

The serving side gives out more than the fetch takes. It advertises every ref of
the tree to the collecting account, also `refs/stash`, the tags and
`refs/remotes`, unless the tree's own git config hides one. The fetch takes only
`refs/heads`. An object whose id is known can be asked for even if no ref
reaches it, such as a commit that was dropped or a file that was staged and
never committed: git allows this under protocol version 2, which `serve` sets,
and no setting of `serve` stops it. It is still only that one repository.

The policy is the project's file of the owner's rules, read only when it and
its folder are owned by root and not writable by their group or others (its
format is in the package comment of `internal/intake/policy`). Before anything runs, `fetch`
refuses ("refused: policy") a policy it cannot read or one for another
project or role, and ("refused: template") a template whose SHA-256 is not
the policy's `template_sha256`, computed over the bytes the template was read
and parsed from. The fetch limits are the policy's; a limit option may lower
one and never raise it, and a higher value is a usage error. A template whose
`serve` section names the lead's clone on this host is refused too: it serves
a local tree, not a remote one. After a fetch the output ends with the
policy's digest.

The other way round holds too. A fetch without `--remote` refuses ("refused:
template") a template whose `serve` section names the lead's clone nowhere:
not as `repository` and not as an element of `upload_pack` or `measure`.
Such a template serves a remote source, and a plain fetch of it would skip
the policy and the screen. This holds also when the state root holds
`leads/ROLE/tree` from an earlier run. The refusal comes after the walk of
step 2 and before anything runs, and the mirror is unchanged.

What `--remote` changes, against [the fetch](#the-fetch-step-by-step):

- **Step 2 is skipped.** The collecting account cannot open the clone and may
  not, since it belongs to another account. `serve` makes the same walk of the
  clone (and refuses a link, a FIFO, a socket or a device below
  `.git/objects`) before it starts git.
- **The measure is the pre-flight.** Step 4 runs `connect --measure` through
  the same socket. The serving side makes every check of its own (its account,
  the socket, the view, the network, the clone, the size and git) and answers
  the size or a refusal with a code. A refusal shows as "refused by the
  serving side: CODE" with exit status 1. Any other failure of the measure
  stays a failure (exit status 3), with its words escaped.
- **What arrives is screened** in the staging repository before it enters the
  mirror (step 7). Every new commit is judged on its own, not only the net
  change of a branch: a link that one commit adds and the next removes is
  still refused. The screen refuses a mode other than a file, an executable
  file, a link or a submodule; a symbolic link; a submodule; an odd path name;
  a path element that is one of the policy's login names; a file over the
  policy's limit; a marker of the policy in a commit, a file, a path or a ref
  name; and more commits or content than its limits. A refusal names kinds
  and counts only, such as "refused by the screen: link 1", and never a path,
  a name or a byte of content. The mirror is unchanged.

Two things follow that the command does not tell you, nor the lead:

- A refusal of the serving side after the measure, while git's stream runs,
  shows only as a failed git fetch, because git's error text is not passed on.
  To see the code, run the template's launcher by hand with `--measure`, for
  example `ataniq-intake connect --socket SOCKET --project PROJECT --role ROLE
  --measure`; it prints the size, or "ataniq-intake connect: refused: CODE".
  On the scratch machine the coordinating lead runs it only as the printed step
  `exchange-check` of
  [the agent kit](../qualification/devlaunch/README.md#the-exchange-units) has
  it. Any other run by hand is the owner's.
- A branch that the screen refuses stays refused, at every fetch, until the
  lead rewrites it. The command does not tell the lead that it was refused.

Give the mirror the commit the lead's tree was cloned from before the first
remote fetch, as the plain `git fetch` of your own repository does in
[the worked example](#a-worked-example). On the scratch machine the coordinating
lead does this, with a plain `git fetch` from its own repository into the
mirror, which is the collecting account's own. The screen counts every commit
that the mirror does not hold yet as new. A first fetch into a mirror without the
project's base therefore judges the whole history of the project as the
lead's, and ends with the kind limit, with no other word.

## The intake, step by step

The steps are `review`, `verify` and `integrate`. `ataniq-intake help` and
`ataniq-intake help SUBCOMMAND` print the exact flags and exit statuses of
each; this guide does not repeat them. The six subcommands of the intake take
`--state` and `--project`. `classify` takes neither: it reads no state root and
no mirror.

### review

`review` shows what a lead branch changes against an upstream branch. Nothing
is checked out: the review reads the change with git plumbing in the mirror,
and writes nothing. The upstream commit must be an ancestor of the lead's tip,
so a branch that cannot be fast-forwarded is refused.

It prints:

- the base and tip commit ids and the **review digest**, a hash over the base,
  the tip, the two ref names, the changed paths with their modes and ids, and
  the flags (kind, path and matching pattern). Under a policy it also covers
  the policy's digest. A change in any of them changes the digest;
- the commits between the base and the tip, newest first;
- the changed paths of the net change, with status and modes;
- with the optional `--records DIR`, the newest three verification records of
  the project for this tip, newest first, each with its outcome, its start
  time, its plan digest and its **gates** (name and command), before the
  sign-off, and a count of the earlier ones that are not shown; or a line that
  says that none is recorded. The newest record decides, as for `integrate`.
  Under a policy, the line of a pass that does not count for it says "not made
  under this policy", and the newest record decides only when no check failed
  (see below);
- the section **Needs your sign-off**: each path that needs its own sign-off,
  with the kind of each flag, its reason and the exact
  `--accept-path-sha256` argument to paste (see [integrate](#integrate)). The
  path is on a line of its own above it.

`--diff` also prints the patch of the net change. The review has limits that
are not options: 5000 commits, 20 000 paths and 16 MiB of patch.

**How the commits are read.** The commits are lead text. When git prints a
message, it converts the text from the charset that the commit's own
`encoding` header names, with a converter the lead chose, in the owner's
process. The review therefore never asks git to print a message. It lists the
commits with `git rev-list`, checks the size of each object with
`git cat-file --batch-check`, reads the raw objects with
`git cat-file --batch` and parses the headers itself:

- The headers are `tree`, the `parent` lines, `author` and `committer`, in that
  order, and then any others. A header that continues on lines starting with a
  space (`gpgsig`, `mergetag`) is one header. A header out of order, without a
  value, not ended by a newline, a second `encoding` header, or an `author` or
  `committer` that is not `Name <address> seconds zone` (the seconds as digits,
  the zone as a sign and four digits) refuses the review: "a commit object is
  malformed", with the commit id.
- Only the `encoding` header is looked at, and only to refuse. A value of
  `UTF-8` or `utf8`, in any case, is UTF-8; any other value, a charset git
  knows (`ISO-8859-1`, `SHIFT_JIS`) or not, and an empty one, refuses the
  review: "a commit declares an encoding other than UTF-8", with the commit id
  and the value escaped. Nothing is converted and nothing of that commit is
  shown. The lead has to commit the branch again in UTF-8. Refusing was chosen
  over showing such a commit as raw bytes: a commit that the owner cannot read
  is not one to sign off, and a refusal adds no code that handles a charset.
- The names, the addresses and the subject are the stored bytes. A message
  with bytes that are not UTF-8 and no encoding header is not refused; it is
  shown escaped, as any lead text (see
  [How lead text is shown](#how-lead-text-is-shown)). The subject is what
  `git log --format=%s` prints: the first paragraph, its lines joined by single
  spaces, white space at the end of each line dropped, and a NUL byte ending the
  message.
- Each header with its continuation lines, a name, and the subject may be at
  most 32 KiB, a whole commit object at most 64 KiB, and all the commits
  together at most 8 KiB for each commit plus one commit object of 64 KiB.
  More is a limit error, with the commit id; an object over its size limit is
  not read. Of the message only the subject is kept. A header of many
  continuation lines is parsed in time linear in its size, and the time limit
  of the call and the caller's context are checked between the commits that
  are parsed, so a branch of such commits is refused when the time is used up.

**Under a policy.** `review --policy FILE` reviews the change under the
project's intake policy, the file that root owns (see
[policy mode](#policy-mode-and-the-merge-listing)). A policy that cannot be read, or is for
another project or role, is refused ("refused: policy"). The execution-config
rules are then the policy's, the built-in ones and its `owner_first` patterns,
so `--path-rule` does not go with it. A changed path that is not on the
policy's `ordinary` list is flagged, and so are an executable file and an odd
path. After "Needs your sign-off", and before the patch of `--diff`, the review
prints the policy's digest and a verdict: `Verdict: ordinary`, or
`Verdict: needs-owner:` and each reason that applies, with its count. The exit
status is 0 in both cases. The reasons, in the order they are printed:

| Reason | What it counts |
| --- | --- |
| `flagged` | The flags of the review, of any kind. |
| `binary` | The changed files that are binary. |
| `too-large` | The bounds of the policy's small change that are passed: commits, paths, bytes of patch, and bytes of the largest new file. A change too large to measure passes the bound it was measured for. So does one whose measurement was stopped by its time limit, so running the command again can change the verdict. |
| `target` | 1 when the policy does not allow the upstream branch as a target. |
| `gates` | 1 when the pass ran other gates than the policy's. |
| `no-pass` | 1 when the newest verification of the tip is not a clean pass made under this very policy, or when a check of the policy failed on the files of the tip (see below). Without `--records` the review sees no pass, and this reason is always there. |

**A failed check.** With `--records`, the review asks the records for a check
of the policy that failed on the files of the tip, on this commit or on another
with the same tree, and that is final (see [verify](#verify)). When there is
one, the verdict has no pass, whatever the newest record says, and the review
prints one line of its own, in the first column, before the line `Verdict:`:
`Failed check: commit HEX at TIME; final for this tree under this policy`. HEX
is the commit of the failed run and TIME its start. The newest of the records
shown is then not the one that decides. The reason is `no-pass`, and the six
reasons are the same. Without `--records` the review sees neither a pass nor a
failure.

A path can carry several flags. These are the kinds:

| Kind | Why it exists |
| --- | --- |
| `exec-config` | The path is in the execution-config set (see [the next section](#the-execution-config-set)). Code at that path can run as the owner when the tree is next used without a sandbox. Under a policy also: the path is not on the policy's `ordinary` list, or the entry is, or was, an executable file. |
| `symlink` | The entry is, or was, a symbolic link. A link can make a checkout reach an execution-config path through another name. |
| `submodule` | The entry is, or was, a submodule. A submodule fetches and runs other code. |
| `aliased` | A symbolic link whose own path is execution config stands for a folder, and this path lies in that folder. A link that points out of the repository, at an absolute path, or through too long a chain of links, is flagged on its own path. |
| `history-only` | The path is execution config, a link or a submodule, or lies in a folder that a link stands for, in the change of some commit of the branch, and the net change does not show it: it was added and removed again, or changed and changed back, or it was a link or a submodule in a commit and is neither at the tip. It still enters upstream history, so it needs a sign-off too. Under a policy also a path that is not on the `ordinary` list, or an executable file, that only a commit of the branch shows. Under a policy, and in the review of a merge the host built, also a path with an odd name (see `odd-path`) that only a commit shows. The review under a policy prints `an odd path` and why in the reason; the owner channel's card lists the path as `history-only` and says that it was flagged in a commit of the branch. |
| `odd-path` | The matcher cannot be trusted with the path: it holds bytes that are not UTF-8, a control or format character, a colon, a `~` followed by a digit, or it is not in Unicode normalization form C, so another file system could read it as a different name. The review of a merge the host built flags it (see [merge mode](#merge-mode-of-verification)), and so does a review under a policy, of a lead branch too. The review of a lead branch without a policy does not. |

### verify

`verify` runs gates on the tip of a lead branch. Each `--gate NAME=COMMAND`
runs as `/bin/sh -c COMMAND`. The gates run in order, and the first failure
ends the run.

- **Where.** In the verification sandbox of your template, never as you and
  never in your checkout. The command makes two new folders in `--work`, a
  scratch folder and a home folder, and removes both afterwards, also when an
  interrupt, terminate or hang-up signal stops the run. The sandbox makes a
  scratch clone from the mirror, fetches the tip into it (no tags, no
  hardlinks, no alternates), checks that it is exactly the reviewed tip,
  checks it out detached and runs each gate from the root of the tree. The
  home folder is empty: there is no provider login and no lead credential.
- **Limits.** 30 minutes (`--timeout`) and 4 MiB of output. A gate that ends
  with an output over the cap, or past the time, stops the run and the run is
  not a pass.
- **What a pass means.** The gates ran inside the sandbox on the tip's tree,
  and each exited 0 within the limits. The tip's own build files decide what a
  gate does. A pass is evidence for the reviewer. It is not proof that the
  code is correct, safe or free of hostile behaviour. A line
  `ataniq-verify: gate NAME` in the output can be imitated by a gate and
  proves nothing.
- **Under a policy.** `verify --policy FILE` runs exactly the gates of the
  project's policy, in its order, so `--gate` does not go with it. The template
  must be the one whose SHA-256 the policy names: another one is refused
  ("refused: template") before anything runs. The output has the policy's
  digest after the line of the gates, and the record holds it. It says which
  policy the command was given; a run made without `--policy`, with the same
  gates, has none and does not count under the policy.
- **A failed check is final.** Under a policy, a run that ends by itself with a
  status other than 0, after a gate has begun, is final for the files it ran
  on. The record then also holds the tree of the tip, the id of its files,
  whatever the commit's message, author, date and parents are. A later
  `verify --policy` of that tip, or of another commit with the same tree, is
  refused before anything starts: `refused: check-failed-final:`, the commit
  and the start time of the failed run, and status 1. The command makes no
  scratch folder, runs nothing and writes no record. A change to the files has
  another tree and is checked on its own. Before it looks, the command reads
  every verification record of the records folder, also those of other tips:
  one that cannot be read stops it with exit status 3 before anything runs. A
  failed run prints one more line of the command's own, `Final: this failure is
  final for this tree under this policy; it is not repeated`, which it takes
  from the record it stored. The line comes right after `Outcome: fail` and
  before the exit status, the duration, the stored line and the output tail; it
  does not end the output. Without `--policy` nothing of this applies: the record holds no tree,
  and a failure may be run again as before. What gives no verdict is not final
  and may be repeated: a run that was stopped (the time limit, the output limit
  or an error), a run that ended before its first gate (no line
  `ataniq-verify: gate NAME` in its output), and a pass whose output was cut.
  A gate that hangs or floods therefore gives no verdict. The limits of this
  are in [policy mode](#policy-mode-and-the-merge-listing).
- **`--tip ID`.** Optional, with a policy and without one. It is the full
  commit id that the caller means to check, 40 or 64 lower-case hexadecimal
  digits; any other form is a usage error. When the lead branch is at another
  commit the command refuses with `refused: tip-moved: the branch is at ID`
  and status 1, before anything starts. A caller that decided on a commit, and
  must not check another that the branch has moved to, gives it. The check of
  the tip in the script of the run (status 90) stays.
- **The records.** The result is written to the records folder as a JSON file
  named `<UTC time>-verification-<id>.json`. It holds the project, the lead ref,
  the tip, the gates, the digest of the plan, the digest of the policy when
  there was one and then also the tree of the tip and whether a gate began, the
  outcome and the hash and length of the output. The raw output, if there was
  any, is written beside it with the suffix `.out`. Nothing ever overwrites or deletes a record. The
  command prints the outcome and the last 40 lines of the output, escaped. A
  failed run is recorded too: the newest record decides, so a later failure
  withdraws an earlier pass. Under a policy the newest record decides only when
  no check failed on these files (see above).

The exit status is 0 only for a pass. A pass whose record was stored but could
not be synced to disk is still a pass: the command exits 0 and warns on
standard error.

#### Merge mode of verification

Merge mode is the mode of the intake's review as well as of its verification: the owner channel (tagged build only, not qualified) reviews a merge the host built, with the flag kind `odd-path` and a fuller summary, and verifies it.
The package `internal/intake/verify` and the records store also verify a merge
that the host built, which sits under a pin in `refs/ataniq/pending/`. No
command offers this mode: the host adapter of the owner channel (package
`internal/approval/hostadapter`, tagged build only) calls it for each merge it
builds, with the pin, the merge and the target's tip it was built on, and counts
the records of this mode by the rules below before it moves a target. It differs
from the verification of a lead branch in these ways:

- **The request.** `Merge` is set, `TipRef` is the pin (a name under
  `refs/ataniq/pending/` only) and `Base` is the target's tip the merge was
  built against. A pin is refused in lead mode, a lead ref in merge mode, a
  base in lead mode, and merge mode without a full-length base.
- **The script.** It fetches the pin by its exact name, checks that it is
  exactly the merge that was reviewed, and then checks that this commit has
  exactly two parents and that the first is the base. Any other shape (one
  parent, three, none, the parents the other way round, another first parent)
  ends the run with status 93 before any gate runs. The run is not a pass.
- **The record.** A record of merge mode holds `"merge": true` and the `"base"`
  next to the pin, as `tip_ref`, and the merge, as `tip`. A record of a lead
  branch has neither key and is written and read as before; the store refuses
  a pin in a lead-mode result and a lead ref in a merge-mode one.
- **The evidence.** `integrate` of a merge counts only merge-mode records of
  its project whose merge is the tip being integrated and whose base is the
  target's tip the review was made against. A record of a lead branch for the
  same commit id, and a merge record made against another base, are not
  evidence and do not withdraw a pass either. Among the records that count, the
  newest decides, as for a lead branch: a later failed run withdraws an earlier
  pass. `integrate` of a lead branch ignores merge-mode records in the same
  way.

### integrate

`integrate` moves the upstream branch to the lead's tip. You sign off by
typing arguments:

- `--tip` and `--digest`, as `review` printed them. They bind the sign-off to
  the review you saw.
- `--accept-change`, which accepts the change as a whole.
- each path under "Needs your sign-off", by the `--accept-path-sha256 HEX` that
  `review` printed below it. You can also type a path yourself with
  `--accept-path` and its escaped text.
- the same `--path-rule` list you gave to `review`. The digest covers the
  flags, not the list: a list that flags a different set of paths changes the
  digest, and `integrate` refuses; a rule that flags nothing in this change
  goes unnoticed.

**A path by its digest.** `--accept-path-sha256 HEX` accepts one flagged path
by its digest: the SHA-256 of the raw bytes of the path, as 64 lower-case hex
digits. It has no prefix and no domain string. Give it once for each path,
alone or together with `--accept-path`. A path that both name counts once. A
value that is not 64 lower-case hex digits is a usage error, and so is
`--ordinary` with it.

To check a digest by hand, run `printf %s 'PATH' | sha256sum`. Type the path
yourself inside single quotes and never paste it: a path is lead text, and
pasted into a shell line it would run as the lead chose. Use the check only for
a path that `review` shows without a backslash and that holds no single quote.
The escaped text of another path is not its raw bytes, and gives another
digest.

The reason for the digest is that nothing a lead wrote should stand on a line
that you paste. A path is lead text. Escaping and quoting leave printable ASCII
as it is, so a quoted path on the line to paste would still be text that the
lead chose. `review` prints the escaped path on a line of its own, under a
heading that carries the label, and below it the line to paste, which holds
only bytes that the command made: `--accept-path-sha256` and the digest. The
path is not in that line on purpose. You still have to read the path above it,
because the digest is the path's name and says nothing about what the path is.
It is a digest and not a number in the list: a number typed from an older
listing, with a new tip and digest, could sign another path, and the digest
names the path itself. It is the whole digest, because a lead chooses its paths
and could search for two with the same short prefix.

Every blank in a path is shown as `\x20`, in the line of the path and in the
refusals that name it, and in the paths and link targets inside the reasons of
the flags. A path then cannot end in blanks that nobody sees, and a row of a
long path that the terminal wraps cannot look like a line of the command.
`--accept-path` reads `\x20` as a blank, so it still takes the text as printed.

The promise holds for the line that starts with "to accept it, add:". The
terminal wraps long lines, and a wrapped row belongs to the line above it.
Commit messages and other lead text elsewhere in the output can hold any words.
Copy only from the section "Needs your sign-off", and only the flag and its 64
hex digits.

The digest names the path and not the change. What binds the sign-off to the
change is `--digest`, as before. For that reason the command makes the review
itself first, from the same request that it gives the integration, and looks
the digests up among the flagged paths of that review. If its tip or digest is
not the one you signed, it refuses as in step 2 (a review that moved), and
the integration is not called: the digests would be looked up in another
review than the one you signed. A lead branch that is at the upstream branch
already goes on, and the integration says so. A digest that no flagged path of
this review has is refused, with status 1 and the words "refused: no flagged
path of this review has the digest HEX". The refusal names no path, because
there is none. The integration then reviews again and checks the tip, the
digest and the sign-off, as in steps 1 to 3.

The command then does these things, in this order, and stops at the first that
fails:

1. It reviews again, with the refs as they are now. A tip that does not
   contain the upstream branch, or a missing upstream branch, stops here. The
   command never creates a branch. A lead branch that is already at the
   upstream branch is refused: there is nothing to integrate.
2. The fresh review's tip and digest must be the ones you signed. If either
   moved, it refuses and names the old and new commit ids.
3. The sign-off must be complete: the change accepted, every flagged path
   accepted, and no accepted path that is not flagged. It lists everything
   wrong at once. For a path that is not accepted it names the path, escaped,
   at the end of its own line, and on the next line the argument to add. A path
   that was accepted and is not flagged is named and has no argument: take it
   out of what you typed.
4. Under a policy, no check may have failed on the files of the tip (see
   below). The newest verification record for this project and this tip must
   be a clean pass. A pass whose output was cut, or that was stopped, is not clean.
   Any pass for this tip counts, whatever gates it ran: the command does not
   compare the record's gates with anything. (Under a policy it does: see
   below.) `review --records` shows the
   gates of the records before you sign off, and `integrate` prints the gates
   of the pass it used after the move. Read them; the command cannot judge
   them. With `--verifications DIR --verifications-owner UID` the records are
   those of another account (see [the shared records](#the-shared-records)).
5. The upstream branch moves to the tip with one compare-and-swap of
   `git update-ref` in the mirror, expecting the branch to be at the base the
   review saw. It is fast-forward only. The command never deletes a ref, never
   forces, and writes no ref but the target.
6. An intake record is written to the folder of `--records`, with the digest,
   the signed paths and the verification record that allowed the move.

**Under a policy.** `integrate --policy FILE` has two forms. Both take the
policy that `review` and `verify` were given, and `--path-rule` does not go
with it. Before the mirror and the records are opened, both refuse a target
that the policy does not allow ("refused: target"). The review of step 1 is the
review under the policy, so the digest of a review made without it, or under
another one, is refused in step 2. In step 4 the newest verification record
must be a pass with the policy's gates that was made under this very policy: a
later run without the policy takes the place of an earlier pass under it.

In step 4 a failed check comes first. When a check of the policy failed on the
files of the tip, on this commit or on another with the same tree, whatever
record came after it, both forms refuse with
`refused: check-failed-final:`, the commit and the start time of the failed run,
and "nothing was moved", and exit with status 1. That check is final
(see [verify](#verify)), so the advice is that the lead has to commit a change
to the files, and not to run `verify` again. The ordinary form looks for it
before it computes its verdict: `needs-owner: no-pass` would send the reader
to the owner's form, which refuses it too. In the owner's form the library
refuses and the command prints the same words.

- **The owner's form**, `--policy FILE` alone, wants the sign-off of step 3,
  each flagged path accepted by `--accept-path-sha256` or `--accept-path`. The
  size of the change does not matter.
- **The ordinary form**, `--policy FILE --ordinary`, takes only a change that
  the policy's verdict calls ordinary (see [review](#review)). Any other change
  is refused with the reasons, such as "refused: needs-owner: flagged 1,
  too-large 1; nothing was moved". There is no path to accept, so
  `--accept-path` and `--accept-path-sha256` do not go with it.
  `--accept-change` is still needed, and a tip or digest that is not the
  reviewed one is refused before the verdict.

The intake record holds the form (`ordinary` or `owner`) and the policy's
digest, and the command prints both after the review digest.

If the branch moved and the record cannot be written, the command says so and
prints the record: keep that output.

If the update of the branch ends unclearly (a time-out, a signal or a kill of
git), the command reads the branch again. When it finds the branch at the tip,
it writes the record, prints it and exits 0 with a warning; do not run it
again. A record that was written but could not be synced to disk is the same:
exit 0 with a warning. When the command cannot read the branch, it says that
the outcome is unknown and exits with status 3, and the branch may have moved
without an intake record (see the limits below). `ataniq-intake help` lists
the exit statuses.

State plainly what this does and does not do:

- **Your working checkout is never touched.** The command writes no checkout,
  merge, pull, reset or push. It moves a branch in the bare mirror. Your
  checkout gets the commits later, by your own `git fetch` from the mirror.
- **After the sign-off the code runs as you,** as any merged code does. The
  review is the boundary. What you sign is what enters the history.

## The execution-config set

A path is in the set when one rule matches it. The set has three built-in
lists and any additions you give. Each rule has a short reason that `review`
prints. The lists come from `internal/intake/execconfig`.

**Design** rules, which the design requires:

| Pattern | Reason |
| --- | --- |
| `.claude/` | agent settings and hooks |
| `.codex/` | agent settings and hooks |
| `.mcp.json` | MCP servers start as programs |
| `.envrc` | runs on direnv allow |
| `.vscode/` | editor tasks and settings run programs |
| `.idea/` | editor run configurations run programs |
| `.githooks/` | git hooks run on git commands |
| `Makefile` | build entry point |
| `scripts/` | scripts the build and the tools run |
| `.gitattributes` | git filters and drivers run programs |
| `.gitmodules` | submodules fetch and run other code |
| `go.mod` | selects the Go toolchain and dependencies |

**Feature scope** rules, added by the lead-mirror feature:

| Pattern | Reason |
| --- | --- |
| `.git` | git config and hooks run programs |
| `.husky/` | git hooks run on git commands |
| `.pre-commit-config.yaml` | git hooks run on git commands |
| `lefthook.yml` | git hooks run on git commands |
| `.agents/` | agent settings and skills |
| `.github/` | CI workflows and actions |
| `.gitlab-ci.yml` | CI pipeline |
| `.circleci/` | CI pipeline |
| `.woodpecker/` | CI pipeline |
| `.woodpecker.yml` | CI pipeline |
| `Jenkinsfile` | CI pipeline |

**Added relatives**, close relatives of the two lists above:

| Pattern | Reason |
| --- | --- |
| `.cursor/` | agent settings and rules |
| `.gemini/` | agent settings and hooks |
| `.aider.conf.yml` | agent settings |
| `CLAUDE.md` | agent instructions |
| `CLAUDE.local.md` | agent instructions |
| `AGENTS.md` | agent instructions |
| `AGENTS.override.md` | agent instructions |
| `GEMINI.md` | agent instructions |
| `.cursorrules` | agent instructions |
| `GNUmakefile` | build entry point |
| `*.mk` | included by make |
| `Justfile` | task entry point |
| `Taskfile.yml` | task entry point |
| `Taskfile.yaml` | task entry point |
| `magefile.go` | task entry point |
| `lefthook.yaml` | git hooks run on git commands |
| `go.work` | selects Go modules and toolchain |
| `go.sum` | selects dependency contents |
| `go.work.sum` | selects dependency contents |
| `.go-version` | selects the Go toolchain |
| `.tool-versions` | selects tool versions |
| `.mise.toml` | selects tools and runs tasks |
| `mise.toml` | selects tools and runs tasks |
| `.npmrc` | package manager settings and scripts |
| `package.json` | package scripts and dependencies |
| `.devcontainer/` | container setup commands |
| `.devcontainer.json` | container setup commands |
| `devcontainer.json` | container setup commands |
| `Dockerfile` | container build commands |
| `.env` | environment of every command |
| `.env.*` | environment of every command |

### Project additions

`--path-rule PATTERN` adds a pattern to the set, after the built-in ones. It
may be given more than once, up to 256 times. Its reason is "project
addition". Give the same list to `review` and to `integrate`.

The syntax is the same as for the built-in rules. A pattern is split at `/`
into elements.

- `name` matches any path that has an element `name`, at any depth, the last
  element included. A tracked file can become a folder and the reverse, so
  both are matched.
- `name/` matches the same paths as `name`. The matcher sees no file modes, so
  a folder rule cannot ask for a folder. The trailing `/` is for the reader.
  `scripts/` therefore also matches a file named `scripts`.
- A leading `/` anchors the pattern at the root of the repository.
- `*` matches any run of bytes inside one element, and `?` matches one
  character inside one element. Nothing else is special. Brackets and
  backslashes are refused.
- A pattern with several elements, such as `a/b`, matches a run of consecutive
  path elements.
- An element must not end in a dot or a space, and a pattern may not hold an
  empty element, `.` or `..`. A pattern is at most 255 bytes.

Matching ignores ASCII case: only `A` to `Z` fold. `makefile` matches the rule
`Makefile`. An element is also tried without its trailing dots and spaces, so
`.claude.` matches `.claude`. Other folding, such as Unicode normalisation and
other file system short names, is not done, except that the element `git~1`
also matches as `.git`.

A symbolic link is matched by its own name only. A link named `cfg` that points
at `.claude` does not match a rule. That is why the review flags symbolic links
and what they alias.

## How lead text is shown

Everything a lead wrote is hostile: ref names, paths, commit subjects, author
names, symlink targets, diff content and the output of gates. The command
shows it only through the `leadtext` package.

- **Escaping.** Printable ASCII passes, except the backslash, which is shown
  as two. Newline, return and tab are `\n`, `\r` and `\t`. Other control
  bytes and bytes that are not UTF-8 are `\xNN`. Invisible and dangerous
  characters become `\u{HEX}`: bidirectional controls, zero-width characters,
  variation selectors, line and paragraph separators, the braille blank,
  private use and unassigned code points. The escaping can be undone. For
  `--branch`, `--target` and `--accept-path`, you type a name as printed, and
  the command unescapes it, so a name with odd bytes can be named exactly. The
  line that `review` prints for a path to accept is not like that: it holds the
  flag `--accept-path-sha256` and a digest that the command made, and no text
  of the lead.
- **Bytes that are not UTF-8.** A commit message, name or path that is not
  valid UTF-8 is shown escaped and never crashes the command. A commit that
  declares an encoding other than UTF-8 is not shown at all: the review is
  refused (see [review](#review)).
- **Layout.** A line that starts in the first column is the command's own.
  Lead text is on indented lines, under a heading that carries the label
  `unverified lead data`. The output of a gate is shown on lines that start
  with a bar after the indent.
- **The label.** Keep it near the text. Escaped text is still the lead's text:
  a lead can write a sentence that reads as an instruction or a status.

What is not handled: look-alike letters (homoglyphs). Two names that differ
only by look-alike letters stay possible. A tool that compares names must
compare bytes, not the escaped text.

## A worked example

This is a toy: one project, one lead and one small change. The output below was
produced by the command built from this branch. To run it without a real
sandbox, the template used a stand-in launcher that confines nothing, and the
`STATE` and other paths are shortened to the names used in this guide. Never
use a launcher like that for a real lead.

Create the mirror. Then put the upstream branch `develop` in it. Here that is
a fetch of your own repository into the mirror, which is a write by the mirror's
owner:

```text
$ ataniq-intake init --state /srv/ataniq-state --project myproject
Created the exchange mirror of project myproject.
Mirror: /srv/ataniq-state/mirrors/myproject.git
Next: fetch a lead's branches into it with 'ataniq-intake fetch'.
$ git --git-dir=/srv/ataniq-state/mirrors/myproject.git fetch /path/to/my/repo develop:refs/heads/develop
```

The lead `coder` has made a commit on a branch `feature` in its clone at
`/srv/ataniq-state/leads/coder/tree`. It changed `Makefile` and added
`docs/notes.md`. Its commit subject holds a terminal escape sequence. Fetch it:

```text
$ ataniq-intake fetch --state /srv/ataniq-state --project myproject --role coder --sandbox /srv/ataniq-sandbox.json
Fetched the branches of the lead "coder" into the mirror.
Lead object store (the lead's own statement): 32768 bytes
Mirror before: 36864 bytes
Added by this fetch: 32768 bytes
Mirror after: 57344 bytes
Duration: 46ms
Ref updates (unverified lead data):
  created refs/leads/coder/heads/feature 30205c7864875913553896f203f0900b33718534
```

Review it. With `--records` the review also says what verification the tip
has; here there is none yet:

```text
$ ataniq-intake review --state /srv/ataniq-state --project myproject --role coder --branch feature --target develop \
    --records /srv/ataniq-records
Review of a lead branch against an upstream branch
Branches (unverified lead data):
  lead branch: coder/feature
  upstream branch: develop
Base: 737e1bd27db924f3bce4a7c054c43ab9b53c6431
Tip: 30205c7864875913553896f203f0900b33718534
Digest: ea76d76545258473b87fe4c472a8a6dbc3a8b5b714e901f98800c13ef4cacbbe
Commits, newest first (unverified lead data):
  30205c7864875913553896f203f0900b33718534  2026-11-17T15:39:05Z  Owner <owner@example.org>  add notes\x1b[31m and a build step
Changed paths: status, old mode, new mode, path (unverified lead data):
  M  100644  100644  Makefile
  A  000000  100644  docs/notes.md
Verification: no verification recorded for this tip
Needs your sign-off (unverified lead data):
  path: Makefile
    exec-config: build entry point
    to accept it, add: --accept-path-sha256 76ed074a9305c04054cdebb9e9aad2d818052b07091de1f20cad0bbac34ffb52
To sign off the change as a whole, add: --accept-change
To integrate, give integrate this tip and this digest: --tip 30205c78... --digest ea76d765...
```

(The last line is shortened here. The command prints the full ids.) Only
`Makefile` needs its own sign-off. The escape sequence in the subject is shown
as `\x1b[31m`, and nothing reached the terminal.

Run a gate. The gate quotes its command, because it is passed as one argument:

```text
$ ataniq-intake verify --state /srv/ataniq-state --project myproject --role coder --branch feature \
    --gate check='test -f docs/notes.md && make' --sandbox /srv/ataniq-sandbox.json \
    --records /srv/ataniq-records --work /srv/ataniq-work
Verification of a lead branch
Branch (unverified lead data):
  coder/feature
Tip: 30205c7864875913553896f203f0900b33718534
Gates: 1, plan digest 505d2fcf3018c152a40f1342611bee07e1cee200d76afa8ef1f43ee293d6e7b6
Outcome: pass
Exit status: 0
Duration: 33ms
Stored: a verification record for the tip, output 58 bytes, sha256 a0c1fbd3...
Output tail (unverified lead data):
  | ataniq-verify: gate check
  | echo build
  | build
  | echo more
  | more
```

Integrate without the path sign-off. The command refuses, moves nothing, and
says what to add:

```text
$ ataniq-intake integrate ... --accept-change
ataniq-intake integrate: refused: the sign-off is incomplete. Nothing was moved.
  - a flagged path is not accepted (exec-config): Makefile
      add --accept-path-sha256 76ed074a9305c04054cdebb9e9aad2d818052b07091de1f20cad0bbac34ffb52
Paths above are unverified lead data, shown escaped.
```

The exit status is 1. Paste the argument that it printed for the path:

```text
$ ataniq-intake integrate --state /srv/ataniq-state --project myproject --role coder --branch feature \
    --target develop --tip 30205c78... --digest ea76d765... \
    --accept-change --accept-path-sha256 76ed074a9305c04054cdebb9e9aad2d818052b07091de1f20cad0bbac34ffb52 \
    --records /srv/ataniq-records
Integrated: the upstream branch moved, fast-forward only.
Branches (unverified lead data):
  upstream branch: develop
  lead branch: coder/feature
Old: 737e1bd27db924f3bce4a7c054c43ab9b53c6431
New: 30205c7864875913553896f203f0900b33718534
Record: intake of 2026-11-17T15:39:21Z, 1 commits, 2 changed paths, 1 signed paths
Review digest: ea76d76545258473b87fe4c472a8a6dbc3a8b5b714e901f98800c13ef4cacbbe
Verification: a pass of 2026-11-17T15:39:20Z, plan digest 505d2fcf..., output sha256 a0c1fbd3...
Gates that the pass stands for (your records, shown escaped):
  gate check: test -f docs/notes.md && make
Signed paths (unverified lead data):
  Makefile
Your working checkout was not touched. It gets the commits with its own fetch from the mirror at /srv/ataniq-state/mirrors/myproject.git.
```

Reviewing again with `--records` now shows the pass and its gate:

```text
Verification of this tip (your records, shown escaped):
  pass of 2026-11-17T15:39:20Z, plan digest 505d2fcf..., the newest, which decides
    gate check: test -f docs/notes.md && make
```

A second `integrate` with the same arguments moves nothing and exits with
status 1: "nothing to integrate: the lead branch coder/feature is at the
upstream branch develop already".

In the `integrate` lines above, `30205c78...` and the other shortened values
stand for the full ids and digests, which the command requires in full. Your
own checkout then gets the commit with its own fetch from the mirror.

The records folder now holds a verification record, its `.out` file and an
intake record.

## Policy mode and the merge listing

A policy is one file for each project and lead role. It says which changes are
ordinary and which come to the owner first. `fetch --remote`, `review`,
`verify` and `integrate` take it with `--policy FILE`. Root owns the file and
its folder, and neither may be writable by their group or others; these four
refuse any other file. Its format is in the package comment of
`internal/intake/policy`. A policy is named by its digest, the SHA-256 of its
bytes. The review digest covers it, and the verification record and the intake
record hold it.

- **An allow list.** A path is the owner's unless it is on the policy's
  `ordinary` list. A pattern of the list is anchored at the root of the
  repository and matches a whole path. The execution-config rules, with the
  policy's `owner_first` patterns, flag a path also when it is on the list.
- **The targets.** A target is a branch name of one or more elements separated
  by `/`, each of the letters `a` to `z`, digits and dashes, at most 200 bytes in
  all. A pattern of the policy's `targets` must match it: `NAME` exactly, or
  `NAME/*` with exactly one more element, so `accepted/*` matches
  `accepted/one`, and neither `accepted/a/b` nor `accepted`. `develop`,
  `master`, `main` and every branch below `release/` or `hotfix/` are refused
  whatever the policy says. A merge into those is never an intake under a
  policy.
- **The accepted line.** `accepted/TOPIC` is the line of the reviewed commits
  of one topic. Its first commit is put there by a plain `git fetch` of your own
  repository into the mirror, as in [the worked example](#a-worked-example),
  with `refs/heads/accepted/TOPIC` as the destination. After that only
  `integrate` moves it. The coordinating lead's own commits go on its feature
  branch, never on the accepted line.
- **The two forms of `integrate`** are described [above](#integrate).
- **A failed check is final** for the files it ran on, under the policy it ran
  under ([verify](#verify) says what counts). `verify` does not repeat it,
  [review](#review) shows it and gives the verdict no pass, and both forms of
  `integrate` refuse it. Its limits:
  - A gate that hangs or floods gives no verdict, and the run can be repeated.
  - A gate that fails because of the machine, such as a full disk or a kill
    for memory, is final like any other failure. The ways on are a change to
    the files or a new policy file.
  - A gate that reads the pipe of its own output back before the host does can
    take away the line that says it began. Its failure then counts as a run
    that ended before its first gate, and can be repeated.
  - A failure whose record could not be written is not remembered.
  - A new policy file, also one with the same gates, has another digest and
    starts anew.
  - The records folder is where the failure is remembered. A folder that was
    moved or emptied forgets it, and so does the use of another one.
  - The records belong to the account that runs the command, or to the one that
    it names, so this is a rule that keeps a slip or a retry from passing a
    failed tree. It is no fence against the account that owns the records.

What the forms do not do: the command cannot tell who typed it, and the mirror
and the intake records belong to the account that runs it. That account can name
the owner's form, move a branch without the command, write a record, or name
another folder of checks. The ordinary form keeps an agent from integrating an
owner-first change by a slip or by being misled. It is not a fence against an
agent that means to pass it.
The fence is the merge listing below, read before a merge into `develop`, and
the owner's own merge.

### The merge listing

`classify --policy FILE` lists the changed paths of a merge that come to the
owner, whatever the intakes before it said. It reads the change from standard
input, as the raw records that git writes and the review itself reads. `BASE` is
the branch the merge goes to and `TIP` is what is merged. Run this as a script,
because `exit` ends the shell:

```sh
B=$(git --no-replace-objects rev-parse --verify 'BASE^{commit}') || exit 3
T=$(git --no-replace-objects rev-parse --verify 'TIP^{commit}') || exit 3
M=$(git --no-replace-objects merge-base "$B" "$T") || exit 3
git --no-replace-objects diff-tree -r -z --raw --no-renames --no-ext-diff \
  --no-textconv --ignore-submodules=none --full-index \
  --end-of-options "$M" "$T" > FILE.raw || exit 3
ataniq-intake classify --policy FILE < FILE.raw
```

- **Ids, not names.** The first two commands turn the names into full commit
  ids, `$B` and `$T`, and the others use only those. Merge exactly the commit
  `$T`: the name `TIP` can move after the listing. Keep both ids with the
  listing, so that it says what it was made of.
- **A failure of git is handled on its own.** Each git command ends the script
  with status 3 when it fails. `git merge-base` ends with status 1 when there is
  no common ancestor, and that must not pass for the status 1 of `classify`.
- **The words of `git diff-tree`** are the review's own. A checkout can hold what
  the bare mirror does not: `--ignore-submodules=none` lists a changed submodule
  that a `.gitmodules` or the configuration says to ignore, and
  `--no-replace-objects` reads the real objects where a replacement is set.
- **Never the porcelain `git diff --raw`**: it follows the setting
  `diff.renames` and shortens the ids, and `classify` refuses its records.
- **A file, and no pipe**: `sh` keeps only the last status of a pipe, so a
  listing that git cut short could pass for a whole one.

What `classify` does with it:

- **The policy.** A merge gate gives `classify` the tracked policy file as it is
  at `develop`, never the feature's own copy, which the feature may have
  changed. `classify` does not check that root owns it.
- **The rule** is the review's: each entry is judged as `review` judges it under
  the same policy, one at a time.
- **The output.** The first line is the policy's digest. Then comes one line
  for each path that is not ordinary by itself: its flags, each with its
  reason, a colon and the escaped path, which is the last thing on the line.
  The last line counts what was listed, for example "Listed: 2 of 5 changed
  paths".
- **With `--records DIR`** it also reads the intake records of the policy's
  project. Below a listed path it names each intake that signed that very path,
  with its time, tip and form. A second section lists each intake that was made
  under another policy, or under none.
- **The status**, of `classify` alone and not of the git commands before it.
  0: nothing is listed. 1: something is, so read the listing.
  2: an error in the arguments. 3: everything else, with nothing on standard
  output, such as a policy or a record that cannot be read, an input in another
  form or over 16 MiB or 100 000 records, or an input of no bytes. For a merge
  that changes no path, give `--allow-empty`. One case of 3 can leave a part of
  a listing: when standard output itself cannot be written. A whole listing ends
  with its "Listed:" line.

What `classify` does not see: it judges the net change, entry by entry. A path
that was added and removed again inside the range, the folder that a symbolic
link stands for, sizes and binary files are judged by the review of each
intake, and not by the listing. A records folder also holds the records of
earlier work, so a record made under an older policy is listed again each time.

## Reading with another account

One account can collect the commits and another can review and check them.
**This is not in use, and it was tested with one account only**, which stood for
both. Until the owner says otherwise, one account does everything.

These flags name another account, or let one in:

| Flag | Subcommands | What it says |
| --- | --- | --- |
| `--state-owner UID` | `branches`, `review`, `verify` | The state root and the mirror belong to this account. |
| `--records-readers` | `verify` | A group may read your records folder. |
| `--records-owner UID` | `review` | The folder of `--records` belongs to this account. |
| `--verifications DIR` with `--verifications-owner UID` | `integrate` | The verification records are in this folder, which belongs to this account. |

`branches`, `review` and `verify` take `--state-owner UID`. The state root and
the mirror must then belong to the account with that number, must not be
writable by their group, and must give others nothing. They are only read. The
account is a number and not a name, so that no name service decides who is
trusted. An empty value is a usage error and never means your own account.
`init`, `fetch` and `integrate` write into the state. They do not have the
option, and only the account that owns the state runs them.

What root prepares, before `init --readers`:

- a group for the readers. Its members are the collecting account itself and the
  accounts that may read, and nobody else. The collecting account must stay a
  member as long as it writes the mirror: without that the kernel drops the
  setgid bit of the folders that git makes;
- the state root, which belongs to the collecting account, has that group and
  has mode 02750.

What a reader can and cannot do:

- It sees all the collected commits and all the ref names, of every lead, of
  every project below this state root whose mirror was made with
  `init --readers`. There is no narrower choice within one state root.
- It cannot write the mirror. The modes see to that, and the command opens the
  mirror for reading only.
- It can also enter every other folder of the state root whose own mode lets the
  group in, such as a lead's local clone under `leads`. `init` checks the state
  root and `mirrors` only.
- Its work folder is its own, with mode 0700, as for any caller. So is the
  records folder that its `verify` writes, unless a group is to read it (see
  [the shared records](#the-shared-records)). It does not see the records of the
  collecting account.

**Whom a reader trusts.** The command looks at the mirror's config and hooks when
it opens the mirror, and that look is a snapshot. The account named with
`--state-owner` owns the mirror and can change all of it afterwards. So a reader
trusts that account not to attack it. The package comment of `internal/mirror`
says what the second layer, the environment of every git run, still covers.

**git's own owner check.** git refuses a repository of another account when it
has to discover it. The command always names the mirror with `--git-dir`, so the
check does not apply, and no `safe.directory` setting is needed or may be added.
The script of `verify` is the one exception: inside the sandbox it fetches from
the mirror's path. The git this was tested with (2.56.1) accepts that too. A
version that refuses it gets no commit, so the run ends before its first gate
and is no pass.

### The shared records

An account that checks can let others read its verification records. Root
prepares a new, empty folder: it belongs to the checking account, has the group
of the readers and has mode 02750. A folder that holds records already does not
do: those written before it had readers keep mode 0600 and stop every reader
with exit status 3. The folder lies outside the state root, and only root can
write the folders above it. The command checks the owner and the mode and
refuses any other. It does not check the group: that the group holds the right
accounts is root's work.

- **Writing.** `verify --records-readers` writes into such a folder of its own.
  Without the switch it refuses the folder, so that nobody shares their records
  by a slip, and with the switch it refuses a folder of mode 0700. `verify` does
  not write into the folder of another account.
- **Reading.** `review` takes `--records-owner UID` together with
  `--records DIR`. The folder must belong to exactly that account and have mode
  02750, and it is only read. The checking account reads its own shared folder
  in the same way, with its own number. The heading of the records in the review
  names the account.
- **What is refused, for `review` and `integrate`.** A folder that cannot be
  opened at all, for example because the caller is not in its group, is a usage
  error, exit status 2. A folder that opens and has another owner or another
  mode, and a record that cannot be read, are exit status 3.
- **What a reader sees.** Every record in the folder, of every project, and so
  the ref names, the commit ids and the commands of the gates. It does not see
  the raw output of a gate: the `.out` files stay at mode 0600.
- **What a reader cannot do.** It cannot write, change or remove a record.
- **What a reader can do.** It can take the lock of the folder, which needs no
  more than reading, and hold it. A write then fails after 30 seconds, and no
  record is made, also not that of a failed check, which is then not remembered.
  So only accounts that are trusted not to do that belong in the group.
- **Whose word it is.** The records are the word of the account that you name.
  It can write any record, and it can remove one, also that of a failure. It
  runs the lead's code in its gates, so its records are worth no more than the
  sandbox of its verification. They do not decide alone. Under a policy a failed
  check recorded in the integrating account's own folder still refuses, and the
  strict review, the allowed targets and, in the ordinary form, the bounds of a
  small change stand before the move. The checking account can also stop or slow
  an integration, by removing its passes, by a malformed record or by filling the
  folder, so root sets a quota on it. `review` and `integrate` hold only a few
  records in memory, however many the folder has: the newest three, and one for
  the pass. They still read and decode every verification record, because one
  that cannot be read could be the failure that withdraws a pass. So the time
  grows with the folder, and the quota is what bounds it.

`integrate` takes the verification records of the checking account with
`--verifications DIR --verifications-owner UID`. Neither flag goes alone. DIR
must be outside the state root and must not be the folder of `--records`, also
not under another name, and it is only read. The `--records` folder stays the
caller's own, with mode 0700, and the intake record goes there.

- **A pass** counts from DIR alone. One in the caller's own records counts for
  nothing.
- **A failed check** that is final under a policy counts from both folders, also
  when the other one holds a pass: the caller's own records can be from a time
  when one account did everything. `review` reads one folder only, so it does not
  show a failure that is in the other, and `integrate` still refuses it.
- **Without a policy** only the newest record in DIR decides, and a later failed
  run in the caller's own records withdraws nothing.

After the move the command names the account in the heading of the gates. The
intake record holds the verification record and, as `verification_owner`, the
number of the account that owns DIR. The command takes it from the folder it
opened, which it opened only because that account owns it, and the caller cannot
give another. It is information: it names the owner of the folder and proves
nothing of who ran the checks, and nothing reads it to decide. A record without
that member has its pass in the folder it is in itself.

`classify` over intake records is run by the integrating account, on its own
records: in a folder of another account, a line that says who signed a path
would be that account's word only.

## Limits, and what is not built

- **No quota.** The size of the mirror is a check made before and after a
  fetch, not a quota. A fetch that ends over the limit has already moved the
  refs.
- **"Offered", not "authored".** A ref under a lead's namespace says that the
  role offered that commit. It does not say that the role wrote it or that its
  objects came from that role's clone. A lead can point a ref at any commit in
  the mirror, such as another lead's, because the mirror is readable by every
  lead and a check would protect nothing. Commit authorship is lead text.
- **A pass is evidence, not proof.** Without a policy, the record of a pass is
  not compared with your project's gates. `review --records` shows the gates
  before the sign-off and `integrate` prints them after the move. Read them
  yourself. Under a policy the newest pass must have run the policy's gates and
  name the policy. It is still evidence only: the tip's own files decide what
  a gate does, and the record is a file of the account that ran `verify`.
- **After "outcome unknown", the branch may have moved without a record.** When
  `integrate` says the outcome of the update is unknown (exit status 3), look
  at the upstream branch with `ataniq-intake branches`. If it is at the tip,
  the change is in and no intake record was written: keep the output of the
  command, because running `integrate` again only says "nothing to integrate".
- **Intermediate commits enter history.** A fast-forward brings every commit of
  the branch, not only the net change. That is why `history-only` exists.
- **No project registry.** The execution-config additions are options you must
  repeat on `review` and `integrate`. Nothing stores them for a project. A
  policy holds a project's rules, ordinary paths, targets and gates in one
  file, but nothing says that a project has one: you give its path each time,
  and a command without `--policy` does not know that there is a policy.
- **No owner channel.** The sign-off is typed arguments, and the command cannot
  tell who typed them. That holds for both forms under a policy: a record with
  the form `owner` says which form was typed, not who typed it. Under a policy
  the lead's form refuses what the owner must see, but the same account could
  type the owner's form. What holds is the listing of owner-first paths before a
  merge into develop (`classify`) and the owner's merge. The lead whose
  work it is cannot run `integrate`, because the mirror is
  read-only in its sandbox and the records folder is not mounted there. That is
  a job of the sandbox profile and is not checked here. The profile that
  [the lead sandbox guide](lead-sandbox.md) proposes binds the mirror
  read-only; it is unqualified, and nothing launches a lead in it, except in a build with
  the `ataniq_canary` tag, under `--canary`.
- **Same-user processes outside a sandbox are not fenced.** The state root, the
  mirror and the records are protected by file modes of one user. A process of
  the same user that is not in a sandbox can write them.
- **Not wired.** The fetch is not yet called by a daemon or a handoff: the
  daemon skeleton `ataniqd` is read-only and calls nothing here (see
  [the lead daemon guide](lead-daemon.md)). You run the commands by hand. The
  canary slice, which exists only in a build with the `ataniq_canary` tag and
  under `--canary`, does not change that: it joins the daemon, the holder, the
  sandbox and an injected message to a throwaway lead, and the owner still
  types `fetch`, `review`, `verify` and `integrate` (see
  [the canary slice guide](canary-slice.md)).
- **Qualification is separate.** Nothing here qualifies a sandbox. The opt-in
  harness and its manual are in
  [the lead mirror qualification manual](qualification-lead-mirror.md).
