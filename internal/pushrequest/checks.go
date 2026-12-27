package pushrequest

import (
	"context"
	"errors"
	"strings"

	"ataniq/internal/mirror"
)

// session is one start of the program on one request.
type session struct {
	p *Program
	w *work
	m *mirror.Mirror
	j *journal

	req Request
	// blob is the id of the request file.
	blob string
	// requests is the newest commit of the request branch.
	requests string
	// asked is the nonce in the name of the request file.
	asked string
	// known is the commit whose content the scan took as already public, or ""
	// when it scanned everything.
	known string
}

// readRequest is the first half of check a: the form of the newest commit of
// the request branch.
func (s *session) readRequest(ctx context.Context) error {
	tip, err := leadRef(ctx, s.m, s.p.s.Role, RequestsBranch)
	if err != nil {
		return err
	}
	if tip == "" {
		return errNoRequest
	}
	s.requests = tip
	// The listings are not deep, so an empty folder is seen too.
	top, err := s.smallTree(ctx, tip)
	if err != nil {
		return err
	}
	if len(top) != 1 || top[0].path != "r" || top[0].mode != modeTree {
		return refuse(Malformed, "tree")
	}
	files, err := s.smallTree(ctx, top[0].id)
	if err != nil {
		return err
	}
	nonce, file, text, err := requestFiles(files)
	if err != nil {
		return err
	}
	s.asked = nonce
	ids := []string{file.id}
	if text != nil {
		ids = append(ids, text.id)
	}
	objs, err := s.w.objects(ctx, ids)
	if err != nil {
		return err
	}
	if objs[0].kind != "blob" || objs[0].size > maxRequest || (text != nil && (objs[1].kind != "blob" || objs[1].size > maxReviewText)) {
		return refuse(Malformed, "too-long")
	}
	data, err := s.w.read(ctx, file.id, objs[0])
	if err != nil {
		return err
	}
	s.req, err = parseRequest(nonce, data)
	s.blob = file.id
	return err
}

// errNoRequest means that the request branch is not there.
var errNoRequest = errors.New("pushrequest: the lead has no request branch")

// requestFiles judges the listing of the folder r: exactly one file
// NONCE.json, and at most one other, NONCE.review.md, both plain files.
func requestFiles(entries []treeEntry) (nonce string, request, text *treeEntry, err error) {
	bad := refuse(Malformed, "tree")
	for i := range entries {
		e := &entries[i]
		n, isRequest := strings.CutSuffix(e.path, ".json")
		switch {
		case e.mode != modeFile:
			return "", nil, nil, bad
		case isRequest && request == nil:
			nonce, request = n, e
		case strings.HasSuffix(e.path, ".review.md") && text == nil:
			text = e
		default:
			return "", nil, nil, bad
		}
	}
	if request == nil || !nonceForm.MatchString(nonce) || (text != nil && text.path != nonce+".review.md") {
		return "", nil, nil, bad
	}
	return nonce, request, text, nil
}

// smallTree lists the top of a tree that has two short entries at most when it
// is well formed. A tree with more is malformed, whatever its size.
func (s *session) smallTree(ctx context.Context, id string) ([]treeEntry, error) {
	entries, err := s.w.tree(ctx, id, false, 4<<10)
	var ge *gitError
	if errors.Is(err, errPathTwice) || errors.As(err, &ge) && ge.exit < 0 && ctx.Err() == nil {
		return nil, refuse(Malformed, "tree")
	}
	return entries, err
}

// local makes the checks b to f, which need the mirror and nothing else.
func (s *session) local(ctx context.Context) error {
	r := s.req
	// b: the collected branch stands exactly at new.
	tip, err := leadRef(ctx, s.m, s.p.s.Role, r.collected())
	if err != nil {
		return err
	}
	if tip != r.New {
		return refuse(TipMoved, "collected")
	}
	// c: new holds nothing of the request branch. Its newest commit names new, so
	// new cannot hold that one unless SHA-1 is broken; an older one of it shows
	// by its path r/, which noRequestPath looks for below.
	in, err := s.w.contains(ctx, r.New, s.requests)
	if err != nil {
		return err
	}
	if in {
		return refuse(ShapeWrong, "request-branch")
	}
	// The commits that count as public: old, which GitHub must hold (check g),
	// or for a new branch develop as this machine knows it. That one is a guess,
	// which check h sets right.
	if r.Old != noneID {
		ok, err := s.w.isCommit(ctx, r.Old)
		if err != nil {
			return err
		}
		if !ok {
			return refuse(NotForward, "old-unknown")
		}
		s.known = r.Old
	} else if name, err := mirror.UpstreamRef(developBranch); err != nil {
		return err
	} else if s.known, err = resolve(ctx, s.m, name); err != nil {
		return err
	}
	if err := s.noRequestPath(ctx, s.knownList()...); err != nil {
		return err
	}
	// d: a step forward.
	if r.Old != noneID {
		ok, err := s.w.contains(ctx, r.New, r.Old)
		if err != nil {
			return err
		}
		if !ok {
			return refuse(NotForward, "old")
		}
	}
	// e: the scanners.
	if err := s.scan(ctx, r.Branch, r.New, s.knownList()...); err != nil {
		return err
	}
	// f: the shape of a merge into develop.
	if r.Kind == KindDevelop {
		return s.mergeShape(ctx)
	}
	return nil
}

func (s *session) knownList() []string {
	if s.known == "" {
		return nil
	}
	return []string{s.known}
}

// noRequestPath refuses a path r or r/ in the tree of new and in the change of
// any new commit.
func (s *session) noRequestPath(ctx context.Context, known ...string) error {
	top, err := s.w.tree(ctx, s.req.New, false, maxListing)
	if err != nil {
		return ofNew(err)
	}
	for _, e := range top {
		if e.path == "r" {
			return refuse(ShapeWrong, "request-path")
		}
	}
	commits, err := s.w.newCommits(ctx, s.req.New, known...)
	if err != nil {
		return err
	}
	paths, err := s.w.changedPaths(ctx, commits)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if p == "r" || strings.HasPrefix(p, "r/") {
			return refuse(ShapeWrong, "request-path")
		}
	}
	return nil
}

// ofNew turns the error of a listing of new into its refusal, if new is at
// fault.
func ofNew(err error) error {
	if errors.Is(err, errPathTwice) {
		return refuse(ShapeWrong, "path-twice")
	}
	return err
}

// mergeShape is check f.
func (s *session) mergeShape(ctx context.Context) error {
	r := s.req
	c, err := s.w.commit(ctx, r.New)
	if err != nil {
		return err
	}
	if len(c.Parents) != 2 || c.Parents[0] != r.Old || c.Parents[1] != r.Head {
		return refuse(ShapeWrong, "parents")
	}
	ok, err := s.w.contains(ctx, r.Head, r.Old)
	if err != nil {
		return err
	}
	if !ok {
		return refuse(ShapeWrong, "head-behind")
	}
	same, err := s.sameTree(ctx, r.New, r.Head)
	if err != nil {
		return err
	}
	if !same {
		return refuse(ShapeWrong, "tree")
	}
	for _, m := range r.Members {
		ok, err := s.w.isCommit(ctx, m)
		if err == nil && ok {
			ok, err = s.w.contains(ctx, r.Head, m)
		}
		if err != nil {
			return err
		}
		if !ok {
			return refuse(ShapeWrong, "member")
		}
	}
	return nil
}

// sameTree reports whether two commits hold the same files.
func (s *session) sameTree(ctx context.Context, a, b string) (bool, error) {
	var ids [2]string
	for i, id := range []string{a, b} {
		out, err := s.w.run(ctx, nil, smallOutput, nil, "rev-parse", "--verify", "--end-of-options", id+"^{tree}")
		if err != nil {
			return false, err
		}
		ids[i] = strings.TrimSuffix(string(out), "\n")
		if !isCommitID(ids[i]) {
			return false, errOutput
		}
	}
	return ids[0] == ids[1], nil
}

// tested is the commit whose runs check j looks at.
func (r Request) tested() string {
	if r.Kind == KindDevelop {
		return r.Head
	}
	return r.New
}

// localRun is the half of check j that needs no network. No run of the tested
// commit is noted as failed, for whatever branch it was pushed. For a merge the
// feature was pushed by this program at exactly head, and a run is noted for
// it: that request is returned, and nil for a feature.
func (s *session) localRun() (*request, error) {
	for _, r := range s.j.state.pushedCommit(s.req.tested()) {
		if st := r.failedStart(); st != nil {
			return nil, &refusal{word: RunFailed, detail: "test", runs: r.runIDs(), failed: st.line.Failed}
		}
	}
	if s.req.Kind != KindDevelop {
		return nil, nil
	}
	f := s.j.state.pushedAs(KindFeature, s.req.Feature, s.req.Head)
	if f == nil {
		return nil, refuse(NoRun, "not-pushed")
	}
	if len(f.starts) == 0 {
		return nil, refuse(NoRun, "not-started")
	}
	return f, nil
}
