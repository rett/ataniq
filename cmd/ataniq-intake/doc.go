// Command ataniq-intake is the owner's command for the reviewed intake of a
// managed lead's work.
//
// A managed lead works in its own clone, inside a sandbox, and its branches
// are untrusted. The only way out of the lead is the exchange mirror, a bare
// repository that Ataniq keeps in its state folder. This command moves work
// from a lead into the owner's upstream branch in steps that the owner types:
// init makes the mirror, fetch brings a lead's branches into it, branches
// lists them, review shows what a branch changes and which paths need their
// own sign-off, verify runs the gates in a sandbox, and integrate moves the
// upstream branch to the reviewed tip, fast-forward only. The sign-off is made
// of arguments. The command never asks a question.
//
// It has eleven subcommands. Besides those six, connect and serve are the two
// halves of a remote fetch, which the owner does not type: git starts connect
// as the launcher that a sandbox template names, and a unit starts serve on
// the lead's side, inside its view, for each connection. classify lists the
// changed paths of a merge that come to the owner under a policy, for a look
// before the merge. deliver and mail-serve are the two halves of a mailbox
// delivery, the one way into a lead's sandbox for a text: the coordinating
// lead's account runs deliver with one file, and a unit is to start mail-serve
// on the lead's side for each connection; no such unit exists yet. connect,
// serve, mail-serve and classify alone read standard input: for the first two
// it carries git's stream, for mail-serve the delivery, for classify the raw
// records of git diff-tree. The others never read it.
//
// Everything a lead wrote is hostile. Every line of output that holds lead
// text is escaped with the leadtext package, sits on an indented line, and is
// under a heading that carries leadtext.Label. A line that starts in the first
// column is the command's own. The one exception is the patch that review
// --diff prints: it follows its own heading, is written unindented through the
// lead-text writer, which keeps its tabs, and every line of it starts with a
// diff marker or is diff content, so none can pass for a heading.
//
// The command only parses its arguments and calls the packages of the
// exchange, the mirror and the intake. It starts no process and opens no
// socket itself, and an import test keeps it that way: connect, serve, deliver
// and mail-serve only build the configuration of exchangeconnect,
// exchangeserve, mailboxconnect and mailboxserve from their flags and call
// them. As the owner, git runs only through those
// packages, in the mirror, never in a lead's tree; serve runs as the lead's
// account and hands the connection to git-upload-pack in the lead's clone,
// through exchangeserve. Sandbox commands come
// from a template file that the owner wrote; without a usable template the
// commands that need a sandbox refuse, and nothing runs unsandboxed. No
// sandbox is shipped or qualified with this command.
//
// The owner's working checkout is never touched. It gets the commits by its
// own fetch from the mirror.
//
// With --policy, review and verify work under a project's intake policy, a
// file that root owns (package policy): the review flags every path that is
// not on the policy's list of ordinary paths and says whether the change is
// ordinary or the owner's, with the reasons, and verify runs exactly the
// policy's gates with the template that it names. integrate has two forms
// under a policy: the owner's, with a sign-off of each flagged path, and with
// --ordinary one that takes only a change whose verdict is ordinary. Both
// refuse a target that the policy does not allow, and a pass that was not made
// under the policy. A failed check of the policy is final for the files it ran
// on: verify does not repeat it, review shows it and counts no pass, and both
// forms of integrate refuse it. A run that gave no verdict (stopped, ended
// before its first gate, or a pass with cut output) may be repeated. The flag
// selects the form by being given; without it the
// three work as they do without a policy. The command cannot tell who typed
// it, and the mirror and the intake records belong to the account that runs it:
// the ordinary form guards against a slip or a misled caller, and is no fence.
//
// With --state-owner, branches, review and verify read the state root and the
// mirror of another account, named by its number, and write neither. A second
// account can read only a mirror that init --readers made. The work folder
// stays the caller's own, and so does the records folder of verify. fetch,
// integrate and init write into the state and do not have the flag. Without it
// the state belongs to the caller, as above.
//
// The records can be shared in the same way. With --records-readers, verify
// writes them into a folder of the caller that root prepared for a group to
// read, and with --records-owner, review reads the folder of the account with
// that number. integrate takes the checks from such a folder with
// --verifications and --verifications-owner: a pass counts from there alone, a
// failed check that is final from there and from the caller's own records,
// where the intake record goes. Without these flags a records folder belongs to
// the caller alone, and one that a group may read is refused.
//
// Before the sign-off, review shows the gates of the verification records of
// the tip when it is given the records folder, and after an integration the
// gates of the verification that allowed it are shown, so that the owner sees
// what a pass stands for.
//
// Exit statuses: 0 success, also when the branch moved and the intake is
// recorded but the update ended unclearly or the records folder could not be
// synced (a warning on standard error); 1 a refusal that the owner can act on
// (sign-off incomplete, not verified, a failed check that is final, not
// ordinary, moved, a tip that is not the one asked for with verify --tip,
// nothing to integrate, a limit, a
// hostile tree, a commit that names an encoding other than UTF-8 or is not in
// the form git writes, a template path that exists on the host, busy, no
// usable sandbox, a policy or a template that is refused); 2 usage; 3 any other failure, among them an update whose
// outcome is unknown: the owner looks at the upstream branch with branches
// before trying again. classify has statuses of its own meaning: 0 nothing is
// listed, 1 read the listing, 2 usage, and 3 everything else, with nothing on
// standard output. For deliver 3 means that the outcome is unclear.
//
// The command is provisional.
package main
