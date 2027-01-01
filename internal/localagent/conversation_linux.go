package localagent

import (
	"errors"
	"path"
	"slices"
	"strings"

	"ataniq/internal/leadsandbox/safefile"
)

// CommandLine is what runs in the sandbox for an agent on a screen: the client
// alone, or with the one word that makes it go on with its last conversation. The
// only other form is [Agent.JobCommandLine].
func (a Agent) CommandLine(goOn bool) []string {
	if goOn {
		return append(slices.Clone(a.Argv), a.Continue)
	}
	return slices.Clone(a.Argv)
}

// HasConversation says that the agent's config folder holds a stored conversation.
// The agent can write there, so this may choose between the two command lines and
// nothing else. It reads no file and follows no link, and what it cannot look at,
// or what is too much to look at, counts as none.
func (s *Store) HasConversation(a Agent) bool {
	dir, err := a.Profile.Layout().ConfigDir(a.Profile.Runtime)
	if err != nil {
		return false
	}
	t, err := openTree(dir)
	if err != nil {
		return false
	}
	defer t.Close()
	left := maxNames
	return t.holds(".", strings.Split(s.client.Continue.Stored, "/"), &left)
}

// holds says that a regular file below dir has a path that matches the patterns,
// one for each name. left is how many more entries it may look at.
func (t *tree) holds(dir string, patterns []string, left *int) bool {
	names, err := t.ReadDirNames(dir, *left)
	if errors.Is(err, safefile.ErrTooLarge) {
		*left = -1 // with which every other folder is refused unread
	}
	if err != nil {
		return false
	}
	*left -= len(names)
	for _, name := range names {
		if ok, _ := path.Match(patterns[0], name); !ok {
			continue
		}
		rel := path.Join(dir, name)
		if len(patterns) > 1 {
			if t.holds(rel, patterns[1:], left) {
				return true
			}
		} else if info, err := t.Lstat(rel); err == nil && info.IsRegular() {
			return true
		}
	}
	return false
}
