//go:build linux

package mountpoints

import (
	"errors"
	"fmt"
	"io/fs"
	"path"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/safefile"
)

// maxAside bounds the git metadata folders that are set aside for one agent.
const maxAside = 1000

// AddGitMeta makes the git metadata folder for a repository that came into a
// plain workspace folder later than the agent. The inputs name the folder, as
// those of a workspace with a .git do.
//
// [Prepare] is for the time before the first run. This is for any time at which
// no agent runs, which the caller must know. It has Prepare's rules and
// Prepare's copy: no link is followed, .git/config and .git/info must be there,
// an include section is refused, the copy has no hooks, and it is moved into its
// place whole. In the workspace folder it makes an empty .git/hooks when there
// is none, and nothing else. What an agent may have put into the folder's
// .git/config is copied as it is.
//
// Unlike Prepare it never keeps a copy that it finds, finished or not: that is
// of another repository or of an interrupted call, and it is set aside as
// [SetGitMetaAside] does. A refusal found while looking changes nothing. After
// an interruption at any point a second call does the whole again.
func AddGitMeta(in profile.Inputs) error {
	pts, err := List(in)
	if err != nil {
		return err
	}
	if !in.PlainWorkspace() || !in.HasGitRows() {
		return problem(ErrInvalid, in.TreeDir(), "the inputs do not name a plain folder with a git metadata folder")
	}
	rs := newRootSet(in)
	defer rs.close()
	tree, hooks, m, prob := lookLater(rs, in, pts)
	if prob != nil {
		return prob
	}
	parent, prob := rs.get(path.Dir(in.GitMeta))
	if prob != nil {
		return prob
	}

	if prob := setGitMetaAside(parent, in.GitMeta); prob != nil {
		return prob
	}
	if hooks != nil {
		if err := create(tree, *hooks); err != nil {
			return fromErr(hooks.HostPath, err)
		}
	}
	if prob := writeGitMeta(parent, in, m); prob != nil {
		return prob
	}
	return nil
}

// LookPlainFolder says whether [Prepare] would refuse the user's folder or its
// .git. It needs none of Ataniq's own folders, which need not be there yet, and
// it writes nothing.
func LookPlainFolder(in profile.Inputs) error {
	pts, err := List(in)
	if err != nil {
		return err
	}
	if !in.PlainWorkspace() {
		return problem(ErrInvalid, in.TreeDir(), "the inputs name a clone")
	}
	rs := newRootSet(in)
	defer rs.close()
	if _, _, _, prob := lookLater(rs, in, pts); prob != nil {
		return prob
	}
	return nil
}

// lookLater looks at the user's folder. With a .git it returns what the git
// metadata folder is made of, and .git/hooks when that is missing.
func lookLater(rs *rootSet, in profile.Inputs, pts []Point) (tree *safefile.Root, hooks *Point, m *metaCopy, prob *Problem) {
	if tree, prob = lookPlain(rs, in); prob != nil || !in.HasGitRows() {
		return tree, nil, nil, prob
	}
	for _, w := range walkList(pts) {
		if w.Root != RootTree {
			continue
		}
		switch ok, prob := inspect(tree, w); {
		case prob != nil:
			return nil, nil, nil, prob
		case ok:
		case w.Rel == gitRel+"/"+profile.GitMetaHooks:
			hooks = &w.Point
		default:
			return nil, nil, nil, problem(ErrMissing, w.HostPath, "a repository has it: it is never invented")
		}
	}
	m, prob = readCloneMeta(tree, in.TreeDir(), placeholdersOf(pts))
	return tree, hooks, m, prob
}

// SetGitMetaAside renames the git metadata folder of a repository that is gone,
// and an unfinished one, to the first free name gitmeta.old-N beside it. Nothing
// reads it there. It does nothing when there is none.
func SetGitMetaAside(in profile.Inputs) error {
	if err := in.Validate(); err != nil {
		p := problem(ErrInvalid, "", "%v", err)
		p.Err = err
		return p
	}
	rs := newRootSet(in)
	defer rs.close()
	gitMeta := in.Layout().GitMeta()
	parent, prob := rs.get(path.Dir(gitMeta))
	if prob == nil {
		prob = setGitMetaAside(parent, gitMeta)
	}
	if prob != nil {
		return prob
	}
	return nil
}

func setGitMetaAside(parent *safefile.Root, gitMeta string) *Problem {
	name := path.Base(gitMeta)
	n := 1
	for _, old := range []string{name, gitMetaTmp(gitMeta)} {
		for ; ; n++ {
			err := parent.RenameNoReplace(old, fmt.Sprintf("%s.old-%d", name, n))
			if err == nil || isNotExist(err) {
				break
			}
			if !errors.Is(err, fs.ErrExist) || n == maxAside {
				return fromErr(path.Join(path.Dir(gitMeta), old), err)
			}
		}
	}
	if err := parent.Sync("."); err != nil {
		return fromErr(path.Dir(gitMeta), err)
	}
	return nil
}
