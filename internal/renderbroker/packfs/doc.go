// Package packfs loads the render broker's installed packs from the host
// into the in-memory filesystem form the core reads (rbpack.LoadRules and
// rbstate.Deps.Packs take an fs.FS), through the no-follow walk of formats.md
// section 2.4.
//
// # The walk
//
// The root is acquired component by component, from / for an absolute
// spelling and from the working directory otherwise: each component is
// opened with O_PATH|O_NOFOLLOW relative to the previous one and checked with
// fstat, so a link anywhere in the root path, the root included, is refused
// (LINK). Empty and "." components are ignored; a ".." component is refused
// (ROOT_INVALID). Below the root every name comes from the directory's own
// listing and is opened with openat from its parent's descriptor, never
// through a path, so nothing outside the root is reached: the name is first
// opened O_PATH|O_NOFOLLOW and its status taken (the listing), and a
// directory or regular file is then opened for reading with O_NOFOLLOW and
// its fstat must show the same type, mode, owner, device and inode as the
// listing (CHANGED otherwise). A symbolic link is refused (LINK), and so is a
// FIFO, socket, device or any other file that is neither a regular file nor a
// directory (SPECIAL_FILE). An entry on another device than the root, a mount
// point inside the pack, is refused (OUTSIDE_ROOT). The root and every entry
// must be owned by root (OWNER) and carry no group or world write bit and no
// setuid, setgid or sticky bit (MODE), and a regular file must have one link
// (HARD_LINK): a second link would let whoever holds it change the bytes from
// outside the walk. Two names of one directory equal under ASCII case
// folding are refused (CASE_COLLISION). The entries then go through
// rbpack.BuildManifest, which applies the remaining rules of section 2.4
// (path spelling, depth, file/directory clash, empty pack) and computes the
// skill-manifest/1 digest.
//
// File bytes are read once, into memory, and the digest is computed over
// those bytes: what the core later reads from the loaded form is exactly what
// was hashed, whatever happens on the disk afterwards.
//
// # The registry
//
// The installed packs live as directories in one packs folder, root's
// configuration (hostlayout RenderPacksDir), never in the broker's state
// folder: the owner installs each pack there by hand as root. LoadRegistry
// acquires the folder the same no-follow way, refuses a folder that is not
// root's (OWNER) or that its group or the world can write (MODE), refuses any
// entry that is not a directory, loads every pack from the folder's
// descriptor and maps each pack's skill-manifest/1 digest to its loaded form.
// Two packs with one digest are refused (DUPLICATE_PACK). Any refused entry
// refuses the whole folder: the broker never runs on a partly loaded set.
//
// # The owner
//
// Load and LoadRegistry, the loaders of the service, require root (uid 0) as
// the owner of the folder, every pack and every entry. The packs carry the
// hosts a job may reach and the pricing rules, so the broker's own account
// must not be able to change them. A test that makes packs in a temporary
// folder, owned by its own uid, names that uid in Options.Owner.
package packfs
