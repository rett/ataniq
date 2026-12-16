# Changelog fragments

Each change records its changelog entry here, in the same commit as the
change, instead of editing `CHANGELOG.md`, so that parallel features do not
collide on it. Entries already under `[Unreleased]` in `CHANGELOG.md` stay
there; correcting one of them is an edit of `CHANGELOG.md`.

- One file per entry, named `<section>-<slug>.md`. The section is one of
  `added`, `changed`, `deprecated`, `removed`, `fixed` or `security`, matching
  the headings of `CHANGELOG.md`; the slug is lowercase letters, digits and
  hyphens and is unique, for example `added-changelog-fragments.md`.
- The content is the entry as it appears in `CHANGELOG.md`: a list item
  starting with `- `, wrapped at about 80 columns with continuation lines
  indented by two spaces. No blank line and no heading.
- The repository's rules for fragments and `CHANGELOG.md` are stricter than
  the site generator's. Use inline links only, with `https://`, `http://`,
  `mailto:` or `#anchor` targets. Prefer `https://`, for example
  `[guide](https://example.org/guide/)`. Keep the URL on one line.
  Code blocks, site paths, repository-relative paths, reference links,
  autolinks, images, footnotes and raw HTML are not allowed in the changelog.
  Use inline code for literal examples.
- No line starts with `<` after its leading spaces and any list or quote
  markers (`-`, `*`, `+`, `1.` or `1)` followed by a space, and `>`), in a
  fragment or in `CHANGELOG.md`. This rule applies even inside code. Keep a
  placeholder such as `<file>` on the same line as the text before it, so a
  renderer cannot mistake it for a raw HTML block. The fold refuses a
  fragment that breaks this rule. For an offending line in `CHANGELOG.md`,
  `make changelog-check` fails and names `CHANGELOG.md:N`. It exits with
  status 2 if `CHANGELOG.md` is missing.
- `qargi release start VERSION` dates the changelog in the release branch's
  first commit, leaving a new empty `## [Unreleased]` above `## [VERSION] -
  DATE`. When the release's entries are all fragments, `[Unreleased]` is empty
  and `qargi release start` refuses it, so pass `--allow-empty-notes`; the fold
  fills the dated section afterwards (`make changelog-fold ARGS=--dry-run` lists
  the fragments). The first fix commit on the release branch folds the fragments
  into that dated section with `make changelog-fold ARGS='--into VERSION'`
  (`ARGS='--into VERSION --dry-run'` previews), committed through `qargi release
  fix`; the fold removes them. Then `make changelog-check` must pass, and then
  `qargi release push`. A later fix that adds a fragment is folded the same way.
  A hotfix does the same before its pull request. CI runs `make changelog-check`
  on `release/*` and `hotfix/*` pull requests and on manual runs of those
  branches. Without `--into` the fold writes to `[Unreleased]`, for a changelog
  that is not yet dated.
- The fold refuses, without changing anything, an invalid fragment or an
  `--into` version with no dated section in `CHANGELOG.md` (exit 2), and an
  interrupted run leaves `CHANGELOG.md` intact. A fragment whose whole
  text is already in `[Unreleased]` is removed without being added again.

This file is not a fragment.
