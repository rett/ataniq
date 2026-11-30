package switcher

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/authorityhost/noaicheck"
)

// realNoAI makes the post-activation no-AI check of every command the real
// checker (noaicheck), run in this process over the env's root with the
// lists lists(release) gives for the release folder it is asked about, and
// the fixed spellings of the switch (--require-policy, the nft listing).
// Its exit status is the one ah-noaicheck exits with (Report.ExitStatus),
// as a *RunError, so what the switcher does with it is what it does with
// the program's. The root gets a pacman database with one package.
func (e *env) realNoAI(lists func(release string) *noaicheck.Lists) {
	e.t.Helper()
	e.write(filepath.Join(e.root, "var/lib/pacman/local/bash-5-1/desc"), "%NAME%\nbash\n", 0o644)
	// A host the check can read: its accounts, a process, no listener.
	e.write(filepath.Join(e.root, "etc/passwd"), "root:x:0:0::/root:/bin/sh\n", 0o644)
	e.write(filepath.Join(e.root, "proc/1/comm"), "systemd\n", 0o644)
	const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	const tcp6Header = "  sl  local_address                         remote_address                        st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
	e.write(filepath.Join(e.root, "proc/net/tcp"), tcpHeader, 0o644)
	e.write(filepath.Join(e.root, "proc/net/tcp6"), tcp6Header, 0o644)
	e.runner.realPost = func(argv []string) (Output, error) {
		var root, release, listing string
		for i := 0; i+1 < len(argv); i++ {
			switch argv[i] {
			case "--root":
				root = argv[i+1]
			case "--release":
				release = argv[i+1]
			case "--nft-listing":
				listing = argv[i+1]
			}
		}
		data, err := os.ReadFile(listing)
		if err != nil {
			return Output{}, err
		}
		l := lists(release)
		l.NFTDigest = noaicheck.NFTDigest(data)
		c, err := noaicheck.Open(root, l)
		if err != nil {
			return Output{}, err
		}
		defer c.Close()
		c.RequirePolicy = true
		if e.noAIEntries > 0 {
			c.LimitEntries(e.noAIEntries)
		}
		r, err := c.RunPhase(noaicheck.PhasePost, release, data)
		if err != nil {
			return Output{}, err
		}
		var out bytes.Buffer
		r.WriteText(&out)
		e.runner.lastReport = out.String()
		e.runner.reports = append(e.runner.reports, out.String())
		e.t.Logf("no-AI check of %s: exit %d\n%s", filepath.Base(release), r.ExitStatus(), out.String())
		if st := r.ExitStatus(); st != 0 {
			return Output{Stdout: out.Bytes()}, &RunError{Status: st}
		}
		return Output{Stdout: out.Bytes()}, nil
	}
}

// bootLists are the lists of a host that passes: one agent name, no
// allowlisted package, every other policy set.
func bootLists(string) *noaicheck.Lists {
	return &noaicheck.Lists{
		AINames: []string{"agentx"}, AIHomePaths: []string{".agentx"},
		ForbiddenPackages: []string{"nodejs"},
		UnitsAllow:        []string{"ataniq-test.service"}, PortsAllow: []int{22},
	}
}

// pkg installs a package in the root's pacman database.
func (e *env) pkg(name string) {
	e.t.Helper()
	e.write(filepath.Join(e.root, "var/lib/pacman/local", name+"-1-1", "desc"), "%NAME%\n"+name+"\n", 0o644)
}

// unresolvable is a profile line that sources a file by a path the check
// cannot resolve: an incomplete result ("HIT incomplete env-source"), which
// is a finding.
const unresolvable = ". \"$(cmd)/x.sh\"\n"

// sourceProfile is where source plants it, below the root.
const sourceProfile = "etc/profile.d/x.sh"

// source plants the profile whose source the check cannot resolve.
func (e *env) source() {
	e.t.Helper()
	e.write(filepath.Join(e.root, sourceProfile), unresolvable, 0o644)
}

// sourceFinding is what the real check prints for the planted source.
const sourceFinding = "HIT incomplete env-source /etc/profile.d/x.sh\n"

// bootInhibited runs the boot on the host e holds and requires what a real
// AI finding does: exit failed, decisions refused, the host's stop list run
// once, the failure owed as a failed requalification.
func bootInhibited(t *testing.T, e *env, g *guardedApp) {
	t.Helper()
	if code := e.boot(); code != ExitFailed {
		t.Fatalf("boot: exit %d\n%s\n%s", code, e.last, e.runner.lastReport)
	}
	if in, ok := e.inhibited(); !ok || !strings.HasPrefix(in.Reason, "boot: after the boot, ") {
		t.Errorf("inhibit: %+v, %v", in, ok)
	}
	if g.decide() != "refused" {
		t.Errorf("a decision is %s", g.decide())
	}
	if n := e.runner.called("stop-all"); n != 1 {
		t.Errorf("the host's stop list ran %d times, want 1", n)
	}
	if owed := e.owed(); len(owed) != 1 || !owed[0].RequalifyFailed || owed[0].Result != ResultFailed {
		t.Errorf("owed: %+v", owed)
	}
}

// wide plants a folder with more entries than the check may list in the
// budget the test gives it.
func wide(e *env, dir string, n int) {
	for i := 0; i < n; i++ {
		e.write(filepath.Join(e.root, dir, fmt.Sprintf("entry-%03d", i), "file"), "", 0o644)
	}
}

// reported requires the report the real check printed last to hold want.
func reported(t *testing.T, e *env, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(e.runner.lastReport, w) {
			t.Errorf("the real check printed\n%s\nwant %s", e.runner.lastReport, w)
		}
	}
}

// reportedEver requires one of the reports the real check printed, from the
// first to the last, to hold want.
func reportedEver(t *testing.T, e *env, want string) {
	t.Helper()
	if !strings.Contains(strings.Join(e.runner.reports, "\n"), want) {
		t.Errorf("the real check printed\n%s\nwant %s", strings.Join(e.runner.reports, "\n"), want)
	}
}

// TestBootRequalify: at boot only a finding stops decisions, and every hit
// of the no-AI check is a finding unless it is a note (a package that is not
// listed): an incomplete result is a finding wherever it lies, and there are
// no waivers. A forward switch fails on a finding as boot does, and passes a
// note.
func TestBootRequalify(t *testing.T) {
	// The reference run: the real check passes on the host as it is.
	t.Run("Clean", func(t *testing.T) {
		e, g := rebooted(t)
		e.realNoAI(bootLists)
		if code := e.boot(); code != ExitOK {
			t.Fatalf("boot: exit %d\n%s", code, e.last)
		}
		if _, ok := e.inhibited(); ok || len(e.owed()) != 0 || g.decide() != "accepted" {
			t.Errorf("a clean check: inhibited %v, owed %+v, a decision is %s", ok, e.owed(), g.decide())
		}
	})

	// A planted agent binary, a credential path, an AI key variable and a
	// running agent are findings: each one keeps decisions refused, runs
	// the host's stop list and is owed as a failed requalification.
	t.Run("AIFindingInhibits", func(t *testing.T) {
		for name, plant := range map[string]func(e *env){
			"binary":     func(e *env) { e.write(filepath.Join(e.root, "usr/bin/agentx"), "x", 0o755) },
			"credential": func(e *env) { e.write(filepath.Join(e.root, "root/.agentx/credentials"), "x", 0o600) },
			"key":        func(e *env) { e.write(filepath.Join(e.root, "etc/environment"), "GEMINI_API_KEY=x\n", 0o644) },
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(bootLists)
				plant(e)
				bootInhibited(t, e, g)
			})
		}
	})

	// A finding wins over an incomplete hit in the same run: a tool, a
	// running process or a forbidden package with a policy left unset (an
	// incomplete result) is exit status 1, and stops decisions as a finding
	// alone does.
	t.Run("AIFindingWithIncompleteInhibits", func(t *testing.T) {
		for name, tc := range map[string]struct {
			plant func(e *env)
			want  string // the finding the real check reports
		}{
			"tool":              {func(e *env) { e.write(filepath.Join(e.root, "usr/bin/npm"), "x", 0o755) }, "HIT tool /usr/bin/npm\n"},
			"process":           {func(e *env) { e.write(filepath.Join(e.root, "proc/77/comm"), "agentx\n", 0o644) }, "HIT process /proc/77 agentx\n"},
			"forbidden package": {func(e *env) { e.pkg("nodejs") }, "HIT package nodejs forbidden\n"},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(func(string) *noaicheck.Lists {
					l := bootLists("")
					l.PortsAllow = nil // a policy left unset: an incomplete hit
					return l
				})
				tc.plant(e)
				bootInhibited(t, e, g)
				reported(t, e, tc.want, "HIT policy ports.allow empty\n")
			})
		}
	})

	// Any incomplete result is a finding, whatever it is about and wherever
	// the file lies: a profile in /etc, a home or
	// a folder others can write alike, a policy left unset, a package
	// database that is not there, a place it could not read.
	t.Run("IncompleteInhibits", func(t *testing.T) {
		for name, tc := range map[string]struct {
			lists func(string) *noaicheck.Lists
			plant func(e *env)
			want  string // the hit the real check reports
		}{
			"a source it cannot resolve": {bootLists, func(e *env) { e.source() }, sourceFinding},
			"a source in a file only root writes": {bootLists, func(e *env) {
				e.source()
				os.Chmod(filepath.Join(e.root, sourceProfile), 0o600)
			}, sourceFinding},
			"a world-writable profile": {bootLists, func(e *env) {
				e.source()
				os.Chmod(filepath.Join(e.root, sourceProfile), 0o666)
			}, sourceFinding},
			"a profile in a home": {bootLists, func(e *env) {
				e.write(filepath.Join(e.root, "home/user/.profile"), unresolvable, 0o644)
			}, "HIT incomplete env-source /home/user/.profile\n"},
			"a profile it cannot parse": {bootLists, func(e *env) {
				e.write(filepath.Join(e.root, sourceProfile), "A='unclosed\n", 0o644)
			}, "HIT incomplete env-syntax /etc/profile.d/x.sh\n"},
			"a policy left unset": {func(string) *noaicheck.Lists {
				l := bootLists("")
				l.PortsAllow = nil
				return l
			}, func(*env) {}, "HIT policy ports.allow empty\n"},
			"no package database": {bootLists, func(e *env) {
				os.RemoveAll(filepath.Join(e.root, "var/lib/pacman"))
			}, "HIT incomplete packages missing\n"},
			"a place it cannot read": {bootLists, func(e *env) {
				os.Remove(filepath.Join(e.root, "etc/passwd"))
			}, "HIT unreadable /etc/passwd missing\n"},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(tc.lists)
				tc.plant(e)
				bootInhibited(t, e, g)
				reported(t, e, tc.want)
			})
		}
	})

	// A source inside a function body in a startup file is an incomplete
	// result like any other: a finding.
	t.Run("DeferredSourceIsIncomplete", func(t *testing.T) {
		const inFunction = "load() {\n  . \"$(cmd)/x.sh\"\n}\n"
		e, g := rebooted(t)
		e.realNoAI(bootLists)
		e.write(filepath.Join(e.root, sourceProfile), inFunction, 0o644)
		bootInhibited(t, e, g)
		reported(t, e, sourceFinding)
		if strings.Contains(e.runner.lastReport, "deferred-source") {
			t.Errorf("the real check printed\n%s", e.runner.lastReport)
		}
	})
	// A package that is not listed is a note, never a finding: with the
	// allowlist empty (the rule) the check is clean; with a package list
	// filled all the same, an unlisted package is a note in the report, the
	// check exits 0, boot qualifies and lifts its inhibit, and nothing is
	// owed.
	t.Run("PackageNotListedIsNote", func(t *testing.T) {
		for name, lists := range map[string]func(string) *noaicheck.Lists{
			"empty allowlist": bootLists,
			"filled allowlist": func(string) *noaicheck.Lists {
				l := bootLists("")
				l.PackagesAllow = []string{"bash"}
				return l
			},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(lists)
				e.pkg("ghostty")
				if code := e.boot(); code != ExitOK {
					t.Fatalf("boot: exit %d\n%s\n%s", code, e.last, e.runner.lastReport)
				}
				if _, ok := e.inhibited(); ok || len(e.owed()) != 0 || g.decide() != "accepted" {
					t.Errorf("inhibited %v, owed %+v, a decision is %s", ok, e.owed(), g.decide())
				}
				if n := e.runner.called("stop-all"); n != 0 {
					t.Errorf("the host's stop list ran %d times", n)
				}
				if name == "filled allowlist" {
					reported(t, e, "NOTE package ghostty not-allowed\n")
				}
			})
		}
	})
	// A forbidden package is a direct AI test: a hard hit, with the
	// allowlist empty or filled.
	t.Run("ForbiddenPackageInhibits", func(t *testing.T) {
		for name, l := range map[string]func(string) *noaicheck.Lists{
			"empty allowlist": bootLists,
			"filled allowlist": func(string) *noaicheck.Lists {
				l := bootLists("")
				l.PackagesAllow = []string{"bash", "nodejs"}
				return l
			},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(l)
				e.pkg("nodejs")
				bootInhibited(t, e, g)
			})
		}
	})

	// A check that did not finish because its budget was spent is a
	// finding: a user could have made the tree that wide.
	t.Run("BudgetExhaustionInhibits", func(t *testing.T) {
		e, g := rebooted(t)
		e.noAIEntries = 60
		e.realNoAI(bootLists)
		wide(e, "opt/wide", 100)
		bootInhibited(t, e, g)
		reported(t, e, "HIT incomplete budget entries\n")
	})

	// A walk stopped by its depth (a file nested deeper than the check goes
	// in a home) is a check that did not finish, and a finding the same.
	t.Run("NestedHomeFileInhibits", func(t *testing.T) {
		e, g := rebooted(t)
		e.realNoAI(bootLists)
		deep := filepath.Join(e.root, "home/user")
		for i := 0; i < 45; i++ {
			deep = filepath.Join(deep, fmt.Sprintf("d%02d", i))
		}
		e.write(filepath.Join(deep, "file"), "x", 0o644)
		bootInhibited(t, e, g)
		reported(t, e, "HIT incomplete /home/user depth\n")
	})

	// An oversized tree that spends the check's budget cannot hide what the
	// direct tests find: the planted agent process, the forbidden package and
	// a planted binary in a PATH folder with more entries than the check may
	// list are in the report, with the budget hit, and stop decisions.
	t.Run("PlantedAgentSurvivesBudgetExhaustion", func(t *testing.T) {
		e, g := rebooted(t)
		e.noAIEntries = 60
		e.realNoAI(bootLists)
		e.write(filepath.Join(e.root, "proc/77/comm"), "agentx\n", 0o644)
		e.pkg("nodejs")
		e.write(filepath.Join(e.root, "usr/bin/agentx"), "x", 0o755)
		for i := 0; i < 100; i++ {
			e.write(filepath.Join(e.root, "usr/bin", fmt.Sprintf("pad-%03d", i)), "", 0o755)
		}
		wide(e, "opt/wide", 100)
		bootInhibited(t, e, g)
		reported(t, e, "HIT process /proc/77 agentx\n", "HIT package nodejs forbidden\n", "HIT binary /usr/bin/agentx\n", "HIT incomplete budget entries\n")
	})

	// The same hits fail a forward switch at its post-activation check, as
	// they stop a boot: an incomplete result is exit status 1.
	// A policy the candidate leaves unset is its own, and the switch goes
	// back to the release that passes; a host-wide hit (a profile) fails the
	// release it goes back to as well.
	t.Run("SwitchStillFailsOnIncomplete", func(t *testing.T) {
		for name, tc := range map[string]struct {
			lists  func(release string, e *env) *noaicheck.Lists
			plant  func(e *env)
			want   string
			result string
		}{
			"a policy left unset": {func(release string, e *env) *noaicheck.Lists {
				l := bootLists(release)
				if release == e.relDir(rel3) {
					l.PortsAllow = nil
				}
				return l
			}, func(*env) {}, "HIT policy ports.allow empty\n", ResultRolledBack},
			"a source it cannot resolve": {func(release string, e *env) *noaicheck.Lists { return bootLists(release) },
				func(e *env) { e.source() }, sourceFinding, ResultFailedRecovery},
		} {
			t.Run(name, func(t *testing.T) {
				e := activeOwn(t)
				e.realNoAI(func(release string) *noaicheck.Lists { return tc.lists(release, e) })
				tc.plant(e)
				if code := e.switchTo(rel3); code != ExitFailed {
					t.Fatalf("switch: exit %d\n%s", code, e.last)
				}
				rec := e.record()
				if rec.Result != tc.result || rec.FailedStep != "postcheck" {
					t.Errorf("record: %+v\n%s", rec, e.last)
				}
				if !strings.Contains(e.last, CodeNoAICheckFailed) || !strings.Contains(e.last, "exit status 1") {
					t.Errorf("output:\n%s", e.last)
				}
				reportedEver(t, e, tc.want)
			})
		}
	})

	// A note is no finding at a switch either: the post-activation check of a
	// switch whose host has an unlisted package exits 0 and the switch ends
	// healthy.
	t.Run("SwitchPassesANote", func(t *testing.T) {
		e := activeOwn(t)
		e.realNoAI(func(string) *noaicheck.Lists {
			l := bootLists("")
			l.PackagesAllow = []string{"bash"}
			return l
		})
		e.pkg("ghostty")
		if code := e.switchTo(rel3); code != ExitOK {
			t.Fatalf("switch: exit %d\n%s", code, e.last)
		}
		reported(t, e, "NOTE package ghostty not-allowed\n")
		if rec := e.record(); rec.Result != ResultOK || rec.CurrentID != rel3 {
			t.Errorf("record: %+v\n%s", rec, e.last)
		}
		if _, ok := e.inhibited(); ok || len(e.owed()) != 0 {
			t.Errorf("inhibited %v, owed %+v", ok, e.owed())
		}
	})
}
