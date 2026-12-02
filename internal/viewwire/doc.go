// Package viewwire is the line form of a desk view stream: the one grammar
// that the daemon, which relays a managed holder's screen, and every desk
// client that shows it decode (the N4 control note, section 2.1 rule 4 and
// section 2.2).
//
// A desk principal asks [OpViewOpen] on its live control connection and gets
// a single-use view token ([OpenResult]); it opens a view stream with that
// token ([EncodeOpen], answered as [DecodeOpenAnswer] reads it). The answer's
// conn is the stream's eight-digit display ID, and a refusal is one of the six
// codes clientapi sends on the first line of a desk stream; any other answer
// is [ErrLine], whose text holds nothing of the line. The daemon
// then copies the holder's frames onto the stream, in order and unparsed: each
// holder-to-client frame becomes one or more JSON lines of the form
//
//	{"protocol":"ataniq.client/2","frame":"view","seq":1,"type":"welcome","part":0,"last":true,"data":"..."}
//
// in that member order. seq counts every line of the stream from 1, the end
// line included. type is the lower-case name of a holder-to-client frame type.
// part counts the lines of one frame from 0 and last is true on its final
// line; a frame's parts are consecutive lines of one type. data is standard
// base64 with padding of at most [MaxPartBytes] payload bytes, so that every
// line fits a response line of the desk protocol; it is empty only for a frame
// of one part. The stream ends with at most one end line,
//
//	{"protocol":"ataniq.client/2","frame":"view-end","seq":9,"reason":"holder-ended"}
//
// whose reason is one of a closed set ([EndReasons]). Nothing follows it.
//
// [Encoder] writes the lines and [Reader] reads them back into whole frames.
// The reader is strict: a line in any form but the one the encoder writes, a
// gap or repeat of seq, a part out of order, a type change inside a frame, a
// frame whose size passes the cap of its type (refused as soon as it passes,
// before more is allocated) and anything after an end line are refused. Each
// whole frame is then read again by the reader of [wire] as if it came from
// the holder's socket, so a relayed frame meets the same minimum, maximum and
// direction rules. Errors wrap [ErrLine] or [ErrTooLarge] and never hold the
// data of a line; an end line is an [*EndError].
//
// The package opens no file, process, socket or clock and logs nothing.
package viewwire
