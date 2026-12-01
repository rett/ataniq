// Package heldtext keeps the side texts of desk sends (internal/inject/command,
// N4 3.3, F2.3): one file per command id in one folder, so that a desk send's
// text is never in the journal and is deleted when the send ends. Dir is a
// command.TextStore.
//
// The folder is the caller's: the daemon passes the path that
// internal/hostlayout names, and this package names no path. Open refuses a
// path that is relative or not clean, a symlink, anything but a directory, a
// folder that the effective user does not own, and a folder with any group or
// other permission bit; it then holds the folder through os.OpenRoot, so no
// name leads out of it.
//
// Put refuses an id that does not match command.ValidName, a text over the
// size bound, and an id that has a text. It writes the text to ".tmp-<id>"
// (removing a stale one first), created exclusively with mode 0600 set after
// the create so the umask cannot widen or narrow it, syncs the file, renames it
// to the id and syncs the folder, so the text is durable when Put returns nil.
// Get refuses a symlink, anything but a regular file, a file over the bound, a
// mode other than 0600 and a file of another owner, and checks that the file
// it opened is the one it examined; a missing text is command.ErrTextMissing.
// Remove of a missing text is not an error, and syncs the folder otherwise.
// List returns the names that match command.ValidName, never a ".tmp-" one,
// and ignores every other name. SweepTemp removes every ".tmp-" file, which a
// crash between the sync and the rename leaves; command.RestoreDesk calls it
// (command.TempSweeper) with its sweep of the texts no send needs.
package heldtext
