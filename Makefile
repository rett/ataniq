.PHONY: bootstrap doctor quick test test-dash test-canary test-ownerchannel test-devlaunch ownerchannel-build scratch-seat-build devlaunch-build home-build managed-build desk-build local-package canary-build test-dev test-patched qualification-host-build qualification-leadsandbox-build changelog-fold changelog-check

# Under load, ./tests/ can exceed Go's default 10-minute package timeout.
TEST_TIMEOUT ?= 40m

# The patched charmbracelet modules in third_party/patched are directory
# replacements, so ./... does not reach them; they are tested by package name
# from the main module, which gives them its dependency set. The packages run
# are x/vt, x/ansi and its parser, kitty and iterm2 subpackages. The x/ansi
# sixel package is not listed: it needs a module that is not cached.
PATCHED_PACKAGES = github.com/charmbracelet/x/vt github.com/charmbracelet/x/ansi github.com/charmbracelet/x/ansi/parser github.com/charmbracelet/x/ansi/kitty github.com/charmbracelet/x/ansi/iterm2

bootstrap:
	@sh scripts/go-tool.sh bootstrap

doctor:
	@sh scripts/go-tool.sh doctor

# ./tests/ is named first: go starts the packages in the order of the patterns
# and runs one that two patterns name once, so the same packages run and the
# slowest, ./tests/, starts first instead of last. Go prints the results in
# that order too, so nothing is printed until ./tests/ ends.
test: doctor
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) ./tests/ ./...
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) $(PATCHED_PACKAGES)

# The shell tests of ./tests/ again, under dash, the shell CI's /bin/sh is, from
# a host whose /bin/sh is bash (which lets through what POSIX does not). It sets
# ATANIQ_TEST_SH (see tests/testshell_test.go) to DASH, /usr/bin/dash unless
# DASH=PATH says otherwise, and changes nothing else: /bin/sh stays as it is.
# It refuses with one line when dash is not installed. Its run is never cached:
# scripts/go-tool.sh adds -count=1 to a test while ATANIQ_TEST_SH is set. It is
# not part of CI, whose /bin/sh is dash already, and make test stays untagged
# and, when ATANIQ_TEST_SH is unset, on /bin/sh.
DASH ?= /usr/bin/dash

test-dash: doctor
	@[ -f "$(DASH)" ] && [ -x "$(DASH)" ] || { echo 'missing: dash (make test-dash needs it; /bin/sh is not changed)' >&2; exit 1; }
	@ATANIQ_TEST_SH="$(DASH)" sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) ./tests/

test-patched: doctor
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) $(PATCHED_PACKAGES)

# $(call tagged_packages,variable,tag pattern) sets a shell variable. Only
# grep's no-match status with empty output selects the fallback. Check each
# stage before using its output, even when a failed tool printed some paths.
tagged_packages = \
	if files=$$(grep -rl --include='*.go' --exclude-dir='.?*' --exclude-dir='_*' --exclude-dir=testdata -E '^[[:space:]]*//(go:build|[[:space:]]*\+build)[[:space:]].*$(2)' .); then \
		[ -n "$$files" ] || exit 1; \
		dirs=$$(printf '%s\n' "$$files" | while IFS= read -r f; do dirname "$$f" || exit $$?; done) || exit $$?; \
		$(1)=$$(printf '%s\n' "$$dirs" | LC_ALL=C sort -u) || exit $$?; \
		[ -n "$${$(1)}" ] || exit 1; \
	else \
		rc=$$?; \
		[ "$$rc" -eq 1 ] && [ -z "$$files" ] || exit "$$rc"; \
		$(1)=./tests/; \
	fi

# The tests of the code behind the canary build tag, which make test does not
# build. They run with the tag, over every package that holds a Go file whose
# build constraint names it, found here by grep so that no list needs editing.
# The grep reads every form Go builds with the tag: a go:build line or an old
# style plus build line, indented or not, with a space or a tab after it. It
# skips the folders that ./... skips (testdata and those that start with a dot
# or an underscore, such as a worktree under a hidden folder) and no folder
# named build. The placement test refuses a tagged file in any of those
# folders, so no tagged test goes unrun. ./tests/, which holds the checks of
# the tag, runs once, in make test: no file it builds names either tag, so it
# is the same under every tag set (TestCanaryTagTestsClosure fails when that
# changes), and its checks run go list with the tags they need. With no tagged
# package the target runs ./tests/ alone, so that go test is never given an
# empty list, which would test the current folder. It builds no binary and
# runs nothing but tests.
test-canary: doctor
	@$(call tagged_packages,pkgs,ataniq_canary); \
	sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) -tags ataniq_canary $$pkgs

# The tests of the code behind the owner channel's build tag, which make test
# does not build, in two runs: with that tag alone, and with it and the canary
# tag together, since no other target tests the pair. Each run covers every
# package that holds a Go file whose build constraint names a tag it sets, found
# here by the same grep as make test-canary (it reads the same folders and the
# same line forms). ./tests/, which holds the checks of both tags, runs once, in
# make test, as for make test-canary; a run with no tagged package runs it
# alone, so that go test is never given an empty list. It builds no binary and
# runs nothing but tests (make ownerchannel-build and make scratch-seat-build
# build the daemon).
test-ownerchannel: doctor
	@$(call tagged_packages,own,ataniq_ownerchannel); \
	$(call tagged_packages,both,ataniq_(canary|ownerchannel)); \
	sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) -tags ataniq_ownerchannel $$own && \
	sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) -tags ataniq_ownerchannel,ataniq_canary $$both

# The tests of the code behind the dev launch build tag, which make test does not
# build, except that one check of ./tests/ runs the waiver reader of
# ./internal/activation/ with the tag. This target runs the tests with that tag
# alone, over every package that holds a Go file
# whose build constraint names it, found here by the same grep as make
# test-canary (it reads the same folders and the same line forms), so that no
# list needs editing. With no tagged package the target runs ./tests/ alone, so
# that go test is never given an empty list, which would test the current
# folder; ./tests/, which holds the checks of the tag, otherwise runs once, in
# make test. It builds no binary and runs nothing but tests (make
# devlaunch-build builds the commands). CI runs it as its fourth job, naming
# the target and never the tag. A scan that finds nothing (grep exits 1) falls
# back to ./tests/; a scan that fails (any other status) fails the target
# before any test runs, so that a failed scan never selects ./tests/ and drops
# the tagged packages' tests unseen.
test-devlaunch: doctor
	@$(call tagged_packages,pkgs,ataniq_devlaunch); \
	sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) -tags ataniq_devlaunch $$pkgs

# The whole suite on one machine, as groups side by side: the tests of make
# test and of the three tagged test targets, each test and each package in
# exactly one group, none from Go's test cache. scripts/suite.sh holds the
# groups, their order and their load limits, prints each group's output,
# result and time, and fails when a group fails or did not run. GROUP=NAME
# runs one group; sh scripts/suite.sh --list prints them. The four targets
# above and CI's four jobs stay as they are: CI has a runner for each job.
# The recipe is one line without a make call, so make -n prints it and runs
# nothing.
GROUP =
.PHONY: suite
suite: doctor
	@TEST_TIMEOUT=$(TEST_TIMEOUT) sh scripts/suite.sh $(GROUP)

# The quick check before a feature is merged into develop: the repository's
# own rules (QUICK_TESTS of ./tests/) first, then every package but ./tests/,
# and the patched ones. It takes results from Go's test cache, so after a small
# change only the changed packages and what imports them run again. That cache
# does not see what a go command started by a test reads, so the packages known
# to have such tests (QUICK_FRESH, a list kept by hand, which may miss one) never
# take a result from it. CI, started by hand on the pushed feature, runs every
# test, and a release runs make suite, so neither may use this target.
QUICK_TESTS = Documentation|Instruction|Changelog|Permission|PackBoundary|Handoff|ProjectHomeOperator|ManagedLeadIdentity|DeskGuide|FederationStateRoot|Suite(Groups|MakeTarget|Quick)
QUICK_FRESH = ./cmd/ataniq/ ./cmd/ataniq-holder/ ./cmd/ataniq-launcher/ ./cmd/ataniq-probe/ ./internal/authorityhost/noaicheck/ ./internal/authorityhost/release/ ./internal/buildtags/ ./internal/homeclient/ ./internal/launcher/ ./internal/leadholder/hookport/ ./packaging/deb/
quick: doctor
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) ./tests/ -run '$(QUICK_TESTS)'
	@sh scripts/go-tool.sh test -count=1 -timeout=$(TEST_TIMEOUT) $(QUICK_FRESH)
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) ./cmd/... ./internal/... ./packaging/... ./packs/... ./qualification/... $(PATCHED_PACKAGES)

# The daemon with the owner channel, built with the owner channel's build tag
# into build/owner/, which git ignores, and nothing else: no console, no holder,
# no other command. The owner channel is provisional and unqualified, so this
# is a build for the owner's own trial, never a release's: no release, no CI job
# and no other target uses it, and none depends on it. It is the one target that
# builds a binary with that tag alone (scratch-seat-build builds the daemon with
# it and the canary tag together); tests/ownerchannel_tag_test.go refuses any
# other recipe that names it, and any line in this one but the mkdir and the
# build. Building it runs nothing.
ownerchannel-build: doctor
	@mkdir -p build/owner
	@sh scripts/go-tool.sh build -tags ataniq_ownerchannel -trimpath -o build/owner/ataniqd ./cmd/ataniqd

# The daemon with the owner channel and the scratch leads, built with both
# build tags, the owner channel's and the canary's, into build/scratch-seat/,
# which git ignores, and nothing else: no console, no holder, no other command.
# It is for the owner's own trial of real scratch leads with the seat gate;
# both are provisional and unqualified, so this is never a release's build: no
# release, no CI job and no other target uses it, and none depends on it. It is
# the one target that builds a binary with the pair of tags (ownerchannel-build
# builds with the owner channel's tag alone, canary-build with the canary's
# alone); tests/ownerchannel_tag_test.go holds its recipe to exactly these two
# lines and its prerequisite to doctor alone. Building it runs nothing.
scratch-seat-build: doctor
	@mkdir -p build/scratch-seat
	@sh scripts/go-tool.sh build -tags ataniq_ownerchannel,ataniq_canary -trimpath -o build/scratch-seat/ataniqd ./cmd/ataniqd

# The managed commands of the dev launch mode, built with the dev launch build
# tag into build/devlaunch/, which git ignores: the daemon, the holder, the
# launcher, the home, the dev witness, the render broker and the render
# witness, each named with a -devlaunch suffix so that none can be taken for a
# release binary. They are for the
# scratch machine only: no release, no CI job and no other target uses this
# one, and none depends on it. It is the one target that builds binaries with
# that tag, never paired with another tag. The witness was left out until a
# release that refuses dev builds; that release is 0.0.18, which is tagged, so
# the witness is built and installed with the others, but its keys, its slot
# and its certificate are the owner's. The render broker and the render witness
# are installed with the others too; the dev install kit installs their units
# and never starts them. Building them runs nothing, and no agent
# runs what it builds. tests/devlaunch_tag_test.go holds its recipe to exactly
# these lines and its prerequisite to doctor alone.
devlaunch-build: doctor
	@mkdir -p build/devlaunch
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniqd-devlaunch ./cmd/ataniqd
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-holder-devlaunch ./cmd/ataniq-holder
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-launcher-devlaunch ./cmd/ataniq-launcher
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-home-devlaunch ./cmd/ataniq-home
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-witness-devlaunch ./cmd/ataniq-witness
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-render-devlaunch ./cmd/ataniq-render
	@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-render-witness-devlaunch ./cmd/ataniq-render-witness

# Build the checkpoint home's Linux command for the local identity ceremony.
home-build: doctor
	@mkdir -p build/home
	@sh scripts/go-tool.sh build -trimpath -o build/home/ataniq-home ./cmd/ataniq-home

# The managed commands of a release, built with no build tag into build/managed/,
# which git ignores, each under the name the release layout installs it by: the
# daemon, the holder, the launcher and the home, and the probe and the hook
# static for Linux/amd64, because both run inside the sandbox. They are the six
# executables whose SHA-256 the managed activation record names, so the owner
# compares the record with what this target builds. No recipe line names a
# build tag, and none may (tests/managed_build_test.go holds the recipe to
# exactly these lines, and the canary and owner channel guards refuse a tag in
# it). The managed commands run only on an AI host, installed by root; building
# them runs nothing, no CI job uses this target yet, and no agent runs what it
# builds. make home-build still builds the home alone for the identity
# ceremony.
managed-build: doctor
	@mkdir -p build/managed
	@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniqd ./cmd/ataniqd
	@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-holder ./cmd/ataniq-holder
	@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-launcher ./cmd/ataniq-launcher
	@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-home ./cmd/ataniq-home
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-probe ./cmd/ataniq-probe
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-hook ./cmd/ataniq-hook

# The desk's one binary, the broker and its render mode (cmd/ataniq-desk), built
# static for Linux/amd64 into build/desk/, which git ignores. Its renderer's
# seccomp program is for the x86-64 syscall table, and nothing in its closure
# uses cgo or a build tag (tests/desk_binary_test.go checks both). Building it
# starts nothing: the owner's desk account runs it as its login shell (see
# docs/desk-control.md).
desk-build: doctor
	@mkdir -p build/desk
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/desk/ataniq-desk ./cmd/ataniq-desk

# The Debian package of the one-machine mode: its six programs, static for
# Linux/amd64 and with no build tag, and then the package that packaging/deb
# writes from them, build/local/ataniq_VERSION_amd64.deb. It needs no root and
# no Debian tool. The four programs that show a version get the one of the
# VERSION file. The writer is built and then run, not started with go run,
# because every Go command goes through scripts/go-tool.sh, which has no run.
# tests/local_package_test.go holds the recipe to exactly these lines and the
# prerequisite to doctor alone.
local-package: doctor
	@mkdir -p build/local
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -ldflags "-X main.version=$$(cat VERSION)" -o build/local/ataniq ./cmd/ataniq
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -ldflags "-X main.version=$$(cat VERSION)" -o build/local/ataniq-holder ./cmd/ataniq-holder
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -ldflags "-X main.version=$$(cat VERSION)" -o build/local/ataniq-egress ./cmd/ataniq-egress
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -ldflags "-X main.version=$$(cat VERSION)" -o build/local/ataniq-phone ./cmd/ataniq-phone
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/local/ataniq-probe ./cmd/ataniq-probe
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/local/ataniq-console ./cmd/ataniq-console
	@sh scripts/go-tool.sh build -trimpath -o build/local/write-deb ./packaging/deb
	@./build/local/write-deb

# The binaries of the attended canary run, built with the canary build tag into
# build/canary/, which git ignores: the daemon, the holder, the provisioning
# command, the stand-in agent, the console, the intake and the probe. They are
# what qualification/canary/run/canary-run.sh runs and no more. This is the one
# target that builds binaries with the tag alone (scratch-seat-build builds the
# daemon with it and the owner channel's tag together); no release and no CI
# job uses it.
# The stand-in and the probe are static, because both run inside the sandbox.
# Building them runs nothing: the script is run only by the owner's hand (see
# qualification/canary/run/README.md).
canary-build: doctor
	@mkdir -p build/canary
	@sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniqd ./cmd/ataniqd
	@sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-holder ./cmd/ataniq-holder
	@sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-canary ./cmd/ataniq-canary
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-canary-standin ./cmd/ataniq-canary-standin
	@sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-console ./cmd/ataniq-console
	@sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-intake ./cmd/ataniq-intake
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-probe ./cmd/ataniq-probe
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -tags ataniq_canary -trimpath -o build/canary/ataniq-hook ./cmd/ataniq-hook

test-dev: doctor
	@sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) ./tests/...

qualification-host-build: doctor
	@mkdir -p build
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/qualification-probe ./qualification/host/cmd/probe
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/qualification-qualify ./qualification/host/cmd/qualify

# The opt-in lead sandbox harness and the static probe it launches. The probe
# is the command in ./cmd/ataniq-probe. Building them runs nothing: the
# harness is run only by a coordinator, on a host the coordinator chose (see
# docs/qualification-lead-sandbox.md).
qualification-leadsandbox-build: doctor
	@mkdir -p build
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/ataniq-probe ./cmd/ataniq-probe
	@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/qualification-leadsandbox ./qualification/leadsandbox/cmd/qualify

# Changelog fragments: changelog.d/<section>-<slug>.md are folded into
# CHANGELOG.md by the release or hotfix branch, as its first fix commit after
# the changelog is dated (ARGS='--into VERSION' folds into the dated section;
# without it the fold writes to [Unreleased]), and again after a fix that adds
# a fragment, and the release checks that none are left. ARGS=--dry-run
# previews the fold. Neither target needs the Go toolchain.
changelog-fold:
	@sh scripts/changelog-fold.sh $(ARGS)

changelog-check:
	@sh scripts/changelog-fold.sh --check
