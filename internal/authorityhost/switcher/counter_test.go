package switcher

import (
	"strings"
	"testing"
)

// TestCounterAllowed: the counter rule of a forward switch and of a stage,
// on its own: above the highest and the evidence, and a step of more than
// MaxCounterStep only when --counter-jump names that very counter.
func TestCounterAllowed(t *testing.T) {
	id := func(s string) ReleaseID {
		t.Helper()
		r, err := ParseID(s)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	for _, tc := range []struct {
		name    string
		id      string
		highest uint64
		ev      evidence
		jump    uint64
		code    string // "" allowed
		want    string // in the line or the refusal
	}{
		{"one above", "0003-ccccccc", 2, evidence{2, "current"}, 0, "", "counter 3 is above the highest ever attempted, 2"},
		{"first release", "0001-aaaaaaa", 0, evidence{}, 0, "", "above the highest ever attempted, 0"},
		{"a step of 8", "0010-aaaaaaa", 2, evidence{2, "current"}, 0, "", "counter 10 is above"},
		{"a step of 8 from nothing", "0008-aaaaaaa", 0, evidence{}, 0, "", "counter 8 is above"},
		{"a step of 9", "0011-aaaaaaa", 2, evidence{2, "current"}, 0, CodeCounterJump, "counter 11 jumps from 2, the highest ever attempted, by more than 8"},
		{"a step of 9 names the flag", "0011-aaaaaaa", 2, evidence{}, 0, CodeCounterJump, "run again with --counter-jump 11"},
		{"a first release of 9", "0009-aaaaaaa", 0, evidence{}, 0, CodeCounterJump, "jumps from 0"},
		{"the jump named", "0011-aaaaaaa", 2, evidence{2, "current"}, 11, "", "the jump from 2 is named by --counter-jump 11"},
		{"another counter named", "0011-aaaaaaa", 2, evidence{}, 12, CodeCounterJump, "--counter-jump 12 does not name the counter 11 of 0011-aaaaaaa"},
		{"another counter named, no jump", "0003-ccccccc", 2, evidence{}, 4, CodeCounterJump, "does not name the counter 3"},
		{"the counter named, no jump", "0003-ccccccc", 2, evidence{}, 3, "", "counter 3 is above"},
		{"not above the highest", "0002-bbbbbbb", 2, evidence{}, 0, CodeCounterNotAbove, "not above the highest ever attempted, 2"},
		{"a jump does not lower the rule", "0002-bbbbbbb", 2, evidence{}, 2, CodeCounterNotAbove, "not above the highest"},
		{"not above the evidence", "0005-eeeeeee", 2, evidence{5, "releases/0005-eeeeeee"}, 0, CodeCounterNotAbove, "not above 5, the counter of releases/0005-eeeeeee"},
		{"evidence above the highest, a jump from the highest", "0012-aaaaaaa", 2, evidence{11, "releases/0011-aaaaaaa"}, 0, CodeCounterJump, "jumps from 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, err := counterAllowed(id(tc.id), tc.highest, tc.ev, tc.jump)
			if tc.code == "" {
				if err != nil || !strings.Contains(line, tc.want) {
					t.Fatalf("line %q, err %v; want %q", line, err, tc.want)
				}
				return
			}
			code, detail := codeOf(err)
			if err == nil || code != tc.code || !strings.Contains(detail, tc.want) || line != "" {
				t.Fatalf("line %q, err %v; want %s with %q", line, err, tc.code, tc.want)
			}
		})
	}
}

// TestSwitchRefusesCounterJump: the switch itself applies the jump rule
// (the owner's ruling): a release more than MaxCounterStep above the
// highest fails at the counter step, with nothing run, unless
// --counter-jump names its counter; a jump that names another counter is
// a usage error, and so is one given to a rollback.
func TestSwitchRefusesCounterJump(t *testing.T) {
	const jump = "0011-abcdef0" // 9 above the highest, 2
	e := active(t)
	e.release(jump, "2026-11-01")
	if code := e.switchTo(jump); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	e.unchanged("releases/"+rel2, "counter")
	if rec := e.record(); rec.Error != CodeCounterJump || !strings.Contains(rec.Detail, "--counter-jump 11") {
		t.Errorf("record: %s: %s", rec.Error, rec.Detail)
	}
	if len(e.runner.calls) != 0 {
		t.Errorf("commands run: %v", e.runner.calls)
	}
	if e.highest() != "2" {
		t.Errorf("highest-counter %q", e.highest())
	}
	// A dry run refuses it too.
	if code := e.switchTo(jump, func(c *Config) { c.Dry = true }); code != ExitFailed || !strings.Contains(e.last, "counter-jump") {
		t.Errorf("dry: exit %d\n%s", code, e.last)
	}
	// Another counter named: refused before anything, as a usage error.
	before := e.deployJSON()
	if code := e.switchTo(jump, func(c *Config) { c.CounterJump = 12 }); code != ExitUsage || !strings.Contains(e.last, "--counter-jump 12 does not name the counter 11") {
		t.Errorf("--counter-jump 12: exit %d\n%s", code, e.last)
	}
	if e.deployJSON() != before {
		t.Errorf("a usage error changed %s", DeployFile)
	}
	if code := e.switcher(func(c *Config) { c.CounterJump = 2 }).RollBack(t.Context(), "previous"); code != ExitUsage {
		t.Errorf("rollback with --counter-jump: exit %d", code)
	}
	e.out.Reset()
	// The jump named: the switch goes on.
	if code := e.switchTo(jump, func(c *Config) { c.CounterJump = 11 }); code != ExitOK {
		t.Fatalf("--counter-jump 11: exit %d", code)
	}
	if !strings.Contains(e.last, "the jump from 2 is named by --counter-jump 11") || e.link("current") != "releases/"+jump || e.highest() != "11" {
		t.Errorf("current %q, highest %q\n%s", e.link("current"), e.highest(), e.last)
	}

	// A step of exactly MaxCounterStep needs no flag.
	g := active(t)
	g.release("0010-abcdef0", "2026-11-01")
	if code := g.switchTo("0010-abcdef0"); code != ExitOK {
		t.Fatalf("a step of 8: exit %d", code)
	}
}
