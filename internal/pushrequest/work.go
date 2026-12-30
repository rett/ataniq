package pushrequest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"ataniq/internal/exchange/boundedexec"
	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/intake"
	"ataniq/internal/mirror"
)

// Bounds of one git run and of what is read from it.
const (
	gitTimeout  = 5 * time.Minute
	smallOutput = 16 << 10
	maxStderr   = 64 << 10
	maxListing  = 64 << 20
	// maxCommits is the most new commits of one push, and maxCommitBytes the
	// most bytes of their objects together.
	maxCommits     = 5000
	maxCommitBytes = 48 << 20
	// maxMaterial is the most bytes that a scanner is given.
	maxMaterial = 256 << 20
)

// Modes of a tree entry, as git writes them.
const (
	modeFile = "100644"
	modeExec = "100755"
	modeTree = "040000"
)

// work is a repository without a work tree of its own in a new work folder. It borrows
// the objects of the mirror and holds what is fetched from GitHub, so that the
// mirror is only read. All commands but the reading of the mirror's refs run
// here, where no configuration, hook, graft or replacement of anybody is.
type work struct {
	git    gitenv.Git
	dir    string
	gitDir string
	// unlock gives back the lock of dir.
	unlock func()
}

// newWork makes the repository in a new work folder of the journal folder.
func newWork(ctx context.Context, git gitenv.Git, journal, mirrorPath string) (*work, error) {
	dir, unlock, err := makeWorkDir(journal)
	if err != nil {
		return nil, err
	}
	w := &work{git: git, dir: dir, gitDir: filepath.Join(dir, "work.git"), unlock: unlock}
	fail := func(err error) (*work, error) {
		w.remove()
		return nil, err
	}
	if err := os.Mkdir(w.gitDir, 0o700); err != nil {
		return fail(err)
	}
	c := gitenv.Cmd{Dir: w.gitDir, Args: []string{"init", "--bare", "--quiet", "--template=", "--object-format=sha1"}}
	argv, err := git.Argv(c)
	if err != nil {
		return fail(err)
	}
	if _, err := boundedexec.Run(ctx, boundedexec.Cmd{Argv: argv, Env: git.Env(c), Dir: w.gitDir,
		Timeout: gitTimeout, MaxStdout: smallOutput, MaxStderr: maxStderr}); err != nil {
		return fail(gitFailed("init", err))
	}
	// An authenticated push refuses a config file. Without one git takes the
	// folder that it runs in, dir, for a work tree and reads attributes there.
	// So no file whose name a lead chose may ever stand in dir.
	if err := os.Remove(filepath.Join(w.gitDir, "config")); err != nil {
		return fail(err)
	}
	info := filepath.Join(w.gitDir, "objects", "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return fail(err)
	}
	if err := os.WriteFile(filepath.Join(info, "alternates"), []byte(filepath.Join(mirrorPath, "objects")+"\n"), 0o600); err != nil {
		return fail(err)
	}
	return w, nil
}

// remove removes the folder. What cannot be removed is left for removeLeft.
func (w *work) remove() {
	_ = os.RemoveAll(w.dir)
	w.unlock()
}

// gitError is the error of a git run. It says which command and how it ended,
// and nothing that git wrote, because git repeats names that a lead chose.
type gitError struct {
	sub  string
	exit int // -1 when git did not end by itself
	why  error
}

func (e *gitError) Error() string {
	if e.why != nil {
		return fmt.Sprintf("git %s: %v", e.sub, e.why)
	}
	return fmt.Sprintf("git %s ended with status %d", e.sub, e.exit)
}

func (e *gitError) Unwrap() error { return e.why }

func gitFailed(sub string, err error) error {
	var ee *boundedexec.ExitError
	if errors.As(err, &ee) {
		return &gitError{sub: sub, exit: ee.Exit}
	}
	return &gitError{sub: sub, exit: -1, why: err}
}

// exitOf returns the status of a git run that ended by itself with one.
func exitOf(err error) (int, bool) {
	var ge *gitError
	if errors.As(err, &ge) && ge.why == nil && ge.exit >= 0 {
		return ge.exit, true
	}
	return 0, false
}

// run runs one git command on the work repository.
func (w *work) run(ctx context.Context, stdin io.Reader, max int64, sink io.Writer, args ...string) ([]byte, error) {
	c := gitenv.Cmd{GitDir: w.gitDir, Args: args}
	argv, err := w.git.Argv(c)
	if err != nil {
		return nil, err
	}
	return w.start(ctx, args[0], argv, w.git.Env(c), stdin, max, sink)
}

// remote runs one command that talks to GitHub.
func (w *work) remote(ctx context.Context, sub string, r gitenv.Remote, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	return w.start(ctx, sub, r.Argv, r.Env, nil, smallOutput, nil)
}

func (w *work) start(ctx context.Context, sub string, argv, env []string, stdin io.Reader, max int64, sink io.Writer) ([]byte, error) {
	res, err := boundedexec.Run(ctx, boundedexec.Cmd{Argv: argv, Env: env, Dir: w.dir, Stdin: stdin, Stdout: sink,
		Timeout: gitTimeout, MaxStdout: max, MaxStderr: maxStderr})
	if err != nil {
		return nil, gitFailed(sub, err)
	}
	return res.Stdout, nil
}

// contains reports whether the commit id contains the commit part: part is id
// or one of its ancestors. Both must be commits of the repository.
func (w *work) contains(ctx context.Context, id, part string) (bool, error) {
	_, err := w.run(ctx, nil, smallOutput, nil, "merge-base", "--is-ancestor", "--end-of-options", part, id)
	if exit, ok := exitOf(err); ok && exit == 1 {
		return false, nil
	}
	return err == nil, err
}

// objects returns the type and the size of each id, "missing" for one that
// the repository does not have.
func (w *work) objects(ctx context.Context, ids []string) ([]object, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out, err := w.run(ctx, strings.NewReader(strings.Join(ids, "\n")+"\n"), max(int64(len(ids))*128, smallOutput), nil,
		"cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != len(ids) {
		return nil, errOutput
	}
	objs := make([]object, len(ids))
	for i, line := range lines {
		f := strings.Split(line, " ")
		if f[0] != ids[i] {
			return nil, errOutput
		}
		if len(f) == 2 && f[1] == "missing" {
			objs[i].kind = f[1]
			continue
		}
		if len(f) != 3 {
			return nil, errOutput
		}
		size, err := strconv.ParseInt(f[2], 10, 64)
		if err != nil || size < 0 {
			return nil, errOutput
		}
		objs[i] = object{kind: f[1], size: size}
	}
	return objs, nil
}

type object struct {
	kind string
	size int64
}

// errOutput means that git printed what it never prints.
var errOutput = errors.New("unexpected output of git")

// isCommit reports whether the repository has the commit id.
func (w *work) isCommit(ctx context.Context, id string) (bool, error) {
	o, err := w.objects(ctx, []string{id})
	return err == nil && o[0].kind == "commit", err
}

// read returns the content of one object whose type and size are known.
func (w *work) read(ctx context.Context, id string, o object) ([]byte, error) {
	out, err := w.run(ctx, strings.NewReader(id+"\n"), o.size+256, nil, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	body, ok := bytes.CutPrefix(out, fmt.Appendf(nil, "%s %s %d\n", id, o.kind, o.size))
	if !ok || int64(len(body)) != o.size+1 {
		return nil, errOutput
	}
	return body[:o.size], nil
}

// commit reads and parses one commit.
func (w *work) commit(ctx context.Context, id string) (intake.Commit, error) {
	o, err := w.objects(ctx, []string{id})
	if err != nil {
		return intake.Commit{}, err
	}
	if o[0].kind != "commit" || o[0].size > maxCommitBytes {
		return intake.Commit{}, errOutput
	}
	raw, err := w.read(ctx, id, o[0])
	if err != nil {
		return intake.Commit{}, err
	}
	return intake.ParseCommit(id, raw)
}

// treeEntry is one line of git ls-tree.
type treeEntry struct{ mode, kind, id, path string }

// errPathTwice is the error of a tree in which one path stands twice. git makes
// no such tree. A reader that keeps one entry for each path would judge one of
// the two while a checkout can give the other.
var errPathTwice = errors.New("a path stands twice in a tree")

// tree lists the tree of a commit, or a tree. With deep set it lists every
// file with its whole path, else the entries of the top only. Every path in the
// result is there once, or the error is errPathTwice.
func (w *work) tree(ctx context.Context, id string, deep bool, max int64) ([]treeEntry, error) {
	args := []string{"ls-tree", "-z"}
	if deep {
		// With the folders: two folders of one name need not share a file.
		args = append(args, "-rt")
	}
	out, err := w.run(ctx, nil, max, nil, append(args, "--end-of-options", id)...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	if out[len(out)-1] != 0 {
		return nil, errOutput
	}
	var entries []treeEntry
	seen := map[string]bool{}
	for _, line := range strings.Split(string(out[:len(out)-1]), "\x00") {
		head, path, ok := strings.Cut(line, "\t")
		f := strings.Split(head, " ")
		if !ok || len(f) != 3 || !gitenv.IsObjectID(f[2]) || path == "" {
			return nil, errOutput
		}
		if seen[path] {
			return nil, errPathTwice
		}
		seen[path] = true
		if deep && f[0] == modeTree {
			continue
		}
		entries = append(entries, treeEntry{mode: f[0], kind: f[1], id: f[2], path: path})
	}
	return entries, nil
}

// ids runs rev-list and returns the ids it prints.
func (w *work) ids(ctx context.Context, args ...string) ([]string, error) {
	out, err := w.run(ctx, nil, maxListing, nil, append([]string{"rev-list"}, args...)...)
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	ids := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if slices.ContainsFunc(ids, func(id string) bool { return !isCommitID(id) }) {
		return nil, errOutput
	}
	return ids, nil
}

// newCommits lists the commits of id that the commits of known do not hold,
// at most maxCommits of them.
func (w *work) newCommits(ctx context.Context, id string, known ...string) ([]string, error) {
	args := []string{fmt.Sprintf("--max-count=%d", maxCommits+1), "--end-of-options", id}
	for _, k := range known {
		args = append(args, "^"+k)
	}
	ids, err := w.ids(ctx, args...)
	if err == nil && len(ids) > maxCommits {
		return nil, refuse(ScanRefused, scanTooMuch)
	}
	return ids, err
}

// changedPaths lists every path that one of the commits changes against one
// of its parents, or against nothing for a first commit.
func (w *work) changedPaths(ctx context.Context, commits []string) ([]string, error) {
	if len(commits) == 0 {
		return nil, nil
	}
	out, err := w.run(ctx, strings.NewReader(strings.Join(commits, "\n")+"\n"), maxListing, nil,
		"diff-tree", "--stdin", "-r", "-m", "--root", "-z", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv",
		"--ignore-submodules=none", "--full-index")
	if err != nil {
		var ge *gitError
		if errors.As(err, &ge) && errors.Is(ge.why, boundedexec.ErrOutputLimit) {
			return nil, refuse(ScanRefused, scanTooMuch)
		}
		return nil, err
	}
	// Each entry is a field ":MODE MODE ID ID STATUS" and a field with the
	// path; the id of a commit may stand before the entries of the commit.
	seen := map[string]bool{}
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i < len(fields); i++ {
		if gitenv.IsObjectID(fields[i]) {
			continue
		}
		if len(fields[i]) == 0 || fields[i][0] != ':' || i+1 >= len(fields) {
			if len(out) == 0 {
				break
			}
			return nil, errOutput
		}
		i++
		seen[fields[i]] = true
	}
	paths := make([]string, 0, len(seen))
	for p := range seen {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	return paths, nil
}

// newBlobs lists the files that come with the commits of id that known does
// not hold.
func (w *work) newBlobs(ctx context.Context, id string, known ...string) ([]string, error) {
	args := []string{"rev-list", "--objects", "--end-of-options", id}
	for _, k := range known {
		args = append(args, "^"+k)
	}
	out, err := w.run(ctx, nil, maxListing, nil, args...)
	if err != nil {
		return nil, err
	}
	var ids []string
	for line := range strings.Lines(string(out)) {
		if len(line) < 41 || !isCommitID(line[:40]) || (line[40] != ' ' && line[40] != '\n') {
			return nil, errOutput
		}
		ids = append(ids, line[:40])
	}
	objs, err := w.objects(ctx, ids)
	if err != nil {
		return nil, err
	}
	var blobs []string
	for i, o := range objs {
		switch o.kind {
		case "blob":
			blobs = append(blobs, ids[i])
		case "commit", "tree":
		default:
			return nil, errOutput
		}
	}
	return blobs, nil
}

// leadRef returns the commit of a collected branch of the lead, or "".
func leadRef(ctx context.Context, m *mirror.Mirror, role, branch string) (string, error) {
	name, err := mirror.LeadRef(role, branch)
	if err != nil {
		return "", err
	}
	return resolve(ctx, m, name)
}

func resolve(ctx context.Context, m *mirror.Mirror, name string) (string, error) {
	ref, err := m.Resolve(ctx, name)
	if errors.Is(err, mirror.ErrNoRef) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if ref.Type != "commit" || !isCommitID(ref.ID) {
		return "", errors.New("a ref of the mirror is not a commit")
	}
	return ref.ID, nil
}
