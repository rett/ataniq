package pushrequest

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/inject/command"
)

func TestJournalDestination(t *testing.T) {
	l := started(t)
	l.gh.end("success")
	l.crashIn("verdict-noted")
	original := l.s
	path := l.s.Journal + "/" + journalName
	data := l.read(path)
	for _, field := range []string{"role", "project", "remote", "unbound", "partial"} {
		t.Run(field, func(t *testing.T) {
			l.s = original
			text := data
			switch field {
			case "role":
				l.s.Role = "other"
			case "project":
				l.s.Project = "other"
				l.s.Mirror = l.dir + "/mirrors/other.git"
				l.gitIn(l.dir, "init", "--quiet", "--bare", l.s.Mirror)
			case "remote":
				l.s.GitHub.Name = "other"
				l.s.Remote = "git@github.com:example/other.git"
			case "unbound":
				text = `{"v":1,"time":"t","event":"refused","nonce":"` + l.nonce() + `"}` + "\n"
			case "partial":
				text = `{"v":1`
			}
			l.must(os.WriteFile(path, []byte(text), 0600))
			for _, cmd := range []func(*Program) error{
				func(p *Program) error { p.results = nil; return p.Status("") },
				func(p *Program) error { return p.Verdict(context.Background(), "") },
			} {
				out, err, _ := l.run(cmd)
				if err == nil || !strings.Contains(err.Error(), "journal") || len(l.files()) != 0 || l.read(path) != text {
					t.Fatalf("journal reused: %v, %v", words(out), err)
				}
				l.want(out, Stopped)
			}
		})
	}
}

func TestMailboxNames(t *testing.T) {
	l := withResults(t)
	l.feature("ataniq-m_s.g", map[string]string{"file": "x"})
	l.refused(l.push(), Malformed, "branch")
	l.untouched()
	for _, body := range l.files() {
		if reason, _ := command.CheckBody(body); reason != "" {
			t.Error(reason)
		}
	}
}

func TestMailboxSettings(t *testing.T) {
	for _, field := range []string{"project", "role", "job"} {
		s := sampleSettings(t.TempDir())
		switch field {
		case "project":
			s.Project = "ataniq-msg"
			s.Mirror = "/mirrors/ataniq-msg.git"
		case "role":
			s.Role = "ataniq-msg"
		case "job":
			s.Jobs = []string{"ATANIQ MSG"}
		}
		if s.check() == nil {
			t.Errorf("%s accepted", field)
		}
	}
}

func TestMailboxFailedJobs(t *testing.T) {
	names := fitJobs([]string{"ATANIQ MSG", "suite", "ataniq", "msg"})
	if !slices.Contains(names, "suite") {
		t.Fatal(names)
	}
	if reason, _ := command.CheckBody(strings.Join(names, ",")); reason != "" {
		t.Errorf("%q: %s", names, reason)
	}
}

func TestRecoveryGuide(t *testing.T) {
	data, err := os.ReadFile("../../docs/push-request.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := strings.Join(strings.Fields(string(data)), " ")
	for _, warning := range []string{"Removing it too soon can bring it back", "The reserve can run out before every request is settled"} {
		if !strings.Contains(guide, warning) {
			t.Errorf("missing warning: %s", warning)
		}
	}
}
