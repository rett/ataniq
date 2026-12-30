//go:build linux

package sandboxstart

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/managedprovision"
)

// ErrAgentDigest is wrapped by a refusal of the agent's file: its SHA-256 is
// not the one root's inputs pin (the holder's later code agent-digest).
var ErrAgentDigest = errors.New("sandboxstart: the agent's file is not its pinned digest")

// HolderHost is the holder's host-only seam of a managed start: what the
// holder can see across the UID line, which is never the workspace. It is not
// System: the holder runs no workspace step, and System does not grow.
type HolderHost interface {
	// CheckSources checks every source the inputs name that is not under the
	// workspace, and every executable: opened by the read rule, owned by the
	// rule's owner and not writable by group or others; the three executables
	// and the agent hashed from the descriptor (an agent whose hash is not
	// agentSHA256 wraps ErrAgentDigest), the managed settings and the seccomp
	// file against their digests.
	CheckSources(in Inputs, agentPath, agentSHA256 string) ([]ExeRecord, error)
	// HostRows gives the real path of each row of the host and which optional
	// rows the host has, for the rows of the host and the symbolic-link rows
	// only, as a scratch start's build step says them. Only a missing entry
	// of an optional row is absent: any other failure to look up or resolve a
	// row refuses.
	HostRows(pin profile.Inputs) (sources map[string]string, present map[string]bool, err error)
	NewCanary() (*assert.Canary, error)
	Assert() assert.System
	Now() time.Time
}

// NewHolderHost is the real HolderHost under the read rule r. It never opens,
// stats, resolves or lists a path under the workspace or the state root.
func NewHolderHost(r managedprovision.Rule) HolderHost { return holderHost{rule: r} }

// holderHost is the real HolderHost; lstat is the lookup of an optional
// symbolic-link row, nil meaning unix.Lstat. toolMax and agentMax are the
// bounds of the tools' files and of the agent's file; zero means
// maxExecutableBytes and maxAgentBytes. Only a test sets them, to look at the
// edges of a bound without hashing hundreds of megabytes.
type holderHost struct {
	rule     managedprovision.Rule
	lstat    func(path string, st *unix.Stat_t) error
	toolMax  int64
	agentMax int64
}

// bounds returns the size bounds of the tools' files and of the agent's file.
func (h holderHost) bounds() (tool, agent int64) {
	tool, agent = h.toolMax, h.agentMax
	if tool == 0 {
		tool = maxExecutableBytes
	}
	if agent == 0 {
		agent = maxAgentBytes
	}
	return tool, agent
}

func (holderHost) NewCanary() (*assert.Canary, error) { return assert.NewCanary() }
func (holderHost) Assert() assert.System              { return assert.HostSystem{} }
func (holderHost) Now() time.Time                     { return time.Now() }

// hostSource is one source the holder checks: a folder, or a file hashed (and
// compared with sha when it is given). An executable (exe) is never skipped.
type hostSource struct {
	field, path    string
	dir, hash, exe bool
	sha            string
	max            int64
}

func (h holderHost) CheckSources(in Inputs, agentPath, agentSHA256 string) ([]ExeRecord, error) {
	s := in.Sources
	toolMax, agentMax := h.bounds()
	list := []hostSource{
		{field: "pasta", path: in.Executables.Pasta, hash: true, exe: true, max: toolMax},
		{field: "bwrap", path: in.Executables.Bwrap, hash: true, exe: true, max: toolMax},
		{field: "probe", path: in.Executables.Probe, hash: true, exe: true, max: toolMax},
		{field: "agent", path: agentPath, hash: true, exe: true, sha: agentSHA256, max: agentMax},
		{field: "sources.managed_settings", path: s.ManagedSettings, hash: true, sha: s.ManagedSettingsSHA256, max: maxManagedBytes},
		{field: "sources.instruction_file", path: s.InstructionFile, max: maxManagedBytes},
	}
	for _, d := range []struct{ field, p string }{
		{"sources.agent_install", s.AgentInstall}, {"sources.lead_skills", s.LeadSkills}, {"sources.git_identity_dir", s.GitIdentityDir},
		{"sources.qargi_install", s.QargiInstall}, {"sources.assignment_dir", s.AssignmentDir}, {"sources.projection_dir", s.ProjectionDir},
	} {
		list = append(list, hostSource{field: d.field, path: d.p, dir: true})
	}
	if d := s.GitInfoDir; d != "" {
		list = append(list, hostSource{field: "sources.git_info_dir", path: d, dir: true},
			hostSource{field: "sources.git_exclude_sha256", path: filepath.Join(d, profile.GitExcludeFileName), hash: true, sha: s.GitExcludeSHA256, max: maxExcludeBytes})
	}
	if sc := s.Seccomp; sc != nil {
		list = append(list, hostSource{field: "sources.seccomp", path: sc.File, hash: true, sha: sc.SHA256, max: maxSeccompBytes})
	}
	for _, p := range s.ExtraPlaceholders {
		list = append(list, hostSource{field: "sources.extra_placeholders", path: p.Source, dir: p.Dir})
	}
	ws := filepath.Dir(in.StateRoot)
	var exes []ExeRecord
	for _, src := range list {
		if !src.exe && (src.path == ws || below(src.path, ws)) {
			// The starter's to check: the holder cannot see the workspace. An
			// executable and the agent are never skipped (the judge refuses
			// them there): one the holder cannot open fails closed.
			continue
		}
		sum, size, err := h.check(src)
		switch {
		case err != nil:
			return nil, err
		case src.field == "agent" && sum != src.sha: // an empty pin matches no file
			return nil, fmt.Errorf("%w: its SHA-256 is not the inputs' agent.sha256", ErrAgentDigest)
		case src.sha != "" && sum != src.sha:
			return nil, inputsErr(src.field, "the file's SHA-256 is not the one the inputs give")
		case src.exe:
			exes = append(exes, ExeRecord{Name: src.field, Path: src.path, SHA256: sum, Size: size})
		}
	}
	return exes, nil
}

// check opens one source by the read rule and judges it on its descriptor.
func (h holderHost) check(src hostSource) (string, int64, error) {
	f, err := managedprovision.OpenTrusted(h.rule, src.path)
	if err != nil {
		return "", 0, inputsErr(src.field, "is not opened by the read rule: %v", err)
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", 0, inputsErr(src.field, "cannot stat: %v", err)
	}
	want := uint32(unix.S_IFREG)
	if src.dir {
		want = unix.S_IFDIR
	}
	switch {
	case st.Mode&unix.S_IFMT != want:
		return "", 0, inputsErr(src.field, "is not the %s its row binds", kindOf(src.dir))
	case st.Uid != h.rule.Owner || st.Mode&0o022 != 0:
		return "", 0, inputsErr(src.field, "is not the trusted owner's, or its group or others can write it")
	case !src.hash:
		return "", 0, nil
	case st.Size > src.max:
		return "", 0, inputsErr(src.field, "is larger than %d bytes", src.max)
	}
	d := sha256.New()
	n, err := io.Copy(d, io.LimitReader(f, src.max+1))
	if err != nil || n > src.max {
		return "", 0, inputsErr(src.field, "cannot be read within its bound")
	}
	return hex.EncodeToString(d.Sum(nil)), n, nil
}

func kindOf(dir bool) string {
	if dir {
		return "folder"
	}
	return "regular file"
}

func (h holderHost) HostRows(pin profile.Inputs) (map[string]string, map[string]bool, error) {
	binds, err := pin.Binds()
	if err != nil {
		return nil, nil, err
	}
	lstat := h.lstat
	if lstat == nil {
		lstat = unix.Lstat
	}
	sources, present := map[string]string{}, map[string]bool{}
	for _, b := range binds {
		switch {
		case b.Kind == profile.KindSymlink && b.Optional:
			// Only a missing entry is absent; any other lookup failure (EIO,
			// EACCES, ELOOP) says nothing of the row and refuses.
			var st unix.Stat_t
			switch err := lstat(b.Inside, &st); {
			case err == nil:
				present[b.Inside] = true
			case errors.Is(err, unix.ENOENT):
				present[b.Inside] = false
			default:
				return nil, nil, fmt.Errorf("the optional row of the host at %s cannot be looked up: %w", b.Inside, err)
			}
		case b.Kind == profile.KindRoBind && b.SourceRole == profile.RoleHost:
			real, err := filepath.EvalSymlinks(b.Source)
			if err != nil && b.Optional && errors.Is(err, unix.ENOENT) {
				present[b.Inside] = false
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("the row of the host at %s does not resolve: %w", b.Inside, err)
			}
			sources[b.Inside] = real
			if b.Optional {
				present[b.Inside] = true
			}
		}
	}
	return sources, present, nil
}
