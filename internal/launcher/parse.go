package launcher

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// ruleError is a trust-root file that breaks a rule of its form. It names the
// rule and never the content that broke it.
type ruleError struct{ rule string }

func (e *ruleError) Error() string { return e.rule }

func rulef(format string, args ...any) error {
	return &ruleError{rule: fmt.Sprintf(format, args...)}
}

// instanceConf is one instance file, parsed. The slice is not a key of the
// file: it is hostlayout's, from the instance. The ledger authority of N1 1.1
// is the instance authority, so it is not a key either.
type instanceConf struct {
	Inst16       string
	Authority    string
	Incarnation  string
	LogID        string
	HomeKey      ed25519.PublicKey
	DaemonUID    uint32
	DaemonGID    uint32
	DaemonCgroup string
	Slice        string
}

// projectConf is one line of the projects file, parsed.
type projectConf struct {
	Name         string
	HolderUser   string
	HolderUID    uint32
	HolderGID    uint32
	WorkloadUser string
	WorkloadUID  uint32
	WorkloadGID  uint32
	Workspace    string
	Limits       leadunit.Limits
}

func isLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// parseID reads a canonical decimal id: no sign, no leading zero, from 1 to
// 2^31-1 and outside the dynamic range of systemd.
func parseID(s string) (uint32, bool) {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n < 1 || n > maxID || (n >= dynamicIDLow && n <= dynamicIDHigh) {
		return 0, false
	}
	return uint32(n), true
}

// parseCount reads a canonical decimal number of at most 20 digits.
func parseCount(s string) (uint64, bool) {
	if s == "" || len(s) > 20 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	return n, err == nil
}

// lines splits a file of LF-terminated lines. A file that does not end in an
// LF, or holds a CR or a NUL, is refused.
func lines(b []byte) ([]string, error) {
	if len(b) == 0 {
		return nil, rulef("the file is empty")
	}
	if strings.ContainsAny(string(b), "\r\x00") {
		return nil, rulef("the file holds a CR or a NUL")
	}
	s := string(b)
	if !strings.HasSuffix(s, "\n") {
		return nil, rulef("the last line has no LF")
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n"), nil
}

// parseDigests reads the digests file in the form sha256sum prints: on each
// line 64 lower-case hex digits, two blanks and a file name with no slash; no
// blank or comment line, no name twice.
func parseDigests(b []byte) (map[string]string, error) {
	ls, err := lines(b)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, l := range ls {
		sum, name, ok := strings.Cut(l, "  ")
		if !ok || !isLowerHex(sum, 64) {
			return nil, rulef("line %d is not 64 lower-case hex digits, two blanks and a name", i+1)
		}
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/ ") || strings.ContainsFunc(name, func(r rune) bool { return r < 0x21 || r >= 0x7f }) {
			return nil, rulef("line %d: the name is not a plain file name", i+1)
		}
		if _, dup := out[name]; dup {
			return nil, rulef("line %d: the name is pinned twice", i+1)
		}
		out[name] = sum
	}
	return out, nil
}

// instanceKeys are the keys of an instance file, each exactly once.
var instanceKeys = []string{"authority", "incarnation", "log-id", "home-key", "daemon-uid", "daemon-gid", "daemon-cgroup"}

// parseInstance reads the instance file named inst16+".conf": lines of one key,
// one blank and the rest of the line as the value; each key once, no unknown
// key.
func parseInstance(inst16 string, b []byte, lay hostlayout.Layout) (*instanceConf, error) {
	ls, err := lines(b)
	if err != nil {
		return nil, err
	}
	kv := map[string]string{}
	for i, l := range ls {
		key, val, ok := strings.Cut(l, " ")
		if !ok || key == "" {
			return nil, rulef("line %d is not a key, one blank and a value", i+1)
		}
		known := false
		for _, k := range instanceKeys {
			known = known || k == key
		}
		if !known {
			return nil, rulef("line %d: unknown key", i+1)
		}
		if _, dup := kv[key]; dup {
			return nil, rulef("line %d: key %s appears twice", i+1, key)
		}
		if val == "" || val[0] == ' ' || val[len(val)-1] == ' ' || strings.Contains(val, "\t") {
			return nil, rulef("line %d: the value is empty, has a leading or trailing blank or a tab", i+1)
		}
		kv[key] = val
	}
	for _, k := range instanceKeys {
		if _, ok := kv[k]; !ok {
			return nil, rulef("key %s is missing", k)
		}
	}
	c := &instanceConf{Inst16: inst16, Authority: kv["authority"], Incarnation: kv["incarnation"], LogID: kv["log-id"], DaemonCgroup: kv["daemon-cgroup"]}
	if !isLowerHex(c.Authority, 64) || c.Authority[:16] != inst16 {
		return nil, rulef("authority is not 64 lower-case hex digits starting with the file name")
	}
	if !isLowerHex(c.Incarnation, 32) {
		return nil, rulef("incarnation is not 32 lower-case hex digits")
	}
	if !isLowerHex(c.LogID, 32) {
		return nil, rulef("log-id is not 32 lower-case hex digits")
	}
	key, _, err := awire.LoadPublicKey(kv["home-key"])
	if err != nil || !strings.HasPrefix(kv["home-key"], "ssh-ed25519 ") {
		return nil, rulef("home-key is not an ssh-ed25519 public key")
	}
	c.HomeKey = key
	var ok bool
	if c.DaemonUID, ok = parseID(kv["daemon-uid"]); !ok {
		return nil, rulef("daemon-uid is not a canonical id from 1 to 2147483647 outside 61184 to 65519")
	}
	if c.DaemonGID, ok = parseID(kv["daemon-gid"]); !ok {
		return nil, rulef("daemon-gid is not a canonical id from 1 to 2147483647 outside 61184 to 65519")
	}
	if _, err := holderwire.EncodeEnrolledPeer(holderwire.EnrolledPeer{Version: 1, UID: c.DaemonUID, GID: c.DaemonGID, Cgroup: c.DaemonCgroup}); err != nil {
		return nil, rulef("daemon-cgroup is not the cgroup of a daemon unit")
	}
	if c.Slice, err = lay.Slice(inst16); err != nil {
		return nil, rulef("the instance has no slice name")
	}
	return c, nil
}

// projectKeys are the members of a project line, in their order.
var projectKeys = []string{"project", "holder", "workload", "workspace", "memory", "swap", "tasks"}

// parseProjects reads the projects file: one project per line, empty lines and
// lines that start with # skipped, members separated by single blanks and in
// the order of projectKeys, each exactly once.
func parseProjects(b []byte, lay hostlayout.Layout) (map[string]*projectConf, error) {
	ls, err := lines(b)
	if err != nil {
		return nil, err
	}
	out := map[string]*projectConf{}
	for i, l := range ls {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		p, err := parseProject(l, lay)
		if err != nil {
			return nil, rulef("line %d: %s", i+1, err)
		}
		if _, dup := out[p.Name]; dup {
			return nil, rulef("line %d: the project appears twice", i+1)
		}
		out[p.Name] = p
	}
	return out, nil
}

func parseProject(l string, lay hostlayout.Layout) (*projectConf, error) {
	f := strings.Split(l, " ")
	if len(f) != len(projectKeys) {
		return nil, errors.New("the members are not the seven of a project, one blank apart")
	}
	val := make([]string, len(f))
	for i, m := range f {
		v, ok := strings.CutPrefix(m, projectKeys[i]+"=")
		if !ok || v == "" {
			return nil, fmt.Errorf("member %d is not %s=VALUE in order", i+1, projectKeys[i])
		}
		val[i] = v
	}
	p := &projectConf{Name: val[0], Workspace: val[3]}
	// A lead's role only, as the holder's reader: "a/coord" + "/lead" is a
	// coordinator's role, not a project's lead.
	if k, err := unitid.ClassifyRole(p.Name + "/lead"); err != nil || k != unitid.RoleLead {
		return nil, errors.New("the project name is not a project name")
	}
	var nHolder, nWorkload int
	var err error
	if p.HolderUser, p.HolderUID, p.HolderGID, nHolder, err = parseAccount(val[1], lay.HolderUserPrefix); err != nil {
		return nil, fmt.Errorf("holder: %w", err)
	}
	if p.WorkloadUser, p.WorkloadUID, p.WorkloadGID, nWorkload, err = parseAccount(val[2], lay.WorkloadUserPrefix); err != nil {
		return nil, fmt.Errorf("workload: %w", err)
	}
	if nHolder != nWorkload {
		return nil, errors.New("the holder and workload accounts have different numbers")
	}
	if p.HolderUID == p.WorkloadUID || p.HolderGID == p.WorkloadGID {
		return nil, errors.New("the holder and workload share an id")
	}
	if !path.IsAbs(p.Workspace) || path.Clean(p.Workspace) != p.Workspace || p.Workspace == "/" ||
		strings.ContainsFunc(p.Workspace, func(r rune) bool { return r <= 0x20 || r == 0x7f }) {
		return nil, errors.New("the workspace is not an absolute clean path without a blank")
	}
	mem, ok1 := parseCount(val[4])
	swap, ok2 := parseCount(val[5])
	tasks, ok3 := parseCount(val[6])
	if !ok1 || !ok2 || !ok3 {
		return nil, errors.New("memory, swap and tasks are not canonical numbers")
	}
	p.Limits = leadunit.Limits{MemoryMax: mem, SwapMax: swap, TasksMax: tasks}
	if err := p.Limits.Validate(); err != nil {
		return nil, errors.New("the limits are outside what a unit may be given")
	}
	return p, nil
}

// parseAccount reads USER:UID:GID where USER is prefix and two digits (1 to
// 99), and returns the account number too.
func parseAccount(v, prefix string) (user string, uid, gid uint32, n int, err error) {
	f := strings.Split(v, ":")
	if len(f) != 3 {
		return "", 0, 0, 0, errors.New("not USER:UID:GID")
	}
	digits, ok := strings.CutPrefix(f[0], prefix)
	if !ok || len(digits) != 2 {
		return "", 0, 0, 0, errors.New("the user is not the layout's prefix and two digits")
	}
	n, aerr := strconv.Atoi(digits)
	if aerr != nil || n < 1 || n > 99 || digits[0] < '0' || digits[0] > '9' || digits[1] < '0' || digits[1] > '9' {
		return "", 0, 0, 0, errors.New("the user's digits are not 01 to 99")
	}
	if uid, ok = parseID(f[1]); !ok {
		return "", 0, 0, 0, errors.New("the uid is not a canonical id")
	}
	if gid, ok = parseID(f[2]); !ok {
		return "", 0, 0, 0, errors.New("the gid is not a canonical id")
	}
	return f[0], uid, gid, n, nil
}

// checkIDs refuses a table in which two accounts share a uid, or two share a
// gid: the daemon of each instance, and the holder and workload of each
// project.
func checkIDs(instances map[string]*instanceConf, projects map[string]*projectConf) error {
	uids, gids := map[uint32]string{}, map[uint32]string{}
	add := func(m map[uint32]string, id uint32, who string) error {
		if prev, dup := m[id]; dup {
			return rulef("%s and %s share an id", prev, who)
		}
		m[id] = who
		return nil
	}
	for _, i := range sortedKeys(instances) {
		c := instances[i]
		if err := add(uids, c.DaemonUID, "daemon "+c.Inst16); err != nil {
			return err
		}
		if err := add(gids, c.DaemonGID, "daemon "+c.Inst16); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(projects) {
		p := projects[name]
		for _, e := range []struct {
			m   map[uint32]string
			id  uint32
			who string
		}{
			{uids, p.HolderUID, "holder of " + name}, {gids, p.HolderGID, "holder of " + name},
			{uids, p.WorkloadUID, "workload of " + name}, {gids, p.WorkloadGID, "workload of " + name},
		} {
			if err := add(e.m, e.id, e.who); err != nil {
				return err
			}
		}
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string { return slices.Sorted(maps.Keys(m)) }
