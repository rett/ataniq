// Package deskgrid is what the desk broker and its renderers say to each
// other, and what the broker does with it before anything reaches the screen.
//
// A desk renderer reads lead output, which is hostile text, and may be taken
// over. The broker, which holds the control connection, therefore never parses
// that output and never trusts the renderer's picture of it. Three pipes join
// them: framed lead bytes go to the renderer ([WriteFrame], [ReadFrame]), a
// grid of cells comes back ([EncodeGrid], [DecodeGrid]), and the renderer's
// stderr is a bounded log. The grid carries no escape sequence and no width:
// a cell is one printable rune, two colours and a set of attributes, each
// checked on decoding, and a grid that breaks a rule is refused as a whole.
//
// Older rows, which scrolled off the lead's screen, go in as one history
// ([WriteHistory], [ReadHistory]): bytes this package does not look into, in
// chunks that nothing may interrupt, as a snapshot goes. A scroll
// ([ScrollPayload], [ParseScroll]) goes in to ask for an older part, a newer
// one or the live one, and says how many rows the pane shows. The grid that
// comes back says how far up it is and how many rows the renderer keeps
// ([Grid]). The broker treats these numbers as the renderer's claim and uses
// them for words only, never for a position on the screen.
//
// The broker lays a grid out itself ([Draw]): it measures every rune with its
// own table, clips the picture to the pane it gave that renderer (not to the
// terminal), moves the cursor explicitly to the start of each row, and writes
// only the few sequences it builds from validated numbers. A renderer that
// lies about widths or sizes can spoil its own pane and nothing outside it.
// Text that comes from the daemon in other frames, and that a lead may have
// written, passes through [FilterText] before it is drawn.
//
// While the daemon runs in the dev launch mode the broker draws [DevBand]
// last on every frame, on row 1, and moves its own header down a row; the
// band's line ([DevBandText]) is the one rule the console's band uses too.
//
// The package has no file, process or network access.
package deskgrid
