- The dev launch holder also journals the failing step and the error text of a
  refused managed start, cut to printable ASCII with long encoded runs removed
  and bounded to 240 bytes. A release build does not.
- A refused managed start now carries the judgement's problems in the text of the
  error (the holder's words and the wire are unchanged), so the dev holder's
  journal line names which check refused the start.
