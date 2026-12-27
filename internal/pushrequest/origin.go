package pushrequest

import (
	"context"
	"slices"
	"strings"
)

// farDevelop is the ref of the work repository that holds GitHub's develop.
const farDevelop = "refs/far/develop"

// far asks GitHub now for the commits of the branches. A branch that does not
// exist is "none". An error is the refusal not-read.
func (s *session) far(ctx context.Context, branches ...string) (map[string]string, error) {
	refs := make([]string, len(branches))
	heads := map[string]string{}
	for i, b := range branches {
		refs[i], heads[b] = "refs/heads/"+b, noneID
	}
	cmd, err := s.w.git.LsRemote(s.w.gitDir, s.p.from, refs...)
	out, err := s.w.remote(ctx, "ls-remote", cmd, err)
	if err != nil {
		return nil, notRead(ctx, "branches")
	}
	for line := range strings.Lines(string(out)) {
		id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok || !isCommitID(id) {
			return nil, notRead(ctx, "branches")
		}
		// git also lists a longer name that ends with one that was asked for.
		if i := slices.Index(refs, name); i >= 0 {
			heads[branches[i]] = id
		}
	}
	if id, asked := heads[developBranch]; asked {
		s.p.seen = reading{}
		if id != noneID {
			s.p.seen = reading{id: id, at: stamp(s.p.now())}
		}
	}
	return heads, nil
}

// notRead is the refusal for a read of GitHub that gave nothing, or the end of
// the context when that was the cause.
func notRead(ctx context.Context, what string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return refuse(NotRead, what)
}

// fetchDevelop brings GitHub's develop into the work repository and returns
// its commit. git asks for what is missing beside the pushed commit's history,
// so a fetch is short.
func (s *session) fetchDevelop(ctx context.Context) (string, error) {
	if _, err := s.w.run(ctx, nil, smallOutput, nil, "update-ref", "--end-of-options", "refs/have/new", s.req.New); err != nil {
		return "", err
	}
	cmd, err := s.w.git.FetchRemote(s.w.gitDir, s.p.from, "refs/heads/"+developBranch, farDevelop)
	if _, err := s.w.remote(ctx, "fetch", cmd, err); err != nil {
		return "", notRead(ctx, "develop")
	}
	out, err := s.w.run(ctx, nil, smallOutput, nil, "rev-parse", "--verify", "--end-of-options", farDevelop+"^{commit}")
	if err != nil {
		return "", err
	}
	id := strings.TrimSuffix(string(out), "\n")
	if !isCommitID(id) {
		return "", errOutput
	}
	return id, nil
}

// remote makes the checks g to l, which ask GitHub.
func (s *session) remote(ctx context.Context) error {
	r := s.req
	// g: the branch holds exactly old.
	heads, err := s.far(ctx, r.Branch, developBranch)
	if err != nil {
		return err
	}
	if heads[r.Branch] != r.Old {
		return &refusal{word: OriginMoved, detail: "branch", origin: heads[r.Branch]}
	}
	develop, err := s.fetchDevelop(ctx)
	if err != nil {
		return err
	}
	if develop != heads[developBranch] {
		return notRead(ctx, "develop-moving")
	}
	// h: a new branch starts from GitHub's develop.
	if r.Old == noneID {
		ok, err := s.w.contains(ctx, r.New, develop)
		if err != nil {
			return err
		}
		if !ok {
			return &refusal{word: NotForward, detail: "develop", origin: develop}
		}
		// The local checks took develop as this machine knows it for public. What
		// is not in GitHub's develop is not public, so it is checked now.
		if s.known != "" {
			if ok, err = s.w.contains(ctx, develop, s.known); err != nil {
				return err
			}
			if !ok {
				if err := s.noRequestPath(ctx, develop); err != nil {
					return err
				}
				if err := s.scan(ctx, r.Branch, r.New, develop); err != nil {
					return err
				}
			}
		}
	}
	// i: what runs with a write token is GitHub's develop, or accepted.
	if err := s.contentRule(ctx, r.New, develop); err != nil {
		return err
	}
	// j: no run of the commit failed, and the feature of a merge was pushed by
	// this program and its run passed.
	f, err := s.localRun()
	if err != nil {
		return err
	}
	v, err := s.verdictOf(ctx, r.tested(), f)
	if err != nil {
		return err
	}
	if r.Kind == KindDevelop {
		if v.word != RunPassed {
			return &refusal{word: v.word, detail: v.detail, runs: f.runIDs(), failed: v.failed}
		}
		// k: the review record.
		return checkReview(s.p.s.Journal, r.Old, r.Head)
	}
	// l: no merge into develop that is still on its way.
	return s.developWay(ctx, develop)
}

// contentRule is check i. It compares contents and not changes: a branch that
// was cut from an old develop can carry an old, weaker workflow file without
// any commit that touches it.
func (s *session) contentRule(ctx context.Context, id, develop string) error {
	mine, err := s.judged(ctx, id)
	if err != nil {
		return ofNew(err)
	}
	theirs, err := s.judged(ctx, develop)
	if err != nil {
		return err
	}
	var differ []string
	for p, e := range mine {
		if theirs[p] != e {
			differ = append(differ, p)
		}
	}
	for p := range theirs {
		if _, ok := mine[p]; !ok {
			differ = append(differ, p)
		}
	}
	if len(differ) == 0 {
		return nil
	}
	accepted, err := readAcceptance(s.p.s.Acceptance)
	if err != nil {
		return err
	}
	differ = slices.DeleteFunc(differ, func(p string) bool {
		e, there := mine[p]
		// An acceptance speaks of the content of a plain file. It does not
		// accept that a file is gone, a link, or a new right to be executed.
		mode := modeFile
		if d, ok := theirs[p]; ok {
			mode = d.mode
		}
		return there && (mode == modeFile || mode == modeExec) && e.mode == mode && slices.Contains(accepted[p], e.id)
	})
	if len(differ) == 0 {
		return nil
	}
	slices.Sort(differ)
	return &refusal{word: OwnerFirst, detail: "content", origin: develop, paths: differ}
}

// judged returns the entries of a commit that check i compares, by path.
func (s *session) judged(ctx context.Context, id string) (map[string]treeEntry, error) {
	all, err := s.w.tree(ctx, id, true, maxListing)
	if err != nil {
		return nil, err
	}
	roots := append([]string{".github"}, s.p.s.JudgedPaths...)
	entries := map[string]treeEntry{}
	for _, e := range all {
		if slices.ContainsFunc(roots, func(r string) bool { return e.path == r || strings.HasPrefix(e.path, r+"/") }) {
			entries[e.path] = e
		}
	}
	return entries, nil
}

// developWay is check l. A merge into develop waits when a push of it is asked
// for and not done, or when the lead's collected develop-next or develop holds
// it and GitHub's develop does not. The lead's develop counts too, as a feature
// can be cut from it. A feature that contains such a merge would publish it
// before its own checks.
func (s *session) developWay(ctx context.Context, develop string) error {
	waiting := s.j.state.openDevelop()
	for _, branch := range []string{DevelopNextBranch, developBranch} {
		tip, err := leadRef(ctx, s.m, s.p.s.Role, branch)
		if err != nil {
			return err
		}
		if tip == "" {
			continue
		}
		merges, err := s.w.ids(ctx, "--first-parent", "--min-parents=2", "--end-of-options", tip, "^"+develop)
		if err != nil {
			return err
		}
		waiting = append(waiting, merges...)
	}
	if len(waiting) == 0 {
		return nil
	}
	mine, err := s.w.newCommits(ctx, s.req.New, develop)
	if err != nil {
		return err
	}
	for _, id := range mine {
		if slices.Contains(waiting, id) {
			return refuse(DevelopOpen, "merge")
		}
	}
	return nil
}
