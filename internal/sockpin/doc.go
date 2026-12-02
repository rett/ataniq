// Package sockpin is the one way a managed process reaches a holder's socket:
// it pins one entry beneath an open folder, checks that the entry is a socket,
// and connects a stream socket through the pin.
//
// A pin is an O_PATH descriptor on the entry, opened beneath a folder
// descriptor the caller holds, without following a link. The type and the
// identity (device and inode) are read from the pin, never from the name.
// Connect then dials /proc/self/fd/N, N being the pin, so the address is the
// same few bytes at any path length (a pathname socket address holds 107 bytes,
// and a launch folder's control socket is 114 bytes on the dev layout) and no
// name is looked up again between the check and the connect.
//
// What a pin proves: the socket a Connect reaches is the inode that was
// checked, whatever is done to the entry's name afterwards (unlinked, replaced
// by another socket, replaced by a link). While a pin is open its inode cannot
// be freed, so its ID cannot be given to another socket. OpenExpect refuses an
// entry whose ID is not the one the caller expects.
//
// What it does not prove: who listens. The peer check, before the first byte,
// is the caller's. Nor does it prove that the folder was the right one: the
// caller opens the folder, judges it and passes its descriptor; the package
// opens no folder and takes no path. A name is one plain entry name, never a
// path.
//
// A full listener queue is reported as ErrBusy at once. The package has no
// clock and no wait; a caller with a deadline retries under its own clock.
//
// /proc must be mounted where the caller runs. A missing /proc is an error of
// Connect, never a fallback to a path.
//
// Connect returns a plain descriptor, not a net.Conn. The package imports the
// standard library and golang.org/x/sys/unix only, and no net, because the
// lead sandbox's probe links it and may not import net; a caller that needs a
// net.Conn wraps the descriptor itself. No error text holds an entry's name,
// a folder's path or a descriptor's target; callers map the errors of this
// package to their own codes.
package sockpin
