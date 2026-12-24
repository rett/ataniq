package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake"
	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/verify"
)

// Version is the one version of the format.
const Version = 1

// MaxFileBytes is the largest policy file: 64 KiB.
const MaxFileBytes = 64 << 10

// Limits of the lists of a policy.
const (
	// MaxPatterns is the most patterns of the ordinary list, and of the
	// owner-first list.
	MaxPatterns = execconfig.MaxAdditions
	// MaxTargets is the most target patterns.
	MaxTargets = 16
	// MaxGates is the most gates.
	MaxGates = 8
	// MaxMarkers is the most markers, MinMarkerBytes and MaxMarkerBytes the
	// bounds of one decoded marker.
	MaxMarkers     = 64
	MinMarkerBytes = 8
	MaxMarkerBytes = 256
	// MaxLoginNames is the most login names, MaxLoginNameBytes the longest.
	MaxLoginNames     = 64
	MaxLoginNameBytes = 255
)

// The ceilings of the numbers of a policy. Every number is at least 1 and at
// most its ceiling.
const (
	MaxFetchSource         int64 = 64 << 30 // max_source, bytes
	MaxFetchStaged         int64 = 64 << 30 // max_staged, bytes
	MaxFetchMirror         int64 = 1 << 40  // max_mirror, bytes
	MaxFetchTimeoutSeconds int64 = 24 * 60 * 60
	MaxScreenCommits       int64 = 100000
	MaxScreenBlobBytes     int64 = 1 << 30
	// The numbers of a small change cannot pass what one review reads.
	MaxSmallCommits    int64 = intake.DefaultMaxCommits
	MaxSmallPaths      int64 = intake.DefaultMaxPaths
	MaxSmallPatchBytes int64 = intake.DefaultMaxDiffBytes
	MaxSmallFileBytes  int64 = 1 << 30
)

// Fetch holds the limits of one fetch of the lead's work.
type Fetch struct {
	MaxSource, MaxStaged, MaxMirror int64
	Timeout                         time.Duration
}

// Screen holds the numbers and the login names of the arrival screen. The
// markers are given by [Policy.Markers].
type Screen struct {
	MaxCommits, MaxBlobBytes int64
	LoginNames               []string
}

// Small holds the bounds of a small change: a change over any of them is
// not ordinary.
type Small struct {
	MaxCommits, MaxPaths, MaxPatchBytes, MaxFileBytes int64
}

// Policy is a project's policy, read and checked. It is read-only: every
// accessor returns a copy.
type Policy struct {
	digest     string
	project    string
	role       string
	template   string
	fetch      Fetch
	screen     Screen
	markers    [][]byte
	ordinary   []wholePath
	ownerFirst execconfig.Set
	targets    []target
	small      Small
	gates      []verify.Gate
}

type fileJSON struct {
	Version        int        `json:"version"`
	Project        string     `json:"project"`
	Role           string     `json:"role"`
	TemplateSHA256 string     `json:"template_sha256"`
	Fetch          fetchJSON  `json:"fetch"`
	Screen         screenJSON `json:"screen"`
	Ordinary       []string   `json:"ordinary"`
	OwnerFirst     []string   `json:"owner_first"`
	Targets        []string   `json:"targets"`
	Small          smallJSON  `json:"small"`
	Gates          []gateJSON `json:"gates"`
}

type fetchJSON struct {
	MaxSource      int64 `json:"max_source"`
	MaxStaged      int64 `json:"max_staged"`
	MaxMirror      int64 `json:"max_mirror"`
	TimeoutSeconds int64 `json:"timeout_seconds"`
}

type screenJSON struct {
	MaxCommits   int64    `json:"max_commits"`
	MaxBlobBytes int64    `json:"max_blob_bytes"`
	LoginNames   []string `json:"login_names"`
	MarkersHex   []string `json:"markers_hex"`
}

type smallJSON struct {
	MaxCommits    int64 `json:"max_commits"`
	MaxPaths      int64 `json:"max_paths"`
	MaxPatchBytes int64 `json:"max_patch_bytes"`
	MaxFileBytes  int64 `json:"max_file_bytes"`
}

type gateJSON struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// Parse reads a policy file's bytes strictly and checks every rule (see the
// package comment). An unknown key, one that differs from the format's only
// in letter case, a key twice, a missing key, a null, bytes after the value,
// bytes that are not UTF-8 and more than [MaxFileBytes] are errors.
func Parse(data []byte) (*Policy, error) {
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("policy: the file has more than %d bytes", MaxFileBytes)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("policy: the file is not UTF-8")
	}
	if err := checkShape(data); err != nil {
		return nil, err
	}
	var f fileJSON
	if err := decodeStrict(data, &f); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	p := &Policy{digest: hex.EncodeToString(sum[:])}
	if err := p.fill(f); err != nil {
		return nil, err
	}
	return p, nil
}

// number checks that v is at least 1 and at most ceiling.
func number(name string, v, ceiling int64) error {
	if v < 1 || v > ceiling {
		return fmt.Errorf("policy: %s is %d; it must be from 1 to %d", name, v, ceiling)
	}
	return nil
}

// fill checks f and sets p from it.
func (p *Policy) fill(f fileJSON) error {
	if f.Version != Version {
		return fmt.Errorf("policy: version %d is not %d", f.Version, Version)
	}
	if !sandboxplan.ValidName(f.Project) || !sandboxplan.ValidName(f.Role) {
		return errors.New("policy: project and role are names of [a-z0-9][a-z0-9-]{0,62}")
	}
	if !isHex64(f.TemplateSHA256) {
		return errors.New("policy: template_sha256 is not 64 lower-case hex digits")
	}
	p.project, p.role, p.template = f.Project, f.Role, f.TemplateSHA256

	for _, n := range []struct {
		name    string
		v, ceil int64
	}{
		{"fetch.max_source", f.Fetch.MaxSource, MaxFetchSource},
		{"fetch.max_staged", f.Fetch.MaxStaged, MaxFetchStaged},
		{"fetch.max_mirror", f.Fetch.MaxMirror, MaxFetchMirror},
		{"fetch.timeout_seconds", f.Fetch.TimeoutSeconds, MaxFetchTimeoutSeconds},
		{"screen.max_commits", f.Screen.MaxCommits, MaxScreenCommits},
		{"screen.max_blob_bytes", f.Screen.MaxBlobBytes, MaxScreenBlobBytes},
		{"small.max_commits", f.Small.MaxCommits, MaxSmallCommits},
		{"small.max_paths", f.Small.MaxPaths, MaxSmallPaths},
		{"small.max_patch_bytes", f.Small.MaxPatchBytes, MaxSmallPatchBytes},
		{"small.max_file_bytes", f.Small.MaxFileBytes, MaxSmallFileBytes},
	} {
		if err := number(n.name, n.v, n.ceil); err != nil {
			return err
		}
	}
	p.fetch = Fetch{MaxSource: f.Fetch.MaxSource, MaxStaged: f.Fetch.MaxStaged, MaxMirror: f.Fetch.MaxMirror,
		Timeout: time.Duration(f.Fetch.TimeoutSeconds) * time.Second}
	p.small = Small(f.Small)

	if len(f.Screen.LoginNames) > MaxLoginNames {
		return fmt.Errorf("policy: more than %d login names", MaxLoginNames)
	}
	for i, n := range f.Screen.LoginNames {
		if n == "" || len(n) > MaxLoginNameBytes || strings.ContainsAny(n, "/\x00") {
			return fmt.Errorf("policy: login name %d is empty, longer than %d bytes, or holds a slash or a NUL", i+1, MaxLoginNameBytes)
		}
	}
	p.screen = Screen{MaxCommits: f.Screen.MaxCommits, MaxBlobBytes: f.Screen.MaxBlobBytes,
		LoginNames: append([]string(nil), f.Screen.LoginNames...)}
	if len(f.Screen.MarkersHex) > MaxMarkers {
		return fmt.Errorf("policy: more than %d markers", MaxMarkers)
	}
	for i, m := range f.Screen.MarkersHex {
		b, err := hex.DecodeString(m)
		if err != nil || len(b) < MinMarkerBytes || len(b) > MaxMarkerBytes {
			return fmt.Errorf("policy: marker %d is not hex of %d to %d bytes", i+1, MinMarkerBytes, MaxMarkerBytes)
		}
		p.markers = append(p.markers, b)
	}

	if len(f.Ordinary) > MaxPatterns || len(f.OwnerFirst) > MaxPatterns {
		return fmt.Errorf("policy: more than %d patterns in ordinary or owner_first", MaxPatterns)
	}
	for _, o := range f.Ordinary {
		w, err := compileOrdinary(o)
		if err != nil {
			return fmt.Errorf("policy: ordinary: %w", err)
		}
		p.ordinary = append(p.ordinary, w)
	}
	set, err := execconfig.Default().With(f.OwnerFirst)
	if err != nil {
		return fmt.Errorf("policy: owner_first: %w", err)
	}
	p.ownerFirst = set

	if len(f.Targets) < 1 || len(f.Targets) > MaxTargets {
		return fmt.Errorf("policy: targets holds 1 to %d patterns", MaxTargets)
	}
	for _, t := range f.Targets {
		c, err := compileTarget(t)
		if err != nil {
			return err
		}
		p.targets = append(p.targets, c)
	}

	if len(f.Gates) < 1 || len(f.Gates) > MaxGates {
		return fmt.Errorf("policy: gates holds 1 to %d gates", MaxGates)
	}
	seen := map[string]bool{}
	for _, g := range f.Gates {
		gate, err := verify.ShellGate(g.Name, g.Command)
		if err != nil {
			return fmt.Errorf("policy: %w", err)
		}
		if seen[gate.Name] {
			return fmt.Errorf("policy: gate %s twice", gate.Name)
		}
		seen[gate.Name] = true
		p.gates = append(p.gates, gate)
	}
	return nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Digest is the lower-case hex SHA-256 of the exact bytes the policy was
// read from.
func (p *Policy) Digest() string { return p.digest }

// Project is the project the policy is for.
func (p *Policy) Project() string { return p.project }

// Role is the role of the lead whose work the policy judges.
func (p *Policy) Role() string { return p.role }

// TemplateSHA256 is the SHA-256 of the sandbox template the fetch must use,
// lower-case hex.
func (p *Policy) TemplateSHA256() string { return p.template }

// Fetch returns the limits of a fetch.
func (p *Policy) Fetch() Fetch { return p.fetch }

// Screen returns the numbers and the login names of the arrival screen.
func (p *Policy) Screen() Screen {
	s := p.screen
	s.LoginNames = append([]string(nil), s.LoginNames...)
	return s
}

// Markers returns the decoded markers, each a copy.
func (p *Policy) Markers() [][]byte {
	out := make([][]byte, 0, len(p.markers))
	for _, m := range p.markers {
		out = append(out, append([]byte(nil), m...))
	}
	return out
}

// Small returns the bounds of a small change.
func (p *Policy) Small() Small { return p.small }

// Ordinary returns the matcher of the ordinary list, for
// intake.Request.Ordinary: true only when one pattern of the list matches
// the whole path (see the package comment). It never calls
// execconfig.Set.Match, whose patterns match a run of elements anywhere.
func (p *Policy) Ordinary() func(path string) bool {
	list := p.ordinary
	return func(path string) bool { return ordinaryPath(list, path) }
}

// OwnerFirst returns the rules whose paths always come to the owner first,
// for intake.Request.Rules: the built-in set with the owner_first patterns
// added.
func (p *Policy) OwnerFirst() execconfig.Set { return p.ownerFirst }

// Gates returns the gates, each written as /bin/sh -c COMMAND
// ([verify.ShellGate]), in order.
func (p *Policy) Gates() []verify.Gate {
	out := make([]verify.Gate, 0, len(p.gates))
	for _, g := range p.gates {
		out = append(out, verify.Gate{Name: g.Name, Argv: append([]string(nil), g.Argv...)})
	}
	return out
}

// PlanDigest is [verify.PlanDigest] of the gates, for
// intake.IntegrateRequest.PlanDigest.
func (p *Policy) PlanDigest() string { return verify.PlanDigest(p.gates) }

// Lower returns the number a command uses for a limit whose policy value is
// policy, when the flag name gave flag: the policy's value when flag is 0
// (not given), flag when it is from 1 to policy, and an error otherwise. A
// flag may only lower the policy's number, never raise it.
func Lower(name string, flag, policy int64) (int64, error) {
	switch {
	case flag == 0:
		return policy, nil
	case flag < 0:
		return 0, fmt.Errorf("policy: --%s must not be negative", name)
	case flag > policy:
		return 0, fmt.Errorf("policy: --%s %d is over the policy's %d; a flag may only lower it", name, flag, policy)
	}
	return flag, nil
}
