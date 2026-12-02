//go:build linux

package main

// The holder's reader of the root launcher's projects file (N7 2.6, line
// 346). The holder may not import the launcher, so it reads the file with its
// own code, in the launcher's form (internal/launcher/parse.go, parseProjects);
// a shared golden, internal/launcher/testdata/projects.golden, keeps the two
// parsers in step. The holder takes from it the workload's user, uid and gid
// and the workspace of the record's project, and checks that the project's
// holder account is this process.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
	"ataniq/internal/unitid"
)

// projectKeys are the members of a project line, in their order: the
// launcher's projectKeys.
var projectKeys = []string{"project", "holder", "workload", "workspace", "memory", "swap", "tasks"}

// maxCountDigits is the most digits of a limit: the launcher's parseCount.
const maxCountDigits = 20

// projectLine is what the holder uses of one line of the projects file: the
// project, its two accounts (user, uid, gid) and its workspace. The limits are
// checked for their form only: their ranges are the launcher's, which the
// holder does not read.
type projectLine struct {
	project                                  string
	holderUser                               string
	holderUID, holderGID                     uint32
	workloadUser                             string
	workloadUID, workloadGID                 uint32
	workspace                                string
	memory, swap, tasks                      string
	holderNumber, workloadNumber, lineNumber int
}

// parseProjectsFile reads the projects file b in the launcher's form:
// LF-terminated lines, no CR or NUL, a final LF; empty lines and lines that
// start with # skipped; every other line exactly the seven members of
// projectKeys, one blank apart, in order; no project twice. Any fault refuses
// the whole file. Its errors name the rule and the line number, never a
// value. It reads nothing but b and the layout's two account prefixes.
func parseProjectsFile(b []byte, lay hostlayout.Layout) (map[string]projectLine, error) {
	if len(b) == 0 {
		return nil, errors.New("is empty")
	}
	if strings.ContainsAny(string(b), "\r\x00") {
		return nil, errors.New("holds a CR or a NUL")
	}
	s := string(b)
	if !strings.HasSuffix(s, "\n") {
		return nil, errors.New("has a last line without an LF")
	}
	out := map[string]projectLine{}
	for i, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		p, err := parseProjectLine(l, lay)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if _, dup := out[p.project]; dup {
			return nil, fmt.Errorf("line %d: the project appears twice", i+1)
		}
		p.lineNumber = i + 1
		out[p.project] = p
	}
	return out, nil
}

// parseProjectLine reads one project line: the launcher's parseProject, but
// for the ranges of the limits.
func parseProjectLine(l string, lay hostlayout.Layout) (projectLine, error) {
	f := strings.Split(l, " ")
	if len(f) != len(projectKeys) {
		return projectLine{}, errors.New("the members are not the seven of a project, one blank apart")
	}
	val := make([]string, len(f))
	for i, m := range f {
		v, ok := strings.CutPrefix(m, projectKeys[i]+"=")
		if !ok || v == "" {
			return projectLine{}, fmt.Errorf("member %d is not %s=VALUE in order", i+1, projectKeys[i])
		}
		val[i] = v
	}
	p := projectLine{project: val[0], workspace: val[3], memory: val[4], swap: val[5], tasks: val[6]}
	if k, err := unitid.ClassifyRole(p.project + "/lead"); err != nil || k != unitid.RoleLead {
		return projectLine{}, errors.New("the project name is not a project name")
	}
	var err error
	if p.holderUser, p.holderUID, p.holderGID, p.holderNumber, err = parseProjectAccount(val[1], lay.HolderUserPrefix); err != nil {
		return projectLine{}, fmt.Errorf("holder: %w", err)
	}
	if p.workloadUser, p.workloadUID, p.workloadGID, p.workloadNumber, err = parseProjectAccount(val[2], lay.WorkloadUserPrefix); err != nil {
		return projectLine{}, fmt.Errorf("workload: %w", err)
	}
	if p.holderNumber != p.workloadNumber {
		return projectLine{}, errors.New("the holder and workload accounts have different numbers")
	}
	if p.holderUID == p.workloadUID || p.holderGID == p.workloadGID {
		return projectLine{}, errors.New("the holder and workload share an id")
	}
	if !path.IsAbs(p.workspace) || path.Clean(p.workspace) != p.workspace || p.workspace == "/" ||
		strings.ContainsFunc(p.workspace, func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
		return projectLine{}, errors.New("the workspace is not an absolute clean path without a blank")
	}
	for _, c := range []string{p.memory, p.swap, p.tasks} {
		if !canonicalCount(c) {
			return projectLine{}, errors.New("memory, swap and tasks are not canonical numbers")
		}
	}
	return p, nil
}

// parseProjectAccount reads USER:UID:GID, USER the prefix and two digits 01 to
// 99, the ids by the launcher's id rule; it returns the account's number too.
func parseProjectAccount(v, prefix string) (user string, uid, gid uint32, n int, err error) {
	f := strings.Split(v, ":")
	if len(f) != 3 {
		return "", 0, 0, 0, errors.New("not USER:UID:GID")
	}
	digits, ok := strings.CutPrefix(f[0], prefix)
	if !ok || len(digits) != 2 || prefix == "" {
		return "", 0, 0, 0, errors.New("the user is not the layout's prefix and two digits")
	}
	if digits[0] < '0' || digits[0] > '9' || digits[1] < '0' || digits[1] > '9' {
		return "", 0, 0, 0, errors.New("the user's digits are not 01 to 99")
	}
	if n = int(digits[0]-'0')*10 + int(digits[1]-'0'); n < 1 {
		return "", 0, 0, 0, errors.New("the user's digits are not 01 to 99")
	}
	if uid, ok = parseInstanceID(f[1]); !ok {
		return "", 0, 0, 0, errors.New("the uid is not a canonical id")
	}
	if gid, ok = parseInstanceID(f[2]); !ok {
		return "", 0, 0, 0, errors.New("the gid is not a canonical id")
	}
	return f[0], uid, gid, n, nil
}

// canonicalCount reports a canonical decimal number of at most 20 digits
// that fits 64 bits: no sign, no leading zero.
func canonicalCount(s string) bool {
	if s == "" || len(s) > maxCountDigits || (len(s) > 1 && s[0] == '0') {
		return false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return false
		}
		d := uint64(c - '0')
		if n > (^uint64(0)-d)/10 {
			return false
		}
		n = n*10 + d
	}
	return true
}

// readProjectsFile reads the launcher's projects file by the rules of the
// instance file (regular, the trusted owner, one link, mode 0644 or stricter,
// at most 64 KiB, reached by the trust walk) and returns the line of the
// project, whose holder account must be this process's effective uid and gid.
// Its faults are projects-file, with the rule and never a value.
func readProjectsFile(root string, lay hostlayout.Layout, project string) (projectLine, *managedFault) {
	bad := func(format string, args ...any) (projectLine, *managedFault) {
		return projectLine{}, fault(codeProjectsFile, "the launcher's projects file: "+format, args...)
	}
	f, rule := openTrustedFile(root, lay.LauncherProjects)
	if rule != "" {
		return bad("%s", rule)
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return bad("cannot be inspected")
	}
	if rule := judgeInstanceFile(&st, managedOwner); rule != "" {
		return bad("%s", rule)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxInstanceFile+1))
	if err != nil || len(b) > maxInstanceFile {
		return bad("cannot be read within its size bound")
	}
	all, err := parseProjectsFile(b, lay)
	if err != nil {
		return bad("%v", err)
	}
	p, ok := all[project]
	if !ok {
		return bad("has no line for the launch's project")
	}
	if p.holderUID != uint32(os.Geteuid()) || p.holderGID != uint32(os.Getegid()) {
		return bad("line %d: the project's holder account is not this process's user and group", p.lineNumber)
	}
	return p, nil
}
