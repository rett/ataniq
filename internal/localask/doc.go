// Package localask holds the questions that agents on this machine ask their
// user, until the user answers them. An agent's client asks with the JSON of
// its permission hook. Parse turns that into text that is safe to show, a
// Queue keeps the question open, and a Result is what the client gets back.
//
// The package has no HTTP, no socket and no clock. It does not know who
// answers: the caller must have checked that before it calls Queue.Answer.
// The agent's name also comes from the caller, never from the client's JSON.
//
// Every string of a Question is the agent's text, even the tool's name. The
// strings hold no control character and no character that is known to print as
// nothing, but the words can still say anything, and look-alike letters stay
// as they are. A page must
//
//   - set them as text, never as markup, and apart from its own words;
//   - show all of them, each of Field.Lines on a line of its own, and wrap a
//     long line instead of cutting or scrolling it;
//   - where a value has two Field.Lines or more, mark where each begins, outside
//     the agent's text, because in a command the end of a line means more than a
//     wrap does;
//   - force the direction from left to right (bidi-override), because letters
//     of a right-to-left script reorder the signs next to them without any mark;
//   - say when Escaped, Cut or a Field's NotShown is set;
//   - offer a yes only when Question.Whole is true.
package localask
