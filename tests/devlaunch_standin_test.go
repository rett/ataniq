package tests

// This file holds the line around the render broker's stand-in provider,
// internal/renderbroker/devstandin: a fake provider for the scratch machine's
// end-to-end proof. Its package carries no build tag, so its tests run in make
// test, but no release may contain it: the only importer is the dev file of the
// render broker, cmd/ataniq-render/devlaunch_linux.go, built with linux and the
// dev launch tag. The check reads two listings of the commands with their
// dependencies:
//
//   - without a tag, no command depends on the stand-in, so neither the
//     release build of the broker nor any other command carries it;
//   - with the dev launch tag alone, the render broker depends on it and no
//     other command does, so the check holds the wiring it guards and cannot
//     pass on a package that has moved.

import (
	"fmt"
	"strings"
	"testing"
)

// devLaunchStandIn is the stand-in provider's package, below the module.
const devLaunchStandIn = "internal/renderbroker/devstandin"

// devLaunchStandInCommand is the one command whose dev build imports it.
const devLaunchStandInCommand = "cmd/ataniq-render"

// devLaunchCheckStandIn checks the two listings of ./cmd/..., each a line per
// package in the form of canaryDepsFormat: untagged, made without a tag, and
// dev, made with the dev launch tag alone. It answers the problems.
func devLaunchCheckStandIn(module, untagged, dev string) []string {
	standIn := module + "/" + devLaunchStandIn
	command := module + "/" + devLaunchStandInCommand
	var problems []string
	read := func(which, listing string) map[string]bool {
		uses := map[string]bool{}
		for _, line := range strings.Split(listing, "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			parts := strings.SplitN(line, "|", 3)
			if len(parts) != 3 {
				problems = append(problems, fmt.Sprintf("%s listing: unreadable line %q", which, line))
				continue
			}
			pkg, failed := parts[0], parts[1]
			if !strings.HasPrefix(pkg, module+"/cmd/") {
				continue
			}
			if failed != "" {
				problems = append(problems, fmt.Sprintf("%s does not load in the %s listing", pkg, which))
			}
			uses[pkg] = false
			for _, dep := range strings.Fields(parts[2]) {
				if pathIsOrUnder(dep, standIn) {
					uses[pkg] = true
				}
			}
		}
		return uses
	}
	for pkg, uses := range read("untagged", untagged) {
		if uses {
			problems = append(problems, fmt.Sprintf("%s depends on %s without a tag: the stand-in provider would ship in a release", pkg, standIn))
		}
	}
	devUses := read("dev", dev)
	for pkg, uses := range devUses {
		if uses && pkg != command {
			problems = append(problems, fmt.Sprintf("%s depends on %s with the dev launch tag, and only %s may", pkg, standIn, command))
		}
	}
	if uses, listed := devUses[command]; !listed {
		problems = append(problems, fmt.Sprintf("%s is not in the dev listing", command))
	} else if !uses {
		problems = append(problems, fmt.Sprintf("%s does not depend on %s with the dev launch tag: its stand-in switch is gone or this check names the wrong package", command, standIn))
	}
	return problems
}

// TestDevLaunchTagRenderStandIn runs the check on the repository.
func TestDevLaunchTagRenderStandIn(t *testing.T) {
	module := strings.TrimSpace(goListOnce(t, []string{"list", "-m"}))
	untagged := goListOnce(t, []string{"list", "-e", "-f", canaryDepsFormat, "./cmd/..."})
	dev := goListOnce(t, []string{"list", "-e", "-tags", devLaunchTag, "-f", canaryDepsFormat, "./cmd/..."})
	reportCanaryProblems(t, devLaunchCheckStandIn(module, untagged, dev))
}

func TestDevLaunchTagRenderStandInCheck(t *testing.T) {
	const m = "example.test/m"
	render, other := m+"/cmd/ataniq-render", m+"/cmd/ataniqd"
	standIn := m + "/internal/renderbroker/devstandin"
	line := func(pkg, failed string, deps ...string) string {
		return pkg + "|" + failed + "|" + strings.Join(deps, " ") + "\n"
	}
	clean := line(render, "", m+"/internal/hostlayout") + line(other, "", m+"/internal/leaddaemon")
	wired := line(render, "", m+"/internal/hostlayout", standIn) + line(other, "", m+"/internal/leaddaemon")
	for _, tc := range []struct {
		name          string
		untagged, dev string
		want          string // a substring of the one problem, or "" for none
	}{
		{"wired_only_in_dev", clean, wired, ""},
		{"a library line is not read", clean + line(m+"/internal/x", "", standIn), wired + line(m+"/internal/x", "err"), ""},
		{"release_imports_it", wired, wired, "without a tag: the stand-in provider would ship in a release"},
		{"release_imports_below_it", line(render, "", standIn+"/sub") + line(other, ""), wired, "without a tag"},
		{"another_command_imports_it", clean, wired + line(m+"/cmd/ataniq-home", "", standIn), "and only " + render + " may"},
		{"switch_gone", clean, clean, "does not depend on"},
		{"render_missing", clean, line(other, ""), "is not in the dev listing"},
		{"does_not_load", clean, line(render, "err", standIn), "does not load in the dev listing"},
		{"unreadable_line", clean + "nonsense\n", wired, "unreadable line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckStandIn(m, tc.untagged, tc.dev)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for listings that are allowed: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("problems %q, want exactly one that holds %q", got, tc.want)
			}
		})
	}
}
