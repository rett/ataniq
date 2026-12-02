package main

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"
)

// usageUnit is one part of a command line: a verb, or a flag with its value.
type usageUnit struct {
	args     []string
	flag     bool // a flag (with or without a value), not a verb
	required bool // outside brackets
	verb     int  // the position of a verb among the verbs, from 1; 0 for a flag
}

// usageSample is the sample value of each placeholder of the usage.
var usageSample = map[string]string{
	"FILE": "/sample/file", "N": "3", "PATH": "/system.slice/sample.service", "NAME": "alpha", "WORD": "owner",
}

// expandUsage returns every command line one usage line allows: each choice
// of a verb list and each choice of every bracketed group (left out or one of
// its alternatives), and, per line, the bracketed groups that offer more than
// one alternative.
func expandUsage(t *testing.T, line string) (lines [][]usageUnit, groups [][][]string) {
	t.Helper()
	fields := strings.Fields(strings.TrimPrefix(line, "usage:"))
	if len(fields) == 0 || fields[0] != "ataniq-home" {
		t.Fatalf("usage line %q does not start with the command", line)
	}
	value := func(s string) []string {
		parts := strings.Fields(s)
		for i, p := range parts {
			if v, ok := usageSample[p]; ok {
				parts[i] = v
			} else if !strings.HasPrefix(p, "--") {
				t.Fatalf("usage line %q: unknown placeholder %q", line, p)
			}
		}
		return parts
	}
	// choices[i] lists the units position i may hold; nil is "left out".
	var choices [][]*usageUnit
	verbs := 0
	for i := 1; i < len(fields); i++ {
		f := fields[i]
		switch {
		case strings.HasPrefix(f, "["):
			group := f
			for !strings.HasSuffix(group, "]") {
				i++
				group += " " + fields[i]
			}
			alts := []*usageUnit{nil}
			var texts [][]string
			for alt := range strings.SplitSeq(strings.Trim(group, "[]"), "|") {
				args := value(strings.TrimSpace(alt))
				alts = append(alts, &usageUnit{args: args, flag: true})
				texts = append(texts, args)
			}
			if len(texts) > 1 {
				groups = append(groups, texts)
			}
			choices = append(choices, alts)
		case strings.HasPrefix(f, "--"):
			args := []string{f}
			if i+1 < len(fields) && usageSample[fields[i+1]] != "" {
				i++
				args = append(args, usageSample[fields[i]])
			}
			choices = append(choices, []*usageUnit{{args: args, flag: true, required: true}})
		default:
			verbs++
			var alts []*usageUnit
			for v := range strings.SplitSeq(f, "|") {
				alts = append(alts, &usageUnit{args: []string{v}, required: true, verb: verbs})
			}
			choices = append(choices, alts)
		}
	}
	lines = [][]usageUnit{nil}
	for _, alts := range choices {
		var next [][]usageUnit
		for _, prefix := range lines {
			for _, u := range alts {
				l := slices.Clone(prefix)
				if u != nil {
					l = append(l, *u)
				}
				next = append(next, l)
			}
		}
		lines = next
	}
	return lines, groups
}

func flatten(units []usageUnit) []string {
	var args []string
	for _, u := range units {
		args = append(args, u.args...)
	}
	return args
}

func usageExit(args []string) (int, string, string) {
	var out, diag bytes.Buffer
	code := run(args, &out, &diag, 1000)
	return code, out.String(), diag.String()
}

func TestCommandGolden(t *testing.T) {
	golden, err := os.ReadFile("testdata/usage.golden")
	must(t, err)
	t.Run("Usage", func(t *testing.T) {
		code, out, diag := usageExit([]string{"help"})
		if code != 0 || out != string(golden) || diag != "" {
			t.Fatalf("help: exit %d, stdout %q, stderr %q; golden %q", code, out, diag, golden)
		}
		if !bytes.HasSuffix(golden, []byte("\n")) || bytes.HasSuffix(golden, []byte("\n\n")) {
			t.Fatal("the golden does not end with exactly one LF")
		}
		code, out, diag = usageExit([]string{"no-such-verb"})
		if code != 2 || out != "" || diag != string(golden) {
			t.Fatalf("usage: exit %d, stdout %q, stderr %q", code, out, diag)
		}
	})
	t.Run("EveryLineParses", func(t *testing.T) {
		refused := func(args []string, why string) {
			t.Helper()
			if _, ok := parseCommand(args); ok {
				t.Errorf("%s: %q parses", why, args)
			}
			if code, out, diag := usageExit(args); code != 2 || out != "" || diag != string(golden) {
				t.Errorf("%s: %q: exit %d, stdout %q, stderr %q", why, args, code, out, diag)
			}
		}
		count := 0
		for line := range strings.Lines(strings.TrimSuffix(string(golden), "\n")) {
			lines, groups := expandUsage(t, strings.TrimSuffix(line, "\n"))
			for _, units := range lines {
				args := flatten(units)
				count++
				if _, ok := parseCommand(args); !ok {
					t.Errorf("%q does not parse", args)
				}
				for i, u := range units {
					rest := append(slices.Clone(units[:i]), units[i+1:]...)
					if u.flag {
						if u.required {
							refused(flatten(rest), "a required flag dropped")
						}
						doubled := append(slices.Clone(units[:i+1]), units[i:]...)
						refused(flatten(doubled), "a flag doubled")
						continue
					}
					other := slices.Clone(units)
					other[i] = usageUnit{args: []string{"unknown"}}
					refused(flatten(other), "an unknown verb")
				}
			}
			for _, alts := range groups {
				// Two choices of one group together, on the first line.
				both := flatten(lines[0])
				for _, alt := range alts {
					both = append(both, alt...)
				}
				refused(both, "two choices of one group")
			}
		}
		if count == 0 {
			t.Fatal("no usage line was checked")
		}
	})
}
