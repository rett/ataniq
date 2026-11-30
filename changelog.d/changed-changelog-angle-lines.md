- The changelog fold refuses a fragment with a line that starts with `<`
  after its leading spaces and any list or quote markers (such as `- `,
  `1. ` or `>`), with exit 2 and nothing changed, naming the fragment and
  the line, and `make changelog-check` (the fold's `--check`) also fails
  (exit 1) on such a line of `CHANGELOG.md`, naming `CHANGELOG.md:N`. A
  wrapped placeholder such as `<file>` first in a line can begin a raw HTML
  block on the project's site and make its check fail; the site of 0.0.16
  could not be built for one such line. The changelog rule refuses every
  such line, which is stricter than the site's own check, and finds it
  before a tag. `--check` prints `CHANGELOG.md: no line starts with <` after
  its line on the fragments when it passes, and is refused (exit 2), naming
  the path, when `CHANGELOG.md` is missing or is not a regular file.
