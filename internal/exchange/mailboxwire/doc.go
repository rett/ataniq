// Package mailboxwire holds the lines that the two halves of a mailbox
// delivery say to each other, the closed lists of the words they refuse with,
// the kinds of a delivery with their limits, and the one form of a result.
//
// # The lines
//
// The calling side sends one hello and then the body:
//
//	ataniq-mail 1 PROJECT ROLE KIND NONCE SIZE SHA256
//
// PROJECT and ROLE each pass the name rule of sandboxplan
// ([sandboxplan.ValidName]). KIND is "result", "log" or "letter". NONCE is 32
// lower-case hex digits that the caller chose for this delivery. SIZE is the
// number of bytes of the body, with no sign and no leading zero except for "0"
// itself, and SHA256 the 64 lower-case hex digits of their SHA-256. After the
// newline come exactly SIZE bytes, and then the caller closes its write side.
//
// The serving side answers with one line and closes the connection:
//
//	ataniq-mail 1 delivered NUMBER
//	ataniq-mail 1 refused WORD
//
// NUMBER is the number of the file, 8 digits as in its name and never
// 00000000. WORD is one of the serving codes ([ServeCodes]). Nothing else ever
// goes back: no name, no path, no list, no content and no count. A serving
// side that cannot tell whether the file will stay closes without an answer.
//
// Every line ends with one newline, its only one, and is at most [MaxLine]
// bytes with it. Words are separated by one space. A line that is not exactly
// one of these forms is refused by [ParseHello] and [ParseAnswer], and
// [FormatHello] and [FormatAnswer] write only lines that the parsers accept.
// The first word is not the one of the commit exchange (exchangewire), so
// neither side of the one takes a line of the other.
//
// ParseHello does not judge SIZE against the limit of the kind ([MaxBody]):
// the serving side does, with a word of its own.
//
// # The codes
//
// The serving codes name the check of the serving side that refused. The
// caller codes ([CallerCodes]) name a check of the calling side; they never
// travel on the connection. Both lists are closed, so a caller that prints a
// parsed code prints a word of the lists and never bytes that the other side
// chose.
//
// # The result
//
// [Result] is what the coordinating side says of one request to push, for the
// kind "result". Its key "word" is a word of a closed list ([Words]) and says
// how far the request came or which check refused it. Its key "request" is the
// nonce of that request; the key "nonce" is the one of the delivery. "project" and
// "role" name the lead that asked, and both halves refuse a result for another
// one with [CodeProject]. The other values are one more fixed word, a branch and job names of small alphabets, hex commits,
// numbers and UTC times; there is no key for free text.
// [FormatResult] writes its one form and [ParseResult] accepts exactly the
// bytes that FormatResult writes, so an unknown, doubled, missing or
// differently written key is refused, and so is any other order or spacing.
// The program that makes a result uses the same type. How the form may grow is in
// the guide, docs/lead-mailbox.md: this strict reader and the writer change
// together.
//
// The package does no I/O but the reading of a line.
package mailboxwire
