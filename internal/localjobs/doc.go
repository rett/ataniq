// Package localjobs is the core of scheduled work: the times that a user types,
// an agent's jobs with the results of their runs, and the rule for what to do
// now. It has no command, starts no process and no unit, and reads no clock: the
// caller says what time it is.
//
// An instruction and the text of a result are data. Nothing here acts on them,
// and [Printable] makes them fit for a terminal.
package localjobs
