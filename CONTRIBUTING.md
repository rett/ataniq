# Contributing to ataniq

## Branches

The branching model is git-flow, as its author described it.

- `master` holds production releases: every commit on it is a release and is tagged with its version. `develop` is the integration branch, holding the latest delivered changes for the next release.
- Work happens on a feature branch cut from `develop`. A feature can be as broad as a theme and live as long as the work takes; related tasks are merged into it with `--no-ff`. When the feature is complete it is merged back into `develop` with `--no-ff` (a merge commit, so the feature's commits stay grouped) and deleted. `develop` therefore sees one merge per feature.
- When `develop` reflects what the next release should contain, cut `release/<version>` from `develop`. `qargi release start <version>` makes its first commit, which bumps the version and dates the changelog (`## [<version>] - <date>`, with a new empty `[Unreleased]` above it); when `[Unreleased]` is empty because every entry is still a fragment (`make changelog-fold ARGS=--dry-run` lists them), pass `--allow-empty-notes`, since the fold fills the dated section afterwards; only minor fixes follow, never new features. The first fix commit on the release branch folds the changelog fragments into that dated section with `make changelog-fold ARGS='--into <version>'`, committed through `qargi release fix`. A fix that adds a fragment later is folded the same way in its own fix commit. Then `make changelog-check` must pass (it fails while any fragment is left), and then `qargi release push` opens the pull request (CI runs the check on `release/*` and `hotfix/*` pull requests and on manual runs of those branches). The fold refuses when the dated section does not exist; without `--into` it writes to `[Unreleased]`, which is wrong once the changelog is dated.
- A pull request from the release branch into `master` runs CI on the commit that will be released. When it passes, merge the release branch into `master` with `--no-ff`, tag it (`git tag -a <version>`), merge it into `develop` with `--no-ff`, and delete the release branch.
- A critical bug in production gets a `hotfix/<version>` branch cut from `master` and finished the same way: its start also needs `--allow-empty-notes` when its entries are all fragments, and once it has a fix and its dated section, a hotfix folds its fragments with `make changelog-fold ARGS='--into <version>'` and checks with `make changelog-check` before its pull request; if a release branch is open, the hotfix merges into it instead of `develop`.
- A `master` created as a snapshot of the code (one commit with no parent) has no merge base with `develop`, and git refuses to merge a release into it ("refusing to merge unrelated histories"). Join the histories once, on the release branch before it is pushed: merge `master` into it with `git merge -s ours --allow-unrelated-histories master`, which keeps the release's tree and only records the history, and check that the tree is the same before and after. The pull request then runs CI on the joined head and merging into `master` is an ordinary `--no-ff` merge.

## Tests

- While working on a task, run the targeted check that covers your change.
- Before a feature is merged into `develop`, run `make quick`: the repository's own rules and every package outside `./tests/`, with Go's test cache, so a small change takes minutes. What else the merge needs depends on what changed:

  | Change | Before the merge into `develop` |
  | --- | --- |
  | Documents, changelog, comments or tests only | `make quick`, each changed test and a short review, which may be that of the next feature |
  | Anything else | `make quick` and one review of the finished feature. When the review starts, push the feature and start CI on it (`gh workflow run test.yml --ref BRANCH`, since a push to a feature branch starts no run), so that every test runs beside the review. The merge does not wait for the result. |
  | Code for approvals, the sandbox, sign-in, signing or secrets | The same, with up to three reviews, and the merge waits until CI has passed on that commit |
  | A release | `make suite` and CI, both passed on the release branch |

  After a rejection the next review reads only the fix. Scan for secrets before every push. Never waive a failed check. When CI fails on `develop`, repair it before anything else: no release and no deployment until it passes.
- The full offline suite is `make test` (untagged, including patched packages). It prints nothing until `./tests/` has ended, which takes several minutes. Then run `make test-canary`, `make test-ownerchannel` and `make test-devlaunch`, in that order. The owner-channel target checks the owner tag alone and paired with canary. The dev launch target tests its tag alone. `make suite` runs the same tests on one machine in groups and never takes a result from Go's test cache: `./tests/` in three groups and the other packages in one, and beside them `make test-patched` and the three tagged targets one after another. It prints each group's output, result and time, and fails if a group fails or did not run. `make suite GROUP=NAME` runs one group, and `sh scripts/suite.sh --list` prints the groups and their commands. CI keeps its four jobs. The make targets among the groups read the whole repository while the tests run, so a test must not make, change or remove a file in the checkout (scripts/suite.sh names the one exception): it works in a temporary folder.
- `.github/workflows/test.yml` carries two lines for the release tool: a `run-name` that records the event, the base branch and the head commit of a pull request, and a comment `# qargi-release-checks:` that lists the jobs in order as a JSON list. The release tool accepts the checks of a release pull request only from a workflow that has both. A new or renamed job must also go into that list, and a test holds it. An edit of a pull request's title, text or base branch now starts a new run and cancels the one that is running, so wait for the new run.
- Run `make test-dash` separately after changing a shell script or test stub and before release. See [test selection](AGENTS.md#test-selection).

## Release documentation review

For every release, including hotfixes, review the README and any website after
the version bump and before the release pull request. Check the version against the
changelog and intended tag. Verify shipped and planned claims, provider and
platform evidence, installation examples and limitations against the source
and qualification records. Check website source before publication and deployed
content afterward when a website exists. Follow applicable sharing permissions
when using outside review. Preserve independent review of the release.

## Changes

- Every user-visible change gets a changelog fragment in the same commit as the change: a file `changelog.d/<section>-<slug>.md` (section: added, changed, deprecated, removed, fixed or security) holding the entry, so parallel features do not collide on `CHANGELOG.md`. Do not edit `CHANGELOG.md` for it; the first fix commit on the release branch folds the fragments into the release's section. Entries already under `[Unreleased]` stay there, and correcting one of them is an edit of `CHANGELOG.md`. A feature branch cut before fragments were introduced that still edits `[Unreleased]` merges as before. See [the fragment guide](changelog.d/README.md).
- One logical change per commit; no private names (hosts, users, home paths) in files or commit messages.
