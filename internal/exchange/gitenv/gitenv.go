package gitenv

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Git names the git executable that owner-side code runs.
type Git struct {
	// Path is the absolute path of the git executable.
	Path string
}

// Cmd describes one git command.
type Cmd struct {
	// GitDir is the absolute path of the repository, passed as --git-dir.
	// It may be empty only for the subcommands that need none ("init",
	// "version").
	GitDir string
	// Args is the git subcommand and its arguments. Before the first "--"
	// or "--end-of-options", an option must be written "--name=value" or be
	// a flag that takes no value (see valuelessFlags in gitenv.go);
	// [Git.Argv] refuses any other. The options that name a program are
	// refused in every form. "config" does not end its options at "--",
	// so Argv refuses that marker there; use "--end-of-options".
	// "--attr-source" is refused in every place, also abbreviated.
	// "hash-object" and "merge-tree" are the exceptions to all of this:
	// each has one exact form. The arguments of "hash-object" are exactly
	// "-tcommit", "-w", "--stdin" (see hashObjectArgs in gitenv.go). Those
	// of "merge-tree" are "--write-tree", then any of "--name-only",
	// "--no-messages" and "-z", then "--end-of-options" and two full object
	// ids (see checkMergeTree in gitenv.go).
	Args []string
	// Protocols lists the transports this command may use. The only name
	// known is "file". Empty means no transport.
	Protocols []string
	// Dir is the working folder the caller will give the process. It is
	// optional. When it is an absolute path, repository discovery cannot
	// leave it by walking to a parent folder. Commands with a GitDir do not
	// discover anything, so this matters for "init" and "version" only.
	Dir string
	// UploadPack, for "fetch" only, is the program git starts in place of
	// git-upload-pack, as an argument vector. It is the only way to name
	// one: "--upload-pack" in Args stays refused.
	//
	// [Git.Argv] refuses it for any other subcommand, refuses it unless
	// Protocols is exactly ["file"], requires UploadPack[0] to be an
	// absolute path, and refuses an empty element and a NUL or newline in
	// any element. It requires Args to hold "--end-of-options" (or "--")
	// with only options before it (values joined by "=", as in
	// "--depth=1"), and the first argument after it, the source, to be an
	// absolute local path with no "::" and no "://". Argv quotes every element as one
	// POSIX shell word (single quotes, a quote written as '\'') and puts
	// "--upload-pack=<the words joined by spaces>" right after "fetch".
	//
	// What git does with it: it runs the value through /bin/sh and appends
	// the shell-quoted source path as one more word, so the program gets
	// the elements as its first arguments and the source as its last. The
	// -c settings and GIT_CONFIG_PARAMETERS do not reach the program, as
	// git clears them for a local transport. The program gets this
	// package's environment (plus GIT_EXEC_PATH, GIT_PROTOCOL and the git
	// exec path at the front of PATH). A sandbox wrapper must therefore
	// clear the environment itself and carry its own settings, such as
	// fixed -c hardening for git-upload-pack. The checks of the fetched
	// objects (fsck) run on the receiving side, here, in the owner's git.
	UploadPack []string
	// SourceFileURL, for a fetch with UploadPack, makes [Git.Argv] pass the
	// source (the first argument after the end of the options, checked as
	// above: an absolute local path) to git as the URL "file://" and the
	// path, with each "%" written "%25". The caller still writes a path, and
	// the refusal of a source that is itself a URL stays.
	//
	// Why: git reads a source that is a path to a file as a git bundle,
	// when the file is one, itself and never starts the program of
	// UploadPack. A source that is a "file://" URL is never read that way:
	// git takes the smart transport and starts the program, whatever is at
	// the path. git decodes "%" and two hexadecimal digits in the path of
	// the URL and gives the program the decoded path, so the encoding makes
	// the program get the path the caller wrote. The tests ask the installed
	// git about both points, and about the other characters of a path (a
	// space, "#", "?", ":" and the rest need no encoding, but for one
	// sequence). One sequence cannot be written so that git keeps it: after the decoding git takes
	// the path of a "file://" URL for a host and a path, and strips the
	// brackets that follow an "@" ("@[" up to "]") from what it takes for
	// the host, which for a local path is the whole path, so the program
	// would get another path or none. No encoding protects it, and Argv
	// refuses a source with "@[" in it. Argv refuses the field without
	// UploadPack.
	SourceFileURL bool
}

// fixedPaths are the places Find looks for git. $PATH is never read.
var fixedPaths = []string{"/usr/bin/git", "/bin/git", "/usr/local/bin/git"}

// safePath is the PATH of every command. git finds its helpers by its own
// compiled-in exec path; this only serves what a helper starts.
const safePath = "/usr/bin:/bin"

// homeDir is the HOME of every command. /dev/null is a character device, so
// nothing can be found under it (".gitconfig", ".config/git", ".git-credentials")
// and nothing can be created there.
const homeDir = "/dev/null"

// defaultCeilings stops discovery at the top of the usual roots when the
// caller gives no working folder. A ceiling cannot name a folder the builder
// does not know, so this is weak; the real protection is that every command
// but "init" and "version" passes --git-dir.
const defaultCeilings = "/home:/root:/tmp:/var:/dev/shm:/run:/mnt:/srv:/opt"

// protocolNames are the transports a command may allow.
var protocolNames = []string{"file"}

// subcommands are the git subcommands that follow the option rule of
// [checkOptions]. "hash-object" and "merge-tree" are not here: each is
// allowed in one exact form only (see [exactForms]). "log" is not here
// either: it converts a message from the charset that the commit's own
// "encoding" header names, with a converter the lead chose, and prints a
// patch with the textconv program of a diff driver. A caller that needs
// commits reads them as raw objects ("rev-list" and "cat-file"), and a
// later change that wants "log" has to add it here, to [noDiffPrograms] and
// to [attrPinned] on purpose; the tests assert that it is refused.
var subcommands = []string{
	"init", "version", "fetch", "for-each-ref", "rev-parse", "rev-list",
	"merge-base", "diff-tree", "diff", "cat-file", "update-ref",
	"symbolic-ref", "show-ref", "count-objects", "config",
	"check-ref-format", "ls-tree",
}

// exactForms are the subcommands outside [subcommands] that Argv accepts.
// Each serves one use of the host and has its own rule for its arguments,
// which runs in place of [checkOptions] and accepts one form only.
var exactForms = map[string]func(args []string) error{
	hashObject: checkHashObject,
	mergeTree:  checkMergeTree,
}

// hashObject is a subcommand outside [subcommands] that Argv accepts, and
// hashObjectArgs are the only arguments it accepts for it, in this
// order: write (-w) an object of the type commit (-tcommit) from the text on
// standard input (--stdin). The host uses it to write a merge commit whose
// every byte it wrote itself: the tree, the parents in order, the author,
// the committer, the dates and the message. git checks the text and refuses
// a malformed commit. "commit-tree" is not allowed: it takes its parents as
// "-p <id>", an option with a separate value, and its identity and dates
// from the environment.
//
// "-tcommit" is the type joined to its option, one argument, and "-w" is a
// short flag. Neither is in [valuelessFlags], and [checkOptions] would
// refuse both, so this subcommand has its own rule, [checkHashObject], and
// no other subcommand can use these two.
const hashObject = "hash-object"

var hashObjectArgs = []string{"-tcommit", "-w", "--stdin"}

// mergeTree is the other subcommand outside [subcommands] that Argv accepts.
// The host builds a merge with it in a bare repository, with no working
// tree. Its one form, checked by [checkMergeTree], is
//
//	merge-tree --write-tree [flags] --end-of-options <id> <id>
//
// where the flags are any of [mergeTreeFlags], each at most once and in any
// order, and each id is a full object id ([IsObjectID]). So git merges
// exactly the two commits named, from the merge base it finds itself, in the
// one way it merges by default.
//
// The form is exact because other options of "merge-tree" change what the
// merge is, and the attribute pin (see [attrPinned]) exists so that a merge
// which should report a conflict cannot end cleanly. With
// "--strategy-option=ours" (or "-X") a conflicting merge ends cleanly with
// one side's lines. With "--merge-base=<one side>" it ends cleanly with the
// other side's tree. "--allow-unrelated-histories", which git also accepts
// as "--all", merges two commits that share no history. "--stdin" reads the
// merges to do from standard input. A name in place of an id would make the
// merge depend on where a ref points when git runs. None of these can be
// written in the form, with one limit: an id is checked for 40 or 64 hex
// digits, not for the repository's object format, and in a SHA-256
// repository git reads 40 hex digits as a ref name first. A caller passes
// ids of the repository's own format. The tests show each of these effects
// with the installed git.
const mergeTree = "merge-tree"

// mergeTreeWrite is the first argument of the one form of [mergeTree]: the
// mode that writes the merged tree and reports conflicts by exit status 1.
// The other mode, "--trivial-merge", is refused.
const mergeTreeWrite = "--write-tree"

// mergeTreeFlags are the flags that may follow [mergeTreeWrite]. None takes
// a value and none changes the merge: "--name-only" lists the conflicting
// paths without their modes and ids, "--no-messages" leaves out the
// informational text, and "-z" ends each line with a NUL.
var mergeTreeFlags = []string{"--name-only", "--no-messages", "-z"}

// mergeTreeForm is the one form as the error text of [checkMergeTree] shows
// it.
const mergeTreeForm = "merge-tree --write-tree [--name-only] [--no-messages] [-z] --end-of-options <id> <id>"

// mergeTreeEnd is the marker that ends the options in the one form of
// [mergeTree]. The installed git (2.56) takes it for "merge-tree
// --write-tree"; the tests run the form.
const mergeTreeEnd = "--end-of-options"

// noGitDir are the subcommands that may run without --git-dir.
var noGitDir = []string{"init", "version"}

// refusedOptions name a program to run, or switch on a program set in the
// configuration. git accepts a unique abbreviation of a long option, so a
// prefix of one of these, at least "--" and three letters, is refused too.
var refusedOptions = []string{"--upload-pack", "--receive-pack", "--exec", "--ext-diff"}

// noDiffPrograms are the subcommands that run the programs of the
// configuration when they print a patch: "git diff" runs diff.external and
// the textconv program of a diff driver by default ("git log -p" would run
// the textconv program too, but "log" is not allowed; see [subcommands]). An
// empty or dummy diff.external does not stop it:
// git reports "cannot run" and fails. For these [Git.Argv] adds the options
// "--no-ext-diff" and "--no-textconv" right after the subcommand, which do
// stop both. "diff-tree" is plumbing and runs neither unless asked; the
// tests show that for the installed git.
//
// A tree cannot name a diff driver, because of the attribute pin (see
// [attrPinned]), but the repository's own "info/attributes" can, and a
// caller of "diff" is not required to run [CheckInfoAttributes].
var noDiffPrograms = []string{"diff"}

// emptyTree is the id of the tree with no entry, in a SHA-1 repository. git
// knows it without the object being stored.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// attrPinned are the subcommands whose result depends on attributes: an
// attribute turns a text file into a binary one in a diff ("-diff",
// "binary") or names the way two sides of a file are merged ("merge=union").
// For these [Git.Argv] adds the setting "attr.tree=<emptyTree>" to its own
// -c settings, so that git reads no ".gitattributes" from any tree, not from
// the trees it compares or merges and not from HEAD. Trees hold what a lead
// wrote, so an attribute in one must not change what the owner sees or what
// the host merges.
//
// The setting on the command line comes before the same key in the
// repository's config. Two things come before the setting, and the builder
// keeps both out: the option "--attr-source" (see [attrSourceOption]) and
// the variable GIT_ATTR_SOURCE, which [Git.Env] never sets. In a SHA-256
// repository this id names no object; git then reads no attributes from a
// tree either, which the tests show, so the pin holds there too.
//
// What the pin cannot reach is the repository's own "info/attributes"; see
// [CheckInfoAttributes].
var attrPinned = []string{"diff", "diff-tree", "merge-tree"}

// attrSourceOption is the git option that names the attribute source. It
// comes before the setting "attr.tree", so it would undo the pin of
// [attrPinned]. git takes it before the subcommand, where every option is
// refused already; Argv also refuses it in every other place of Args, in
// every form ("--attr-source", "--attr-source=X") and abbreviated down to
// "--" and three letters, as it does for [refusedOptions], so that the pin
// does not rest on how git reads an argument.
const attrSourceOption = "--attr-source"

// New returns a Git for an absolute path that names an executable regular
// file (a symbolic link to one is accepted).
func New(path string) (Git, error) {
	if path == "" || strings.ContainsRune(path, 0) {
		return Git{}, errors.New("gitenv: git path is empty or holds a NUL")
	}
	if !filepath.IsAbs(path) {
		return Git{}, fmt.Errorf("gitenv: git path %q is not absolute", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return Git{}, fmt.Errorf("gitenv: git path: %w", err)
	}
	if !info.Mode().IsRegular() {
		return Git{}, fmt.Errorf("gitenv: git path %q is not a regular file", path)
	}
	if info.Mode().Perm()&0o111 == 0 {
		return Git{}, fmt.Errorf("gitenv: git path %q is not executable", path)
	}
	return Git{Path: path}, nil
}

// Find tries a fixed list of absolute paths and returns the first that
// [New] accepts. It never reads $PATH.
func Find() (Git, error) {
	var errs []error
	for _, p := range fixedPaths {
		g, err := New(p)
		if err == nil {
			return g, nil
		}
		errs = append(errs, err)
	}
	return Git{}, fmt.Errorf("gitenv: no git in %s: %w", strings.Join(fixedPaths, ", "), errors.Join(errs...))
}

// IsObjectID reports whether s is a full object id: 40 (SHA-1) or 64
// (SHA-256) lower-case hexadecimal digits.
func IsObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Argv returns the command line for c: the git path, the fixed -c settings,
// for "diff", "diff-tree" and "merge-tree" the setting that pins the
// attribute source to the empty tree, --git-dir=..., the subcommand, for
// "diff" the options "--no-ext-diff" and "--no-textconv", then the
// arguments. It starts nothing. It refuses what the package comment lists.
func (g Git) Argv(c Cmd) ([]string, error) {
	if !filepath.IsAbs(g.Path) {
		return nil, errors.New("gitenv: Git has no absolute path; use New or Find")
	}
	if len(c.Args) == 0 {
		return nil, errors.New("gitenv: no git subcommand")
	}
	for i, a := range c.Args {
		if strings.ContainsRune(a, 0) {
			return nil, fmt.Errorf("gitenv: argument %d holds a NUL", i)
		}
	}
	sub := c.Args[0]
	if strings.HasPrefix(sub, "-") {
		return nil, fmt.Errorf("gitenv: %q comes before the subcommand; options there are the builder's alone", sub)
	}
	exactForm := exactForms[sub]
	if exactForm == nil && !slices.Contains(subcommands, sub) {
		return nil, fmt.Errorf("gitenv: subcommand %q is not allowed", sub)
	}
	for _, a := range c.Args[1:] {
		if name, _, _ := strings.Cut(a, "="); len(name) >= 5 && strings.HasPrefix(attrSourceOption, name) {
			return nil, fmt.Errorf("gitenv: argument %q is refused in every place: the attribute source is the builder's alone", a)
		}
	}
	if c.GitDir == "" {
		if !slices.Contains(noGitDir, sub) {
			return nil, fmt.Errorf("gitenv: %q needs a GitDir", sub)
		}
	} else {
		if strings.ContainsRune(c.GitDir, 0) {
			return nil, errors.New("gitenv: GitDir holds a NUL")
		}
		if !filepath.IsAbs(c.GitDir) {
			return nil, fmt.Errorf("gitenv: GitDir %q is not absolute", c.GitDir)
		}
	}
	if c.Dir != "" {
		if strings.ContainsRune(c.Dir, 0) || !filepath.IsAbs(c.Dir) {
			return nil, fmt.Errorf("gitenv: Dir %q is not an absolute path", c.Dir)
		}
	}
	protocols, err := cleanProtocols(c.Protocols)
	if err != nil {
		return nil, err
	}
	if exactForm != nil {
		// The exact form stands in place of the option rule.
		if err := exactForm(c.Args[1:]); err != nil {
			return nil, err
		}
	} else if err := checkOptions(sub, c.Args[1:]); err != nil {
		return nil, err
	}
	uploadPack, sourceAt, err := uploadPackOption(c, sub, protocols)
	if err != nil {
		return nil, err
	}
	args := c.Args[1:]
	if sourceAt >= 0 && c.SourceFileURL {
		args = slices.Clone(args)
		args[sourceAt-1] = fileURL(args[sourceAt-1])
	}

	argv := []string{g.Path}
	for _, kv := range settings(protocols) {
		argv = append(argv, "-c", kv)
	}
	if slices.Contains(attrPinned, sub) {
		// No attribute from any tree; see attrPinned.
		argv = append(argv, "-c", "attr.tree="+emptyTree)
	}
	if c.GitDir != "" {
		argv = append(argv, "--git-dir="+c.GitDir)
	}
	argv = append(argv, sub)
	if uploadPack != "" {
		argv = append(argv, uploadPack)
	}
	if slices.Contains(noDiffPrograms, sub) {
		// No external diff and no textconv program; see noDiffPrograms.
		argv = append(argv, "--no-ext-diff", "--no-textconv")
	}
	return append(argv, args...), nil
}

// fileURL returns the "file://" URL of an absolute path, with each "%"
// written "%25" (see [Cmd.SourceFileURL]).
func fileURL(path string) string {
	return "file://" + strings.ReplaceAll(path, "%", "%25")
}

// Env returns the whole environment for c, sorted. Nothing is inherited.
// An unknown protocol allows no transport; [Git.Argv] reports it as an error.
func (g Git) Env(c Cmd) []string {
	allow := ""
	if p, err := cleanProtocols(c.Protocols); err == nil {
		allow = strings.Join(p, ":")
	}
	ceiling := defaultCeilings
	if c.Dir != "" && !strings.ContainsRune(c.Dir, 0) && filepath.IsAbs(c.Dir) {
		// Git does not look at a ceiling folder or above, so the parent
		// of the working folder makes the working folder the last stop.
		if parent := filepath.Dir(filepath.Clean(c.Dir)); parent != "/" {
			ceiling = parent
		}
	}
	return []string{
		// An empty list allows no transport; git treats a set but empty
		// GIT_ALLOW_PROTOCOL as "none allowed" (the tests check it).
		"GIT_ALLOW_PROTOCOL=" + allow,
		// Empty askpass programs run nothing; with GIT_TERMINAL_PROMPT=0
		// a credential request fails instead of asking.
		"GIT_ASKPASS=",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_CEILING_DIRECTORIES=" + ceiling,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_EDITOR=:",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_NO_REPLACE_OBJECTS=1",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_PAGER=cat",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_TERMINAL_PROMPT=0",
		"HOME=" + homeDir,
		"LC_ALL=C",
		"PATH=" + safePath,
		"SSH_ASKPASS=",
	}
}

// uploadPackOption checks c.UploadPack and returns the option for it, or ""
// when it is unset, and the index in c.Args of the source, or -1 when there
// is none.
func uploadPackOption(c Cmd, sub string, protocols []string) (string, int, error) {
	if len(c.UploadPack) == 0 {
		if c.SourceFileURL {
			return "", -1, errors.New("gitenv: SourceFileURL needs UploadPack")
		}
		return "", -1, nil
	}
	if sub != "fetch" {
		return "", -1, fmt.Errorf("gitenv: UploadPack is only for fetch, not %q", sub)
	}
	if !slices.Equal(protocols, []string{"file"}) {
		return "", -1, errors.New(`gitenv: UploadPack needs Protocols to be exactly ["file"]`)
	}
	words := make([]string, len(c.UploadPack))
	for i, w := range c.UploadPack {
		switch {
		case w == "":
			return "", -1, fmt.Errorf("gitenv: UploadPack element %d is empty", i)
		case strings.ContainsAny(w, "\x00\n"):
			return "", -1, fmt.Errorf("gitenv: UploadPack element %d holds a NUL or a newline", i)
		}
		words[i] = shellQuote(w)
	}
	if !filepath.IsAbs(c.UploadPack[0]) {
		return "", -1, fmt.Errorf("gitenv: UploadPack program %q is not an absolute path", c.UploadPack[0])
	}
	// Git appends the source to the command, so the source must be a local
	// path and must be named after the end of the options.
	i := slices.IndexFunc(c.Args[1:], func(a string) bool { return a == "--" || a == "--end-of-options" })
	if i < 0 || i+2 >= len(c.Args) {
		return "", -1, errors.New(`gitenv: UploadPack needs "--end-of-options" and then the source in Args`)
	}
	// Before the end of the options only options may stand, so that no
	// other argument can be the repository git runs the program for. An
	// option takes its value after "=" ("--depth=1", not "--depth 1").
	for _, a := range c.Args[1 : i+1] {
		if !strings.HasPrefix(a, "-") || a == "-" {
			return "", -1, fmt.Errorf("gitenv: UploadPack allows only options before the end of options, not %q", a)
		}
	}
	src := c.Args[i+2]
	if !filepath.IsAbs(src) || strings.Contains(src, "::") || strings.Contains(src, "://") {
		return "", -1, fmt.Errorf("gitenv: UploadPack needs the source to be an absolute local path, not %q", src)
	}
	if c.SourceFileURL && strings.Contains(src, "@[") {
		// git strips "[...]" after "@[" from the path of a "file://" URL after
		// it has decoded it, so no encoding keeps such a path (see
		// [Cmd.SourceFileURL]); the program would be started for another path.
		return "", -1, fmt.Errorf(`gitenv: SourceFileURL cannot pass a source with "@[" in it, as git would change the path: %q`, src)
	}
	return "--upload-pack=" + strings.Join(words, " "), i + 2, nil
}

// shellQuote returns s as one POSIX shell word: in single quotes, with each
// single quote written as: close the quotes, a backslash and a quote, open
// the quotes again (like git's sq_quote).
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// cleanProtocols checks the names and returns them sorted, without repeats.
func cleanProtocols(in []string) ([]string, error) {
	var out []string
	for _, p := range in {
		if !slices.Contains(protocolNames, p) {
			return nil, fmt.Errorf("gitenv: unknown protocol %q", p)
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out, nil
}

// valuelessFlags are the options that may stand before the end of the
// options without "=". Each one takes no value, in every subcommand that
// accepts it here except those named in [valueIn], so git never reads the
// next argument as its value. This is the one list to extend: add a flag
// only when it takes no value in any subcommand of [subcommands], or name
// the subcommands where it does in [valueIn]; write every other option as
// "--name=value". The flags come from the callers of this package (the
// mirror, the intake check) and from its own tests.
// TestValuelessFlagsTakeNoValueInGit asks the installed git about every
// entry in every subcommand, so a wrong entry fails there.
var valuelessFlags = []string{
	// Fetch and update.
	"--no-tags", "--prune", "--no-recurse-submodules", "--no-write-fetch-head",
	"--no-auto-maintenance", "--no-auto-gc", "--all", "--atomic",
	// Init.
	"--bare",
	// Output control.
	"--quiet", "-q", "-v", "-z", "--raw", "--count",
	// Diff and rev-list.
	"-r", "-m", "--root", "--no-renames", "--full-index", "--no-color",
	"--no-ext-diff", "--no-textconv", "--no-mailmap", "--no-notes",
	"--no-decorate", "--no-show-signature", "--first-parent", "--no-walk",
	"--objects",
	// Reading and checking.
	"--verify", "--is-ancestor", "--is-bare-repository", "--no-deref",
	"--stdin", "--list", "--local", "--batch-check", "--batch",
	// Added for the callers and tests of this package. The "config" action
	// flags name the key as a plain argument, not as their value.
	"--get", "--get-all", "--unset", "--show-origin", "--oneline", "--stat",
	"--name-only", "--exit-code", "--update-head-ok", "-e", "--show-signature",
	// Diff output: the patch and the line counts, which the tests of the
	// attribute pin compare.
	"-p", "--numstat",
	// For ls-tree: every file, and the folders too. The flag "-t" alone stays
	// out, because hash-object has another one of that name.
	"-rt",
}

// valueIn names, for flags of [valuelessFlags], the subcommands in which the
// flag takes a value. There it is refused as a bare flag, because it would
// take the end-of-options marker as its value and git would then read the
// next argument as an option. In "update-ref" and "symbolic-ref", "-m" takes
// the reflog message and has no "=" form, so it cannot be used there at all.
// In "for-each-ref", "--count" takes a number and is written "--count=N".
var valueIn = map[string][]string{
	"-m":      {"update-ref", "symbolic-ref"},
	"--count": {"for-each-ref"},
}

// markerNotEnd names, per subcommand, the markers that the installed git
// does not treat as the end of its options: it reads the next argument as an
// option and acts on it. "git config" does so for "--" ("config -- --file=X
// --list" lists the file X, and a key can be written to it). A caller uses
// "--end-of-options" there, which git config reads as a plain argument, so
// "config --end-of-options --file=X" names a key that is not valid. Argv
// refuses these markers. TestMarkerFirstEndsTheOptionsInGit asks git about
// every subcommand and marker and fails when this table and git disagree.
var markerNotEnd = map[string][]string{
	"config": {"--"},
}

// checkOptions refuses what must not stand before the end of the options:
// an option that names a program to run (also abbreviated), and any option
// that git could let take the next argument as its value. It stops at the
// first "--" or "--end-of-options", after which git reads no options, except
// where [markerNotEnd] says git does read them: there the marker is refused.
//
// Some pairs of subcommand and marker stay allowed although git reads the
// argument after the marker as an option, because it then dies and acts on
// nothing. With "--end-of-options" first, "rev-parse", "rev-list",
// "diff" and "diff-tree" fail with "option '...' must come before non-option
// arguments" (TestMarkerReadThenDie pins this). "check-ref-format" fails with
// its usage text for either marker, even before a valid name (it takes no
// marker; TestCheckRefFormatTakesNoMarker pins this).
//
// The rule is strict so that no argument depends on what git does with a
// neighbour. An option such as "-o" takes the next argument as its value,
// even when that is "--", and git then reads the argument after it as an
// option. So before the end of the options an option is either written with
// "=" (which holds its value), or is in [valuelessFlags] and takes no value
// in this subcommand (see [valueIn]).
func checkOptions(sub string, args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if slices.Contains(markerNotEnd[sub], a) {
			return fmt.Errorf("gitenv: %q does not end the options of %q: git reads the next argument as an option; use \"--end-of-options\"", a, sub)
		}
		if a == "--" || a == "--end-of-options" {
			return nil
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name, _, hasValue := strings.Cut(a, "=")
		if strings.HasPrefix(a, "--") && len(name) >= 5 {
			for _, r := range refusedOptions {
				if strings.HasPrefix(r, name) {
					return fmt.Errorf("gitenv: option %q is refused", a)
				}
			}
		}
		if hasValue {
			continue
		}
		if slices.Contains(valuelessFlags, a) {
			if slices.Contains(valueIn[a], sub) {
				return fmt.Errorf("gitenv: option %q takes a value in %q, so it would take the next argument; write it \"--name=value\" if git accepts that form, otherwise it cannot be used in this subcommand", a, sub)
			}
			continue
		}
		return fmt.Errorf("gitenv: option %q before the end of the options is not allowed: write its value with \"=\" (\"--name=value\"), or ask for the flag to be added to the list of valueless flags", a)
	}
	return nil
}

// checkHashObject is the rule for "hash-object", in place of [checkOptions]:
// the arguments must be exactly [hashObjectArgs], in that order. Every other
// form is refused: another type, the type as a separate argument, another
// order, a missing or repeated argument, a file name, a marker, and options
// such as "--path", "--no-filters", "--literally" and "--stdin-paths".
func checkHashObject(args []string) error {
	if !slices.Equal(args, hashObjectArgs) {
		return fmt.Errorf("gitenv: %q is allowed in one form only, %q with exactly these arguments in this order; %q is refused",
			hashObject, hashObject+" "+strings.Join(hashObjectArgs, " "), args)
	}
	return nil
}

// checkMergeTree is the rule for "merge-tree", in place of [checkOptions]:
// the arguments must have the one form that [mergeTree] describes. Every
// other form is refused: no "--write-tree" first, a flag outside
// [mergeTreeFlags] in any spelling ("--merge-base", "--strategy-option",
// "-X", "--all", "--allow-unrelated-histories", "--stdin",
// "--trivial-merge", with or without "=" and abbreviated), a flag twice, the
// marker "--" or no marker, and after the marker anything but two full
// object ids: a ref name, an abbreviated id, one id, a third id.
func checkMergeTree(args []string) error {
	refuse := func(why string) error {
		return fmt.Errorf("gitenv: %q is allowed in one form only, %q, where each flag stands at most once and each id is a full object id; %s in %q",
			mergeTree, mergeTreeForm, why, args)
	}
	if len(args) == 0 || args[0] != mergeTreeWrite {
		return refuse(fmt.Sprintf("the first argument is not %q", mergeTreeWrite))
	}
	end := slices.Index(args, mergeTreeEnd)
	if end < 0 {
		return refuse(fmt.Sprintf("there is no %q", mergeTreeEnd))
	}
	for i, a := range args[1:end] {
		if !slices.Contains(mergeTreeFlags, a) {
			return refuse(fmt.Sprintf("%q is refused", a))
		}
		if slices.Contains(args[1:1+i], a) {
			return refuse(fmt.Sprintf("%q stands twice", a))
		}
	}
	ids := args[end+1:]
	if len(ids) != 2 {
		return refuse(fmt.Sprintf("%d arguments follow %q, not two", len(ids), mergeTreeEnd))
	}
	for _, id := range ids {
		if !IsObjectID(id) {
			return refuse(fmt.Sprintf("%q is not a full object id", id))
		}
	}
	return nil
}

// settings returns the fixed -c settings as key=value strings.
//
// Each key was checked against "git help config" of git 2.56. Changes from
// the first list, and why:
//   - diff.external is not set. An empty or dummy value does not disable the
//     external diff: "git diff" then fails with "cannot run". [Git.Argv]
//     adds --no-ext-diff and --no-textconv to "diff" instead
//     (see [noDiffPrograms]).
//   - core.alternateRefsCommand is set to the empty string. git 2.56 does
//     not skip an empty command: when a fetch lists the refs of an alternate
//     it tries to start it, fails, prints "error: cannot run : No such file
//     or directory" (once for each listing) and reads no alternate refs. The
//     fetch still succeeds and the alternate's object store still works.
//     The result is safe: no program starts. Without the setting a command
//     from the repository's config runs. The tests show both, and that the
//     error line is the expected sign.
//   - core.protectNTFS and core.protectHFS are added, so the fsck checks of
//     ".git" look-alikes do not depend on the platform.
//   - fetch.bundleURI is set to the empty string, so that a fetch downloads
//     no bundle from an address its repository's own config names. git 2.56
//     reads an empty value as no address and the fetch works as before (a
//     test fetches with the setting).
//   - uploadpack.packObjectsHook is not set. It is read from protected
//     configuration only (the command line, user and system files), never
//     from a repository's config, and an empty value would make
//     git-upload-pack run an empty command. The tests show a hook in the
//     source repository's config is not run.
//   - The settings that name a program (core.sshCommand, gpg.program,
//     gpg.x509.program, gpg.ssh.program) take "false", which exits
//     non-zero, so a use fails instead of running something. core.askPass,
//     core.pager and core.editor take values that start no program.
//
// "url.<base>.insteadOf" and similar come only from configuration files, and
// none is read apart from the repository's own.
func settings(protocols []string) []string {
	s := []string{
		"core.hooksPath=/dev/null",
		"core.fsmonitor=false",
		"core.untrackedCache=false",
		"core.pager=cat",
		"core.attributesFile=/dev/null",
		"core.excludesFile=/dev/null",
		"core.sshCommand=false",
		"core.askPass=",
		"core.editor=:",
		"core.alternateRefsCommand=",
		"core.protectNTFS=true",
		"core.protectHFS=true",
		"credential.helper=",
		"protocol.allow=never",
	}
	for _, p := range protocols {
		s = append(s, "protocol."+p+".allow=always")
	}
	return append(s,
		"protocol.version=2",
		"transfer.fsckObjects=true",
		"fetch.fsckObjects=true",
		"receive.fsckObjects=true",
		"fetch.recurseSubmodules=false",
		"submodule.recurse=false",
		"fetch.writeCommitGraph=false",
		"fetch.bundleURI=",
		"gc.auto=0",
		"maintenance.auto=false",
		"safe.bareRepository=explicit",
		"advice.detachedHead=false",
		"log.showSignature=false",
		// A bare repository reads HEAD:.mailmap by default, which is lead
		// content, and %aN, %aE and the default log format would print it.
		"log.mailmap=false",
		"mailmap.blob=",
		"mailmap.file=",
		"gpg.program=false",
		// The signature's own format picks the program, not gpg.format.
		"gpg.x509.program=false",
		"gpg.ssh.program=false",
	)
}
