package switcher

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
		// The env's tree is this user's, standing for root's.
		c.TrustedUID = uint32(os.Getuid())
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
// is a finding unless the owner waived it.
const unresolvable = ". \"$(cmd)/x.sh\"\n"

// sourceProfile is where source plants it, below the root.
const sourceProfile = "etc/profile.d/x.sh"

// waivers writes the root-owned waiver file of the env's root, one line
// each, and returns nothing: the real check reads it (see realNoAI, which
// stands the test user for root).
func (e *env) waivers(lines ...string) {
	e.t.Helper()
	e.write(filepath.Join(e.root, noaicheck.WaiverHostPath), strings.Join(lines, "\n")+"\n", 0o644)
}

// waiverLine is the line of the waiver file that pins the file at the
// absolute path p, whose content is content, as an incomplete result named by its reason word.
func waiverLine(reason, p, content string) string {
	h := sha256.Sum256([]byte(content))
	return reason + " " + p + " " + hex.EncodeToString(h[:])
}

// source plants the profile whose source the check cannot resolve; with
// waive, also the waiver that pins it.
func (e *env) source(waive bool) {
	e.t.Helper()
	e.write(filepath.Join(e.root, sourceProfile), unresolvable, 0o644)
	if waive {
		e.waivers(waiverLine("env-source", "/"+sourceProfile, unresolvable))
	}
}

// sourceHit is what the real check prints for the planted source, as a
// finding and as a notice.
const (
	sourceFinding = "HIT incomplete env-source /etc/profile.d/x.sh\n"
	sourceNotice  = "NOTICE incomplete env-source /etc/profile.d/x.sh\n"
)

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
	if owed := e.owed(); len(owed) != 1 || !owed[0].RequalifyFailed || owed[0].Incomplete || owed[0].Result != ResultFailed {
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

// notified runs the boot on the host e holds, whose real no-AI check reports
// only notices (hits the owner waived, or notes) and no finding, and
// requires what the owner is promised: decisions run, the host's stop list
// does not, the result is owed as an incomplete outcome of the boot and
// shown by status, a switch is refused until the owner acknowledges it, and
// the acknowledgement leaves decisions running.
func notified(t *testing.T, e *env, g *guardedApp) {
	t.Helper()
	deploy := e.stateFile(DeployFile)
	unguarded := e.guarded()
	if code := e.boot(); code != ExitOK {
		t.Fatalf("boot: exit %d\n%s\n%s", code, e.last, e.runner.lastReport)
	}
	if *unguarded != 0 {
		t.Errorf("%d command(s) ran while decisions were not inhibited", *unguarded)
	}
	if _, ok := e.inhibited(); ok {
		t.Error("decisions are still inhibited")
	}
	if g.decide() != "accepted" || e.guardCheck() != "" {
		t.Errorf("a decision is %s, the guard %q", g.decide(), e.guardCheck())
	}
	if n := e.runner.called("stop-all"); n != 0 {
		t.Errorf("the host's stop list ran %d times", n)
	}
	if strings.Contains(e.runner.lastReport, "HIT ") {
		t.Errorf("the real check printed a finding:\n%s", e.runner.lastReport)
	}
	owed := e.owed()
	if len(owed) != 1 {
		t.Fatalf("owed: %+v", owed)
	}
	o := owed[0]
	if o.Direction != DirBoot || o.Result != ResultOK || !o.Incomplete || o.RequalifyFailed || o.ID != rel2 || o.CurrentID != rel2 || o.RequestID != requestID(DirBoot, rel2) {
		t.Errorf("owed: %+v", o)
	}
	if !strings.Contains(o.Detail, "after the boot") || !strings.Contains(o.Detail, "reported only notices") {
		t.Errorf("detail: %q", o.Detail)
	}
	ack := "ah-switch ack --txn " + o.Txn + " --asked WORDS"
	for _, want := range []string{"decisions are not stopped", "so decisions run", ack, "result: ok; current -> " + rel2 + ", qualified since the boot; its no-AI check reported only notices"} {
		if !strings.Contains(e.last, want) {
			t.Errorf("boot output lacks %q:\n%s", want, e.last)
		}
	}
	if got := e.status(); !strings.Contains(got, "outcome owed (boot requalification of "+rel2+", transaction "+o.Txn+")") || !strings.Contains(got, "reported only notices") || !strings.Contains(got, ack) {
		t.Errorf("status:\n%s", got)
	}
	if e.stateFile(DeployFile) != deploy {
		t.Error("boot changed deploy.json")
	}
	// A forward switch is refused until the owner acknowledges the outcome;
	// the ack takes it back, and decisions keep running.
	if code := e.switchTo(rel3); code != ExitFailed || !strings.Contains(e.last, "refused: an outcome is owed") {
		t.Errorf("a switch while the notices are owed: exit %d\n%s", code, e.last)
	}
	if code := e.ack("saw the notices"); code != ExitOK {
		t.Fatalf("ack: exit %d\n%s", code, e.last)
	}
	if len(e.owed()) != 0 {
		t.Errorf("owed after the ack: %+v", e.owed())
	}
	if _, ok := e.inhibited(); ok {
		t.Error("the ack inhibited decisions")
	}
}

// TestBootRequalify: at boot only a real AI finding stops decisions. Every
// hit of the no-AI check is a finding unless it is a note (a package that is
// not listed) or a notice (an incomplete result the owner waived in the
// root-owned waiver file, naming its reason, its file and the sha256 of the
// bytes the check read).
// Only a check whose hits are all notices or notes leaves decisions running,
// and it is owed to the owner as an incomplete outcome; a forward switch
// fails on a finding as boot does, and passes the notices.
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

	// Any incomplete result the owner did not waive is a finding, whatever
	// it is about and wherever the file lies: a profile in /etc, a home or
	// a folder others can write alike, a policy left unset, a package
	// database that is not there, a place it could not read.
	t.Run("IncompleteInhibits", func(t *testing.T) {
		for name, tc := range map[string]struct {
			lists func(string) *noaicheck.Lists
			plant func(e *env)
			want  string // the hit the real check reports
		}{
			"a source it cannot resolve": {bootLists, func(e *env) { e.source(false) }, sourceFinding},
			"a source in a file only root writes": {bootLists, func(e *env) {
				e.source(false)
				os.Chmod(filepath.Join(e.root, sourceProfile), 0o600)
			}, sourceFinding},
			"a world-writable profile": {bootLists, func(e *env) {
				e.source(false)
				os.Chmod(filepath.Join(e.root, sourceProfile), 0o666)
			}, sourceFinding},
			"a profile in a home": {bootLists, func(e *env) {
				e.write(filepath.Join(e.root, "home/user/.profile"), unresolvable, 0o644)
			}, "HIT incomplete env-source /home/user/.profile\n"},
			// A waiver is only for a file under /etc or /usr: the line for a
			// profile in a home waives nothing, and the owner removes the file.
			"a waived profile in a home": {bootLists, func(e *env) {
				e.write(filepath.Join(e.root, "home/user/.profile"), unresolvable, 0o644)
				e.waivers(waiverLine("env-source", "/home/user/.profile", unresolvable))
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

	// An incomplete result the owner waived (its reason, its exact path and
	// the sha256 of its file in the root-owned waiver file) is a notice: it
	// does not stop decisions; they run, the result is owed and shown by
	// status, and the inhibit is lifted; nothing runs the host's stop list.
	t.Run("WaivedIncompleteNotifies", func(t *testing.T) {
		e, g := rebooted(t)
		e.realNoAI(bootLists)
		e.source(true)
		notified(t, e, g)
		reported(t, e, sourceNotice, "RUN incomplete\n")
	})

	t.Run("IncompleteOnlyNotifies", func(t *testing.T) {
		for name, tc := range map[string]struct {
			plant func(e *env)
			want  string
		}{
			"a waived source with comments in the waiver file": {func(e *env) {
				e.write(filepath.Join(e.root, sourceProfile), unresolvable, 0o644)
				e.waivers("# I read /etc/profile.d/x.sh on 2026-11-29", "", waiverLine("env-source", "/"+sourceProfile, unresolvable))
			}, sourceNotice},
			"a waived profile it cannot parse": {func(e *env) {
				const odd = "A='unclosed\n"
				e.write(filepath.Join(e.root, sourceProfile), odd, 0o644)
				e.waivers(waiverLine("env-syntax", "/"+sourceProfile, odd))
			}, "NOTICE incomplete env-syntax /etc/profile.d/x.sh\n"},
			"two waived profiles": {func(e *env) {
				e.write(filepath.Join(e.root, sourceProfile), unresolvable, 0o644)
				e.write(filepath.Join(e.root, "etc/profile.d/y.sh"), unresolvable, 0o644)
				e.waivers(waiverLine("env-source", "/"+sourceProfile, unresolvable), waiverLine("env-source", "/etc/profile.d/y.sh", unresolvable))
			}, "NOTICE incomplete env-source /etc/profile.d/y.sh\n"},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(bootLists)
				tc.plant(e)
				notified(t, e, g)
				reported(t, e, tc.want)
			})
		}
	})

	// A waiver is for the file it pins at its current content. The file
	// changed since the owner read it (the same unresolvable source and a
	// line more), and it is a finding again.
	t.Run("ChangedWaivedFileInhibits", func(t *testing.T) {
		e, g := rebooted(t)
		e.realNoAI(bootLists)
		e.source(true)
		e.write(filepath.Join(e.root, sourceProfile), unresolvable+"# edited after the waiver\n", 0o644)
		bootInhibited(t, e, g)
		reported(t, e, sourceFinding)
	})

	// A waiver file that anyone but root can write, or that sits below a
	// folder anyone but root can write, is not trusted: nothing it names is
	// waived, and the file is a finding of its own.
	t.Run("WaiverFileWritableIsFinding", func(t *testing.T) {
		for name, plant := range map[string]func(e *env){
			"a file others can write": func(e *env) { os.Chmod(filepath.Join(e.root, noaicheck.WaiverHostPath), 0o666) },
			"a file its group can write": func(e *env) {
				os.Chmod(filepath.Join(e.root, noaicheck.WaiverHostPath), 0o664)
			},
			"a file that is a link": func(e *env) {
				p := filepath.Join(e.root, noaicheck.WaiverHostPath)
				os.Rename(p, p+".real")
				os.Symlink(filepath.Base(p)+".real", p)
			},
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(bootLists)
				e.source(true)
				plant(e)
				bootInhibited(t, e, g)
				reported(t, e, sourceFinding, "HIT incomplete waivers untrusted\n")
			})
		}
	})

	// A waiver file that does not follow the grammar waives nothing, the
	// good lines in it included, and is a finding.
	t.Run("MalformedWaiverIsFinding", func(t *testing.T) {
		for name, content := range map[string]string{
			"a line that is no waiver": waiverLine("env-source", "/"+sourceProfile, unresolvable) + "\nI read it\n",
			"two spaces":               "incomplete  /" + sourceProfile + " " + strings.Repeat("0", 64) + "\n",
			"a kind of a finding":      waiverLine("env-source", "/"+sourceProfile, unresolvable) + "\nbinary /usr/bin/agentx " + strings.Repeat("0", 64) + "\n",
		} {
			t.Run(name, func(t *testing.T) {
				e, g := rebooted(t)
				e.realNoAI(bootLists)
				e.source(false)
				e.write(filepath.Join(e.root, noaicheck.WaiverHostPath), content, 0o644)
				bootInhibited(t, e, g)
				reported(t, e, sourceFinding, "HIT incomplete waivers malformed\n")
			})
		}
	})

	// A source inside a function body in a startup file is an incomplete
	// result like any other: a finding, unless the owner waived the file.
	t.Run("DeferredSourceIsIncomplete", func(t *testing.T) {
		const inFunction = "load() {\n  . \"$(cmd)/x.sh\"\n}\n"
		t.Run("not waived", func(t *testing.T) {
			e, g := rebooted(t)
			e.realNoAI(bootLists)
			e.write(filepath.Join(e.root, sourceProfile), inFunction, 0o644)
			bootInhibited(t, e, g)
			reported(t, e, sourceFinding)
			if strings.Contains(e.runner.lastReport, "deferred-source") {
				t.Errorf("the real check printed\n%s", e.runner.lastReport)
			}
		})
		t.Run("waived", func(t *testing.T) {
			e, g := rebooted(t)
			e.realNoAI(bootLists)
			e.write(filepath.Join(e.root, sourceProfile), inFunction, 0o644)
			e.waivers(waiverLine("env-source", "/"+sourceProfile, inFunction))
			notified(t, e, g)
			reported(t, e, sourceNotice)
		})
	})

	// A package that is not listed is a note, never a finding: with the
	// allowlist empty (the rule) the check is clean and nothing is owed;
	// with a package list filled all the same, an unlisted package is a note,
	// which boot owes as a notice and does not stop decisions for.
	t.Run("PackageNotListedIsNote", func(t *testing.T) {
		t.Run("empty allowlist", func(t *testing.T) {
			e, g := rebooted(t)
			e.realNoAI(bootLists)
			e.pkg("ghostty")
			if code := e.boot(); code != ExitOK {
				t.Fatalf("boot: exit %d\n%s", code, e.last)
			}
			if _, ok := e.inhibited(); ok || len(e.owed()) != 0 || g.decide() != "accepted" {
				t.Errorf("inhibited %v, owed %+v, a decision is %s", ok, e.owed(), g.decide())
			}
		})
		t.Run("filled allowlist", func(t *testing.T) {
			e, g := rebooted(t)
			e.realNoAI(func(string) *noaicheck.Lists {
				l := bootLists("")
				l.PackagesAllow = []string{"bash"}
				return l
			})
			e.pkg("ghostty")
			notified(t, e, g)
			reported(t, e, "NOTE package ghostty not-allowed\n")
		})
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
	// finding, and no waiver covers it: a user could have made the tree that
	// wide. A waived source next to it is a notice all the same.
	t.Run("BudgetExhaustionInhibits", func(t *testing.T) {
		e, g := rebooted(t)
		e.noAIEntries = 60
		e.realNoAI(bootLists)
		wide(e, "opt/wide", 100)
		bootInhibited(t, e, g)
		reported(t, e, "HIT incomplete budget entries\n")
	})

	t.Run("BudgetNotWaivable", func(t *testing.T) {
		e, g := rebooted(t)
		e.noAIEntries = 60
		e.realNoAI(bootLists)
		wide(e, "opt/wide", 100)
		e.source(true)
		// A line for every kind of hit the budget could be taken for: none
		// is about a file, and none waives it.
		e.waivers(waiverLine("env-source", "/"+sourceProfile, unresolvable), waiverLine("env-source", "/opt/wide", ""), waiverLine("env-source", "/budget", ""), waiverLine("env-source", "/entries", ""))
		bootInhibited(t, e, g)
		reported(t, e, "HIT incomplete budget entries\n", sourceNotice)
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
	// they stop a boot: an incomplete result nobody waived is exit status 1.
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
				func(e *env) { e.source(false) }, sourceFinding, ResultFailedRecovery},
			"a waiver for another content": {func(release string, e *env) *noaicheck.Lists { return bootLists(release) },
				func(e *env) {
					e.source(false)
					e.waivers(waiverLine("env-source", "/"+sourceProfile, unresolvable+"# another\n"))
				}, sourceFinding, ResultFailedRecovery},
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

	// A notice is reported at a switch, never a failure: the post-activation
	// check of a switch whose host has only waived hits passes, says so in
	// its step line, and the switch ends healthy. Nothing is owed: only boot
	// owes notices.
	t.Run("SwitchPassesWaivedNotice", func(t *testing.T) {
		e := activeOwn(t)
		e.realNoAI(bootLists)
		e.source(true)
		if code := e.switchTo(rel3); code != ExitOK {
			t.Fatalf("switch: exit %d\n%s", code, e.last)
		}
		reported(t, e, sourceNotice)
		if rec := e.record(); rec.Result != ResultOK || rec.CurrentID != rel3 {
			t.Errorf("record: %+v\n%s", rec, e.last)
		}
		if !strings.Contains(e.last, "passed (phase post) with notices: "+noAINotices) {
			t.Errorf("output:\n%s", e.last)
		}
		if _, ok := e.inhibited(); ok || len(e.owed()) != 0 {
			t.Errorf("inhibited %v, owed %+v", ok, e.owed())
		}
	})
}

// A crash of boot between the incomplete outcome and the lift leaves the
// inhibit (decisions refused) and the outcome owed: status and the ack say
// decisions stay inhibited, not that they run. The ack takes the outcome
// back but leaves the boot's own record, which no failure replaces, so the
// next boot takes it over, qualifies again and lifts it.
func TestBootIncompleteCrash(t *testing.T) {
	e, g := rebooted(t)
	e.realNoAI(bootLists)
	e.source(true)
	e.bootCrashAt(CrashBootIncomplete)
	// The boot did not lift its inhibit: it does not say decisions are not
	// stopped.
	if strings.Contains(e.last, "decisions are not stopped") {
		t.Errorf("a boot that crashed before the lift says decisions are not stopped:\n%s", e.last)
	}
	held, ok := e.inhibited()
	if !ok || g.decide() != "refused" {
		t.Fatalf("after the crash: inhibited %v, a decision is %s", ok, g.decide())
	}
	if owed := e.owed(); len(owed) != 1 || !owed[0].Incomplete {
		t.Fatalf("owed: %+v", owed)
	}
	const inhibited = "decisions stay inhibited until the next boot qualifies current"
	if got := e.status(); !strings.Contains(got, inhibited) || strings.Contains(got, "so decisions run") {
		t.Errorf("status after the crash:\n%s", got)
	}
	// The ack shows the outcome (inhibited too), takes it back, and leaves
	// the inhibit as the boot wrote it.
	if code := e.ack("saw it"); code != ExitOK {
		t.Fatalf("ack: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, inhibited) || strings.Contains(e.last, "decisions run") {
		t.Errorf("ack output:\n%s", e.last)
	}
	if len(e.owed()) != 0 {
		t.Errorf("owed after the ack: %+v", e.owed())
	}
	if in, ok := e.inhibited(); !ok || in != held || in.Reason != bootReason || g.decide() != "refused" {
		t.Errorf("after the ack: inhibit %+v (%v), want the boot's own %+v, a decision is %s", in, ok, held, g.decide())
	}
	// The next boot takes the record over, qualifies again and lifts it.
	if code := e.boot(); code != ExitOK {
		t.Fatalf("the next boot: exit %d\n%s", code, e.last)
	}
	if _, ok := e.inhibited(); ok || g.decide() != "accepted" {
		t.Errorf("after the next boot: inhibited %v, a decision is %s", ok, g.decide())
	}
	if got := e.status(); !strings.Contains(got, "so decisions run") || strings.Contains(got, inhibited) {
		t.Errorf("status after the next boot:\n%s", got)
	}
	owed := e.owed()
	if len(owed) != 1 || !owed[0].Incomplete {
		t.Fatalf("owed: %+v", owed)
	}
	if code := e.ack("saw it"); code != ExitOK || len(e.owed()) != 0 {
		t.Errorf("ack: exit %d, owed %+v\n%s", code, e.owed(), e.last)
	}
}

// An inhibit that is not the boot's own record is named as found, never
// promised away: after an incomplete boot that lifted its own, another
// inhibit (a failed switch's, a held journal's) says it stays as it is, and
// only the boot's own record says the next boot qualifies current again.
func TestIncompleteNamesAnotherInhibitAsFound(t *testing.T) {
	e, g := rebooted(t)
	e.realNoAI(bootLists)
	e.source(true)
	if code := e.boot(); code != ExitOK {
		t.Fatalf("boot: exit %d\n%s", code, e.last)
	}
	if !strings.Contains(e.last, "decisions are not stopped") {
		t.Errorf("a boot that lifted its inhibit does not say so:\n%s", e.last)
	}
	const boots = "decisions stay inhibited until the next boot qualifies current"
	if got := e.status(); !strings.Contains(got, "so decisions run") || strings.Contains(got, boots) {
		t.Errorf("status:\n%s", got)
	}
	owed := e.owed()
	if len(owed) != 1 {
		t.Fatalf("owed: %+v", owed)
	}
	// Another command's inhibit comes after the boot.
	reason := "the switch to " + rel3 + " failed and was not undone"
	data, err := json.Marshal(inhibit{Txn: owed[0].Txn, Reason: reason, Time: "2026-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.inhibitPath(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got := e.status()
	for _, want := range []string{"decisions stay inhibited: " + InhibitFile + " is there as found (" + q(reason) + ") and is not this boot's"} {
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, boots) || strings.Contains(got, "so decisions run") {
		t.Errorf("status promises what the boot cannot:\n%s", got)
	}
	if g.decide() != "refused" {
		t.Errorf("a decision is %s", g.decide())
	}
}

// Without the ack the next boot takes the same record over too, and its
// outcome replaces the one the crashed boot owed: the same notices of the
// same release are owed once (see owedOutcome.coalesces).
func TestBootIncompleteCrashNoAck(t *testing.T) {
	e, g := rebooted(t)
	e.realNoAI(bootLists)
	e.source(true)
	e.bootCrashAt(CrashBootIncomplete)
	if code := e.boot(); code != ExitOK {
		t.Fatalf("the next boot: exit %d\n%s", code, e.last)
	}
	if _, ok := e.inhibited(); ok || g.decide() != "accepted" {
		t.Errorf("after the next boot: inhibited %v, a decision is %s", ok, g.decide())
	}
	owed := e.owed()
	if len(owed) != 1 || !owed[0].Incomplete {
		t.Errorf("owed: %+v", owed)
	}
	if code := e.ack("saw them"); code != ExitOK || len(e.owed()) != 0 {
		t.Errorf("ack: exit %d, owed %+v\n%s", code, e.owed(), e.last)
	}
}

// The same rule on the path that settles an interrupted switch: a switch
// that ended healthy and was interrupted in phase done is qualified again
// by the boot that finds it, and a no-AI check whose hits are all notices
// does not stop decisions there either: the transaction's own outcome is
// owed marked incomplete. A finding still inhibits. Another command that
// settles it passes the notices, with its step line saying so, and fails on
// a finding.
func TestBootSettleIncomplete(t *testing.T) {
	// interrupted is a host on which the switch to rel3 passed its checks
	// and was interrupted in phase done, and then rebooted.
	interrupted := func(t *testing.T) (e *env, g *guardedApp) {
		e = activeOwn(t)
		e.keepOwed = true
		g = guard(e)
		e.realNoAI(bootLists)
		g.started = true
		e.crashAt(CrashDone, false, rel3)
		g.started, g.asked = false, nil
		if _, ok := e.inhibited(); !ok {
			t.Fatal("not inhibited after the crash in done")
		}
		return e, g
	}

	t.Run("IncompleteOnlyNotifies", func(t *testing.T) {
		e, g := interrupted(t)
		e.source(true)
		e.runner.reset()
		if code := e.boot(); code != ExitOK {
			t.Fatalf("boot: exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.runner.lastReport, sourceNotice) || strings.Contains(e.runner.lastReport, "HIT ") {
			t.Errorf("the real check printed\n%s", e.runner.lastReport)
		}
		if _, ok := e.inhibited(); ok || g.decide() != "accepted" {
			t.Errorf("inhibited %v, a decision is %s", ok, g.decide())
		}
		// The one stop-all of a healthy requalification; the host's stop
		// list after a failure would make two.
		if n := e.runner.called("stop-all"); n != 1 {
			t.Errorf("stop-all ran %d times, want 1", n)
		}
		rec := e.record()
		if rec.Result != ResultOK || rec.ID != rel3 || rec.CurrentID != rel3 {
			t.Errorf("record: %+v", rec)
		}
		owed := e.owed()
		if len(owed) != 1 {
			t.Fatalf("owed: %+v", owed)
		}
		o := owed[0]
		if o.Direction != DirForward || o.Result != ResultOK || !o.Incomplete || o.RequalifyFailed || o.ID != rel3 || o.CurrentID != rel3 {
			t.Errorf("owed: %+v", o)
		}
		if !strings.Contains(o.Detail, "reported only notices") {
			t.Errorf("detail: %q", o.Detail)
		}
		for _, want := range []string{"result: decisions run: after the boot the no-AI check of " + rel3 + " reported only notices", "ah-switch ack --txn " + o.Txn} {
			if !strings.Contains(e.last, want) {
				t.Errorf("boot output lacks %q:\n%s", want, e.last)
			}
		}
		if strings.Contains(e.last, "decisions stay inhibited") {
			t.Errorf("boot output says decisions stay inhibited:\n%s", e.last)
		}
		got := e.status()
		for _, want := range []string{"outcome owed (request", "reported only notices and found no AI, so decisions run"} {
			if !strings.Contains(got, want) {
				t.Errorf("status lacks %q:\n%s", want, got)
			}
		}
		if code := e.ack("saw it"); code != ExitOK || len(e.owed()) != 0 {
			t.Errorf("ack: exit %d, owed %+v\n%s", code, e.owed(), e.last)
		}
	})

	t.Run("AIFindingInhibits", func(t *testing.T) {
		e, g := interrupted(t)
		e.source(true)
		e.write(filepath.Join(e.root, "usr/bin/agentx"), "x", 0o755)
		e.runner.reset()
		if code := e.boot(); code != ExitFailed {
			t.Fatalf("boot: exit %d\n%s", code, e.last)
		}
		if _, ok := e.inhibited(); !ok || g.decide() != "refused" {
			t.Errorf("inhibited %v, a decision is %s", ok, g.decide())
		}
		if n := e.runner.called("stop-all"); n != 2 {
			t.Errorf("stop-all ran %d times, want 2 (the host's stop list ran)", n)
		}
		if owed := e.owed(); len(owed) != 1 || !owed[0].RequalifyFailed || owed[0].Incomplete {
			t.Errorf("owed: %+v", owed)
		}
	})

	// An incomplete result nobody waived is a finding for the boot that
	// settles the transaction, as for any command.
	t.Run("IncompleteInhibits", func(t *testing.T) {
		e, g := interrupted(t)
		e.source(false)
		e.runner.reset()
		if code := e.boot(); code != ExitFailed {
			t.Fatalf("boot: exit %d\n%s", code, e.last)
		}
		if _, ok := e.inhibited(); !ok || g.decide() != "refused" {
			t.Errorf("inhibited %v, a decision is %s", ok, g.decide())
		}
		if owed := e.owed(); len(owed) != 1 || !owed[0].RequalifyFailed || owed[0].Incomplete {
			t.Errorf("owed: %+v", owed)
		}
		reported(t, e, sourceFinding)
	})

	t.Run("OtherCommandsFailOnFinding", func(t *testing.T) {
		e, g := interrupted(t)
		e.source(false)
		e.runner.reset()
		if code := e.recover(resumeOnly); code != ExitFailed {
			t.Fatalf("recover: exit %d\n%s", code, e.last)
		}
		if _, ok := e.inhibited(); !ok || g.decide() != "refused" {
			t.Errorf("inhibited %v, a decision is %s", ok, g.decide())
		}
		if owed := e.owed(); len(owed) != 1 || !owed[0].RequalifyFailed || owed[0].Incomplete {
			t.Errorf("owed: %+v", owed)
		}
	})

	// Only boot owes notices; another command settles the transaction as
	// decided, with the notices in its output, and owes nothing for them.
	t.Run("OtherCommandsPassNotices", func(t *testing.T) {
		e, g := interrupted(t)
		e.source(true)
		e.runner.reset()
		// The recover settles the journal, then refuses its snapshot as it
		// always does (see resumeOnly): the exit is that refusal's.
		if code := e.recover(resumeOnly); code != ExitFailed {
			t.Fatalf("recover: exit %d\n%s", code, e.last)
		}
		if !strings.Contains(e.last, "passed (phase post) with notices: "+noAINotices) || !strings.Contains(e.last, "result: ok; current -> "+rel3) {
			t.Errorf("output:\n%s", e.last)
		}
		if _, ok := e.inhibited(); ok || g.decide() != "accepted" {
			t.Errorf("inhibited %v, a decision is %s", ok, g.decide())
		}
		if owed := e.owed(); len(owed) != 1 || owed[0].RequalifyFailed || owed[0].Incomplete {
			t.Errorf("owed: %+v", owed)
		}
	})
}

// A host that boots with the same waived notices again and again, never
// acknowledging them, owes them once: each boot's outcome replaces the one
// before, so that no number of healthy boots fills owed.json (maxOwed) and
// fails the next. A finding still owes its own outcome beside them.
func TestBootNoticesAreOwedOnce(t *testing.T) {
	e, g := rebooted(t)
	e.realNoAI(bootLists)
	e.source(true)
	txns := map[string]bool{}
	for i := 1; i <= 20; i++ {
		if code := e.boot(); code != ExitOK {
			t.Fatalf("boot %d: exit %d\n%s", i, code, e.last)
		}
		owed := e.owed()
		if len(owed) != 1 || !owed[0].Incomplete || owed[0].Direction != DirBoot || txns[owed[0].Txn] {
			t.Fatalf("boot %d: owed %+v", i, owed)
		}
		txns[owed[0].Txn] = true
		if _, ok := e.inhibited(); ok || g.decide() != "accepted" {
			t.Fatalf("boot %d: inhibited %v, a decision is %s", i, ok, g.decide())
		}
	}
	if len(e.owed()) != 1 {
		t.Fatalf("owed: %+v", e.owed())
	}
	// A finding on the next boot is its own outcome, beside the notices.
	e.write(filepath.Join(e.root, "usr/bin/agentx"), "x", 0o755)
	if code := e.boot(); code != ExitFailed {
		t.Fatalf("boot with a finding: exit %d\n%s", code, e.last)
	}
	owed := e.owed()
	if len(owed) != 2 || !owed[0].Incomplete || owed[1].Incomplete || !owed[1].RequalifyFailed {
		t.Errorf("owed after a finding: %+v", owed)
	}
}

// What coalesces is the outcome of a boot with only notices for the same
// release: the notices of another release, of a switch and of a failure stay
// beside it, and the same release's again replaces it.
func TestNoticeOutcomesCoalesceForTheSameReleaseOnly(t *testing.T) {
	e := newEnv(t)
	s := e.switcher()
	if err := os.MkdirAll(filepath.Join(e.root, StateDir), 0o755); err != nil {
		t.Fatal(err)
	}
	state, err := os.OpenRoot(filepath.Join(e.root, StateDir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.Close() })
	s.stateRoot = state
	boot := func(txn, id string) owedOutcome {
		return owedOutcome{
			Txn: txn, RequestID: requestID(DirBoot, id), Direction: DirBoot, Requested: DirBoot,
			ID: id, CurrentID: id, Result: ResultOK, Incomplete: true,
			Detail: boundDetail("after the boot, the no-AI check of " + id + " reported only notices and found no AI (" + noAINotices + ")"),
			Time:   "2026-11-21T12:00:00Z",
		}
	}
	add := func(o owedOutcome) []owedOutcome {
		t.Helper()
		owed, err := s.addOwedOutcome(o)
		if err != nil {
			t.Fatal(err)
		}
		return owed
	}
	txn := func(n int) string { return fmt.Sprintf("%032x", n) }
	add(boot(txn(1), rel2))
	if owed := add(boot(txn(2), rel3)); len(owed) != 2 {
		t.Fatalf("the notices of another release replaced those of the first: %+v", owed)
	}
	owed := add(boot(txn(3), rel2))
	if len(owed) != 2 || owed[0].ID != rel3 || owed[1].ID != rel2 || owed[1].Txn != txn(3) {
		t.Fatalf("the notices of the same release did not replace the first: %+v", owed)
	}
	// A boot that owes a failure, and a switch's outcome, are never replaced:
	// two boots with the same finding each owe their own outcome.
	failed := boot(txn(4), rel2)
	failed.Incomplete, failed.RequalifyFailed, failed.Result = false, true, ResultFailed
	failed2 := failed
	failed2.Txn = txn(7)
	add(failed)
	if owed := add(failed2); len(owed) != 4 || owed[2].Txn != txn(4) || owed[3].Txn != txn(7) {
		t.Fatalf("the second boot's finding replaced the first's: %+v", owed)
	}
	switched := boot(txn(5), rel2)
	switched.Direction, switched.Requested, switched.RequestID = DirForward, rel2, requestID(DirForward, rel2)
	add(switched)
	if owed := add(boot(txn(6), rel2)); len(owed) != 5 {
		t.Fatalf("a failure or a switch was replaced by notices: %+v", owed)
	}
}
