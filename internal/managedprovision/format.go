package managedprovision

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"ataniq/internal/leadrole"
)

// The closed list of errors (errors.Is); a message never holds a value or a path.
var (
	ErrInvalid  = errors.New("managedprovision: invalid")                              // the format, or an argument
	ErrRule     = errors.New("managedprovision: read rule broken")                     // owner, mode, type, links, size, a link or folder on the way
	ErrKey      = errors.New("managedprovision: the file's project is not the path's") // the file's project is not its path's
	ErrRole     = errors.New("managedprovision: not a lead role")                      // a layout role that is not a lead
	ErrLockHeld = errors.New("managedprovision: the lock is held")                     // the lock is held already
)

const (
	// Version is the one version of the file; MaxBytes the most it holds, its
	// final LF included; LayoutRoleLead the one layout role of stage 1.
	Version        = 1
	MaxBytes       = 65536
	LayoutRoleLead = "lead"

	// PrepareFlag is the prepare mode's flag; InputsFlag names the inputs
	// file's path after it.
	PrepareFlag = "--managed-prepare"
	InputsFlag  = "--inputs"

	fileName, lockName, stampName, sourcesName = "lead.json", "lead.lock", "lead.provisioned", "lead.d"
)

// Agent is the agent's launch: its command line inside the sandbox, its file on
// the host and that file's SHA-256, and its environment.
type Agent struct {
	Argv     []string
	HostPath string
	SHA256   string
	Env      []string
}

// Managed is a managed inputs file (version 1). Inputs is the inner object as
// the exact bytes read; this package does not decode it.
type Managed struct {
	Project, LayoutRole, Workspace string
	Inputs                         []byte
	Agent                          Agent
	ProfileDigest                  string
}

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Decode reads a managed inputs file strictly: Encode of the result is raw,
// byte for byte, so one content has one form and one digest.
func Decode(raw []byte) (Managed, error) {
	var w struct {
		Version    *int            `json:"version"`
		Project    *string         `json:"project"`
		LayoutRole *string         `json:"layout_role"`
		Workspace  *string         `json:"workspace"`
		Inputs     json.RawMessage `json:"inputs"`
		Agent      *struct {
			Argv     *[]string `json:"argv"`
			HostPath *string   `json:"host_path"`
			SHA256   *string   `json:"sha256"`
			Env      *[]string `json:"env"`
		} `json:"agent"`
		ProfileDigest *string `json:"profile_digest"`
	}
	// A lenient decode with a pointer for each member, so that a missing member
	// and a null show; the canonical-form check below refuses all else (case,
	// unknown or repeated members, any other byte form).
	if len(raw) > MaxBytes || json.Unmarshal(raw, &w) != nil { // the decoder's text can quote the file
		return Managed{}, invalid("the file is over %d bytes or not a JSON object of the expected types", MaxBytes)
	}
	a := w.Agent
	if w.Version == nil || w.Project == nil || w.LayoutRole == nil || w.Workspace == nil || w.Inputs == nil || a == nil ||
		a.Argv == nil || a.HostPath == nil || a.SHA256 == nil || a.Env == nil || w.ProfileDigest == nil || *w.Version != Version {
		return Managed{}, invalid("a member is missing or null, or version is not %d", Version)
	}
	m := Managed{Project: *w.Project, LayoutRole: *w.LayoutRole, Workspace: *w.Workspace, Inputs: append([]byte(nil), w.Inputs...),
		Agent: Agent{Argv: *a.Argv, HostPath: *a.HostPath, SHA256: *a.SHA256, Env: *a.Env}, ProfileDigest: *w.ProfileDigest}
	out, err := Encode(m)
	if err != nil {
		return Managed{}, err
	}
	if !bytes.Equal(out, raw) {
		return Managed{}, invalid("the file is not in the canonical form (members, order, spaces, case, final LF)")
	}
	return m, nil
}

// Encode validates m as Decode does and writes the canonical form: compact,
// the members in order, exactly one final LF, at most MaxBytes.
func Encode(m Managed) ([]byte, error) {
	if err := validate(m); err != nil {
		return nil, err
	}
	list := func(l []string) string {
		if len(l) == 0 {
			return ""
		}
		return `"` + strings.Join(l, `","`) + `"`
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `{"version":1,"project":"%s","layout_role":"%s","workspace":"%s","inputs":%s,`, m.Project, m.LayoutRole, m.Workspace, m.Inputs)
	fmt.Fprintf(&b, `"agent":{"argv":[%s],"host_path":"%s","sha256":"%s","env":[%s]},"profile_digest":"%s"}`+"\n",
		list(m.Agent.Argv), m.Agent.HostPath, m.Agent.SHA256, list(m.Agent.Env), m.ProfileDigest)
	if b.Len() > MaxBytes {
		return nil, invalid("the form is over %d bytes", MaxBytes)
	}
	return b.Bytes(), nil
}

// Draft makes the canonical file of a lead's project (what the kits write).
func Draft(project, workspace string, inputs []byte, agent Agent, profileDigest string) ([]byte, error) {
	return Encode(Managed{Project: project, LayoutRole: LayoutRoleLead, Workspace: workspace, Inputs: inputs, Agent: agent, ProfileDigest: profileDigest})
}

// Digest is the lower-case hex SHA-256 of exactly the bytes given (the value
// the holder sends as start.inputs_sha256 and the starter compares).
func Digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func validate(m Managed) error {
	a := m.Agent
	switch {
	case !leadrole.ValidProject(m.Project):
		return invalid("project is not a valid project name")
	case m.LayoutRole != LayoutRoleLead:
		return fmt.Errorf("%w: layout_role is not lead", ErrRole)
	case !plainPath(m.Workspace) || m.Workspace == "/":
		return invalid("workspace is not an absolute, clean path below the root")
	case !compactObject(m.Inputs):
		return invalid("inputs is not a compact JSON object")
	case len(a.Argv) < 1 || len(a.Argv) > 64 || !plainPath(a.Argv[0]):
		return invalid("agent.argv has no entry, more than 64, or a first entry that is not an absolute, clean path")
	case !plainPath(a.HostPath):
		return invalid("agent.host_path is not an absolute, clean path")
	case !lowerHex64(a.SHA256):
		return invalid("agent.sha256 is not 64 lower-case hex digits")
	case len(a.Env) > 64:
		return invalid("agent.env has more than 64 entries")
	case !lowerHex64(m.ProfileDigest):
		return invalid("profile_digest is not 64 lower-case hex digits")
	}
	for _, s := range a.Argv {
		if len(s) < 1 || len(s) > 4096 || !printable(s) {
			return invalid("agent.argv has an entry that is empty, over 4096 bytes or not plain text")
		}
	}
	seen := map[string]bool{}
	for _, e := range a.Env {
		name, _, ok := strings.Cut(e, "=")
		if !ok || len(e) > 128 || !printable(e) || !envName(name) || seen[name] {
			return invalid("agent.env has an entry that is not NAME=VALUE of plain text within 128 bytes, or names a variable twice")
		}
		seen[name] = true
	}
	return nil
}

// compactObject reports whether b is a compact JSON object.
func compactObject(b []byte) bool {
	var c bytes.Buffer
	return len(b) > 0 && b[0] == '{' && json.Compact(&c, b) == nil && bytes.Equal(c.Bytes(), b)
}

// printable reports whether s is printable ASCII without a character that
// JSON would escape.
func printable(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r > 0x7e || strings.ContainsRune("\"\\<>&", r) }) < 0
}

func plainPath(p string) bool { return printable(p) && path.IsAbs(p) && path.Clean(p) == p }

func lowerHex64(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

// envName reports whether s is upper-case letters, digits and underscores,
// not starting with a digit.
func envName(s string) bool {
	return s != "" && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789") == "" && (s[0] < '0' || s[0] > '9')
}

// PathFor returns <dir>/<project>/lead.json; a role that is not a lead is ErrRole.
func PathFor(dir string, role leadrole.Role) (string, error) {
	if !path.IsAbs(dir) || path.Clean(dir) != dir {
		return "", invalid("the folder is not an absolute, clean path")
	}
	if role.Kind() != leadrole.KindLead {
		return "", fmt.Errorf("%w: only a project's lead has an inputs file", ErrRole)
	}
	return path.Join(dir, role.Project(), fileName), nil
}

// ParsePath splits the path of an inputs file, absolute and clean, into the
// folder of the inputs and the project; the name is lead.json (another NAME.json
// is ErrRole).
func ParsePath(p string) (dir, project string, err error) {
	if !path.IsAbs(p) || path.Clean(p) != p || strings.Count(p, "/") < 2 {
		return "", "", invalid("the path is not an absolute, clean path of at least <project>/lead.json")
	}
	pdir, name := path.Split(p)
	pdir = strings.TrimSuffix(pdir, "/")
	project = path.Base(pdir)
	switch {
	case !leadrole.ValidProject(project):
		return "", "", invalid("the path's project is not a valid project name")
	case name != fileName && strings.HasSuffix(name, ".json") && name != ".json":
		return "", "", fmt.Errorf("%w: the path names a file that is not %s", ErrRole, fileName)
	case name != fileName:
		return "", "", invalid("the path does not end in %s", fileName)
	}
	return path.Dir(pdir), project, nil
}

func sibling(inputsPath, name string) (string, error) {
	dir, project, err := ParsePath(inputsPath)
	if err != nil {
		return "", err
	}
	return path.Join(dir, project, name), nil
}

// LockPath, StampPath and SourcesDir return the lock file, the stamp and the
// sources folder beside an inputs file ParsePath accepts.
func LockPath(inputsPath string) (string, error)   { return sibling(inputsPath, lockName) }
func StampPath(inputsPath string) (string, error)  { return sibling(inputsPath, stampName) }
func SourcesDir(inputsPath string) (string, error) { return sibling(inputsPath, sourcesName) }

// PrepareArgv returns the prepare mode's argument vector: probe (absolute and
// clean), PrepareFlag, InputsFlag, inputs (a path ParsePath accepts).
func PrepareArgv(probe, inputs string) ([]string, error) {
	if !path.IsAbs(probe) || path.Clean(probe) != probe {
		return nil, invalid("the probe is not an absolute, clean path")
	}
	if _, _, err := ParsePath(inputs); err != nil {
		return nil, err
	}
	return []string{probe, PrepareFlag, InputsFlag, inputs}, nil
}
