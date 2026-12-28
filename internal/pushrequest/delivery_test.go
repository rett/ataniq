package pushrequest

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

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
				text = `{"v":1,"project":"other"`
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

func TestTornFirstLine(t *testing.T) {
	l := newLab(t)
	l.feature("one", map[string]string{"x": "x"})
	l.stop = "push-noted"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
		t.Fatal("no stop")
	}
	l.stop = ""
	path := l.s.Journal + "/" + journalName
	line := l.read(path)
	for n := 1; n < len(line); n++ {
		l.must(os.WriteFile(path, []byte(line[:n]), 0600))
		if _, err := openJournal(l.s, false, time.Now); err != nil || l.read(path) != line[:n] {
			t.Fatalf("read at %d: %v", n, err)
		}
		if _, err := openJournal(l.s, true, time.Now); err != nil || l.read(path) != "" {
			t.Fatalf("repair at %d: %v", n, err)
		}
	}
	for _, bad := range []string{
		"garbage", `{"v":2`, `{"v":1,"project":"demo","wrong"`,
		strings.Replace(line, "push-intent", "deleted", 1)[:len(line)-5],
		strings.TrimSuffix(line, "\n") + "junk",
		strings.Replace(strings.TrimSuffix(line, "\n"), `"nonce":"`, `"nonce":"z`, 1),
	} {
		l.must(os.WriteFile(path, []byte(bad), 0600))
		for _, write := range []bool{false, true} {
			if _, err := openJournal(l.s, write, time.Now); err == nil || l.read(path) != bad {
				t.Fatalf("accepted %q", bad)
			}
		}
	}
	for _, cut := range []string{`{"v":1`, `{"v":1,"project":"demo","ro`, line[:len(line)/2]} {
		l.must(os.WriteFile(path, []byte(cut), 0600))
		l.want(l.do(func(p *Program) error { return p.Status("") }))
		if l.read(path) != cut {
			t.Fatal("status wrote the journal")
		}
		l.want(l.verdict(""), NoRun)
		if l.read(path) != "" {
			t.Fatal("partial first line remains")
		}
	}
	l.want(l.push(), Pushed, RunStarted)
}

func TestTornRefusal(t *testing.T) {
	for _, develop := range []bool{true, false} {
		l := withResults(t)
		l.now = time.Date(2026, 4, 30, 12, 0, 0, 0, time.UTC)
		f := l.feature("one", map[string]string{"scripts/publish.sh": "change"})
		if develop {
			m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New), Members: []string{f.New, l.develop}}
			l.collect(DevelopNextBranch, m.New)
			l.request(m)
		}
		l.want(l.push(), OwnerFirst)
		line, _, _ := strings.Cut(l.read(l.s.Journal+"/"+journalName), "\n")
		for i := 1; i <= len(line); i++ {
			if !firstLinePrefix(l.s, []byte(line[:i])) {
				t.Fatalf("refused prefix %q", line[:i])
			}
		}
	}
}
