package gitenv

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// This file holds the four commands that talk to another host. They are not
// reachable through [Git.Argv], which still refuses "push", "ls-remote" and
// every transport but "file": a caller that reviews a lead's work can never
// name a remote by accident. Each command here has one exact form, and the
// caller chooses only the values in it:
//
//   - [Git.LsRemote] reads refs of a repository over https, without a login.
//   - [Git.FetchRemote] fetches one branch over https, without a login, into
//     one ref of a repository the caller owns, with object checking on.
//   - [Git.PushCommit] sends one commit to one branch over the ssh command
//     the caller gives, with git's lease on the commit the branch must hold.
//   - [Git.DeleteFeature] deletes one feature branch in the same way.
//
// A read also takes a "file://" URL, the transport that the rest of the
// package allows already; the tests read from local repositories with it.

// Remote is the command line and the whole environment of one remote command.
// Nothing is inherited; the caller runs it as it is.
type Remote struct {
	Argv, Env []string
}

var (
	// httpsURL has no user, no password, no port, no query and no "%".
	httpsURL = regexp.MustCompile(`^https://[a-z0-9][a-z0-9.-]*/[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	fileURLs = regexp.MustCompile(`^file:///[A-Za-z0-9._/-]+$`)
	// sshURL is the short form of git for a host and a path. Neither can
	// start with a dash, so ssh and the far side read no option in them.
	sshURL    = regexp.MustCompile(`^git@[a-z0-9][a-z0-9.-]*:[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	remoteRef = regexp.MustCompile(`^refs/[A-Za-z0-9][A-Za-z0-9._/-]*$`)
)

// checkRemoteRef accepts a full ref name of plain characters.
func checkRemoteRef(ref string) error {
	bad := !remoteRef.MatchString(ref) || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".")
	for _, el := range strings.Split(ref, "/") {
		bad = bad || el == "" || el[0] == '.' || el[0] == '-' || strings.HasSuffix(el, ".lock")
	}
	if bad {
		return fmt.Errorf("gitenv: %q is not a full ref name of plain characters", ref)
	}
	return nil
}

// readTransport returns the transport of a URL to read from.
func readTransport(url string) (string, error) {
	switch {
	case strings.Contains(url, ".."):
	case httpsURL.MatchString(url):
		return "https", nil
	case fileURLs.MatchString(url):
		return "file", nil
	}
	return "", fmt.Errorf("gitenv: %q is not a plain https URL", url)
}

// remote builds one command: the fixed settings of the package, those that
// only a transport needs, the repository, and args. Of a key that is set
// twice git takes the last.
func (g Git) remote(gitDir, transport string, extra, args []string) (Remote, error) {
	if !filepath.IsAbs(g.Path) {
		return Remote{}, errors.New("gitenv: Git has no absolute path; use New or Find")
	}
	if !filepath.IsAbs(gitDir) || strings.ContainsRune(gitDir, 0) {
		return Remote{}, fmt.Errorf("gitenv: GitDir %q is not an absolute path", gitDir)
	}
	argv := []string{g.Path}
	for _, kv := range slices.Concat(settings([]string{transport}), extra) {
		argv = append(argv, "-c", kv)
	}
	argv = append(argv, "--git-dir="+gitDir)
	env := g.Env(Cmd{GitDir: gitDir})
	for i, kv := range env {
		if strings.HasPrefix(kv, "GIT_ALLOW_PROTOCOL=") {
			env[i] = "GIT_ALLOW_PROTOCOL=" + transport
		}
	}
	return Remote{Argv: append(argv, args...), Env: env}, nil
}

// httpSettings keep an https read to the host that the URL names: no
// redirect, no proxy and no login, and the certificate is checked.
var httpSettings = []string{
	"http.followRedirects=false",
	"http.proxy=",
	"http.sslVerify=true",
	"http.emptyAuth=false",
}

// LsRemote returns the command that lists refs of the repository at url. git
// matches a name at the end of a longer one too, so the caller keeps only the
// lines whose name is exactly one that it asked for. A ref that does not
// exist gives no line, and the command still ends with status 0.
func (g Git) LsRemote(gitDir, url string, refs ...string) (Remote, error) {
	transport, err := readTransport(url)
	if err != nil {
		return Remote{}, err
	}
	if len(refs) == 0 {
		return Remote{}, errors.New("gitenv: no ref to list")
	}
	for _, ref := range refs {
		if err := checkRemoteRef(ref); err != nil {
			return Remote{}, err
		}
	}
	return g.remote(gitDir, transport, httpSettings,
		append([]string{"ls-remote", "--quiet", "--refs", "--end-of-options", url}, refs...))
}

// FetchRemote returns the command that fetches the ref src of the repository
// at url into the ref dst of the repository gitDir, and nothing else: no tag,
// no submodule, no other ref. dst is not overwritten when it holds a commit
// that src does not contain. The objects are checked (fsck) as in every fetch
// of this package.
func (g Git) FetchRemote(gitDir, url, src, dst string) (Remote, error) {
	transport, err := readTransport(url)
	if err != nil {
		return Remote{}, err
	}
	for _, ref := range []string{src, dst} {
		if err := checkRemoteRef(ref); err != nil {
			return Remote{}, err
		}
	}
	return g.remote(gitDir, transport, httpSettings, []string{
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
		"--no-auto-maintenance", "--end-of-options", url, src + ":" + dst,
	})
}

// PushCommit returns the command that moves the branch ref of the repository
// at url from the commit old to the commit id. An empty old means that the
// branch must not exist yet. The move is made with git's lease, so the far
// side refuses it when the branch holds anything but old. The lease alone does
// not make the move a fast-forward: the caller checks that id contains old.
//
// url has the short form "git@HOST:PATH". ssh is the ssh command, an argument
// vector with an absolute program; git adds the option that passes its
// protocol version, the host and the remote command. No hook runs, no tag, no
// submodule, no signature and no other ref is sent.
func (g Git) PushCommit(gitDir, url string, ssh []string, ref, old, id string) (Remote, error) {
	if !strings.HasPrefix(ref, "refs/heads/") {
		return Remote{}, fmt.Errorf("gitenv: %q is not a branch", ref)
	}
	if !IsObjectID(id) || (old != "" && !IsObjectID(old)) {
		return Remote{}, errors.New("gitenv: a push takes full object ids only")
	}
	return g.push(gitDir, url, ssh, ref, old, id)
}

// DeleteFeature returns the command that deletes the branch ref of the
// repository at url. ref is refs/heads/feature/NAME with one name, so no other
// kind of branch can be deleted. The branch must stand at the commit old: git's
// lease makes the far side refuse the deletion otherwise. url and ssh are as in
// [Git.PushCommit], and so is all that the command does not do.
func (g Git) DeleteFeature(gitDir, url string, ssh []string, ref, old string) (Remote, error) {
	name, ok := strings.CutPrefix(ref, "refs/heads/feature/")
	if !ok || strings.Contains(name, "/") {
		return Remote{}, fmt.Errorf("gitenv: %q is not a feature branch", ref)
	}
	if !IsObjectID(old) {
		return Remote{}, errors.New("gitenv: a deletion takes a full object id only")
	}
	return g.push(gitDir, url, ssh, ref, old, "")
}

// push builds the command that sends src, an object id or nothing, to the one
// ref. Its callers have checked the ids and what kind of ref it is.
func (g Git) push(gitDir, url string, ssh []string, ref, old, src string) (Remote, error) {
	if !sshURL.MatchString(url) || strings.Contains(url, "..") {
		return Remote{}, fmt.Errorf("gitenv: %q is not a plain git@HOST:PATH remote", url)
	}
	if len(ssh) == 0 || !filepath.IsAbs(ssh[0]) {
		return Remote{}, errors.New("gitenv: the ssh command has no absolute program")
	}
	words := make([]string, len(ssh))
	for i, w := range ssh {
		if w == "" || strings.ContainsAny(w, "\x00\n") {
			return Remote{}, fmt.Errorf("gitenv: element %d of the ssh command is empty or holds a NUL or a newline", i)
		}
		words[i] = shellQuote(w)
	}
	if err := checkRemoteRef(ref); err != nil {
		return Remote{}, err
	}
	return g.remote(gitDir, "ssh", []string{
		"core.sshCommand=" + strings.Join(words, " "),
		// Without it git may start the program once more, to ask its kind.
		"ssh.variant=ssh",
		"push.followTags=false",
		"push.gpgSign=false",
	}, []string{
		"push", "--porcelain", "--no-verify", "--no-follow-tags", "--no-signed",
		"--no-recurse-submodules", "--force-with-lease=" + ref + ":" + old,
		"--end-of-options", url, src + ":" + ref,
	})
}
