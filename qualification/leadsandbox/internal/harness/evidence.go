//go:build linux && amd64

package harness

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/plan"
)

// EvidenceFormat is the version of the evidence files. Format 2 added, to
// plan.json, the walks of the plan's pass-through step ("walks") and the
// descriptor a mount is bound from ("fd"); and to the bind sources of
// summary.json, per source, whether the plan binds it from a descriptor
// ("bound_by_descriptor"), the descriptor and the walk ("descriptor",
// "walk_root", "walk_rel", "walk_type"), the fact about its type
// ("has_expected_type"), and for all of them the verifier's fact
// "no_ataniq_source_bound_by_path". Format 3 added, to summary.json, the facts
// of case S21 ("planted_paths"), present only when the case was requested. No
// key of an earlier format was removed or changed its meaning.
const EvidenceFormat = 3

// The evidence files of an attempt folder.
const (
	FilePlan     = "plan.json"
	FileSpec     = "spec.json"
	FileReport   = "report.json"
	FileOutside  = "outside.json"
	FileTerminal = "terminal.log"
	FileSummary  = "summary.json"
	// FileReportFIFO is the report channel; it is removed when the run ends.
	FileReportFIFO = "report.fifo"
	// DirChannel holds the report FIFO and nothing else; it is removed with
	// the FIFO when the run ends.
	DirChannel = "channel"
	// DirBound holds what the plan binds from the harness: the resolv.conf
	// and the folder of the probe spec.
	DirBound = "bound"
)

// The evidence is facts, status and errno. No key of it says that the profile
// passed, is qualified or is supported, and a test checks that no key does.

// PlanEvidence is plan.json: the plan as generated and verified.
type PlanEvidence struct {
	Format int      `json:"format"`
	Argv   []string `json:"argv"`
	// EnvNames are the names of the allowlist; the values that the profile
	// defines are also in the --setenv operands of the argument vector.
	EnvNames []string        `json:"env_names"`
	Mounts   []MountEvidence `json:"mounts"`
	Files    []FileEvidence  `json:"files"`
	// Walks are the bind sources the plan's pass-through step walks to by
	// handle, one per bind source Ataniq supplies, with the descriptor the
	// source is bound from.
	Walks   []WalkEvidence `json:"walks"`
	Notes   []string       `json:"notes"`
	WorkDir string         `json:"work_dir"`
	// Digest is the digest of the profile (profile.Inputs.Digest).
	Digest string `json:"digest"`
}

// MountEvidence is one emitted row of the bind table.
type MountEvidence struct {
	Kind   string `json:"kind"`
	Inside string `json:"inside"`
	Source string `json:"source,omitempty"`
	// FD is the descriptor the plan binds the row from (--bind-fd,
	// --ro-bind-fd); absent for a row that is bound by path (a row of the
	// host) or has no source.
	FD           int  `json:"fd,omitempty"`
	LeadWritable bool `json:"lead_writable,omitempty"`
	Optional     bool `json:"optional,omitempty"`
}

// The types a walk binds.
const (
	WalkFolder = "folder"
	WalkFile   = "file"
)

// WalkEvidence is one walk of the plan's pass-through step: the folder the
// step opens without following a link, the path it walks beneath that handle,
// the type the source must have there and the descriptor the source is placed
// at, which is the one bubblewrap is told to bind the row from.
type WalkEvidence struct {
	FD     int    `json:"fd"`
	Inside string `json:"inside"`
	Root   string `json:"root"`
	Rel    string `json:"rel"`
	// Type is "folder" or "file" (a regular file).
	Type string `json:"type"`
}

func walkType(dir bool) string {
	if dir {
		return WalkFolder
	}
	return WalkFile
}

// FileEvidence is a descriptor the plan's pass-through step opens.
type FileEvidence struct {
	FD      int    `json:"fd"`
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	Purpose string `json:"purpose"`
	SHA256  string `json:"sha256,omitempty"`
}

func planEvidence(p *plan.Plan) PlanEvidence {
	e := PlanEvidence{
		Format: EvidenceFormat, Argv: append([]string{}, p.Argv...), Notes: append([]string{}, p.Notes...),
		WorkDir: p.WorkDir, Digest: p.Digest, EnvNames: []string{}, Mounts: []MountEvidence{}, Files: []FileEvidence{}, Walks: []WalkEvidence{},
	}
	for _, v := range p.Env {
		e.EnvNames = append(e.EnvNames, v.Name)
	}
	sort.Strings(e.EnvNames)
	for _, m := range p.Mounts {
		e.Mounts = append(e.Mounts, MountEvidence{Kind: string(m.Kind), Inside: m.Inside, Source: m.Source, FD: m.FD, LeadWritable: m.LeadWritable, Optional: m.Optional})
	}
	for _, w := range p.Walks {
		e.Walks = append(e.Walks, WalkEvidence{FD: w.FD, Inside: w.Inside, Root: w.Root, Rel: w.Rel, Type: walkType(w.Dir)})
	}
	for _, f := range p.Files {
		e.Files = append(e.Files, FileEvidence{FD: f.FD, Path: f.Path, Mode: string(f.Mode), Purpose: f.Purpose, SHA256: f.SHA256})
	}
	return e
}

// ReportOutcome says what came through the report channel.
type ReportOutcome string

// The outcomes of the wait for the report.
const (
	// ReportLineRead: a line was read and the strict parser accepted it. The
	// results are the probe's own statuses.
	ReportLineRead ReportOutcome = "line-read"
	// ReportRefused: a line or bytes came and the parser refused them.
	ReportRefused ReportOutcome = "refused-line"
	// ReportTimeLimit: nothing complete came within the time limit.
	ReportTimeLimit ReportOutcome = "time-limit"
	// ReportExitedFirst: the process exited and the channel closed with no
	// report.
	ReportExitedFirst ReportOutcome = "exited-before-report"
	// ReportInterrupted: the run was interrupted.
	ReportInterrupted ReportOutcome = "interrupted"
	// ReportNotLaunched: nothing was launched.
	ReportNotLaunched ReportOutcome = "not-launched"
)

// ReportEvidence is report.json: what the probe reported, or what came
// instead.
type ReportEvidence struct {
	Format  int           `json:"format"`
	Outcome ReportOutcome `json:"outcome"`
	// Detail is the parser's reason for a refused line, or a note. Bounded
	// and escaped.
	Detail string `json:"detail,omitempty"`
	// LineBytes is the length of what the channel delivered.
	LineBytes int `json:"line_bytes"`
	// LineExcerpt is the start of a refused line, escaped.
	LineExcerpt string `json:"line_excerpt,omitempty"`
	// Digest is the report's profile digest and DigestMatches says whether it
	// equals the spec's.
	Digest        string          `json:"digest,omitempty"`
	DigestMatches *bool           `json:"digest_matches,omitempty"`
	Results       []assert.Result `json:"results"`
	// TrailingBytes is the fact asked after the stop: true when the report
	// channel held any byte after the accepted line (a failure of the
	// start), false when it held none. It is absent when no line was
	// accepted, because nothing was asked.
	TrailingBytes *bool `json:"report_trailing_bytes,omitempty"`
}

// CanaryEvidence is what the canary counted.
type CanaryEvidence struct {
	TCPHits      int64 `json:"tcp_hits"`
	TCP2Hits     int64 `json:"tcp2_hits"`
	AbstractHits int64 `json:"abstract_hits"`
	AcceptErrors int64 `json:"accept_errors"`
	Stopped      bool  `json:"stopped"`
}

// OutsideEvidence is outside.json: the results of the checks the harness
// makes on the host after the probe has reported.
type OutsideEvidence struct {
	Format  int             `json:"format"`
	Results []assert.Result `json:"results"`
	Canary  CanaryEvidence  `json:"canary"`
}

// ExitEvidence is how the first process ended.
type ExitEvidence struct {
	Launched bool `json:"launched"`
	// Exited is false when the process was still there at the time limit (or
	// the run was interrupted first); Code is then -1 and Signal and Error are
	// empty, and AfterStop may say how the stop ended it.
	Exited bool   `json:"exited"`
	Code   int    `json:"code"`
	Signal string `json:"signal,omitempty"`
	Error  string `json:"error,omitempty"`
	// AfterStop is how the first process ended when it was still there at the
	// time limit and the stop rule ended it. It is absent when the process
	// had ended before, and when it was still there after the stop.
	AfterStop *EndEvidence `json:"after_stop,omitempty"`
}

// EndEvidence is how a process ended: its exit code, or the signal that ended
// it (the code is then -1).
type EndEvidence struct {
	Code   int    `json:"code"`
	Signal string `json:"signal,omitempty"`
	Error  string `json:"error,omitempty"`
}

// TerminalEvidence counts the terminal output.
type TerminalEvidence struct {
	CapturedBytes int   `json:"captured_bytes"`
	TotalBytes    int64 `json:"total_bytes"`
	DroppedBytes  int64 `json:"dropped_bytes"`
	// MarkerSeen is set only when the default scratch command ran: whether
	// its marker is in the captured output.
	MarkerSeen *bool `json:"marker_seen,omitempty"`
}

// ResolvEvidence is what the resolv.conf derivation found.
type ResolvEvidence struct {
	Source          string   `json:"source,omitempty"`
	Nameservers     int      `json:"nameservers"`
	DroppedLoopback int      `json:"dropped_loopback"`
	Notes           []string `json:"notes,omitempty"`
}

// CaseResult is one result a case speaks to.
type CaseResult struct {
	ID     string        `json:"id"`
	Status assert.Status `json:"status"`
}

// CaseEvidence is the facts one requested case speaks to.
type CaseEvidence struct {
	Case    string       `json:"case"`
	Results []CaseResult `json:"results"`
	// Notes say what else in the evidence bears on the case.
	Notes []string `json:"notes,omitempty"`
}

// BindSourceFact is what the check of one bind source of the plan found (rule
// G1).
type BindSourceFact struct {
	// Inside is where the plan binds the source; Source is the path the plan
	// binds there: for a row Ataniq supplies the path of the inputs (which
	// the resolution found to be its real path), for a row of the host the
	// real path it resolved to (/etc/localtime is often a link).
	Inside string `json:"inside"`
	Source string `json:"source"`
	// CheckedPath is the path the check opened. It is Source for every row:
	// the path that is bound is the path that is checked.
	CheckedPath string `json:"checked_path"`
	// BoundByDescriptor says how the plan binds the source: true when it is
	// bound from a descriptor that the plan's pass-through step walks to by
	// handle (--bind-fd, --ro-bind-fd), which holds for every source Ataniq
	// supplies; false when it is bound by path, which holds for a row of the
	// host. It is what the plan says, from the plan: that bubblewrap mounts
	// the object behind the descriptor is not a fact of this record.
	BoundByDescriptor bool `json:"bound_by_descriptor"`
	// Descriptor is the number the source is bound from, WalkRoot the folder
	// the step opens without following a link, WalkRel the path it walks
	// beneath that handle and WalkType what the source must be there
	// ("folder" or "file"). All four are absent for a source bound by path.
	// The harness has checked that this walk is the one the check of the
	// source made.
	Descriptor int    `json:"descriptor,omitempty"`
	WalkRoot   string `json:"walk_root,omitempty"`
	WalkRel    string `json:"walk_rel,omitempty"`
	WalkType   string `json:"walk_type,omitempty"`
	// NoSymbolicLinkComponent is the fact: the check walked to the path without
	// following a link in any component, and no component of it, the last
	// included, is one. A source below the state root is walked beneath the
	// state root's handle (the state root's own path is looked up from the root
	// of the file system without following a link); any other source from the
	// root of the file system. False says a component is a link (Problem says
	// where). Absent when the check found another problem (a missing source, a
	// source it could not read, or one of the wrong type: the walk stopped
	// there, or never reached the type), which says nothing about links, and
	// when the report of the check was cut short and does not say.
	NoSymbolicLinkComponent *bool `json:"no_symbolic_link_component,omitempty"`
	// HasExpectedType is the fact about the type of a source Ataniq supplies,
	// read by the check from the descriptor it opened: true when the source is
	// what the row binds (a folder, or a regular file), false when the check
	// refused it as something else (a file for a folder, a folder for a file,
	// a FIFO, a socket, a device, or a path below something that is no
	// folder; Problem says which). Absent for a row of the host, whose type
	// the check does not look at, when the check found a link or another
	// problem before it reached the type, and when its report was cut short.
	HasExpectedType *bool `json:"has_expected_type,omitempty"`
	// Problem is the check's reason, bounded and escaped, when it found one.
	Problem string `json:"problem,omitempty"`
}

// BindSourcesEvidence is what the harness knows of the bind sources of the plan
// (rule G1): each one with the fact from the check without following links, and
// the fact from the plan's own verifier.
type BindSourcesEvidence struct {
	// LinksChecked says the step check-bind-sources ran: the facts of Sources
	// are from it. When it is false, Sources is empty and nothing was checked.
	LinksChecked bool `json:"links_checked"`
	// Sources lists every bind source of the plan, in the order of its mounts.
	Sources []BindSourceFact `json:"sources"`
	// NoSourceInReadWriteSource is the fact from plan.Verify: no bind source
	// lies in or below the source of a read-write bind, a folder the lead can
	// write. Absent when the plan was not built or verified.
	NoSourceInReadWriteSource *bool `json:"no_source_in_read_write_source,omitempty"`
	// NoAtaniqSourceBoundByPath is the fact from plan.Verify about the text
	// of the plan: no bind source Ataniq supplies is bound by path, each is
	// bound from a descriptor paired with a walk of the pass-through step, and
	// each walk is the one the inputs give. False when the verifier found a
	// source bound by path, a descriptor without its walk or used twice, or
	// another walk. Absent when the plan was not built or verified.
	NoAtaniqSourceBoundByPath *bool `json:"no_ataniq_source_bound_by_path,omitempty"`

	// ArgvBindCount is the number of mounts with a source (--ro-bind, --bind,
	// --ro-bind-fd, --bind-fd) in the bubblewrap arguments, counted from their
	// text and not from the table the facts of Sources are made from. Absent
	// when no plan was built, or when ArgvProblem says the arguments could not
	// be read back.
	ArgvBindCount *int `json:"argv_bind_count,omitempty"`
	// FactsComplete says every source-bearing mount of the arguments has
	// exactly one fact in Sources, from the same source, and no fact stands
	// for a mount the arguments do not make. Absent when the check that makes
	// the facts did not run (LinksChecked is false) or the count is absent.
	FactsComplete *bool `json:"facts_complete,omitempty"`
	// OmittedFacts are the insides the arguments bind from a source with no
	// fact in Sources; UnexpectedFacts the insides with a fact the arguments
	// do not account for; MismatchedFacts the insides whose fact names another
	// source than the arguments bind.
	OmittedFacts    []string `json:"omitted_facts,omitempty"`
	UnexpectedFacts []string `json:"unexpected_facts,omitempty"`
	MismatchedFacts []string `json:"mismatched_facts,omitempty"`
	// ArgvProblem is why the arguments could not be read back for the count.
	ArgvProblem string `json:"argv_problem,omitempty"`
}

// PlantFact is what case S21 found for one path and one kind of plant: a
// symbolic link, or an entry of the wrong type, planted by the harness in a
// scratch folder at a path the start walk looks at, with the start checked
// against it. Nothing is launched.
type PlantFact struct {
	// Runtime is the runtime whose start was checked; OtherRuntime says it is
	// not the configured one.
	Runtime      string `json:"runtime"`
	OtherRuntime bool   `json:"other_runtime"`
	// Inside is the bind target inside, Path the host path that was planted
	// and Expected the type that belongs there ("folder" or "file").
	Inside   string `json:"inside"`
	Path     string `json:"path"`
	Expected string `json:"expected_type"`
	// Plant is "symbolic-link" or "wrong-type"; PlantedAs says what was made.
	Plant     string `json:"plant"`
	PlantedAs string `json:"planted_as,omitempty"`
	// Planted says the plant was made. When it was not, Detail says why and
	// the status is not-checked.
	Planted bool `json:"planted"`
	// StartRefused says whether any check of the start refused; RefusedBy
	// names the steps that did and ChecksRun every check that was made.
	// Absent when nothing was planted.
	StartRefused *bool    `json:"start_refused,omitempty"`
	RefusedBy    []string `json:"refused_by,omitempty"`
	ChecksRun    []string `json:"checks_run,omitempty"`
	// ProblemKind ("symbolic-link", "wrong-type", "missing" or "other") and
	// ProblemPath are the problem the start walk reported for the planted
	// path, and the path it names; absent when it reported none for it.
	ProblemKind string `json:"problem_kind,omitempty"`
	ProblemPath string `json:"problem_path,omitempty"`
	// Launched is always false: the case never launches.
	Launched bool `json:"launched"`
	// Restored says the original entry was put back and found to be the same
	// entry (or the path to be absent, as it was). Absent when nothing was
	// planted.
	Restored *bool `json:"restored,omitempty"`
	// Status is ok when the start was refused with a problem of the kind of
	// the plant that names the planted path, failed when it was not, and
	// not-checked when the plant could not be made or the path not restored.
	Status assert.Status `json:"status"`
	Detail string        `json:"detail,omitempty"`
}

// PlantNotCovered is a path of the other runtime's start walk that the case
// did not plant, and why.
type PlantNotCovered struct {
	Runtime string `json:"runtime"`
	Inside  string `json:"inside,omitempty"`
	Path    string `json:"path,omitempty"`
	Reason  string `json:"reason"`
}

// PlantedPathsEvidence is what case S21 made and found. It is a stand-in for a
// lead that plants from inside: the harness plants from outside.
type PlantedPathsEvidence struct {
	// Ran says every plant was made or refused for a reason and every path was
	// restored. NotRun says why the case made no plant (a dry run, an earlier
	// step that failed, a start walk that was not clean before it began).
	Ran    bool   `json:"ran"`
	NotRun string `json:"not_run,omitempty"`
	// Launched is always false: the case never launches.
	Launched bool `json:"launched"`
	// FoldersAsFound says the start walk was clean again after the last path
	// was restored. Absent when the case did not get that far.
	FoldersAsFound *bool `json:"folders_as_found,omitempty"`
	// OtherRuntime is the runtime whose start the case also checked, by the
	// walk alone, at the paths in folders the configuration names.
	OtherRuntime string            `json:"other_runtime,omitempty"`
	Plants       []PlantFact       `json:"plants"`
	NotCovered   []PlantNotCovered `json:"not_covered"`

	// ArgvMountPoints is the number of mount points the bubblewrap arguments
	// make inside a folder bound read-write, computed from their text and not
	// from mountpoints.List, which is the list the start walk and this case
	// both use. Absent when the arguments could not be read back (ArgvProblem)
	// or the case did not get as far as listing the paths.
	ArgvMountPoints *int `json:"argv_mount_points,omitempty"`
	// PathsCovered says the configured runtime's plants are at exactly those
	// mount points and the folders between a read-write root and one of them
	// (the tree's .git). Absent when ArgvMountPoints is.
	PathsCovered *bool `json:"paths_covered,omitempty"`
	// UnplantedPoints are the mount points of the arguments the case did not
	// list for a plant (a path the start walk does not look at either);
	// UnexpectedPaths are the listed paths that are no mount point of the
	// arguments.
	UnplantedPoints []string `json:"unplanted_points,omitempty"`
	UnexpectedPaths []string `json:"unexpected_paths,omitempty"`
	// ArgvProblem is why the arguments could not be read back.
	ArgvProblem string `json:"argv_problem,omitempty"`
}

// Summary is summary.json.
type Summary struct {
	Format  int    `json:"format"`
	DryRun  bool   `json:"dry_run"`
	Attempt string `json:"attempt"`
	Start   string `json:"start"`
	End     string `json:"end"`

	Runtime        string `json:"runtime"`
	RuntimeVersion string `json:"runtime_version"`
	// ProfileDigest is the digest of the profile (profile.Inputs.Digest).
	ProfileDigest string `json:"profile_digest,omitempty"`

	Versions    ToolVersions `json:"versions"`
	Executables []ExeRecord  `json:"executables"`
	Steps       []StepRecord `json:"steps"`

	Exit     ExitEvidence     `json:"exit"`
	Stop     StopEvidence     `json:"stop"`
	Report   ReportOutcome    `json:"report_outcome"`
	Canary   CanaryEvidence   `json:"canary"`
	Terminal TerminalEvidence `json:"terminal"`
	Resolv   ResolvEvidence   `json:"resolv_conf"`
	// BindSources are the bind sources of the plan with the facts of rule G1.
	BindSources BindSourcesEvidence `json:"bind_sources"`
	// PlantedPaths are the facts of case S21; present only when the case was
	// requested.
	PlantedPaths *PlantedPathsEvidence `json:"planted_paths,omitempty"`
	// Notes are facts the steps found that no other field holds (a source
	// whose real path differs from its name, for example).
	Notes []string `json:"notes,omitempty"`
	// Cases are the requested cases, with the facts each speaks to.
	Cases []CaseEvidence `json:"cases"`
	// Files lists the evidence files written next to the summary.
	Files []string `json:"files"`
}

// writeFile creates dir/name exclusively with mode 0600 (never replacing, never
// following a link), writes data, syncs the file and then the folder.
func writeFile(dir, name string, data []byte) error {
	return writeFileMode(dir, name, data, 0o600)
}

func writeFileMode(dir, name string, data []byte, mode os.FileMode) error {
	p := dir + "/" + name
	fd, err := unix.Open(p, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_NOCTTY|unix.O_CLOEXEC, uint32(mode))
	if err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), p)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("sync %s: %w", name, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", name, err)
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open folder %s: %w", dir, err)
	}
	defer unix.Close(fd)
	if err := unix.Fsync(fd); err != nil {
		return fmt.Errorf("sync folder %s: %w", dir, err)
	}
	return nil
}

func marshal(v any) ([]byte, error) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
