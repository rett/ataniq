// Package exchangewire holds the lines that the two halves of an exchange
// say to each other before git's own stream starts, and the closed lists of
// the codes they refuse with.
//
// # The lines
//
// The collecting side (the launcher) sends one hello:
//
//	ataniq-exchange 1 MODE PROJECT ROLE
//
// MODE is "measure" or "pack", and PROJECT and ROLE each pass the name rule
// of sandboxplan ([sandboxplan.ValidName]). The serving side answers with
// one line:
//
//	ataniq-exchange 1 ok
//	ataniq-exchange 1 size N
//	ataniq-exchange 1 refused CODE
//
// N is a decimal count of at most [MaxSizeDigits] digits (the most that the
// collecting side's measure parser reads), with no sign and no leading zero
// except for "0" itself. CODE is one of the serving codes ([ServeCodes]).
// After an ok line git's stream follows on the same connection; after the
// others the serving side closes it.
//
// Every line ends with one newline, its only one, and is at most [MaxLine]
// bytes with it. Words are separated by one space. A line that is not
// exactly one of these forms is refused by [ParseHello] and [ParseAnswer],
// and [FormatHello] and [FormatAnswer] write only lines that the parsers
// accept, so a formatted line always parses back to the same value.
//
// # The codes
//
// The serving codes name the check of the serving side that refused. The
// launcher codes ([LauncherCodes]) name the check of the launcher that
// refused; they never travel on the connection, and an answer that carries
// one is refused like any other line outside the forms. Both lists are
// closed: a code outside them never parses, so a caller that prints a parsed
// code prints a word of the lists and never bytes that the other side chose.
//
// # Reading a line
//
// [ReadLine] reads one line one byte per read, so that it never takes a byte
// past the newline: on the connection, the bytes after the answer are git's.
//
// The package imports the standard library, the name rule of sandboxplan and
// the frame of a line from wireline only.
package exchangewire
