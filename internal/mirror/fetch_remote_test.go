package mirror

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/exchange/sandboxplan/plantest"
)

// remoteEnv is a mirror whose lead's clone is not at [LeadTree] at all: the
// fetch reaches the lead's repository through a launcher, as a remote fetch
// does. The launcher is a script in a folder of its own that ignores the path
// git appends and starts git-upload-pack on a repository elsewhere. The
// measure is a script that prints a number. Each script leaves a marker file
// in the launcher's folder when it runs. The plan's repository path does not
// exist on the host. Nothing here starts a namespace.
type remoteEnv struct {
	g       gitenv.Git
	m       *Mirror
	state   string
	tree    string     // LeadTree(state, "coder"): absent
	src     *leadClone // the lead's repository, elsewhere
	dir     string     // the launcher's folder
	planner *plantest.Fake
}

func newRemoteEnv(t *testing.T) *remoteEnv {
	t.Helper()
	g, m := newMirror(t)
	state := stateOf(m)
	tree, err := LeadTree(state, "coder")
	if err != nil {
		t.Fatal(err)
	}
	gup, err := plantest.GitUploadPack()
	if err != nil {
		t.Fatalf("these tests need git-upload-pack: %v", err)
	}
	e := &remoteEnv{
		g: g, m: m, state: state, tree: tree,
		src: newLeadClone(t, g, t.TempDir(), "coder"),
		dir: t.TempDir(),
	}
	launcher := e.script(t, "launcher", "exec '"+gup[0]+"' '"+e.src.tree+"'")
	e.planner = &plantest.Fake{
		UploadPack: []string{launcher},
		Repository: filepath.Join(t.TempDir(), "absent", "work"),
	}
	e.measure(t, "echo 1000")
	if _, err := os.Lstat(filepath.Join(state, "leads")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the state root has a leads folder (%v): the case proves nothing", err)
	}
	return e
}

// script writes an executable script named name in the launcher's folder
// that leaves the marker name+".ran" and then runs body. It returns its path.
func (e *remoteEnv) script(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(e.dir, name)
	text := "#!/bin/sh\n: > '" + p + ".ran'\n" + body + "\n"
	if err := os.WriteFile(p, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

// measure makes the plan's measure command a script with body.
func (e *remoteEnv) measure(t *testing.T, body string) {
	t.Helper()
	e.planner.Measure = sandboxplan.Command{
		Argv: []string{e.script(t, "measure", body)},
		Env:  []string{"PATH=/usr/bin:/bin"},
	}
}

// ran reports whether the script name ran, and removes its marker.
func (e *remoteEnv) ran(name string) bool {
	p := filepath.Join(e.dir, name+".ran")
	_, err := os.Lstat(p)
	os.Remove(p)
	return err == nil
}

func (e *remoteEnv) req(s Screen) FetchRequest {
	return FetchRequest{StateRoot: e.state, Role: "coder", Project: "proj", Planner: e.planner, Remote: true, Screen: s}
}

func (e *remoteEnv) state0(t *testing.T) mirrorState {
	t.Helper()
	return mirrorState{refs: mirrorRefs(t, e.m), objects: objectCount(t, e.g, e.m)}
}

func (e *remoteEnv) unchanged(t *testing.T, was mirrorState) {
	t.Helper()
	if got := e.state0(t); !reflect.DeepEqual(got, was) {
		t.Errorf("the mirror changed:\nbefore %+v\nafter  %+v", was, got)
	}
	noLeftovers(t, e.m)
}

// screenCall is what one call of a recording screen got. newCommits is
// git rev-list of the tips, not of known, in the staging repository, run
// while the staging repository still exists.
type screenCall struct {
	git        gitenv.Git
	gitDir     string
	refNames   []string
	tips       []string
	known      []string
	newCommits []string
	staged     bool // the first tip is in the staging repository's own store
}

// recorder is a screen that records its calls and returns err.
type recorder struct {
	t     *testing.T
	calls []screenCall
	err   error
}

func (r *recorder) Check(ctx context.Context, git gitenv.Git, gitDir string, refNames, tips, known []string) error {
	c := screenCall{
		git: git, gitDir: gitDir,
		refNames: slices.Clone(refNames), tips: slices.Clone(tips), known: slices.Clone(known),
	}
	if len(tips) > 0 {
		args := append([]string{"rev-list", "--end-of-options"}, tips...)
		for _, id := range known {
			args = append(args, "^"+id)
		}
		if out := mirrorGit(r.t, git, gitDir, nil, args...); out != "" {
			c.newCommits = strings.Split(out, "\n")
		}
		// count and in-pack are the repository's own objects, not those
		// of its alternate.
		for _, line := range strings.Split(mirrorGit(r.t, git, gitDir, nil, "count-objects", "-v"), "\n") {
			if k, v, _ := strings.Cut(line, ": "); (k == "count" || k == "in-pack") && v != "0" {
				c.staged = true
			}
		}
	}
	r.calls = append(r.calls, c)
	return r.err
}

// sampleRefusal is the error of a screen that refuses.
type sampleRefusal struct{ why string }

func (e *sampleRefusal) Error() string { return "sample screen: " + e.why }

// TestRemoteFetchSkipsTheTreeWalk: with no clone at LeadTree, not even the
// folder leads, a remote fetch arrives, because it does not walk the clone.
// The same request as a local fetch is refused by that walk.
func TestRemoteFetchSkipsTheTreeWalk(t *testing.T) {
	e := newRemoteEnv(t)
	tip := e.src.git(t, "rev-parse", "refs/heads/main")
	scr := &recorder{t: t}
	rep, err := e.m.Fetch(context.Background(), e.req(scr))
	if err != nil {
		t.Fatalf("remote Fetch: %v", err)
	}
	want := []RefUpdate{{Ref: "refs/leads/coder/heads/main", New: tip}}
	if !reflect.DeepEqual(rep.Updates, want) {
		t.Errorf("updates = %+v, want %+v", rep.Updates, want)
	}
	if rep.Source != 1000 {
		t.Errorf("source = %d, want the measure's 1000", rep.Source)
	}
	if !e.ran("launcher") || !e.ran("measure") {
		t.Error("the launcher or the measure did not run")
	}
	if len(scr.calls) != 1 {
		t.Errorf("the screen was called %d times, want once", len(scr.calls))
	}
	noLeftovers(t, e.m)

	was := e.state0(t)
	local := e.req(scr)
	local.Remote = false
	_, err = e.m.Fetch(context.Background(), local)
	if !errors.Is(err, ErrHostileTree) {
		t.Fatalf("local Fetch = %v, want ErrHostileTree", err)
	}
	if e.ran("launcher") || e.ran("measure") {
		t.Error("a command started for the local fetch")
	}
	if len(scr.calls) != 1 {
		t.Errorf("the screen was called for the local fetch")
	}
	e.unchanged(t, was)
}

// TestRemoteFetchRefusesALocalPlan: a remote fetch whose plan names the
// clone's host path is refused before any command starts. The case of the
// repository path also shows where the check stands: the path is the clone's
// and missing, which the check of the repository path would refuse as a
// hostile tree.
func TestRemoteFetchRefusesALocalPlan(t *testing.T) {
	cases := []struct {
		name, part string
		set        func(e *remoteEnv)
	}{
		{"in the upload-pack argv", "upload-pack", func(e *remoteEnv) {
			e.planner.UploadPack = append(e.planner.UploadPack, e.tree)
		}},
		{"in the measure argv", "measure", func(e *remoteEnv) {
			e.planner.Measure.Argv = append(e.planner.Measure.Argv, e.tree)
		}},
		{"as the repository", "repository", func(e *remoteEnv) {
			e.planner.Repository = e.tree
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRemoteEnv(t)
			tc.set(e)
			was := e.state0(t)
			scr := &recorder{t: t}
			_, err := e.m.Fetch(context.Background(), e.req(scr))
			if !errors.Is(err, ErrRemotePlan) {
				t.Fatalf("Fetch = %v, want ErrRemotePlan", err)
			}
			if errors.Is(err, ErrHostileTree) || errors.Is(err, ErrRepositoryPath) {
				t.Errorf("the refusal is another one too: %v", err)
			}
			if !strings.Contains(err.Error(), tc.part) {
				t.Errorf("the message does not say which part of the plan: %v", err)
			}
			if strings.Contains(err.Error(), e.tree) {
				t.Errorf("the message holds the path: %v", err)
			}
			if e.ran("launcher") || e.ran("measure") {
				t.Error("a script of the plan started")
			}
			if len(scr.calls) != 0 {
				t.Error("the screen was called")
			}
			e.unchanged(t, was)
		})
	}
}

// TestRemoteFetchNeedsAScreen: a remote request without a screen fails before
// the lock is taken: it is not ErrBusy while another holds the lock, and with
// the lock free it makes no lock file. The mirror's folder is as it was.
func TestRemoteFetchNeedsAScreen(t *testing.T) {
	e := newRemoteEnv(t)
	mirrors := filepath.Dir(e.m.Path())
	before := listing(t, mirrors)
	if slices.ContainsFunc(before, func(s string) bool { return strings.HasPrefix(s, "proj.git.lock ") }) {
		t.Fatal("the mirror has a lock file before any fetch: the case proves nothing")
	}
	_, err := e.m.Fetch(context.Background(), e.req(nil))
	if err == nil || !strings.Contains(err.Error(), "needs a screen") {
		t.Fatalf("Fetch = %v, want the error that a remote fetch needs a screen", err)
	}
	if errors.Is(err, ErrRefused) || errors.Is(err, ErrBusy) {
		t.Errorf("the error is a refusal or busy: %v", err)
	}
	if got := listing(t, mirrors); !reflect.DeepEqual(got, before) {
		t.Errorf("the mirrors folder changed:\nbefore %q\nafter  %q", before, got)
	}

	release, err := lockFile(e.m.lockPath())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, err = e.m.Fetch(context.Background(), e.req(nil))
	if err == nil || !strings.Contains(err.Error(), "needs a screen") || errors.Is(err, ErrBusy) {
		t.Errorf("Fetch with the lock held = %v, want the error that a remote fetch needs a screen", err)
	}
	if e.ran("launcher") || e.ran("measure") {
		t.Error("a script of the plan started")
	}
}

// listing returns every entry under dir as "path mode size modtime" lines.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out = append(out, rel+" "+fi.Mode().String()+" "+strconv.FormatInt(fi.Size(), 10)+" "+fi.ModTime().Format(time.RFC3339Nano))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRemoteFetchMeasureStillRuns: the measure of a remote fetch is not
// optional. A measure over MaxSource stops the fetch before the launcher of
// the upload-pack starts.
func TestRemoteFetchMeasureStillRuns(t *testing.T) {
	e := newRemoteEnv(t)
	e.measure(t, "echo 5001")
	was := e.state0(t)
	req := e.req(&recorder{t: t})
	req.Limits.MaxSource = 5000
	_, err := e.m.Fetch(context.Background(), req)
	var le *LimitError
	if !errors.As(err, &le) || le.What != "source" || le.Got != 5001 || le.Max != 5000 {
		t.Fatalf("Fetch = %v, want the source limit", err)
	}
	if !e.ran("measure") {
		t.Error("the measure did not run")
	}
	if e.ran("launcher") {
		t.Error("the launcher of the upload-pack started")
	}
	e.unchanged(t, was)
}

// TestRemoteFetchMeasureKeepsTheLauncherWords: the measure is the first
// command that reaches the serving side, and the start of its error stream is
// in the fetch's error. It is the only way by which a refusal code of the
// serving side reaches the operator, and this test pins it.
func TestRemoteFetchMeasureKeepsTheLauncherWords(t *testing.T) {
	e := newRemoteEnv(t)
	words := "sample-launcher: refused: view"
	e.measure(t, "echo '"+words+"' >&2; exit 1")
	was := e.state0(t)
	_, err := e.m.Fetch(context.Background(), e.req(&recorder{t: t}))
	if err == nil || !strings.Contains(err.Error(), words) {
		t.Fatalf("Fetch = %v, want an error that holds %q", err, words)
	}
	if e.ran("launcher") {
		t.Error("the launcher of the upload-pack started")
	}
	e.unchanged(t, was)
}

// TestRemoteFetchScreenRefusal: a screen that refuses refuses the fetch with
// ErrRefused, its own error still found; the staging repository is gone and
// the mirror's refs and objects are those from before.
func TestRemoteFetchScreenRefusal(t *testing.T) {
	e := newRemoteEnv(t)
	ctx := context.Background()
	if _, err := e.m.Fetch(ctx, e.req(&recorder{t: t})); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	tip := e.src.commit(t, "two.txt", "two\n", "two")
	was := e.state0(t)
	scr := &recorder{t: t, err: &sampleRefusal{why: "exchange-sample-marker"}}
	_, err := e.m.Fetch(ctx, e.req(scr))
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Fetch = %v, want ErrRefused", err)
	}
	var sr *sampleRefusal
	if !errors.As(err, &sr) || sr.why != "exchange-sample-marker" {
		t.Errorf("errors.As does not find the screen's error in %v", err)
	}
	if len(scr.calls) != 1 {
		t.Fatalf("the screen was called %d times, want once", len(scr.calls))
	}
	if !scr.calls[0].staged {
		t.Error("the staging repository held nothing of its own when the screen ran: the case proves nothing")
	}
	if _, serr := os.Lstat(scr.calls[0].gitDir); !errors.Is(serr, fs.ErrNotExist) {
		t.Errorf("the staging repository is still there: %v", serr)
	}
	if hasObject(t, e.g, e.m.Path(), tip) {
		t.Error("the refused commit is in the mirror")
	}
	e.unchanged(t, was)
}

// blocker is a screen that runs during, when it is set, waits for the end of
// ctx and returns ctx's error as soon as it ends. It notes that it was called
// and whether ctx had a deadline.
type blocker struct {
	during      func()
	called      bool
	hasDeadline bool
}

func (b *blocker) Check(ctx context.Context, _ gitenv.Git, _ string, _, _, _ []string) error {
	b.called = true
	_, b.hasDeadline = ctx.Deadline()
	if b.during != nil {
		b.during()
	}
	<-ctx.Done()
	return ctx.Err()
}

// screenTimeLimit is the fetch's time limit in the subtest "the time limit"
// of TestRemoteFetchScreenContextEnds. The steps before the screen take a
// fraction of a second on an idle machine; the limit leaves them a wide
// margin under load. The package has no seam through which a test can end
// the fetch's own deadline early, so the subtest waits out the whole limit.
const screenTimeLimit = 30 * time.Second

// TestRemoteFetchScreenContextEnds: a screen whose context ends ends the
// fetch as the other runs of step 7 do, and not as a refusal: past the
// fetch's time limit with ErrFetchTimeout, and when the caller cancels with
// the screen's error. The screen runs under the mirror's lock: a second fetch
// while it runs is ErrBusy. The mirror is as it was.
func TestRemoteFetchScreenContextEnds(t *testing.T) {
	t.Run("the time limit", func(t *testing.T) {
		e := newRemoteEnv(t)
		was := e.state0(t)
		b := &blocker{}
		req := e.req(b)
		req.Limits.Timeout = screenTimeLimit
		start := time.Now()
		_, err := e.m.Fetch(context.Background(), req)
		took := time.Since(start)
		if !b.called {
			t.Fatalf("the fetch did not reach the screen within %v (%v): the case proves nothing", screenTimeLimit, err)
		}
		if !b.hasDeadline {
			t.Error("the screen's context had no deadline")
		}
		if !errors.Is(err, ErrFetchTimeout) || errors.Is(err, ErrRefused) {
			t.Errorf("Fetch = %v, want ErrFetchTimeout and no refusal", err)
		}
		if took < screenTimeLimit {
			t.Errorf("the fetch ended after %v, before its time limit of %v", took, screenTimeLimit)
		}
		e.unchanged(t, was)
	})
	t.Run("the caller cancels", func(t *testing.T) {
		e := newRemoteEnv(t)
		was := e.state0(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var busy error
		b := &blocker{during: func() {
			_, busy = e.m.Fetch(context.Background(), e.req(&recorder{t: t}))
			cancel()
		}}
		_, err := e.m.Fetch(ctx, e.req(b))
		if !b.called {
			t.Fatalf("the fetch did not reach the screen (%v)", err)
		}
		if !errors.Is(busy, ErrBusy) {
			t.Errorf("a fetch while the screen runs = %v, want ErrBusy", busy)
		}
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrRefused) || errors.Is(err, ErrFetchTimeout) {
			t.Errorf("Fetch = %v, want the cancel and no refusal", err)
		}
		e.unchanged(t, was)
	})
}

// TestRemoteFetchScreenSeesNewCommits: the screen gets the mirror's git, the
// staging repository, the arrived ref names, their tips and the ids that the
// mirror held before, in all namespaces. A second fetch with one more commit
// has the first tip among the known ids, so only the new commit is new.
func TestRemoteFetchScreenSeesNewCommits(t *testing.T) {
	e := newRemoteEnv(t)
	ctx := context.Background()
	first := e.src.git(t, "rev-parse", "refs/heads/main")
	// Refs of the mirror outside the lead's namespace: an upstream branch,
	// an upstream tag, and another lead's branch at the upstream commit. The
	// source's commit is the lead's first (the fixture's dates are fixed), so
	// the upstream's is replaced by a root commit of its own, which does not
	// reach the lead's.
	up := newSource(t, e.g)
	fixtureGit(t, e.g, up.dir, "commit", "--quiet", "--no-gpg-sign", "--amend", "-m", "upstream")
	fixtureGit(t, e.g, up.dir, "tag", "--no-sign", "-a", "-m", "upstream tag", "v2")
	upMain := fixtureGit(t, e.g, up.dir, "rev-parse", "HEAD")
	upTag := fixtureGit(t, e.g, up.dir, "rev-parse", "refs/tags/v2")
	if upMain == first {
		t.Fatal("the upstream commit is the lead's: the case proves nothing")
	}
	mirrorGit(t, e.g, e.m.Path(), []string{"file"}, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", up.dir,
		"+refs/heads/main:refs/heads/main", "+refs/tags/v2:refs/tags/v2")
	mirrorGit(t, e.g, e.m.Path(), nil, "update-ref", "refs/leads/other/heads/develop", upMain)

	scr := &recorder{t: t}
	if _, err := e.m.Fetch(ctx, e.req(scr)); err != nil {
		t.Fatalf("first Fetch: %v", err)
	}
	e.src.git(t, "branch", "side")
	second := e.src.commit(t, "two.txt", "two\n", "two")
	knownBefore := knownIDs(t, e.m)
	if !slices.Contains(knownBefore, first) || !slices.Contains(knownBefore, upTag) {
		t.Fatalf("the mirror's ids %v lack the first tip or the upstream tag", knownBefore)
	}
	if _, err := e.m.Fetch(ctx, e.req(scr)); err != nil {
		t.Fatalf("second Fetch: %v", err)
	}
	if len(scr.calls) != 2 {
		t.Fatalf("the screen was called %d times, want twice", len(scr.calls))
	}
	want := []screenCall{
		{
			refNames:   []string{"refs/leads/coder/heads/main"},
			tips:       []string{first},
			known:      sorted(upMain, upTag),
			newCommits: []string{first},
		},
		{
			refNames:   []string{"refs/leads/coder/heads/main", "refs/leads/coder/heads/side"},
			tips:       []string{second, first},
			known:      knownBefore,
			newCommits: []string{second},
		},
	}
	for i, c := range scr.calls {
		if c.git != e.m.Git() {
			t.Errorf("call %d: the screen got another git than the mirror's", i)
		}
		if filepath.Dir(c.gitDir) != filepath.Dir(e.m.Path()) || c.gitDir == e.m.Path() || !strings.Contains(filepath.Base(c.gitDir), stagingInfix) {
			t.Errorf("call %d: the screen got %q, not a staging repository beside the mirror", i, c.gitDir)
		}
		if _, err := os.Lstat(c.gitDir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("call %d: the staging repository is still there: %v", i, err)
		}
		if !c.staged {
			t.Errorf("call %d: the staging repository held nothing of its own", i)
		}
		w := want[i]
		if !reflect.DeepEqual(c.refNames, w.refNames) || !reflect.DeepEqual(c.tips, w.tips) ||
			!reflect.DeepEqual(c.known, w.known) || !reflect.DeepEqual(c.newCommits, w.newCommits) {
			t.Errorf("call %d got names %q, tips %q, known %q, new %q\nwant names %q, tips %q, known %q, new %q",
				i, c.refNames, c.tips, c.known, c.newCommits, w.refNames, w.tips, w.known, w.newCommits)
		}
	}
}

// knownIDs returns the ids of every ref of the mirror, sorted, without
// repeats.
func knownIDs(t *testing.T, m *Mirror) []string {
	t.Helper()
	var ids []string
	for _, line := range mirrorRefs(t, m) {
		ids = append(ids, strings.Fields(line)[1])
	}
	return sorted(ids...)
}

func sorted(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

// TestLocalFetchUnchangedByScreen: a local request with no screen gives the
// report and the refs that it gave before there were screens; the same
// request with a screen gives the same, and the screen is called once. The
// fixture's dates are fixed, so two clones made the same way have the same
// commits.
func TestLocalFetchUnchangedByScreen(t *testing.T) {
	run := func(s Screen) (*fetchEnv, FetchReport) {
		e := newFetchEnv(t)
		e.lead.git(t, "checkout", "--quiet", "-b", "feature/x")
		e.lead.commit(t, "x.txt", "x\n", "x")
		req := e.req()
		req.Screen = s
		rep, err := e.m.Fetch(context.Background(), req)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		noLeftovers(t, e.m)
		return e, rep
	}
	plain, prep := run(nil)
	main := plain.lead.git(t, "rev-parse", "refs/heads/main")
	tip := plain.lead.git(t, "rev-parse", "refs/heads/feature/x")
	want := []RefUpdate{
		{Ref: "refs/leads/coder/heads/feature/x", New: tip},
		{Ref: "refs/leads/coder/heads/main", New: main},
	}
	if !reflect.DeepEqual(prep.Updates, want) || prep.Source != 1000 || len(prep.OutsideChanged) != 0 {
		t.Errorf("report without a screen = %+v, want updates %+v and source 1000", prep, want)
	}

	scr := &recorder{t: t}
	screened, srep := run(scr)
	if len(scr.calls) != 1 {
		t.Fatalf("the screen was called %d times, want once", len(scr.calls))
	}
	if !reflect.DeepEqual(srep.Updates, prep.Updates) || srep.Source != prep.Source || !reflect.DeepEqual(srep.OutsideChanged, prep.OutsideChanged) {
		t.Errorf("report with a screen = %+v, without = %+v", srep, prep)
	}
	if a, b := mirrorRefs(t, plain.m), mirrorRefs(t, screened.m); !reflect.DeepEqual(a, b) {
		t.Errorf("refs with a screen = %q, without = %q", b, a)
	}
	c := scr.calls[0]
	if !reflect.DeepEqual(c.tips, []string{tip, main}) || len(c.known) != 0 {
		t.Errorf("the screen got tips %q and known %q", c.tips, c.known)
	}
}
