package localagent

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadsandbox/profile"
)

func TestCommandLines(t *testing.T) {
	a := newFixture(t).new("notes", "")
	program := profile.AgentInside + "/bin/" + theClient().Program
	word := theClient().Continue.Word
	if !regexp.MustCompile(`^--[a-z]+$`).MatchString(word) {
		t.Errorf("the client's word is %q", word)
	}
	for goOn, want := range map[bool][]string{false: {program}, true: {program, word}} {
		if got := a.CommandLine(goOn); !slices.Equal(got, want) {
			t.Errorf("%v gives %q, want %q", goOn, got, want)
		}
	}
	if !slices.Equal(a.Argv, []string{program}) {
		t.Errorf("the agent's own command line became %q", a.Argv)
	}
}

func TestHasConversation(t *testing.T) {
	many := func(f *fixture, dir string, n int) {
		f.mkdir(dir)
		for i := range n {
			if err := os.WriteFile(fmt.Sprintf("%s/%05d", dir, i), nil, 0o600); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	for name, tc := range map[string]struct {
		put  func(f *fixture, config string)
		want bool
	}{
		"nothing":          {func(*fixture, string) {}, false},
		"no config folder": {func(f *fixture, c string) { f.remove(c) }, false},
		"an empty folder":  {func(f *fixture, c string) { f.mkdir(c + "/projects/-work") }, false},
		"one":              {func(f *fixture, c string) { f.write(c+"/projects/-work/a.jsonl", "{}\n", 0o600) }, true},
		"one in the second": {func(f *fixture, c string) {
			f.mkdir(c + "/projects/-a")
			f.write(c+"/projects/-work/a.jsonl", "", 0o600)
		}, true},
		"one nobody can read": {func(f *fixture, c string) { f.write(c+"/projects/-work/a.jsonl", "{}\n", 0) }, true},
		"another file":        {func(f *fixture, c string) { f.write(c+"/projects/-work/a.json", "{}\n", 0o600) }, false},
		"too high up":         {func(f *fixture, c string) { f.write(c+"/projects/a.jsonl", "{}\n", 0o600) }, false},
		"too deep":            {func(f *fixture, c string) { f.write(c+"/projects/-work/x/a.jsonl", "{}\n", 0o600) }, false},
		"a folder":            {func(f *fixture, c string) { f.mkdir(c + "/projects/-work/a.jsonl") }, false},
		"a pipe": {func(f *fixture, c string) {
			f.mkdir(c + "/projects/-work")
			if err := syscall.Mkfifo(c+"/projects/-work/a.jsonl", 0o600); err != nil {
				f.t.Fatal(err)
			}
		}, false},
		"a link": {func(f *fixture, c string) {
			f.write(f.base+"/x/a.jsonl", "{}\n", 0o600)
			f.link(f.base+"/x/a.jsonl", c+"/projects/-work/a.jsonl")
		}, false},
		"a link to its folder": {func(f *fixture, c string) {
			f.write(f.base+"/x/a.jsonl", "{}\n", 0o600)
			f.link(f.base+"/x", c+"/projects/-work")
		}, false},
		"a link to all of them": {func(f *fixture, c string) {
			f.write(f.base+"/x/-work/a.jsonl", "{}\n", 0o600)
			f.link(f.base+"/x", c+"/projects")
		}, false},
		"a link for the config folder": {func(f *fixture, c string) {
			f.write(f.base+"/x/projects/-work/a.jsonl", "{}\n", 0o600)
			f.remove(c)
			f.link(f.base+"/x", c)
		}, false},
		"far too many entries": {func(f *fixture, c string) {
			many(f, c+"/projects/-work", maxNames+1)
			f.write(c+"/projects/-work/a.jsonl", "{}\n", 0o600)
		}, false},
		"far too many in all": {func(f *fixture, c string) {
			many(f, c+"/projects/-a", maxNames/2)
			many(f, c+"/projects/-b", maxNames/2)
			f.write(c+"/projects/-work/a.jsonl", "{}\n", 0o600)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			a := f.new("notes", "")
			config := f.state() + "/leads/notes-lead/config/" + theClient().Program
			if _, err := os.Stat(config); err != nil {
				t.Fatal(err)
			}
			tc.put(f, config)
			if got := f.open().HasConversation(a); got != tc.want {
				t.Errorf("it says %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHasConversationInAnUnreadableFolder(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read every folder")
	}
	f := newFixture(t)
	a := f.new("notes", "")
	dir := f.state() + "/leads/notes-lead/config/" + theClient().Program + "/projects"
	f.write(dir+"/-work/a.jsonl", "{}\n", 0o600)
	for _, p := range []string{dir + "/-work", dir} {
		f.chmod(p, 0)
		if f.open().HasConversation(a) {
			t.Errorf("it found one behind %s", strings.TrimPrefix(p, dir))
		}
		f.chmod(p, 0o700)
	}
	if !f.open().HasConversation(a) {
		t.Error("it finds none in the same folders when they can be read")
	}
}
