- The changelog fold refuses a fragment with a line that starts with `<`
  after its leading spaces (exit 2, nothing changed), naming the fragment and
  the line, and `make changelog-check` (the fold's `--check`) also fails
  (exit 1) on such a line of `CHANGELOG.md`, naming `CHANGELOG.md:N`. The
  site renders `CHANGELOG.md` with Kramdown, which reads such a line as raw
  HTML, and its build refuses it; the site of 0.0.16 could not be built for
  one such line, which the check now finds before a tag. `--check` prints
  `CHANGELOG.md: no line starts with <` after its line on the fragments when
  it passes.
