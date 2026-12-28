package pushrequest

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/mirror"
)

// The bench of the tests. "GitHub" is a bare repository in a temporary folder
// and a TLS server on an in-memory network. Git uses file URLs. The mirror is a real one. No test
// reaches the network.

const (
	testAPI  = "https://example.com"
	theToken = "token-that-must-not-be-shown"
)

type lab struct {
	byHand     int64 // the id of the last run started by hand
	t          *testing.T
	dir        string
	git        gitenv.Git
	env        []string
	src        string // the lead's work, all commits are made here
	far        string // GitHub's repository
	calls      string // attempts to push or delete
	beforePush func()
	moves      string // one line for each ref that GitHub's repository moved
	s          Settings
	gh         *fakeGitHub
	mu         sync.Mutex
	now        time.Time
	nonces     int
	// stop, when set, ends the program at the step with this name.
	stop  string
	steps []string
	// results, when set, is the folder for the results. resultWrite, when set,
	// writes them, and resultsErr is what the last start said of them.
	results     string
	resultWrite func(*os.File, []byte) (int, error)
	resultsErr  error
	// left are the names beside the journal that a run is to leave there.
	left []string

	develop string // the first commit of develop, on GitHub and in the mirror
}

// crash is what the program panics with when the bench stops it.
type crash struct{ step string }

func newLab(t *testing.T) *lab {
	t.Helper()
	git, err := gitenv.Find()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	l := &lab{t: t, dir: dir, git: git, now: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		src: filepath.Join(dir, "src"), far: filepath.Join(dir, "far.git"),
		moves: filepath.Join(dir, "moves"),
		env: []string{"PATH=/usr/bin:/bin", "HOME=" + dir, "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_AUTHOR_NAME=Lead", "GIT_AUTHOR_EMAIL=lead@example.invalid", "GIT_COMMITTER_NAME=Lead",
			"GIT_COMMITTER_EMAIL=lead@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z"}}
	for _, d := range []string{"src", "mirrors", "journal", "journal/reviews"} {
		l.must(os.Mkdir(filepath.Join(dir, d), 0o700))
	}
	l.gitIn(dir, "init", "--quiet", "--bare", "far.git")
	l.gitIn(l.src, "init", "--quiet", "--initial-branch=develop")
	l.write("far.git/hooks/post-receive", "#!/bin/sh\ncat >>'"+l.moves+"'\n", 0o755)
	l.write("scan-secret", "#!/bin/sh\nif grep -aq SECRETMARK; then echo '{\"findings\":2}'; else echo '{\"findings\":0}'; fi\n", 0o755)
	l.write("scan-name", "#!/bin/sh\nif grep -aq NAMEMARK; then echo '[{\"x\":\"NAMEMARK\"}]'; exit 1; else echo '[]'; fi\n", 0o755)
	l.write("key", keyPEM("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(labKey())), 0600)
	l.write("policy.json", policyText("demo", "lead", thePatterns...), 0o600)

	path := filepath.Join(dir, "mirrors", "demo.git")
	if _, err := mirror.Create(context.Background(), git, path); err != nil {
		t.Fatal(err)
	}
	l.s = sampleSettings(dir)

	l.develop = l.commit("", map[string]string{
		".github/workflows/ci.yml": "strong\n", "scripts/publish.sh": "publish\n", "a.txt": "a\n"}, "first")
	l.gitIn(l.src, "push", "--quiet", l.far, l.develop+":refs/heads/develop")
	l.gitIn(l.src, "push", "--quiet", path, l.develop+":refs/heads/develop")
	l.must(os.WriteFile(l.moves, nil, 0o600))
	l.gh = newFakeGitHub(l)
	return l
}

func (l *lab) must(err error) {
	l.t.Helper()
	if err != nil {
		l.t.Fatal(err)
	}
}

func (l *lab) write(name, text string, mode os.FileMode) {
	l.t.Helper()
	put(l.t, filepath.Join(l.dir, name), text, mode)
}

func (l *lab) read(path string) string {
	l.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		l.t.Fatal(err)
	}
	return string(data)
}

func (l *lab) gitWith(dir, stdin string, args ...string) string {
	l.t.Helper()
	cmd := exec.Command(l.git.Path, args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, l.env, strings.NewReader(stdin)
	var errs bytes.Buffer
	cmd.Stderr = &errs
	out, err := cmd.Output()
	if err != nil {
		l.t.Fatalf("git %q: %v\n%s", args, err, errs.String())
	}
	return strings.TrimSpace(string(out))
}

func (l *lab) gitIn(dir string, args ...string) string {
	l.t.Helper()
	return l.gitWith(dir, "", args...)
}

// commit makes a commit on parent ("" for none) that changes the files; an
// empty content removes one.
func (l *lab) commit(parent string, files map[string]string, message string) string {
	l.t.Helper()
	l.gitIn(l.src, "read-tree", "--empty")
	args := []string{"commit-tree", "-F", "-"}
	if parent != "" {
		l.gitIn(l.src, "read-tree", parent)
		args = append(args, "-p", parent)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if files[p] == "" {
			l.gitIn(l.src, "update-index", "--force-remove", "--", p)
			continue
		}
		l.index("100644", l.blob(files[p]), p)
	}
	return l.gitWith(l.src, message, append(args, l.gitIn(l.src, "write-tree"))...)
}

func (l *lab) blob(text string) string {
	l.t.Helper()
	return l.gitWith(l.src, text, "hash-object", "-w", "--stdin")
}

func (l *lab) index(mode, id, path string) {
	l.t.Helper()
	l.gitWith(l.src, mode+" "+id+"\t"+path+"\x00", "update-index", "-z", "--add", "--index-info")
}

// merge makes the merge commit of head into old, with head's files.
func (l *lab) merge(old, head string) string {
	l.t.Helper()
	return l.gitWith(l.src, "Merge into develop", "commit-tree", "-F", "-", "-p", old, "-p", head, head+"^{tree}")
}

// collect puts a commit into the mirror as a collected branch of the lead.
func (l *lab) collect(branch, id string) {
	l.t.Helper()
	l.gitIn(l.src, "push", "--quiet", l.s.Mirror, "+"+id+":refs/leads/lead/heads/"+branch)
}

// github moves a branch of GitHub, as somebody else would.
func (l *lab) github(branch, id string) {
	l.t.Helper()
	l.gitIn(l.src, "push", "--quiet", l.far, "+"+id+":refs/heads/"+branch)
	l.must(os.WriteFile(l.moves, nil, 0o600))
}

func (l *lab) farHead(branch string) string {
	l.t.Helper()
	return l.gitIn(l.far, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
}

// uncollect takes a collected branch of the lead out of the mirror, as a
// collection does after the lead has deleted it.
func (l *lab) uncollect(branch string) {
	l.t.Helper()
	l.gitIn(l.s.Mirror, "update-ref", "-d", "refs/leads/lead/heads/"+branch)
}

// file is one file of a request tree.
type file struct{ mode, name, text string }

// ask puts a request branch with exactly these files in the folder r into the
// mirror and returns its commit.
func (l *lab) ask(files ...file) string {
	l.t.Helper()
	var list strings.Builder
	for _, f := range files {
		kind, id := "blob", f.text
		switch f.mode {
		case "160000":
			kind = "commit"
		case modeTree:
			kind = "tree"
		default:
			id = l.blob(f.text)
		}
		fmt.Fprintf(&list, "%s %s %s\t%s\x00", f.mode, kind, id, f.name)
	}
	r := l.gitWith(l.src, list.String(), "mktree", "-z", "--missing")
	return l.askTop("040000 tree " + r + "\tr\x00")
}

func (l *lab) askTop(top string) string {
	l.t.Helper()
	id := l.gitWith(l.src, "request", "commit-tree", "-F", "-", l.gitWith(l.src, top, "mktree", "-z", "--missing"))
	l.collect(RequestsBranch, id)
	return id
}

// request asks for r with a new nonce, which it returns.
func (l *lab) request(r Request) string {
	l.t.Helper()
	l.nonces++
	r.Nonce, r.Version = fmt.Sprintf("c0de%028x", l.nonces), 1
	l.ask(file{modeFile, r.Nonce + ".json", form(r)})
	return r.Nonce
}

// feature collects and asks for a new feature branch with one new commit.
func (l *lab) feature(name string, files map[string]string) Request {
	l.t.Helper()
	r := Request{Version: 1, Kind: KindFeature, Branch: "feature/" + name, Old: noneID, New: l.commit(l.develop, files, "work on "+name)}
	l.collect(r.Branch, r.New)
	r.Nonce = l.request(r)
	return r
}

// tested pushes a feature, lets its run pass, and collects and asks for the
// merge into develop, with a review record. The lead's own develop stays at old.
func (l *lab) tested(name string) Request {
	l.t.Helper()
	f := l.feature(name, map[string]string{name + ".txt": "x\n"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	r := Request{Version: 1, Kind: KindDevelop, Branch: "develop", Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New)}
	l.collect(developBranch, r.Old)
	l.collect(DevelopNextBranch, r.New)
	l.record(r, 0)
	r.Nonce = l.request(r)
	return r
}

// record writes the record of a review that accepts the merge.
func (l *lab) record(m Request, high int) {
	l.t.Helper()
	l.write("journal/reviews/"+m.Old+"-"+m.Head+".json",
		fmt.Sprintf(`{"version":1,"old":%q,"head":%q,"new":%q,"verdict":"accept","reviewer":"second-reader","high_open":%d,"date":"2026-01-02"}`,
			m.Old, m.Head, m.New, high), 0o600)
}

// run makes a new program, as a new start does, and gives its outcomes. When
// the bench stops it at a step, stopped is true.
func (l *lab) run(f func(*Program) error) (out []Outcome, err error, stopped bool) {
	l.t.Helper()
	p, err := New(l.s, func(o Outcome) error {
		l.shown(o)
		out = append(out, o)
		return nil
	})
	l.must(err)
	p.from, p.LoadPolicy = "file://"+l.far, policyOfTest
	p.now = l.clock
	if l.results != "" {
		l.must(p.WriteResults(l.results))
		if l.resultWrite != nil {
			p.results.write = l.resultWrite
		}
	}

	p.sleep = func(ctx context.Context, d time.Duration) error { l.later(d); return ctx.Err() }
	p.apiFor = func(a *api) {
		if a.base != "https://api.github.com" || a.client.CheckRedirect == nil || a.client.Timeout != apiTimeout || a.client.Transport.(*http.Transport).Proxy != nil {
			l.t.Error("the client is not the one of the program")
		}
		a.base, a.client.Transport = testAPI, l.gh.transport
	}
	p.step = func(name string) {
		if name == "push-noted" || name == "delete-noted" {
			l.calls += name + "\n"
			if l.beforePush != nil {
				l.beforePush()
			}
		}
		if name == "push-made" || name == "delete-made" {
			l.checkTree(filepath.Join(l.s.Journal, worksName))
		}
		l.steps = append(l.steps, name)
		if l.stop == name {
			panic(crash{name})
		}
	}
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(crash); !ok {
				panic(r)
			}
			stopped = true
		}
		l.resultsErr = p.ResultsErr()
		if err != nil {
			l.noSecret("operator error", err.Error())
		}
		if l.resultsErr != nil {
			l.noSecret("result error", l.resultsErr.Error())
		}
		l.noTraces()
	}()
	err = f(p)
	return out, err, false
}

func (l *lab) later(d time.Duration) { l.mu.Lock(); defer l.mu.Unlock(); l.now = l.now.Add(d) }

// do runs a command that must not end with an error of its own.
func (l *lab) do(f func(*Program) error) []Outcome {
	l.t.Helper()
	out, err, stopped := l.run(f)
	if err != nil || stopped {
		l.t.Fatalf("the program ended with %v (stopped %v), outcomes %+v", err, stopped, out)
	}
	return out
}

func (l *lab) push() []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error { return p.Push(context.Background(), "") })
}

func (l *lab) check() []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error { return p.Check(context.Background()) })
}

func (l *lab) verdict(commit string) []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error { return p.Verdict(context.Background(), commit) })
}

func (l *lab) again(commit string) []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error { return p.Again(context.Background(), commit) })
}

func words(out []Outcome) []Word {
	var w []Word
	for _, o := range out {
		w = append(w, o.Word)
	}
	return w
}

func (l *lab) want(out []Outcome, want ...Word) {
	l.t.Helper()
	if !slices.Equal(words(out), want) {
		l.t.Fatalf("outcomes %+v, want the words %q", out, want)
	}
}

// refused wants one refusal with this word and detail.
func (l *lab) refused(out []Outcome, word Word, detail string) Outcome {
	l.t.Helper()
	if len(out) != 1 || out[0].Word != word || out[0].Detail != detail {
		l.t.Fatalf("outcomes %+v, want %s (%s)", out, word, detail)
	}
	return out[0]
}

// untouched wants that GitHub's repository did not move and no push was attempted.
func (l *lab) untouched() {
	l.t.Helper()
	if m, c := l.read(l.moves), l.calls; m != "" || c != "" {
		l.t.Fatalf("GitHub was touched: moves %q, calls %q", m, c)
	}
}

// pushes counts how often GitHub's repository moved.
func (l *lab) pushes() int { return strings.Count(l.read(l.moves), "\n") }

// shown fails when an outcome holds a secret, or bytes that a terminal acts on.
func (l *lab) shown(o Outcome) {
	l.t.Helper()
	line, err := json.Marshal(o)
	l.must(err)
	l.noSecret("an outcome", string(line))
	for _, p := range append(o.Paths, o.Detail) {
		for _, c := range []byte(p) {
			if c < ' ' || c == 0x7f {
				l.t.Errorf("an outcome shows a raw control byte: %q", p)
			}
		}
	}
}

func (l *lab) noSecret(where, text string) {
	l.t.Helper()
	l.noCredential(where, text)
	if strings.Contains(text, "SECRETMARK") || strings.Contains(text, "NAMEMARK") {
		l.t.Errorf("%s holds a scanner finding", where)
	}
}

func (l *lab) noCredential(where, text string) {
	l.t.Helper()
	for _, s := range []string{theToken, "do not show this answer", "PRIVATE KEY-----", "eyJhbGci", base64.StdEncoding.EncodeToString([]byte("x-access-token:"))} {
		if strings.Contains(text, s) {
			l.t.Errorf("%s holds a secret", where)
		}
	}
}

// inWork returns the names in the folder of the work folders.
func (l *lab) inWork() []string {
	l.t.Helper()
	entries, err := os.ReadDir(filepath.Join(l.s.Journal, worksName))
	if err != nil && !os.IsNotExist(err) {
		l.t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// noTraces looks at what a run leaves behind: no work folder of its own, no object
// or ref in the mirror that was not collected, and no secret in the journal.
func (l *lab) noTraces() {
	l.t.Helper()
	if left := l.inWork(); !slices.Equal(left, l.left) {
		l.t.Errorf("beside the journal is left %q, want %q", left, l.left)
	}
	if refs := l.gitIn(l.s.Mirror, "for-each-ref", "--format=%(refname)"); strings.Contains(refs, "refs/far") || strings.Contains(refs, "refs/have") {
		l.t.Errorf("the mirror was written: %s", refs)
	}
	l.noSecret("the journal", l.read(filepath.Join(l.s.Journal, journalName)))
	if l.results != "" {
		l.checkTree(l.results)
	}
}

func (l *lab) checkTree(dir string) {
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			l.noCredential("a file", l.read(path))
		}
		return err
	})
	if err != nil && !os.IsNotExist(err) {
		l.t.Fatal(err)
	}
}

// fakeGitHub answers for the runs of the repository.
type fakeGitHub struct {
	failRevoke bool
	l          *lab
	transport  *http.Transport
	mu         sync.Mutex
	runs       []*fakeRun
	next       int64
	starts     int
	// unlisted, when set, keeps a run out of the listing by branch or by commit.
	unlisted func(byCommit bool, id int64) bool
	// onStart, when set, answers a start in place of the usual way.
	onStart func(w http.ResponseWriter, r *http.Request, ref string)
	// onAny, when set and true, has answered any request.
	onAny func(w http.ResponseWriter, r *http.Request) bool
	// hidden runs are not listed yet.
	hidden          bool
	asked           []string
	issued, revoked []string
	runToken        string
	onIssue         func(http.ResponseWriter, string)
}

type fakeRun struct {
	ghRun
	attempts []fakeAttempt
}

type fakeAttempt struct {
	status, conclusion string
	jobs               []ghJob
}

func newFakeGitHub(l *lab) *fakeGitHub {
	g := &fakeGitHub{l: l, next: 1000}
	server := httptest.NewTestServer(l.t, http.HandlerFunc(g.serve))
	g.transport = server.Client().Transport.(*http.Transport)
	// The in-memory transport accepts any hostname by default.
	g.transport.TLSClientConfig.ServerName = "example.com"
	g.transport.TLSClientConfig.InsecureSkipVerify = false
	return g
}

// add makes a run that is at work.
func (g *fakeGitHub) add(event, branch, commit string) *fakeRun {
	g.next++
	r := &fakeRun{ghRun: ghRun{ID: g.next, HeadBranch: branch, HeadSHA: commit, Event: event, Path: ".github/workflows/ci.yml"},
		attempts: []fakeAttempt{{status: "in_progress"}}}
	g.runs = append(g.runs, r)
	return r
}

var nextJob atomic.Int64

func job(name, conclusion string, steps ...string) ghJob {
	j := ghJob{ID: nextJob.Add(1), Name: name, Status: "completed", Conclusion: conclusion, Steps: []ghStep{}}
	for _, s := range steps {
		j.Steps = append(j.Steps, ghStep{s})
	}
	return j
}

// end ends the newest attempt of the newest run in one of the usual ways.
func (g *fakeGitHub) end(how string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	r := g.runs[len(g.runs)-1]
	a := &r.attempts[len(r.attempts)-1]
	a.status = "completed"
	switch how {
	case "success":
		a.conclusion, a.jobs = "success", []ghJob{job("suite", "success", "success"), job("tags", "success", "success")}
	case "failure":
		a.conclusion, a.jobs = "failure", []ghJob{job("suite", "failure", "success", "failure"), job("tags", "success", "success")}
	case "lost":
		a.conclusion, a.jobs = "failure", []ghJob{job("suite", "failure", "success", ""), job("tags", "success", "success")}
	default:
		a.conclusion, a.jobs = how, []ghJob{job("suite", how), job("tags", "success", "success")}
	}
}

func (g *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked = append(g.asked, r.Method+" "+r.URL.Path)
	if g.installation(w, r) {
		return
	}
	if g.runToken == "" || r.Header.Get("Authorization") != "Bearer "+g.runToken {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if g.onAny != nil && g.onAny(w, r) {
		return
	}
	path, ok := strings.CutPrefix(r.URL.Path, "/repos/example/demo/actions")
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	seen := func(r *fakeRun, n int) ghRun {
		a := r.attempts[n-1]
		run := r.ghRun
		run.Attempt, run.Status, run.Conclusion = n, a.status, a.conclusion
		return run
	}
	part := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case r.Method == http.MethodPost && path == "/workflows/ci.yml/dispatches":
		var body struct{ Ref string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.starts++
		if g.onStart != nil {
			g.onStart(w, r, body.Ref)
			return
		}
		g.add(eventStart, body.Ref, g.l.farHead(body.Ref))
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && path == "/workflows/ci.yml/runs":
		q, list := r.URL.Query(), []ghRun{}
		for _, run := range slices.Backward(g.runs) {
			if !g.hidden && (g.unlisted == nil || !g.unlisted(q.Get("branch") == "", run.ID)) && (q.Get("event") == "" || run.Event == q.Get("event")) && (q.Get("branch") == "" || run.HeadBranch == q.Get("branch")) && (q.Get("head_sha") == "" || run.HeadSHA == q.Get("head_sha")) {
				list = append(list, seen(run, len(run.attempts)))
			}
		}
		answer(map[string]any{"total_count": len(list), "workflow_runs": list})
	case r.Method == http.MethodGet && len(part) >= 2 && part[0] == "runs":
		id, _ := strconv.ParseInt(part[1], 10, 64)
		i := slices.IndexFunc(g.runs, func(r *fakeRun) bool { return r.ID == id })
		if i < 0 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		run, n := g.runs[i], len(g.runs[i].attempts)
		if len(part) >= 4 {
			n, _ = strconv.Atoi(part[3])
		}
		if len(part) == 5 {
			// Two jobs on a page, to see that every page is read.
			jobs, page := run.attempts[n-1].jobs, 1
			page, _ = strconv.Atoi(r.URL.Query().Get("page"))
			lo, hi := min(2*(page-1), len(jobs)), min(2*page, len(jobs))
			answer(map[string]any{"total_count": len(jobs), "jobs": append([]ghJob{}, jobs[lo:hi]...)})
			return
		}
		answer(seen(run, n))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func isStopped(err error) bool { return err != nil && !errors.Is(err, context.Canceled) }
