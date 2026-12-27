package main

// usageText is the usage of the command. It is checked against
// testdata/usage.golden.
const usageText = `ataniq-intake: the owner's reviewed intake of a managed lead's work

Usage:
  ataniq-intake <subcommand> [flags]
  ataniq-intake help [subcommand]

Subcommands:
  init      create the exchange mirror of a project
  fetch     fetch a lead's branches from its clone into the mirror
  branches  list the lead branches and the upstream branches
  review    show what a lead branch changes and what needs your sign-off
  verify    run gates on a lead branch in the verification sandbox
  integrate move an upstream branch to a reviewed, verified lead tip

The two halves of a remote fetch, which you do not type:
  connect   the collecting side's launcher; git starts it from the template
  serve     serve one exchange connection on the lead's side; a unit starts it

Before a merge, under a policy:
  classify  list the changed paths of the merge that come to the owner

The mailbox of a lead:
  deliver    put one file into the mailbox, from the coordinating lead's side
  mail-serve serve one delivery on the lead's side; for a unit, not typed

Flags of init, fetch, branches, review, verify and integrate:
  --state DIR      the Ataniq state root, an absolute path (required)
  --project NAME   the project name (required)

The steps, in order: init, fetch, review, verify, integrate. The mirror is the
only way out of a lead. A lead's branches are untrusted: work enters the
upstream branch only by integrate, which moves it fast-forward only. Your
working checkout is never touched. It gets the commits by its own fetch from
the mirror.

Sign-off: the command never asks a question. You sign off by typing
arguments to integrate: --accept-change for the change as a whole, and for
each path that review lists under "Needs your sign-off" the argument that
review prints below it, --accept-path-sha256 and 64 hex digits. Read the path
above it, then copy from the line that starts with "to accept it, add:" the
flag and its 64 hex digits, and nothing else. A terminal wraps a long line, and
a wrapped row belongs to the line above it. Commit messages and other lead text
elsewhere in the output can hold any words, so copy only from the section
"Needs your sign-off". Paths and names from a lead are printed escaped, and a
blank in a path is shown as \x20. A name that you type yourself, for --branch,
--target or --accept-path, is typed as printed.

Path rules: --path-rule adds a pattern to the execution-config set, and the
same list must be given to review and to integrate. The review digest covers
the paths that the rules flag and the rule that flagged each. A list that
flags other paths makes the digest differ, and integrate refuses. A rule that
flags nothing changes nothing.

Policy: with --policy FILE, review, verify and integrate work under the
project's intake policy, a file that root owns. It lists the paths that are
ordinary, and every other changed path is the owner's; it also holds the gates,
the template, the targets and the bounds of a small change. Give the same
policy to all three: the review digest and the verification record name it.
The flag selects the form by being given, and an empty path is a usage error.

Text from a lead is shown escaped, on indented lines, under a heading that
says "unverified lead data". A line that starts in the first column is the
command's own. There is one exception: the patch that review --diff prints. It
follows its own heading, is not indented, and is written through the same
escaping, but it keeps tabs. Every line of it starts with a diff marker or is
diff content, so no line of it can pass for a heading of the command.

Sandbox: fetch and verify run commands from a template file that you wrote
(--sandbox FILE). The command ships no sandbox and does not check that the
template confines anything. Without a usable template it refuses and runs
nothing. The template must not be in the state root.

Folders: --records and --work must be absolute, must exist, and must not be
the state root or inside it. verify also refuses --records and --work when they
are the same folder or one is inside the other, with symlinks resolved. --state
must be a real folder that you own. branches, review and verify can read the
state of another account instead, named by its number: --state-owner UID. The
records folder is yours alone, with mode 0700. verify can write one that a group
may read (--records-readers), and review and integrate can read such a folder of
another account (--records-owner UID; for integrate --verifications DIR with
--verifications-owner UID).

Exit status: 0 success (also with a warning on standard error); 1 a refusal you
can act on (sign-off incomplete, not verified, a failed check that is final,
not ordinary, moved, a tip that is not the one asked for, nothing to
integrate, a limit, a hostile tree, a commit that names an encoding other than
UTF-8 or is not in the form git writes, a template path that exists on the
host, busy, no usable sandbox, a policy, template or target that is refused);
2 usage; 3 any other failure, among them an update whose
outcome is unknown. classify and deliver give them another meaning: see their
usage.

Run 'ataniq-intake <subcommand> -h' for the flags of a subcommand.
`

// subUsage is the usage of each subcommand.
var subUsage = map[string]string{
	"init": `Usage: ataniq-intake init --state DIR --project NAME [--readers]

Create the exchange mirror of the project at DIR/mirrors/NAME.git. The folder
DIR/mirrors is created, with mode 0700, if it is missing. No other folder is
created. It refuses when the mirror exists.

  --readers   make a mirror that a group may read. Root has prepared DIR for
              it: it belongs to you, has the group of the readers, of which
              you are a member, and has mode 02750. A DIR of another mode,
              such as one without the setgid bit or one that gives others
              anything, is refused and nothing is made. DIR/mirrors is created
              with mode 02750; one that exists with another mode, or with
              another group than DIR, is refused. Everybody in the group reads
              all the collected commits of the project and can write nothing.
              An existing mirror is never changed into this form.
`,
	"fetch": `Usage: ataniq-intake fetch --state DIR --project NAME --role ROLE --sandbox FILE
                           [--timeout D] [--max-source N] [--max-staged N] [--max-mirror N]
                           [--remote --policy FILE]

Fetch the branches of a lead from its clone, DIR/leads/ROLE/tree, into the
lead's namespace of the mirror. The serving half of the fetch runs in the
sandbox of the template FILE. Nothing runs in the lead's clone as you, and
nothing runs without a usable template.

  --role ROLE      the lead's role (required)
  --sandbox FILE   the sandbox template file, written by you (required)
  --timeout D      time limit of the whole fetch, such as 10m
  --max-source N   most bytes the lead's object store may measure
  --max-staged N   most bytes one fetch may add
  --max-mirror N   most bytes the mirror may hold
  --remote         the clone belongs to another account and this account
                   cannot read it: the template's launcher reaches the
                   serving side, and what arrives is screened before it
                   enters the mirror (needs --policy)
  --policy FILE    the project's intake policy, owned by root (needs
                   --remote). The template must be the one it names, its
                   limits hold and a limit flag may only lower one, and its
                   numbers, login names and markers make the screen.

Prints the sizes, each ref update, and any ref outside the lead's namespace
that changed meanwhile, and for a remote fetch the policy's digest. Exit
status 1 when a limit is passed, the clone is refused, the template's
serve.repository path exists on this host or cannot be checked here, or
another fetch is running; for a remote fetch also when the policy or the
template is refused, the template serves a local tree, the screen refuses
what arrived (it names kinds and counts only), or the serving side refuses
the measure ("refused by the serving side: CODE"). Without --remote, a
template whose serve section names the lead's clone nowhere serves a remote
source and is refused before anything runs.
`,
	"connect": `Usage: ataniq-intake connect --socket PATH --project NAME --role NAME [--measure] [REPOSITORY]

The launcher of the collecting side of a remote fetch. The sandbox template's
serve section names it in place of git-upload-pack, and git starts it; the
fetch's measure starts it with --measure. It connects to the serving side's
socket PATH, checks that root owns the socket's folder and listens on it,
sends the project and the role, and then relays git's stream, or prints the
size of the lead's object store. It needs no state root, no git and no
template. REPOSITORY is the path that git appends; it is not used.

  --socket PATH    the serving side's socket: an absolute, clean path of at
                   most 107 bytes (required)
  --project NAME   the project (required)
  --role NAME      the lead's role (required)
  --measure        print the size instead of relaying git's stream

A refusal prints "ataniq-intake connect: refused: CODE" and exit status 1.
`,
	"serve": `Usage: ataniq-intake serve --project NAME --role NAME --clone PATH --max-source BYTES

Serve one connection of the exchange on the lead's side, with the connection
as standard input and output: check the view, the account and the clone,
measure it, and then answer a measure or start git-upload-pack. Only a unit
file starts it, as the lead's account inside its view, and outside that view
it refuses. It needs no state root and no template.

  --project NAME      the project (required)
  --role NAME         the lead's role (required)
  --clone PATH        the clone inside the view: /ataniq/clone/ and the project
                      name, and no other path (required)
  --max-source BYTES  most bytes of the clone's .git/objects (required)

A refusal writes "refused CODE" to standard error and exit status 1.
`,
	"classify": `Usage: ataniq-intake classify --policy FILE [--records DIR] [--allow-empty] < FILE.raw

List the changed paths of a merge that come to the owner: every path that is
not ordinary by itself under the policy, with its flags and their reasons. It
reads the changes from standard input, as raw records in the form that review
itself reads. It needs no state root and no git, and it starts nothing. Make
the input with this script, where TIP is what is merged into BASE:

  B=$(git --no-replace-objects rev-parse --verify 'BASE^{commit}') || exit 3
  T=$(git --no-replace-objects rev-parse --verify 'TIP^{commit}') || exit 3
  M=$(git --no-replace-objects merge-base "$B" "$T") || exit 3
  git --no-replace-objects diff-tree -r -z --raw --no-renames --no-ext-diff \
    --no-textconv --ignore-submodules=none --full-index \
    --end-of-options "$M" "$T" > FILE.raw || exit 3
  ataniq-intake classify --policy FILE < FILE.raw

Merge exactly the commit $T, not the name TIP, which can move after the
listing, and keep $B and $T with the listing. Each git command ends the script
by itself when it fails: merge-base, too, ends with status 1, when there is no
common ancestor, and that must not pass for the status 1 of classify.

Never use the porcelain 'git diff --raw' for it: that follows the setting
diff.renames and shortens the ids. Keep --ignore-submodules=none: without it a
.gitmodules can hide a changed submodule. Use a file and no pipe: a shell keeps
only the last status of a pipe, and an input that git cut short would pass for
a whole one.

  --policy FILE    the policy (required). Its owner is not checked: give the
                   tracked file as it is at BASE, never as it is at TIP.
  --records DIR    a records folder: under each listed path, also name the
                   intakes that signed it, and list the intakes of the policy's
                   project that were made under another policy or under none
  --allow-empty    take an input of no bytes as a merge that changes no path

Each flag may be given once. The input is at most 16 MiB and 100000 records.
The last line counts what was listed: "Listed: 2 of 5 changed paths; 1 intake
records of another policy", or without --records only the paths.

The listing judges the net change, one entry at a time. It does not see a path
that was added and removed again, the folder that a symbolic link stands for,
a size or a binary file: the review of each intake judges those.

Exit status, of classify alone and not of the git commands before it:
0 nothing is listed; 1 something is: read the listing; 2 usage;
3 everything else, with nothing on standard output: a policy, a records folder
or a record that cannot be read, an input over its bounds or in another form,
or an empty one without --allow-empty. One case of 3 can leave a part of a
listing: when standard output itself cannot be written. A whole listing ends
with the line "Listed: ...".
`,
	"branches": `Usage: ataniq-intake branches --state DIR --project NAME [--role ROLE]
                              [--state-owner UID]

List the lead branches (role, branch, commit) and the upstream branches of the
mirror. Names from a lead are printed escaped.

  --state-owner UID  read the state of another account. UID is the number of
                     the account: decimal digits, no sign, no leading zero, at
                     most 4294967294; a name or an empty value is a usage
                     error. The state root and the mirror must belong to it,
                     must not be writable by their group and must give others
                     nothing. They are only read. You trust that account: it
                     can change the mirror at any time.
`,
	"review": `Usage: ataniq-intake review --state DIR --project NAME --role ROLE --branch BRANCH
                           --target TARGET [--path-rule PATTERN]... [--diff]
                           [--records DIR [--records-owner UID]]
                           [--policy FILE] [--state-owner UID]

Review the lead branch ROLE/BRANCH against the upstream branch TARGET. Nothing
is checked out. It prints the base and tip commit ids, the review digest, the
commits, the changed paths, the verification records of the tip when you give
--records, and the section "Needs your sign-off": every path that needs its own
sign-off, with its kind, its reason and the exact --accept-path-sha256 argument
to paste. The path is on a line of its own above that argument, and not in it,
and every blank in it is shown as \x20.

The commits are read as the raw objects the lead wrote, and no text is
converted. A commit that has an encoding header other than UTF-8, or whose
headers are not in the form git writes, refuses the review (exit status 1); the
lead has to commit the branch again.

  --branch BRANCH     the lead's branch, as 'branches' prints it
  --target TARGET     the upstream branch the work goes to
  --path-rule PATTERN add a pattern to the execution-config set; may be
                      repeated. Give the same list to integrate: the digest
                      covers the paths that the rules flag, so a list that
                      flags other paths is refused there. A rule that flags
                      nothing changes nothing.
  --records DIR       your records folder, as for verify. With it, review
                      shows the gates (name and command) of the verification
                      records of the tip before the sign-off, so that you see
                      what a pass stands for, or says that none is recorded.
  --records-owner UID the records folder belongs to the account with this
                      number (written as for --state-owner, see 'branches -h')
                      and has mode 02750. It is only read. You trust that
                      account: a record in it is its word. The heading of the
                      records names it. Without this flag the folder must be
                      yours, with mode 0700.
  --diff              also print the sanitised patch of the change, after its
                      own heading, not indented and with tabs kept (the one
                      exception to the indented lead text)
  --policy FILE       review under the project's intake policy, owned by root.
                      Its rules hold (so --path-rule does not go with it), a
                      path that is not on its ordinary list and an executable
                      file are flagged as exec-config, an odd path as odd-path,
                      and the digest covers the policy. A policy that cannot be
                      read, or is for another project or role, is refused.
  --state-owner UID   read the state of another account, named by its number
                      (see 'branches -h'). It says nothing about the records
                      folder.

Under a policy the review also prints the policy's digest and a verdict:
"Verdict: ordinary", or "Verdict: needs-owner: " and each reason that applies
with its count. The exit status is 0 in both cases. The reasons:

  flagged    flags of the paths under "Needs your sign-off"
  binary     changed files that are binary
  too-large  bounds of the policy that the change passes, of commits, paths,
             bytes of patch and bytes of the largest new file; a change too
             large to measure passes them, and so does one whose measurement
             was stopped by its time limit, so that running the command again
             can change the verdict
  target     the policy does not allow the upstream branch as a target
  gates      the pass ran other gates than the policy's
  no-pass    the newest verification of the tip is no clean pass made under this
             policy, or --records was not given, or a check of the policy
             failed on the files of the tip (see below)

With --records, a check of the policy that failed on the files of the tip, on
this commit or another with the same tree, is final (see 'verify -h'). The
review then prints one line of its own before the verdict: "Failed check:
commit ID at TIME; final for this tree under this policy". The verdict has no
pass, whatever the newest record says, and the line of the newest record says
that it decides only when no check failed.

Names and paths are printed escaped, and the command unescapes what you type
for --branch, --target and --accept-path, so that a name with odd bytes can be
named exactly.
`,
	"verify": `Usage: ataniq-intake verify --state DIR --project NAME --role ROLE --branch BRANCH
                           {--gate NAME=COMMAND... | --policy FILE} --sandbox FILE
                           --records DIR [--records-readers] --work DIR
                           [--timeout D] [--tip ID] [--state-owner UID]

Run the gates on the tip of the lead branch in the verification sandbox of the
template FILE, in a scratch clone taken from the mirror. Each COMMAND is run
as /bin/sh -c COMMAND inside the verification sandbox, in the scratch clone,
never as you and never in your checkout. The result is stored in the records
folder and the outcome and the tail of the output are printed, escaped.

  --gate NAME=COMMAND  a gate; may be repeated; they run in order and the
                       first failure ends the run. NAME is lower-case letters,
                       digits and dashes.
  --sandbox FILE       the sandbox template file, written by you (required)
  --records DIR        your records folder: absolute, mode 0700, outside the
                       state root (required)
  --records-readers    a group may read the records folder. Root has prepared
                       it: it belongs to you, has the group of the readers and
                       has mode 02750, and any other mode is refused. The group
                       reads the records, with the ref names and the commands of
                       the gates, and not the raw output of a run. Without this
                       switch a folder of mode 02750 is refused.
  --work DIR           your work folder for the scratch folders: absolute,
                       mode 0700, outside the state root (required)
  --timeout D          time limit of the whole run, such as 30m
  --policy FILE        run exactly the gates of the project's intake policy,
                       owned by root, with the template that it names; another
                       template is refused before anything runs. The record
                       holds the policy's digest, which is printed too. Without
                       it at least one --gate is required.
  --tip ID             the full commit id that you mean to check. When the
                       branch is at another commit the command refuses with
                       "refused: tip-moved: the branch is at ID", before
                       anything starts. Any other form of the id is a usage
                       error.
  --state-owner UID    read the state of another account, named by its number
                       (see 'branches -h'). The records folder and the work
                       folder stay yours.

Under a policy a failed check is final for its tree: a run that ended by itself
with a status other than 0 after a gate had begun. The command prints one more
line for it, "Final: ...", and a later verify of any commit with the same files
is refused before anything starts, with "refused: check-failed-final: ...", the
commit and the time of the failed run; nothing is written. A change to the files
is checked on its own. These give no verdict and are run again: a run that was
stopped (a time limit, the output limit, an error of the sandbox), one that
ended before its first gate, and a pass whose output was cut. A new policy file
starts anew, also with the same gates, and so does a records folder that is
empty or another. Without --policy nothing of this applies.

Exit status 0 only for a pass. A pass is evidence, not proof.
`,
	"integrate": `Usage: ataniq-intake integrate --state DIR --project NAME --role ROLE --branch BRANCH
                              --target TARGET --tip ID --digest DIGEST --accept-change
                              [--accept-path-sha256 HEX]... [--accept-path PATH]...
                              [--path-rule PATTERN]... --records DIR
                              [--verifications DIR --verifications-owner UID]
                              [--policy FILE [--ordinary]]

Move the upstream branch TARGET to the tip of the lead branch, fast-forward
only, in the mirror. Your working checkout is not touched.

  --tip ID            the full commit id that 'review' printed (required)
  --digest DIGEST     the review digest that 'review' printed (required)
  --accept-change     you accept the change as a whole; needed for the
                      integration
  --accept-path-sha256 HEX
                      you accept one flagged path by its digest: the SHA-256 of
                      the raw bytes of the path, as 64 lower-case hex digits.
                      'review' prints it below each path under "Needs your
                      sign-off"; copy the flag and the digest from there, after
                      you read the path above it. The digest names the path
                      and not the change: --digest binds the sign-off to the
                      change. The command makes the review again and
                      looks the digest up among its flagged paths. It refuses
                      a review that moved, and a digest that no flagged path
                      has. Not with --ordinary.
  --accept-path PATH  you accept one flagged path that you type yourself, as
                      an escaped path, as an alternative to its digest. 'review'
                      does not print it as an argument to paste.
  --path-rule PATTERN the same list that you gave to review
  --records DIR       your records folder, mode 0700 (required). The intake
                      record is written there.
  --verifications DIR read the verification records from this folder of another
                      account, not from --records. It has mode 02750, is only
                      read, and must be another folder than --records and
                      outside the state root. A pass counts from here alone, and
                      it is the word of that account. Under a policy a failed
                      check counts from here and from --records.
  --verifications-owner UID
                      the number of the account that the folder belongs to,
                      written as for --state-owner (see 'branches -h'). It goes
                      with --verifications, and neither goes alone.
  --policy FILE       integrate under the project's intake policy, owned by
                      root: the one that review and verify were given. A target
                      that it does not allow is refused before anything else,
                      and develop, master, main and every branch below release/
                      or hotfix/ always are. The newest verification of the tip
                      must be a pass made under this policy. --path-rule does
                      not go with it.
  --ordinary          with --policy: the ordinary form. It integrates only a
                      change whose verdict is ordinary (see 'review -h') and
                      takes no path to accept, by --accept-path-sha256 or
                      --accept-path; --accept-change is still needed.
                      Any other change is refused, with the reasons:
                      "refused: needs-owner: flagged 1, too-large 1".

Under a policy without --ordinary it is the owner's form: each flagged path
needs to be accepted, and the size of the change does not matter. The record
holds the form and the policy's digest, and both are printed.

It refuses, and lists everything missing with the exact arguments to add,
when the sign-off is incomplete. A missing --accept-change is such a refusal,
not a usage error: exit status 1 lists everything that is missing, this flag
among it. It refuses when the tip or the upstream branch moved since the
review, or when the newest verification of the tip is not a pass. Under a
policy a check that failed on the files of the tip is final (see 'verify -h'),
and both forms refuse it with "refused: check-failed-final: ...", the commit
and the time of the failed run, whatever the newest record says. The ordinary
form looks for it before it judges the change, so that the reader is not sent
to the owner's form, which refuses it too. Exit status 1 for a refusal, also
when the lead branch is at the upstream branch already ("nothing to
integrate"). After a success it prints the gates of the verification that
allowed it.

Warnings are exit status 0, with the record printed and a line on standard
error: the update ended unclearly but the branch is at the tip and the intake
is recorded, or the record was written but its folder could not be synced. Do
not repeat the command. Exit status 3 when the update ended unclearly and the
upstream branch could not be read afterwards: it may have moved and no record
was written. Look at the branch with 'ataniq-intake branches' before you try
again. If the target is at the tip, the branch moved and no intake record was
written: keep the output of the command as the record of that intake.
`,
	"deliver": `Usage: ataniq-intake deliver --socket PATH --project NAME --role NAME
                             --kind result|log|letter --nonce HEX [--markers LIST] FILE

Put one file into the mailbox of a managed lead. It checks that root owns the
socket's folder and listens on it, sends the file and prints one line:

  delivered NUMBER   the file is in the mailbox under this number (status 0)
  refused WORD       it is not, and WORD says which check refused (status 1)
  unclear            the file went out and no answer came back (status 3)

After "unclear" type the same command again, with the same nonce and the same
FILE: a delivery that is there already gives its number and is not made twice.

  --socket PATH    the mailbox's socket: an absolute, clean path of at most 107
                   bytes (required)
  --project NAME   the project (required)
  --role NAME      the lead's role (required)
  --kind KIND      what FILE is (required): result, one JSON object of the
                   fixed form, at most 4 KiB; log, a raw log of any size;
                   letter, a text, at most 64 KiB
  --nonce HEX      32 lower-case hex digits that name this delivery; a new one
                   for each (required)
  --markers LIST   a JSON file {"markers_hex": [..]} with what keys and tokens
                   begin with, in hex, in the form of an intake policy
                   (required for a log and a letter, and not for a result). A
                   FILE that holds one of them is refused (secret)

Of a log the last lines that fit into 16 KiB are sent, each escaped and with
"| " before it.

FILE is a plain file of your account, not a link. A result and a letter hold
printable text and newlines only; other bytes are refused (text) and never
repaired, and so is the marker word of a message in any kind. The lead reads the file as information that
came by way of your account. It is not the owner's word and approves nothing.
`,
	"mail-serve": `Usage: ataniq-intake mail-serve --project NAME --role NAME

Serve one delivery to a lead's mailbox, with the connection as standard input
and output: check the account, the view and the text, and write one new file
into /ataniq/mail-in/NAME. Only a unit file is to start it, as the lead's
workload account inside its view, and outside that view it refuses. No such
unit exists yet. It never removes a file of the mailbox.

  --project NAME   the project (required)
  --role NAME      the lead's role (required)

Exit status 0 when the caller got a number and 1 for a refusal, with one line
on standard error in both cases.
`,
}
