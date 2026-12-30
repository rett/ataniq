# Push requests: from the mirror to GitHub

This guide is for the owner, for the coordinating lead and for contributors. It
describes `ataniq-push-request`, the program that sends a collected commit of a
managed lead to GitHub after checking it.

## What it is

A managed lead works in a sandbox and cannot reach GitHub. `ataniq-intake`
collects its commits into a bare mirror outside (see
[the intake guide](lead-intake.md)). The lead then asks for a push by putting a
small file on a branch of its own. This program reads the request, checks it
against the mirror and against GitHub, and makes the push. It trusts git and
GitHub, never the lead's word.

**Status: nothing uses it yet.** No service, no other command and no build
target starts it. It is in no release and in no dev build. It was tested with
local repositories and a stand-in for GitHub, and has not been run against
GitHub itself.

## Who may run it

| Mode | Who |
| --- | --- |
| `check`, `push`, `push again`, `verdict`, `status` | Only the coordinating lead or the owner, by hand, outside every sandbox |
| The tests | Anybody: `./internal/pushrequest/ ./cmd/ataniq-push-request/` |

A member agent runs the tests only, never the program, not even `check`. No
managed lead can run it: the mirror is read-only there, and the settings and
the GitHub App's key stay outside the sandbox.

Build it by hand with the repository's Go wrapper, into a folder that Git
ignores, and start the result:

```sh
sh scripts/go-tool.sh build -o build/push-request/ataniq-push-request ./cmd/ataniq-push-request
build/push-request/ataniq-push-request --settings /srv/push/settings.json check
```

## The commands

```text
ataniq-push-request --settings FILE check
ataniq-push-request --settings FILE [--results DIR] push [NONCE]
ataniq-push-request --settings FILE [--results DIR] push again COMMIT
ataniq-push-request --settings FILE [--results DIR] verdict [COMMIT]
ataniq-push-request --settings FILE status [COMMIT]
```

- `check` makes the checks that need this machine only. It opens no key,
  uses no network and adds no line to the journal. The scanners run. It
  also names [the files for the reviewer](#the-files-for-the-reviewer).
- `push` makes all checks and then the push. A repeat gives the noted outcome,
  checks the runs again and finishes any open work, including deletion of a
  [merged branch](#the-branch-of-a-merged-feature). It never repeats a
  confirmed push. If a repeat finds a different run verdict, it prints
  that word after `pushed`.
- `push NONCE` is `push` for the request with this nonce only. When the newest
  request on the branch has another one, nothing is pushed or noted and no result is
  written. The word is `no-request` with the detail `other-nonce`.
- `push again` starts the test workflow once more for a pushed feature commit
  whose run gave no verdict. It pushes nothing.
- `verdict` asks GitHub how the noted runs stand, and how a push or a deletion
  ended that is not clear. It pushes, deletes and starts nothing.
  Once a merge has reached `develop` and every push of both its head and
  the merge has a final run verdict, bare `verdict` leaves both commits out.
  Earlier commits pushed to the feature branch are still checked.
  A pass on hold still needs checking. Use `verdict COMMIT` to check a
  particular commit even after the merge.
- `status` shows what the journal holds and asks nobody.

A command takes these words, full commit ids and the nonce of a request, nothing else. There is no
option for a remote, for a branch or for force. `--results DIR` also writes
[a file for the lead's mailbox](#results-for-the-mailbox) for each outcome. It
stands before the command, and `check` and `status` do not take it.

Each outcome is one line of JSON on standard output. The exit status is 0 when
every outcome is a success or `branch-kept`, 1 when one is not, 2 for a wrong
call, settings file or results folder, and 3 when the program had to stop or
could not write a result. For 2 and 3 standard error says why.

## The settings

The settings file lies outside the repository. It must belong to the user who
runs the program, and nobody else may be able to write it. It is strict JSON:
an unknown, repeated or missing key is refused.

```json
{
  "version": 1,
  "project": "demo",
  "role": "lead",
  "mirror": "/srv/ataniq-state/mirrors/demo.git",
  "github": {"owner": "example", "name": "demo"},
  "app": {"id": 123, "installation": 456, "key_file": "/srv/push/app.pem"},
  "journal": "/srv/push/journal",
  "acceptance": "/srv/push/acceptance.json",
  "policy": "/etc/ataniq-policies/demo.json",
  "judged_paths": ["/bin/", "/install.sh", "Makefile", "*.mk"],
  "workflow": "ci.yml",
  "jobs": ["suite", "tags"],
  "delete_merged": true,
  "secret_scan": {"command": ["/usr/local/bin/scan-secrets"], "report": "list"},
  "name_scan": {"command": ["/usr/local/bin/scan-names"], "report": "findings"}
}
```

| Key | What it names |
| --- | --- |
| `project`, `role`, `mirror` | The mirror of the project, and the lead whose collected branches are read |
| `mirror_owner` | Optional: the number of the account that collects, when it is another one. The mirror is then opened as one of its readers |
| `github` | The public repository. The program builds its https URL from these two names. It reads branches without a login |
| `app` | The [GitHub App](#the-github-app), its installation and its private key file |
| `journal` | A folder of the running user with mode 0700, on a disk with room for what one push adds (see [the work folder](#the-work-folder)) |
| `acceptance` | [The owner's acceptance file](#the-owners-acceptance-file). It may be missing |
| `policy` | The [intake policy](lead-intake.md#policy-mode-and-the-merge-listing) of the project and the role. Root owns the file and its folder, and neither may be writable by their group or others |
| `judged_paths` | The [patterns](#the-judged-paths) of the files outside `.github/` that wait for the owner, a chosen part of the policy's `owner_first` list |
| `workflow`, `jobs` | The file name of the test workflow in `.github/workflows/`, and the names of the jobs that must have passed |
| `delete_merged` | `true` or `false`: whether [a merged feature branch is deleted](#the-branch-of-a-merged-feature) on GitHub |
| `secret_scan`, `name_scan` | The two scanners: a command with an absolute path, and the form of its report |

Every journal line names the project, role and https remote. Every command,
including `status`, refuses a nonempty journal without that binding or with
a different one. Keep the journal with its original settings.
A journal that was begun with an ssh remote is refused too: keep it aside and
start with a new folder.

The mailbox checks project, role, feature and configured job names for
forged headers. Case and punctuation do not hide `ataniq-msg`. The program
refuses these names even without `--results`. It leaves a fitted job name
out of a result if including it would form that marker.

The workflow must allow a start by hand (`workflow_dispatch`) and must run by
itself on a push to `develop`.

### The GitHub App

In GitHub's developer settings make a new GitHub App. Keep it private to
the account. Turn off the webhook. Give it these repository permissions
and no others.

- Actions, Contents and Workflows each need **Read and write**.
- Metadata needs **Read-only**.

Install it on the one repository only. Put the App ID in `id` and the
installation ID in `installation`. Both are positive whole numbers.
Generate a private key. Save it outside the repository and the sandbox.
Use an absolute, clean path of plain characters for `key_file`. The file
must belong to the running user and have mode 0600. Use no link. It holds
one RSA key of at least 2048 bits in PEM form, PKCS#1 or PKCS#8. The file
can be at most 32 KiB.

Anyone with a copy of the key can make tokens until you delete that key
on GitHub. To replace it, generate another key, put it in place with the
same owner and mode, then delete the old key on GitHub. Remove old copies.

For each push or deletion the program asks for a token with Contents and
Workflows. For the runs it asks separately for Actions. It renews that
token when less than five minutes remain. When GitHub cannot be reached for a
token, or answers with its rate limit, the word is `not-read` and the same
request can be tried again. If you hit the rate limit, wait for it to reset
before trying again. The program tries to revoke each token at the end.
If sign-in fails before a push or deletion, there is no intent for that
attempt. Correct the problem and repeat `push`.

On GitHub set rulesets to protect `master` and all tags. Give the App no
bypass. It acts in its own name. These rules are a second guard.
GitHub lets the App change files in `.github/workflows/`. Only this
program makes those changes wait for the owner's acceptance.

### The judged paths

A push waits for the owner when it changes `.github/` or a file that a pattern of
`judged_paths` covers. `.github/` is always judged and need not be listed. Choose from
the `owner_first` list of the intake policy:

- the programs and build files that the jobs of the checks run;
- what installs the project;
- what checks signatures.

The other files of `owner_first`, such as texts for agents, skills and guides, do not
stop a push. The reviewer looks at them, and `check` and `push`
[name them](#the-files-for-the-reviewer).

For example, a policy has this list:

```json
"owner_first": ["/bin/", "/install.sh", "Makefile", "*.mk", "/skills/", "/docs/guide.md"]
```

The jobs run `make` and the programs in `bin/`, so the settings choose:

```json
"judged_paths": ["/bin/", "/install.sh", "Makefile", "*.mk"]
```

A pattern has [the form of the policy](lead-intake.md#project-additions) and is matched
by the same code: `/bin/` is the folder at the root with all that is in it, `Makefile` a
file of that name in any folder, and letter case does not count. A new file that a
pattern covers is judged, and so is one that is gone.

Each pattern must stand in the `owner_first` list of the policy file, word for word. A
pattern that is only built into every policy does not count until the file names it.
Each start of `check` and `push` reads the policy first. When the file is missing or
not root's, is for another project or role, or lacks a pattern, the word is `stopped`,
standard error says why, and GitHub is not asked for anything. So change the policy
first and the settings after it when you add a pattern, and the other way round when
you remove one. `verdict`, `push again` and `status` judge no path and do not read the
policy.

### The files for the reviewer

`check` and `push` compare the files of `new` with those of GitHub's `develop`. The
first outcome after that has the key `for_review`:

```json
{"develop":"2222222222222222222222222222222222222222","count":2,"paths":["docs/guide.md","skills/one/text.md"]}
```

These are the files that differ, are owner-first by the policy, its built-in rules
included, and are not judged. `count` counts them. `paths` shows at most 20, each cut at
120 bytes and escaped like the paths of `owner-first`. `"cut":true` says that a name is
missing or not whole. Then compare the two commits by hand.

The key refuses nothing. It is for the operator and the reviewer only and is not in
[a result for the mailbox](#results-for-the-mailbox) or in the journal. `check` uses no
network: for a merge it compares with `old`, and for a feature with `develop` as the
mirror has it. When the mirror has none, the key is missing.

### The work folder

Each start but `status` works in a new folder below `work` in the journal folder. It
holds what is new for the scanners, so commits that are not public yet, and is
removed at the end. A start that is killed leaves it there. The next `push`,
`push again` or `verdict` removes it at its start, under its lock: only a real folder
of that place with a name of the form `ataniq-push-NUMBER`, the running user as its
owner and mode 0700, and never one that a `check` still uses. `check` removes only its
own.

### The scanners

A scanner reads on standard input everything that the push would publish: the
branch name, each new commit as git stores it, each path that a new commit
touches, and each new file, also one that a later commit removes. It must read
all of it, end with status 0 and print its report and nothing else:

- `findings`: one object `{"findings": N}`.
- `list`: one JSON list with an element for each finding, `[]` for none.

Anything else refuses the push. What a scanner prints is never shown, since a
report can hold the secret that it found. The scanner gets no variable of the
caller's environment.

## The request

The lead writes the request on its branch `ataniq/requests`. Only the newest
commit of the branch counts, and its tree holds the folder `r` and nothing else:

- `r/NONCE.json`, the request, at most 4 KiB;
- if wanted `r/NONCE.review.md`, a text for the reviewer, at most 64 KiB. The
  program does not read it.

`NONCE` is exactly 32 lower-case hex digits (`0` to `9`, `a` to `f`), new for
each request. The service that is to carry the answer back takes no other form.
Both are plain files. The branch must not become part of the lead's work: a commit
that holds a path `r` or `r/` is refused.

To send a feature branch:

```json
{
  "version": 1,
  "nonce": "7d1f0c52a9e84b36a5c3e2f10b9d8e76",
  "kind": "push-feature",
  "branch": "feature/login-page",
  "old": "none",
  "new": "1111111111111111111111111111111111111111"
}
```

`old` is the commit that the branch has on GitHub, or `none` when it is not there
yet. `new` is the commit to send, and the collected branch must stand at it. A
feature branch has one name after `feature/`, of at most 63 lower-case letters,
digits, dots, dashes and underscores. A longer one is `malformed` with the detail
`branch-too-long`. A new branch must contain GitHub's `develop`.

To send the merge of a feature to `develop`:

```json
{
  "version": 1,
  "nonce": "c40be1973f2d6a58b17e90d4425cfa83",
  "kind": "push-develop",
  "branch": "develop",
  "old": "2222222222222222222222222222222222222222",
  "new": "3333333333333333333333333333333333333333",
  "head": "1111111111111111111111111111111111111111",
  "feature": "feature/login-page",
  "members": ["4444444444444444444444444444444444444444"]
}
```

`branch` is the branch on GitHub, so it is always `develop`. The commit itself is
taken from the lead's branch `ataniq/develop-next`, and only from there: the
collected branch must stand exactly at `new`. The lead's own `develop` is not
looked at for this. No branch `ataniq/...` ever goes to GitHub.

`new` is a merge commit with exactly two parents, `old` and then `head`. `head`
is the tested commit of the feature. It must contain `old`, so that the merge has
the same files as `head`. `members` may be left out. It holds at most two
commits, and each must be contained in `head`.

A kind `letter` is refused as `not-supported` for now.

### The lead's steps for a merge

The lead's own `develop` stays where it is until the push is made, so there is
nothing to move back after a refusal. The feature is pushed and its run passed
before the first step.

1. Make the merge on `ataniq/develop-next`, from the commit that GitHub's
   `develop` holds. That commit is `old`:

   ```sh
   git switch -C ataniq/develop-next OLD
   git merge --no-ff -m "Merge branch 'feature/login-page' into develop" feature/login-page
   ```

   Give the message: the one that git makes names `ataniq/develop-next`, and it
   would be public.
2. Ask: write the request on `ataniq/requests`, with the merge as `new`.
3. Wait for `pushed`, or for a refusal that is final. Until then change nothing on
   `ataniq/develop-next`, also after a word with which the same request can be
   tried again: a branch that moved is `tip-moved`, and that is final for the
   request.
4. After `pushed` bring the own `develop` forward to that commit:

   ```sh
   git switch develop
   git merge --ff-only NEW
   ```

`ataniq/develop-next` may stay as it is, or be deleted. The next merge starts at
step 1 again. The branch holds one merge at a time.

**After a refusal that is final** the refused merge is still on
`ataniq/develop-next`. It counts as [on its way](#a-merge-that-is-on-its-way) as
long as it is there. Do step 1 again and ask with a new nonce, or delete the branch
when the merge is not wanted any more. A feature that does not hold that merge is
not hindered meanwhile.

## The checks

They run in this order, and the first that does not pass ends the push.

| Check | Rule | Word |
| --- | --- | --- |
| a | The request has the form above and its nonce is new | `malformed` |
| b | The collected branch stands exactly at `new`. For `develop` that is the lead's `ataniq/develop-next` | `tip-moved` |
| c | `new` holds nothing of the request branch, and no path twice in one tree | `shape` |
| d | `new` contains `old` | `not-forward` |
| e | Neither scanner finds anything in what is new | `scan` |
| f | `develop` only: the merge has the shape above | `shape` |
| g | GitHub's branch holds exactly `old`, or does not exist for `none` | `origin-moved` |
| h | A new feature branch contains GitHub's `develop` | `not-forward` |
| i | All of `.github/` and each file that `judged_paths` covers are as on GitHub's `develop`, or the owner accepted the content | `owner-first` |
| j | No run of the commit (of `head` for `develop`) failed a test, on whatever branch and however the run was started. For a commit that this program pushes for the first time, this is read right after the push | `run-failed` |
| j | For `develop`, every run of `head` on every branch has ended, every attempt was read, and the run of the requested feature passed with all named jobs | `no-run`, `run-broken`, `run-waits`, `not-read` |
| k | `develop` only: a [review record](#the-review-record) for exactly this merge exists and accepts it, with nothing high open | `review-open` |
| l | A feature holds no merge into `develop` that is still on its way | `develop-open` |

Check j reads the runs after both scans and the content check. A reading
to recover a missing result cannot take its place.

Then one commit goes to one branch, with git's lease on `old`, and GitHub is read
again. After a feature the test workflow is started once and its run looked for.
After `develop` the run that starts by itself is looked for.

### A merge that is on its way

For check l a merge is on its way when a request for it is open, or when the
lead's collected `ataniq/develop-next` or its collected `develop` holds it and
GitHub's `develop` does not. The lead's `develop` counts because a feature can be
cut from it. A request that was refused and can be tried again is open, so its merge
stays on its way also after the lead has built `ataniq/develop-next` again. To
close such a request, the lead puts the same request on `ataniq/requests` once
more after that. The answer is `tip-moved`, which is final.

### The branch of a merged feature

With `delete_merged` the program deletes the branch of the request's `feature` on
GitHub, after the push to `develop` is noted as made. It does so only when all of
this holds:

- this program pushed that branch, and pushed nothing more to it after `head`;
- GitHub's `develop`, read at that moment, contains the merge;
- GitHub's branch stands exactly at `head`;
- no request for that branch is open. A request that was refused and can be tried
  again is open, unless `head` already contains its commit.

The deletion names one branch `feature/NAME` and uses git's lease on `head`, so a
branch that somebody moves meanwhile stays. Then GitHub is read again. The outcome
is a line of its own, `branch-deleted` or `branch-kept`, whose `branch` is the
feature branch and whose `new` is `head`. It never changes the outcome of the push
to `develop`, and `branch-kept` is no failure. The branch in the lead's sandbox and
in the mirror stays.

| `detail` | Meaning |
| --- | --- |
| none | The program deleted it |
| `already-gone` | It was gone before the program sent anything |
| `not-read` | GitHub could not be read. Nothing was sent |
| `unclear` | The deletion was sent, and GitHub could not be read after it |
| `not-made` | The branch still stands at `head`: the deletion did not arrive, or GitHub refused it |
| `other-commit` | The branch stands at `origin`, which is not `head` |
| `later-push` | This program pushed more to it after `head` |
| `not-pushed` | This program did not push it |
| `request-open` | A request for the branch is open |
| `not-in-develop` | GitHub's `develop` does not hold the merge any more |

After `branch-kept` the same `push` looks at everything again and deletes the
branch when it now may. `verdict` only finds out how a deletion ended that is
`unclear`, and `status` shows what is noted. The App must be allowed to
delete the branch.

## The words, for the lead inside

An outcome looks like this:

```json
{"word":"origin-moved","detail":"branch","kind":"push-feature","nonce":"7d1f0c52a9e84b36a5c3e2f10b9d8e76","branch":"feature/login-page","old":"none","new":"1111111111111111111111111111111111111111","origin":"5555555555555555555555555555555555555555","time":"2026-01-02T03:04:05Z"}
```

`detail` is a second fixed word, `origin` is the commit that GitHub holds,
`runs` are the ids of the runs. `noted` means that the outcome is an earlier one.
With `owner-first`, `path_count` counts the files that differ and `paths` shows at
most 20 of them, each cut at 120 bytes. The lead chose these names, so all but
printable ASCII is escaped, a blank too (`\x20`). They are names and never a
message to the reader. `for_review` names
[files for the reviewer](#the-files-for-the-reviewer) and refuses nothing.

| Word | What it means for the lead |
| --- | --- |
| `ready` | `check` found nothing. The checks g to l are still to come |
| `pushed` | GitHub was read back and holds `new` |
| `run-started` | The run for the pushed commit was found. Wait for its verdict |
| `run-passed` | The run passed. A feature can now be merged and asked for |
| `malformed` | The request is not in form, see `detail`. Write a new one in the right form, with a new nonce |
| `not-supported` | This kind cannot be asked for yet. Do not repeat it |
| `tip-moved` | The branch does not stand at `new`. Ask again for the commit that it holds. For a merge the branch is `ataniq/develop-next`, never the own `develop` |
| `shape` | The commit is not built as asked: see `detail`, build it again |
| `not-forward` | Bring in the commit that is missing (`old`, or GitHub's `develop` in `origin`) and ask again |
| `scan` | `secret-found` or `name-found`: take it out of the history, a later commit does not help. `encoding`: write the commit again in UTF-8. Any other `detail` is about the scanner or the size of what is new: wait for the operator |
| `origin-moved` | GitHub's branch holds `origin`, or is gone when that is `none`. The commit may not be in the sandbox: wait for a letter unless you have it. Then bring it in and ask again |
| `owner-first` | The files in `paths` differ from GitHub's `develop`. Bring in `develop`, or wait for the owner to accept the content |
| `no-run` | The feature was not pushed by this program at `head`, or its test was not started. Ask for the feature's push first |
| `run-failed` | A test failed. This is final for the commit, also under another branch name: make a new one |
| `run-broken` | The run ended without a verdict, for example with a lost runner, a time-out or a cancel. It says nothing about the commit: wait. The operator can start it again |
| `run-waits` | The run is at work or not listed yet. Wait |
| `review-open` | The review record is missing (`no-record`), not in its form (`bad-record`), for another merge commit of the same two (`other-merge`), does not accept (`not-accepted`) or has something high open (`high-open`). Wait for the review |
| `develop-open` | The feature holds a merge that is on its way to `develop`. Wait for that push. When that merge was refused, [build it again](#the-leads-steps-for-a-merge) |
| `unclear` | A push was tried, and GitHub does not show it. Do not ask again. The operator looks |
| `branch-deleted` | The merge was pushed to `develop`, and the feature branch is gone on GitHub. Nothing to do. A later push of that name is one of a new branch, with `old` as `none` |
| `branch-kept` | The merge was pushed to `develop`, and the feature branch may still be on GitHub. Nothing to do. The operator looks after it |
| `no-request` | There is no branch `ataniq/requests`, or with `other-nonce` its newest request is not the one that `push NONCE` named |
| `busy` | Another start of the program is at work |
| `not-read` | GitHub could not be read. This says nothing about the commit, and a `pushed` before it stays true. Retry a temporary error. See below if the history is gone |
| `stopped` | The program had to stop. Wait: the operator looks |

**The same commit asked for again.** A request with a new nonce for a commit that
this program already pushed to that branch is answered like a repeat of the
earlier request, as long as GitHub's branch stands at that commit. After
checking the nonce, the program first settles any unfinished push of the
same commit to that branch. It gives `pushed` and then the state of its
run, checked across all pushes of the commit. Both have the new nonce,
and so has each later word about that push. Nothing is pushed and no run is started a second
time. The journal notes the new nonce as used, with the earlier one. What the new
request says of `old`, `head` and `feature` is not looked at then: the outcome
shows what was pushed. When GitHub holds another commit, or when somebody else
pushed this one, the checks decide as for any request.

A nonce is done once. After `pushed`, `tip-moved`, `shape`, `not-forward`,
`origin-moved`, `run-failed`, and a `scan` that is the commit's fault, a repeat
gives the noted outcome, and the lead needs a new request. After any other word
the same request can be tried again, and every check is made anew.

## Results for the mailbox

The lead inside does not see what this program prints. With `--results DIR` the
program also writes a file for each outcome, in the one form that
[the lead's mailbox](lead-mailbox.md) takes for the kind `result`. `DIR` is the
absolute path of a folder of the account that runs the program. Its mode is 0700
and it is not a link. Any other folder is refused before anything is done.

The program does not deliver the file and opens no socket for it. The operator
does that next, for each new file, the oldest first (`ls -tr DIR`):

```sh
ataniq-intake deliver --socket PATH --project NAME --role NAME \
    --kind result --nonce NONCE DIR/NONCE.json
```

`PATH` is the project's mail socket, `/run/ataniq-devlaunch-mail/PROJECT/lead.sock` for
the units of the dev agent kit. `NONCE` is the name of the file without `.json`. It names the delivery and is not
the nonce of the request: that one stands in the file under the key `request`,
always, and the lead matches an answer to its request by it. `NONCE` is made of
the content alone: the first 32 hex digits of the SHA-256 of the file as it is
with 32 zeros for its own `nonce`. So the same outcome always gives the same file,
and any other outcome, or the same one of another request, gives another file. A
second delivery of the same file does no harm. Remove a delivered file backed by the
journal only once its `result-written` line is durable. Removing it too soon can bring it back
with the same bytes and delivery nonce. After a crash or write error leave
the file in place and run `verdict` with `--results` before removing it.

**No file** comes from `ready`, `no-request` and `busy`, and from an outcome that
belongs to no request: a commit that no request names, a stop before the request
was read, or a request branch that is not one file `r/NONCE.json` with at most its
text for the reviewer. Any other request that is `malformed` or `not-supported`
has a file: its `request` is the nonce in the name of the request's file.

**The time.** `at` is the time of the journal line that the outcome comes from.
Without a line it is the time of the start, so each start gives a new file:

| Word | In the journal |
| --- | --- |
| `malformed`, `not-supported`, `not-read`, `stopped` | Never |
| `run-waits`, `no-run` | Only when it refuses a merge into `develop` |
| `branch-kept` | Always, but for the detail `not-read` |
| `run-broken` | As the two above for the details `start-lost` and `branch-moved`, else always |
| All others | Always |

You need not deliver a new `run-waits` that says nothing new.

**What differs from the printed outcome:**

- `project` and `role` are the ones of the settings. They say whose result it is, and
  the mailbox of another lead refuses it (see
  [the kinds](lead-mailbox.md#the-kinds-and-their-limits)).
- `paths` of `owner-first` are never in a result. Tell the lead in a letter.
- `runs` has the newest 8. The result of `pushed` has none: they come with the
  words about the run.
- `failed` names at most 8 jobs that did not pass, first those with a failed step.
  A job's name comes from the workflow file, which the lead may have written. It
  is made to fit: lower case, a hyphen for each other byte, cut after 40 bytes,
  none twice. The name as it was is in no result, outcome, error or journal line.
  A job that was skipped is named only when `jobs` of the settings names it.
- `develop` and `develop_read_at` are GitHub's `develop` as this start read it, or
  both empty. For an outcome in the journal they are the ones of the line.

A start with `--results` notes `failed` and `develop` in its journal lines, or a
later start could not write the same file again. For a line that a start without
the option wrote, `develop` stays empty, and so does `failed` of `run-failed`. The
line also names the request that the result answers (`result_for`). A failed run
answers every push of the commit. Each gets a result under the nonce of the
latest request for that push at the time of the failure. After each file is
whole on the disk, a line `result-written` notes it with the nonce of the delivery.

**When a result cannot be written**, for example on a full disk, the push, what the
journal says of it and the printed outcomes are the same as ever. Standard error says
which word it was, and the exit status is 3. No part of a file is left, and a file of
the same name with another content is not replaced. Make room, then start `push` or
`verdict` with `--results` again, without a commit. It first writes each missing file
with a final word: `pushed`, `run-passed`, `run-failed`, `branch-deleted` and every
refusal that ends its request. You need not know which commit it was.

- It is the same file with the same `NONCE`, also when a crash came between the file
  and its note in the journal.
- It writes only what a start with `--results` was to give out. What a start without
  the option noted is not made up for.
- When checking one request gives a final word for another, that result
  is owed to the other request too. The same command writes it.
- Before writing a missing `run-passed`, the program checks the commit again.
  An unreadable or unfinished run holds the pass. If confirmed, the pass
  keeps its place in the journal. A failed run, an ambiguous start or a
  new `run-broken` or `run-started` line rules it out. A later pass takes
  its own place after any results that waited.
- Any other word is not final. Start the same command again for it. `run-started` is
  said only once: use `verdict` for the state of the run.

While a result is missing, no newer one of the same request is written, not even in
the same start. The lead takes the result with the highest mailbox number for the
newest. So deliver the files of the folder in the order they were written, the oldest
first (`ls -tr`), and stop at one that the mailbox does not take.

When the file is there and only its note failed, standard error says that too, and the
start makes no further effect, because the journal took no line.

## What people write

Both files must belong to the user who runs the program, and nobody else may be
able to write them. They are strict JSON.

### The review record

Whoever leads the review writes it by hand after the review, as
`reviews/OLD-HEAD.json` in the journal folder, with the two full commit ids. A
later tool may write it. The lead whose work it is never does, and neither does anybody
on its behalf.

```json
{
  "version": 1,
  "old": "2222222222222222222222222222222222222222",
  "head": "1111111111111111111111111111111111111111",
  "new": "3333333333333333333333333333333333333333",
  "verdict": "accept",
  "reviewer": "second-reader",
  "high_open": 0,
  "date": "2026-01-02"
}
```

- `new` is the exact merge commit that was read, the `new` of the request. The
  reviewer reads its message too. The record counts for this commit only: when the lead
  makes the merge again, with the same parents and the same files, the word is
  `review-open` with the detail `other-merge`, and the reviewer looks at the new message.
- `verdict` is `accept` only when no blocking finding of any weight is open. With
  anything else in it the push is refused with `not-accepted`.
- `reviewer` is a short plain name of who read it: at most 40 lower-case letters,
  digits and dashes, not a dash first.
- `high_open` counts the findings of high weight that are open. It must be 0.

All keys are required.

The program cannot judge these four things. Whoever reviews looks at them:

- **The lead's own tests.** Read the changed tests first: was one weakened, skipped
  or removed? The lead writes them, so a run that passed is evidence and no proof.
- **Files that a job loads** and that are neither in `.github/` nor covered by
  `judged_paths`, also new ones, and [the other owner-first
  files](#the-files-for-the-reviewer).
- **What the code does on a runner.** It runs there with an open network, for a
  feature even before this review.
- **The message of the merge commit.** No check reads it but the scanners, so read
  it. A word such as `[skip ci]` in it leaves `develop` without a run.

### The owner's acceptance file

Only the owner writes it. It holds the path, the blob hash and the date of each
accepted content, and nothing else:

```json
{
  "accepted": [
    {"path": ".github/workflows/ci.yml", "blob": "6666666666666666666666666666666666666666", "date": "2026-01-02"}
  ]
}
```

`git rev-parse COMMIT:PATH` prints the hash. An acceptance speaks of the content
of a plain file. It does not cover a file that is gone, a link, a submodule or a
changed file mode: such a change goes to `develop` by the owner's own hand first.

An acceptance has no end and holds for every branch. Remove its line when `develop`
moves on to another content of that path, or the older one stays accepted.

## When something goes wrong

- **A crash or a lost reply.** The lead may have asked for something else since, and
  a bare `push` would take that newer request. So:
  1. Look at `status`. It shows the nonce and the commit of the request that you
     started. A request that is not there was not begun.
  2. Run `verdict COMMIT` with the commit of that original request. It reads GitHub
     and notes a push that arrived. It pushes nothing.
  3. Run `push NONCE` with the nonce of that request. A push that arrived is not made
     again, and what is still open after it is finished. One that did not arrive is
     checked from the start and made with the same lease. Nothing is pushed twice.

  When step 3 says `other-nonce`, the lead has put a newer request on the branch. The
  push of the first one is then as step 2 says. If it arrived and its test was not
  started, use `push again COMMIT`.
- **`unclear`.** `not-read` and `not-there`: try `verdict` or `push` again. When
  it stays `not-there`, GitHub refuses the push, for example by a branch rule or
  because the App may not write. `other-commit`: somebody else moved the branch.
  Check the branch by hand. Even a new request with the right `old` for
  the same branch and commit must settle the earlier push first. If the
  branch now holds an ancestor of the requested tip, the lead can ask
  for a new commit on top of that tip. Or the owner can push the exact
  requested tip by hand and use `verdict COMMIT` to settle the old request.
  When a later request pushed to the branch meanwhile, the
  earlier one stays `unclear` for good, and the branch is kept after its merge
  (`request-open`): delete it by hand.
- **`branch-kept`.** With `not-read`, `unclear` or `not-made` start the same `push`
  again. When it stays `not-made`, GitHub refuses the deletion, for example by a
  branch rule. Then, and for the other details, look at the branch and delete it
  by hand if it should go.
- **One commit under several names.** The program checks every run it
  found for that commit before it records or reports a pass. A run still
  working on another branch holds the pass, even when the program cannot
  tell which of several runs it started. A failure is final under every
  name and nonce. `status` applies the same rule to the journal alone.
  Bare `verdict` checks passes outside settled merges again and leaves
  unchanged ones out.
- **When `not-read` persists.** A deleted run, a run with more than 20
  attempts or a history GitHub no longer supplies in full can keep the
  commit from passing under any name. Retrying cannot recover lost history.
  The lead makes a new commit, for example by amending the message, and
  asks for that one. Bare `verdict` still checks the unmerged commit.
  Use `verdict COMMIT` to check just the new one.
- **`run-broken`.** Look at the run, then `push again COMMIT`. All run ids stay
  noted. If any of them failed a test, the commit stays failed.
- **A start without a run.** GitHub gives a start no number that the program
  could ask for, so the program never repeats one by itself. After ten minutes
  the word is `run-broken` (`start-lost`), and `push again` is allowed. When two
  runs can be the one that was started, neither lets the commit pass
  (`more-than-one`). But `verdict` asks GitHub about both, and one that failed a
  test fails the commit. While a noted run is still at work, a later one that
  passed does not count yet: the word is `run-waits`.
- **A run started by hand.** Before each verdict the program asks GitHub for
  every run of the commit in the test workflow, on whatever branch and by
  whatever event, so a pull request or a schedule counts too. One that
  belongs to none of the program's starts can hold or fail the commit and
  never pass it: while it is at work no pass counts, and when it fails a
  test the commit stays failed. A run that somebody starts on the same branch
  after the program's own start, while GitHub does not list the own run, cannot
  be told from it and can be taken for it. Start none by hand in that time.
- **A late listing.** There is no time limit on looking again. Each fresh
  verdict checks ids above the highest one seen before the start. A run
  for that commit counts through the highest id seen before the next start
  of **the same commit on that branch**. If B starts after A and GitHub
  then lists a run of A, it counts for A and leaves B alone. A run that
  matches no such start still counts against the start in whose interval
  it appeared. Even after ten minutes or a pass, a run can appear late.
  The program writes every run that an answer names to its journal, with its
  commit and its newest attempt, before it makes anything of it
  (`runs-seen`). From then on neither a crash nor an answer that knows less
  can hide it: until the newest noted attempt was read, the word is
  `not-read`. A second candidate takes back a pass.
  For a push to `develop` it looks by commit.
  If ten pages of 100 runs cannot cover the interval, or the listing is
  incomplete, the program refuses the verdict with `not-read`.
- **A run on `develop` that never comes.** A commit message can tell GitHub to
  skip the runs of a push. The word becomes `run-broken` (`start-lost`).
- **`stopped` with an error about the journal.** The journal is never repaired
  by guessing. A command that writes removes a last line cut off by a
  crash. If it is the only line, it must name the configured project, role
  and remote as far as it goes.
  `status` and `check` ignore a repairable line and leave the file alone.
  Do not delete or move the journal. It makes a push happen once.
- **`stopped` because the journal is full.** It holds at most 64 MiB. In the last 1 MiB
  `push` and `push again` stop before they do anything. Keep the journal, stop pushing,
  and try to settle what is open with `verdict`. The reserve can run out before
  every request is settled. If it does, preserve the journal. Further settlement
  needs an explicit recovery procedure. There is no command to replace it.
  `status` and `check` can still read it.

## Limits

- The App's key binds this program. It cannot bind the account that runs it.
  Whoever can start the program can read the key and push without the program.
  The account must keep the rules. GitHub enforces its own rulesets too.
- A pushed feature branch and the logs of its runs are public at once, before any
  review. The scanners are the last stop before that.
- The checks say where a commit comes from, that it was tested and that a record
  of a review exists. They do not say that the code is good.
- The content rule knows only `.github/` and the listed patterns. A file that no
  pattern covers can still change what a job of the checks loads, so the reviewer
  looks at new files beside programs.
- A scanner is as good as its command. It gets file contents as they are stored,
  so text in a packed file or in another encoding may pass it.
- A run can change after check j, while the review record is checked,
  the push is noted or git is starting. The lease protects the branch tip
  only. Start no re-run while a merge is requested. After the push, use
  `verdict COMMIT` for the feature head to check for a late change.
- A failed step in **any** job fails the commit, even when the job is
  optional, unnamed in the settings or allowed to fail, and even if the job
  or workflow reports success.
- A run that breaks without a failed step counts as no verdict. A test that hangs
  until GitHub ends the job therefore reads `run-broken` and not `run-failed`.
- An attempt that somebody repeated on GitHub's pages is judged together with the
  earlier ones. A failed one stays a failure. More than 20 attempts, an
  incomplete history or a job listing that cannot be read in full gives
  `not-read`. Each job must have a positive id that occurs only once across
  all pages of the attempt. An unreadable listing stops the merge and
  forbids another start.
- A change to the reason for a broken run or the list of failed jobs in its
  result gets its own journal line and time.
- The settings, the journal, the review record and the acceptance file are as
  safe as the account that owns them.
- Linux only.
