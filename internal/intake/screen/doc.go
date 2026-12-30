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
// commit. Every tip must be a commit of the repository: a tip that is a
// tree, a blob, a tag or missing makes the check fail with an error (no
// refusal), as rev-list would skip it and its content would pass unjudged.
// Every new commit is judged on its own, not only the net change of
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
// A record is judged unless it is one of a merge whose path equals a
// parent's: such a record is not judged at all, its path not searched
// either. Of each judged record, the path is searched for the markers, a
// deleted entry's too; every other judgement looks at the new side only and
// skips a deleted entry. The kinds:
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
//   - login-marker: a marker in the content of a file object, in a commit
//     object, in a ref name, or in the bytes of the whole path of a record
//     (the names of its files and folders), searched for every judged
//     record, a deleted entry's too.
//
// The content of a file object is judged when it is new in a record: its id
// differs from the old side's, or the old side was no file. An object is
// judged once, however many records name it. The executable bit is not
// refused here.
//
// The known commits must include the commit the lead's tree was cloned
// from. Otherwise the project's own history counts as new, and a project of
// more than Config.MaxCommits commits is refused with the kind limit alone.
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
// Six git runs at most, whatever the number of commits: cat-file
// --batch-check of the tips, rev-list, cat-file --batch of the commits,
// diff-tree --stdin, cat-file --batch-check and cat-file --batch of the
// files. Every list of ids goes on standard input.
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
// the limit of one file (which is refused for its size anyway).
//
// Nor does it see the mode bytes of a tree object. git reads the mode of a
// tree entry into one of a few normal forms, and diff-tree prints those: a
// stored 100664 or 100600 reads as 100644, a mode with an owner execute bit
// as 100755, and a type git does not know as 160000 (the kind submodule). So
// the kind "mode" is a backstop that judges what git reports. git's own
// object check of the fetch only warns of a bad mode (badFilemode) and does
// not refuse it either. That is harmless here: git checks such an entry out as
// a plain or an executable file whatever the tree stores, and the mode of
// every entry the screen judges is one of the four.
package screen
