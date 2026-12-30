// Package leadrecord is the file format of a recorded lead: the frames that the
// holder sends to a client ([wire.ToClient]), each with the time it came.
//
// The package is pure. It works on [io.Reader] and [io.Writer], opens no file
// and reads no clock. Where a segment is kept, when a new one starts, how large
// one may grow and who may read it are its callers' affair. A segment holds the
// raw screen of a lead, so it holds every secret that the screen showed. The
// header holds none.
//
// # Segment
//
// A segment starts with a header and plays alone, because its first frame is a
// snapshot. All numbers are big-endian and all checksums are CRC-32 (IEEE).
//
//	 8  the text "ataniqLR"
//	 4  format version
//	 8  start, wall clock, in milliseconds since 1970 UTC
//	 8  role epoch of the launch
//	32  launch intent, as lower-case hexadecimal text
//	 2  columns of the terminal at the start
//	 2  rows of the terminal at the start
//	 1  length of the lead's name, 1 to 128
//	 .  the lead's name
//	 4  checksum of all of the above
//
// Records follow until the end of the file:
//
//	8  time since the start, in nanoseconds
//	4  checksum of the frame's payload
//	4  checksum of the 12 bytes before it and the 5 bytes after it
//	5  frame header: type and payload length, as package wire has it
//	.  payload
//
// # End and damage
//
// A holder can be killed while it writes, so a segment that stops inside its
// header or inside a record ends normally there: the reader returns [io.EOF],
// and [Reader.CutOff] says that something was cut. Anything else that is wrong
// is [ErrDamaged]. The second checksum of a record keeps the two apart: without
// it a damaged length would swallow the records after it and look like a cut-off
// end.
//
// Nothing is synced, so after a power loss a file may end in zero bytes where
// its last writes should be. The zeros start at a block boundary, at the start
// of a record or inside one. Two cases are therefore also a cut-off end:
//
//   - a record whose head has a wrong checksum, when every byte from its start
//     to the end of the file is zero, at most [MaxZeroTail] of them;
//   - a record whose head is right and whose payload has a wrong checksum, when
//     it ends exactly at the end of the file and its payload ends in 1 to
//     [MaxZeroTail] zero bytes.
//
// A file of zeros only holds nothing to show, as one cut inside its header.
// More zeros, any other byte after them, or a record after them, are damage.
// Either way the records before are returned. The second case has one cost: a
// damaged last record whose bytes end in zeros reads as a cut-off end.
//
// The version is read before the header's checksum, because another version
// may have another header. A damaged version field therefore reads as
// [ErrVersion], not as damage.
//
// The checksums find accidents. They prove nothing about who wrote the file.
//
// # Hostile input
//
// The reader trusts no byte. It checks each length against a fixed bound before
// it allocates, and a payload's buffer grows only as its bytes arrive. It holds
// one frame at a time. It does not look into a payload: the caller decodes it
// with package wire, checks the output positions, and leaves the content of a
// snapshot or an output to a confined renderer.
package leadrecord
