// Package pushrequest checks one request of a managed lead and then sends the
// collected commit that it names to GitHub.
//
// # What is trusted
//
// Git and GitHub, and the files that the operator and the owner wrote. The
// request is a claim. Everything it says is compared with the bare mirror that
// ataniq-intake collects into, or with what GitHub answers at that moment. The
// mirror is only read. The program runs git in a bare repository that it makes
// for one start, in a folder beside the journal. It borrows the mirror's
// objects, so what it fetches from GitHub never enters the mirror, and no
// configuration, hook, graft or replaced object of anybody is used (see package
// gitenv). A start that takes the lock removes what killed ones left there.
//
// # The order
//
// [Program.Push] makes the checks a to l in the order of the guide and stops at
// the first that does not pass, with its fixed [Word]. a to f need this machine
// only and are what [Program.Check] makes. g to l ask GitHub. Then comes the
// push of one commit id to one branch, with git's lease on the commit that the
// branch must hold, and then GitHub is read again. Only that reading makes a
// push count as made. The end of git's own run does not.
//
// Two checks look further than one rule. The scan of a new branch takes this
// machine's develop as already public, as it cannot know better without a
// network. When GitHub's develop, read later, does not hold that commit, the
// scan is made again from GitHub's develop. And the content rule compares the
// files of the commit with those of GitHub's develop, not the changes: a branch
// can carry an old and weaker workflow file that none of its commits touches.
//
// The files of that rule are .github and a part of the owner-first files of the
// project's intake policy, which the settings choose by its own patterns. The
// policy is read with the loader and matched with the code of package policy.
// The other owner-first files that differ are named in an outcome for the
// reviewer and stop nothing.
//
// # Effects and the journal
//
// There are three effects: the push, the start of the test workflow, and the
// deletion of a feature branch whose merge is in GitHub's develop. Each has
// a line in the journal that is written and synced before it, and one after it.
// One lock covers the whole command. So after a crash or a lost reply:
//
//   - A push that was announced is looked for on GitHub. If the branch holds the
//     commit, the push counts as made. If it still holds the old commit, every
//     check is made again, and the push with the same lease. If it holds another
//     commit, the word is unclear and nothing goes on.
//   - A request with a new nonce for what an earlier one pushed makes no effect
//     when GitHub's branch still stands at that commit. The journal notes it with
//     the nonce of the earlier one. Its run is checked with the other runs of
//     the commit before giving a pass.
//   - A start that was announced is never made again by the program, because
//     GitHub gives a start no number of ours to ask for. Its run is looked for:
//     the one run that a start by hand made on the branch after the runs that were
//     listed before. When there is none for ten minutes the start counts as lost,
//     and the operator can start again with [Program.Again].
//   - A deletion that was announced is looked for on GitHub. If the branch is
//     gone, it counts as made. If it still stands at the tested commit, Push reads
//     every condition anew and tries again with the same lease. Whatever becomes
//     of it, the push of the merge stays what it is.
//
// A run is judged by all its attempts and by its jobs. A step that failed is a
// failed test and is final for the commit, whatever the name of the branch that
// it was pushed to: no push of that commit, and no merge of it, is made after it.
// That holds for every noted run, also where a start has more than one and none
// of them can let the commit pass. A pass waits for every run to end and
// every attempt to be read. An incomplete listing or history stops a new
// start too.
//
// # What is shown
//
// An [Outcome] is what may go back to the lead. It holds fixed words, commit
// ids, numbers and times, the branch name in its strict form, and for the word
// owner-first some paths, in printable ASCII without blanks. The journal holds
// the same. Other errors are for the operator. They never hold what git,
// a scanner or GitHub wrote. They never show a key or a token.
//
// The App signs in with its private key. Each push or deletion uses
// a fresh installation token for Contents and Workflows. The runs use a
// separate token for Actions. Both grants are for one repository only.
// Tokens go in headers over TLS. The clients follow no redirect and use
// no proxy. The program tries to revoke every token when the command ends.
//
// # The results
//
// After [Program.WriteResults] each outcome that the mailbox of the lead takes
// (package mailboxwire) is also written as one file, whole or not at all. The
// name and the nonce of the file follow from its content, which names the
// request. The time in it is the one of the journal line that the outcome comes
// from. Such a start notes in its journal lines what else a result needs: the
// fitted names of the jobs that did not pass, and GitHub's develop as it was
// read. It notes too for which request a result is wanted, and each file once it
// is whole on the disk. So a later start writes the same file when a final word has
// none yet. A result noted as written stays delivered. A missing pass first
// needs another check of every run of the commit. The names of the jobs come
// from the workflow file of the commit and leave this package only in the small
// alphabet of a result. A result that cannot be written changes nothing: the
// error waits in [Program.ResultsErr] until the command is done. Nothing here
// delivers a result.
//
// # What it does not do
//
// The App's key binds this program. It cannot bind the account that runs it.
// Whoever can read the key can push without the program. Only this program
// waits for the owner's acceptance of changes to workflow files. GitHub's
// rulesets can guard master and tags separately. The program does not judge
// what the code does or make the review it asks for. A scanner is only as
// good as the command that the settings name.
package pushrequest
