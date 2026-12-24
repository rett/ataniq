// Package screen judges the new commits of a fetch from a managed lead
// before they move into the exchange mirror.
//
// # Where it runs
//
// A fetch brings a lead's commits into a staging repository that Ataniq made
// and owns. The screen runs there, with git plumbing through package gitenv,
// and never in a lead's own repository: it reads objects that are already
// stored, and it trusts nothing of a lead's configuration, hooks or work
// tree. The fetch calls it through an interface (see internal/mirror) with
// the names of the fetched refs, their tips and the commits the mirror
// already holds.
//
// # What it judges
//
// The new commits are those reachable from the tips and not from a known
// commit. Every new commit is judged on its own, not only the net change of
// a branch: a link that one commit adds and the next removes still enters
// history. For each new commit the screen reads
//
//   - the raw commit object, which is searched for the markers: the message
//     and the author and committer lines;
//   - its change against each parent, and for a root commit against the empty
//     tree. For a merge only the paths that differ from every parent count: a
//     path that equals one parent came in with that parent, and was judged in
//     the commit that brought it, or is known.
//
// The new side of every change is judged (a deleted entry is not):
//
//   - mode: a mode other than a file (100644), an executable file (100755), a
//     symbolic link (120000) or a submodule (160000);
//   - link: a symbolic link; submodule: a submodule entry;
//   - name: a path that intake.OddPath flags, an element longer than 255
//     bytes, a path longer than 4 096 bytes, an empty element, "." or "..",
//     or an element that reads ".git" after ASCII lower-casing and after
//     removing its trailing dots and blanks;
//   - login-name: an element that is one of the configured login names;
//   - large-file: a file object over the limit of one file, judged by its
//     size before any of its content is read; a commit object over that
//     limit is large-file too and is not searched;
//   - login-marker: a marker in the content of a file object, in a path, in
//     a commit object or in a ref name.
//
// An object is judged once. The executable bit is not refused here.
//
// # What a refusal is
//
// One finding refuses the whole fetch: [Screen.Check] returns nil or one
// [*Refusal], which counts the findings of each [Kind] and says nothing else.
// No error of this package holds a path, a name, an object id or a byte of
// content, also not an error about a failed git run, because an agent reads
// the refusal and a lead chose those bytes. A limit is the kind "limit": too
// many commits, change records or bytes to read, or file entries that hold
// too many bytes in all, or a git run that wrote more than its output cap.
// The entries count the size of a file at each record that names it, so one
// object at many paths counts at each, as a checkout would write it at each.
// Once a limit on commits, records, output or the commit objects is reached
// the screen stops, so the counts are those found until then. A check that
// runs out of Config.Timeout, or whose context ends, is an error and no
// refusal.
//
// # How it runs git
//
// Five git runs at most, whatever the number of commits: rev-list, cat-file
// --batch of the commits, diff-tree --stdin, cat-file --batch-check and
// cat-file --batch of the files. Every list of ids goes on standard input.
// Each run has the time left of the check and a cap on its output, and its
// output is read as it arrives: content by the size in the header of each
// object, never by lines, and none of it held.
//
// # What it cannot find
//
// The search for markers and names is a plain search for the configured
// bytes. A login that the lead re-encoded (split by a line break, written
// backwards, in another case or encoding, compressed) is not found, nor a
// marker in an object the screen does not read: a tag object, or a file over
// the limit of one file (which is refused for its size anyway). git reads
// the mode of a tree entry into one of a few normal forms (a tree object
// that stores 100664 reports 100644), so the kind "mode" judges what git
// reports, not the bytes of a tree object.
package screen
