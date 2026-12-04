// Command ataniq-desk is the desk's one process on the AI host: the login shell
// and forced command of the desk account, and the renderers it starts.
//
// This command is provisional and unqualified. It is one binary in two parts.
// The broker (no argument) holds the parent and its view streams on the daemon's desk
// socket, reads the keyboard and draws the screen. A renderer (the argument
// "render", given only by the broker to a copy of itself) turns the output of
// one lead into a grid of cells under a seccomp allow list and Landlock; see
// docs/desk-control.md.
//
// The broker treats everything it is handed as untrusted. It makes itself
// non-dumpable first, clears its environment and keeps only a checked TERM,
// refuses to run unless its input and output are terminals, ignores its
// arguments and SSH_ORIGINAL_COMMAND, and takes the daemon's socket and user
// from a root-owned file. It sends the daemon nothing before the socket's
// listener is root's (the system manager made it) and the daemon's first
// frame, its greeting, came with that user's kernel-checked credentials. It
// starts no process but its own renderers, and exits on hangup or when its
// terminal fails.
//
// The command imports no approval, owner-channel or scratch-writer package
// and has no file with a build tag: tests/ checks its whole import closure.
//
// A renderer refuses every descriptor but its three pipes, so the runtime
// must not hold one of its own. Since Go 1.25 a runtime in a cgroup that has
// the cpu controller (or the cgroup v1 CPU-limit files) opens the cgroup's CPU
// limit for its container-aware GOMAXPROCS and keeps it open, close-on-exec, at
// the lowest free number, which is 3 in a renderer: it would end every view
// with "view failed". The command turns that default off in the program itself
// (containermaxprocs=0), as the holder and the probe do; a GODEBUG setting in
// the environment overrides the directive, and the broker clears its own.
//
//go:debug containermaxprocs=0
package main
