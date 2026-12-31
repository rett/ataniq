package profile

import (
	"path"
	"strconv"
	"strings"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// IdentityMode says who the lead is inside the sandbox.
type IdentityMode string

const (
	// IdentityRoot is UID and GID 0 inside, mapped to the owner outside, as
	// tested for the design. Tools that run as UID 0 are untested.
	IdentityRoot IdentityMode = "root"
	// IdentityOwner is the stated fallback: the owner's own ids inside.
	IdentityOwner IdentityMode = "owner"
	// IdentityUser is a fixed ordinary user inside, UserUID and UserGID with
	// the name UserName, mapped to the owner outside. It takes no id and no
	// name from the caller, and the sandbox shows a passwd and a group file of
	// its own (UserFiles). A lead in this mode can run the bubblewrap-based
	// tools (its own nested sandboxes) that fail under the root mode's UID 0; a
	// bare nested namespace starts in any mode.
	IdentityUser IdentityMode = "user"
)

// Placeholder is an extra bind target in the lead's work tree, bound read-only
// from a host path over the tree. It is a lead-writable target, so it is made
// by Ataniq before the lead's first run and never by bubblewrap at start.
type Placeholder struct {
	// Rel is the target relative to the tree: clean, not above the tree, not
	// the .git folder or below it.
	Rel string
	// Source is the host path bound over it.
	Source string
	// Dir says the target is a folder (else a file).
	Dir bool
}

// Inputs is every host-side source the profile needs. Nothing here is read
// from the environment: the caller gives all of it, and Validate refuses what
// the profile cannot use. All host paths are absolute and clean, and the
// caller has resolved any symbolic link in them.
type Inputs struct {
	// StateRoot, Role and Project give the host layout (see Layout).
	StateRoot string
	Role      string
	Project   string

	// Workspace is the kind of the work tree; empty means WorkspaceClone.
	// Folder is the user's folder: required for WorkspacePlain and refused for
	// a clone, whose folder is Layout.Tree.
	Workspace WorkspaceKind
	Folder    PlainFolder

	// Runtime is the epoch's runtime and RuntimeVersion its pinned version.
	Runtime        Runtime
	RuntimeVersion string

	// Identity is the identity mode. OwnerUID, OwnerGID and OwnerUser are
	// given only for IdentityOwner (and then are required, and non-zero).
	Identity  IdentityMode
	OwnerUID  uint32
	OwnerGID  uint32
	OwnerUser string

	// AgentInstall is the agent's install folder for the pinned version.
	AgentInstall string
	// ProbeBinary is the static probe, bound at ProbeInside.
	ProbeBinary string
	// SpecDir is the folder that holds the probe spec, bound at SpecDirInside.
	SpecDir string

	// ManagedSettings is the managed-settings file written by Ataniq.
	// ManagedSettingsInside is where it appears: for claude it is
	// ClaudeManagedInside (empty means that, and no other path is accepted,
	// because claude reads its policy only there); for codex it must be
	// given, because the design names no path for codex's managed
	// configuration, and it must lie under /etc, outside every lead-writable
	// folder.
	ManagedSettings       string
	ManagedSettingsInside string
	// ManagedSettingsSHA256 is the SHA-256 (64 lower-case hex digits) of the
	// managed-settings file's content: required, and part of the digest,
	// because the file is the policy half of the profile. The package does
	// not read the file or compare the digest.
	ManagedSettingsSHA256 string

	// LeadSkills is the Ataniq-owned folder bound over the skills folder of
	// the config folder; InstructionFile is the Ataniq-owned instruction file
	// bound over its place in the config folder. Where ManagedPlaces gives
	// other places, on the read-only root, they are bound there.
	LeadSkills      string
	InstructionFile string

	// GitIdentityDir is the Ataniq-owned folder that holds the git identity
	// file, GitIdentityFileName ("config"), which the holder writes. The
	// folder is bound read-only at GitIdentityDirInside and GIT_CONFIG_GLOBAL
	// names the file in it, GitIdentityInside. The folder is bound, not the
	// file, because a bind of a single file keeps the file it was made from
	// when the holder replaces the file by rename. Everything in the folder
	// is readable inside, so it holds the identity file and nothing else.
	GitIdentityDir string

	// GitMeta is the Ataniq-owned folder of the tree's protected git files:
	// config (a file), hooks and info (folders). The tree's .git/config,
	// .git/hooks and .git/info are bound read-only over the tree from the
	// entries of this folder, not from the tree itself, because bubblewrap
	// follows a symbolic link in a bind source and the lead writes the tree.
	// It is required and must be Layout.GitMeta, <state>/leads/<role>/gitmeta:
	// beside the lead's home, config folder and tree, which are never bound
	// as a whole, so the lead cannot reach it, and below the state root, so
	// the holder's lookup from the state root without links covers its whole
	// path.
	//
	// For WorkspacePlain it is given exactly when the folder has a .git folder:
	// empty, the table has no .git row (HasGitRows).
	GitMeta string

	// GitInfoDir is optional, for IdentityUser only: a folder of the system's
	// that holds the file GitExcludeFileName ("exclude") and nothing else. When
	// it is set, the tree's .git/info is bound read-only from it (the role
	// RoleGitInfo) and not from the entry of GitMeta, so the lines can be
	// changed without a write below the state root. It lies outside the state
	// root, and it is refused together with extra placeholders, whose lines are
	// kept and checked in the entry of GitMeta.
	GitInfoDir string

	// QargiInstall is the Qargi install, bound at QargiInside.
	QargiInstall string

	// QargiRecordsInside is the inside path the lead's working Qargi records
	// are bound at, read-write: the path Qargi's layout names. It is
	// required, and the caller gives it, under the rules of checkRecords. The
	// host folder is not an input: it is Layout.QargiRecords,
	// <state>/leads/<role>/qargi, below the lead's own state folder, so that
	// every rule about another lead's state covers it (a folder the lead
	// writes at any other place could be, or lie above, a source that another
	// lead's sandbox binds).
	QargiRecordsInside string

	// AssignmentDir and ProjectionDir are written outside the sandbox and
	// bound read-only, each as a folder.
	AssignmentDir string
	ProjectionDir string

	// ResolvConf is the resolv.conf file the holder wrote.
	ResolvConf string

	// PasswdFile and GroupFile are the passwd and the group file the starter
	// wrote, with the content of IdentityMode.UserFiles. They are required for
	// IdentityUser and refused for every other mode, which binds the host's
	// own two files. The package does not read them.
	PasswdFile string
	GroupFile  string

	// EmptyInstruction and EmptySkills are the empty file and the empty folder
	// the starter made, which cover the places in the config folder when the
	// lead's own instruction file and skills lie on the read-only root. They are
	// required where ManagedPlaces is ok and refused everywhere else. The
	// package does not look at them: the starter makes them empty.
	EmptyInstruction string
	EmptySkills      string

	// MachineIDFile is the file the starter wrote with the lead's made-up
	// machine id (LeadMachineID), and EmptyMnt the empty folder it made for
	// MntInside. Both are required where IdentityMode.UserPlaces is true and
	// refused everywhere else. The package does not look at them.
	MachineIDFile string
	EmptyMnt      string

	// Network names the network policy of the sandbox: one that
	// sandboxnet.LookupPolicy knows, which are sandboxnet.PolicyOpen,
	// PolicyDropLocal (drop-local/1), PolicyProviderOnly1
	// (provider-only/1), PolicyProviderOnly (provider-only/2) and
	// PolicyProviderSocket (provider-socket/1). Any other name is refused.
	// Empty means PolicyOpen, the policy of scratch, canary and qualification
	// starts; a managed start names sandboxnet.ManagedPolicy. NetworkPolicy
	// resolves it: read the policy there and not from this field.
	Network sandboxnet.PolicyName

	// RenderGateDir is the host folder of the render broker's gate socket
	// (the host layout's RenderSocketDir), bound read-only at
	// RenderGateInside so that Qargi's gate inside reaches the socket
	// RenderGateSocketInside. It is optional: empty means the table has no
	// such row, and the digest of a table without it is the digest it had
	// before the row existed. Only a managed start names it, and a network
	// policy with an egress proxy refuses it. It must lie
	// outside the state root, and no other source may be, lie in or contain
	// it (see ValidateTable). The package does not know the host's layout:
	// the caller pins the path to the layout's folder.
	RenderGateDir string

	// EgressSocketDir is the host folder of the socket the egress proxy listens
	// on for this agent alone, bound read-only at the policy's ProxySocketDir. It
	// is required under a policy whose proxy is behind a socket and refused under
	// every other. It lies outside the state root, no other source may be, lie in
	// or contain it, and for WorkspacePlain it is not the home folder, Ataniq's
	// runtime or settings folder, or a folder above one of them. The package does
	// not look at the folder: that it holds the socket alone is the caller's to
	// see to.
	EgressSocketDir string

	// SeccompFile and SeccompSHA256 name a reviewed BPF file and its SHA-256
	// (64 lower-case hex digits). Both or none. The package does not read the
	// file or compare the digest.
	SeccompFile   string
	SeccompSHA256 string

	// ExtraPlaceholders are extra bind targets in the work tree.
	ExtraPlaceholders []Placeholder

	// NeverMounted are the host paths no bind source may equal, lie below or
	// lie above: the owner's checkout, the real provider folders, .ssh, and
	// whatever else the caller names. At least one is required. The other
	// runtime's config folder is always added.
	NeverMounted []string

	// Environment inputs. Term is required; ColorTerm, Lang and TZ are left
	// empty when the host terminal has none, and then the variable is not set.
	// Path and Shell override the profile's defaults. LeadIdentity is the
	// value of QARGI_LEAD. Managed starts set it from the instance authority.
	// Offline and qualification profiles can omit it. ExtraEnv is what a profile
	// adds to the allowlist.
	Term         string
	ColorTerm    string
	Lang         string
	TZ           string
	Path         string
	Shell        string
	LeadIdentity string
	ExtraEnv     []EnvVar
}

// Layout is the host layout the inputs name.
func (in Inputs) Layout() Layout {
	return Layout{StateRoot: in.StateRoot, Role: in.Role, Project: in.Project}
}

// OtherConfigDir is the host path of the other runtime's config folder, which
// is never mounted. It is "" when the runtime is not valid.
func (in Inputs) OtherConfigDir() string {
	dir, err := in.Layout().ConfigDir(in.Runtime.Other())
	if err != nil {
		return ""
	}
	return dir
}

// ManagedInside is the managed-settings path inside: the given path, else the
// default of the runtime ("" for codex).
func (in Inputs) ManagedInside() string {
	if in.ManagedSettingsInside != "" {
		return in.ManagedSettingsInside
	}
	return ManagedSettingsDefaultInside(in.Runtime)
}

// NetworkPolicy is the network policy the inputs name: the one place that
// gives the empty name its meaning, sandboxnet.PolicyOpen. An unknown name is
// a *Refusal of the field.
func (in Inputs) NetworkPolicy() (sandboxnet.Policy, error) {
	name := in.Network
	if name == "" {
		name = sandboxnet.PolicyOpen
	}
	p, err := sandboxnet.LookupPolicy(name)
	if err != nil {
		return sandboxnet.Policy{}, refuse("network policy", "must be %q, %q, %q, %q or %q (empty means %q)",
			sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly,
			sandboxnet.PolicyProviderSocket, sandboxnet.PolicyOpen)
	}
	return p, nil
}

// SeccompEnabled says a reviewed BPF file is named.
func (in Inputs) SeccompEnabled() bool { return in.SeccompFile != "" }

// Validate refuses inputs the profile cannot use: a missing input, a relative
// or unclean path, an invalid name, a source that a never-mounted path
// covers, the other runtime's config folder, a read-only source that overlaps
// a folder the lead can write, or a bind table that is not valid for
// bubblewrap. The error is a *Refusal.
func (in Inputs) Validate() error {
	if err := in.check(); err != nil {
		return err
	}
	return in.checkTable()
}

// check validates the fields one by one, before the table is built.
func (in Inputs) check() error {
	if err := in.Layout().Validate(); err != nil {
		return err
	}
	if err := in.checkWorkspace(); err != nil {
		return err
	}
	if !in.Runtime.Valid() {
		return refuse("runtime", "must be %q or %q", Claude, Codex)
	}
	if err := checkVersion("runtime version", in.RuntimeVersion); err != nil {
		return err
	}
	if err := in.checkIdentity(); err != nil {
		return err
	}
	required := []struct{ field, p string }{
		{"agent install folder", in.AgentInstall},
		{"probe binary", in.ProbeBinary},
		{"spec folder", in.SpecDir},
		{"managed-settings file", in.ManagedSettings},
		{"lead skills folder", in.LeadSkills},
		{"instruction file", in.InstructionFile},
		{"git identity folder", in.GitIdentityDir},
		{gitMetaField, in.GitMeta},
		{"Qargi install", in.QargiInstall},
		{"assignment folder", in.AssignmentDir},
		{"projection folder", in.ProjectionDir},
		{"resolv.conf file", in.ResolvConf},
	}
	for _, r := range required {
		if r.field == gitMetaField && !in.HasGitRows() {
			continue
		}
		if err := CheckPath(r.field, r.p); err != nil {
			return err
		}
	}
	if err := in.checkManaged(); err != nil {
		return err
	}
	if err := in.checkRecords(); err != nil {
		return err
	}
	if err := checkSHA256("managed-settings digest", in.ManagedSettingsSHA256); err != nil {
		return err
	}
	if err := in.checkSeccomp(); err != nil {
		return err
	}
	if err := in.checkPlaceholders(); err != nil {
		return err
	}
	if err := in.checkNeverList(); err != nil {
		return err
	}
	if err := in.checkGitMeta(); err != nil {
		return err
	}
	if err := in.checkGitInfo(); err != nil {
		return err
	}
	if err := in.checkRenderGate(); err != nil {
		return err
	}
	network, err := in.NetworkPolicy()
	if err != nil {
		return err
	}
	// The render gate is a way to the broker that is not an IP path, so the
	// address filter and the proxy do not hold it.
	if network.HasProxy() && in.RenderGateDir != "" {
		return refuse("render gate folder", "a network policy with an egress proxy binds no render gate")
	}
	if err := in.checkEgressSocket(network); err != nil {
		return err
	}
	return in.checkEnv(network)
}

// checkEgressSocket holds the folder of the egress proxy's socket to the network
// policy and to the places it may have.
func (in Inputs) checkEgressSocket(network sandboxnet.Policy) error {
	const field = "egress socket folder"
	dir := in.EgressSocketDir
	if network.ProxySocketDir() == "" {
		if dir != "" {
			return refuse(field, "is given for the network policy %q, which has no egress proxy behind a socket", network.Name())
		}
		return nil
	}
	if err := CheckPath(field, dir); err != nil {
		return err
	}
	switch {
	case dir == "/":
		return refuse(field, "must not be the file system root")
	case related(dir, in.StateRoot):
		return refuse(field, "must lie outside the state root, and not above it")
	}
	if !in.PlainWorkspace() {
		return nil
	}
	for _, o := range []struct{ name, p string }{
		{"home folder", in.Folder.Home}, {"Ataniq runtime folder", in.Folder.RuntimeDir}, {"Ataniq settings folder", in.Folder.SettingsDir},
	} {
		if dir == o.p || below(o.p, dir) {
			return refuse(field, "is or lies above the %s %s: it holds the socket of this agent alone", o.name, o.p)
		}
	}
	return nil
}

// checkRenderGate checks the render gate folder, when one is named: an
// absolute, clean path that is not the root and lies neither in nor above the
// state root. The folder is the system's (the broker's socket unit makes the
// socket in it); a folder under the state root would be a lead's or
// Ataniq's, and one above it would bring the state into the sandbox.
func (in Inputs) checkRenderGate() error {
	if in.RenderGateDir == "" {
		return nil
	}
	const field = "render gate folder"
	if err := CheckPath(field, in.RenderGateDir); err != nil {
		return err
	}
	switch {
	case in.RenderGateDir == "/":
		return refuse(field, "must not be the file system root")
	case related(in.RenderGateDir, in.StateRoot):
		return refuse(field, "must lie outside the state root, and not above it")
	}
	return nil
}

func checkVersion(field, v string) error {
	if v == "" || len(v) > maxVersionLen {
		return refuse(field, "must be 1 to %d characters", maxVersionLen)
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if i > 0 {
			ok = ok || c == '.' || c == '-' || c == '_' || c == '+'
		}
		if !ok {
			return refuse(field, "must start with a letter or digit and hold only letters, digits and . - _ +")
		}
	}
	return nil
}

func (in Inputs) checkIdentity() error {
	switch in.Identity {
	case IdentityRoot:
		if in.OwnerUID != 0 || in.OwnerGID != 0 || in.OwnerUser != "" {
			return refuse("identity", "owner ids are given for the %q mode", IdentityRoot)
		}
	case IdentityOwner:
		if in.OwnerUID == 0 || in.OwnerGID == 0 {
			return refuse("identity", "the %q mode needs the owner's non-zero uid and gid (use %q for UID 0)", IdentityOwner, IdentityRoot)
		}
		if !validLogin(in.OwnerUser) {
			return refuse("identity", "the %q mode needs the owner's login name ([a-z_][a-z0-9_-]{0,31})", IdentityOwner)
		}
	case IdentityUser:
		if in.OwnerUID != 0 || in.OwnerGID != 0 || in.OwnerUser != "" {
			return refuse("identity", "owner ids or a name are given for the %q mode, whose ids and name are fixed", IdentityUser)
		}
	default:
		return refuse("identity", "must be %q, %q or %q", IdentityRoot, IdentityUser, IdentityOwner)
	}
	if err := in.checkUserFiles(); err != nil {
		return err
	}
	if err := in.checkEmptyCovers(); err != nil {
		return err
	}
	return in.checkUserPlaces()
}

// checkUserPlaces holds the machine id file and the empty folder for MntInside
// to the identity mode: both for the mode that has the places, none for a mode
// that has not.
func (in Inputs) checkUserPlaces() error {
	for _, f := range []struct{ field, p string }{{"machine id file", in.MachineIDFile}, {"empty mnt folder", in.EmptyMnt}} {
		if !in.Identity.UserPlaces() {
			if f.p != "" {
				return refuse(f.field, "is given for the %q mode, which does not show it", in.Identity)
			}
			continue
		}
		if err := CheckPath(f.field, f.p); err != nil {
			return err
		}
	}
	return nil
}

// checkEmptyCovers holds the empty file and the empty folder to ManagedPlaces:
// both where the lead's instruction file and skills lie on the read-only root,
// none where they lie in the config folder.
func (in Inputs) checkEmptyCovers() error {
	_, _, onRoot := ManagedPlaces(in.Runtime, in.Identity)
	for _, f := range []struct{ field, p string }{{"empty instruction file", in.EmptyInstruction}, {"empty skills folder", in.EmptySkills}} {
		if !onRoot {
			if f.p != "" {
				return refuse(f.field, "is given for the %q mode of %s, in which the lead's own covers the place in the config folder", in.Identity, in.Runtime)
			}
			continue
		}
		if err := CheckPath(f.field, f.p); err != nil {
			return err
		}
	}
	return nil
}

// checkUserFiles holds the passwd and group files to the identity mode: both
// for the mode that shows files of its own, none for a mode that shows the
// host's.
func (in Inputs) checkUserFiles() error {
	_, _, own := in.Identity.UserFiles()
	for _, f := range []struct{ field, p string }{{"passwd file", in.PasswdFile}, {"group file", in.GroupFile}} {
		if !own {
			if f.p != "" {
				return refuse(f.field, "is given for the %q mode, which shows the host's own", in.Identity)
			}
			continue
		}
		if err := CheckPath(f.field, f.p); err != nil {
			return err
		}
	}
	return nil
}

func validLogin(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c == '_'
		if i > 0 {
			ok = ok || c >= '0' && c <= '9' || c == '-'
		}
		if !ok {
			return false
		}
	}
	return true
}

func (in Inputs) checkManaged() error {
	inside := in.ManagedInside()
	if inside == "" {
		return refuse("managed-settings path", "the lead-hosting design names no managed-settings path for %s: the caller must give one", in.Runtime)
	}
	if err := CheckPath("managed-settings path", inside); err != nil {
		return err
	}
	// The provider reads its policy only at its system path: a file bound
	// anywhere else delivers nothing. The table binds the policy before
	// every lead-writable folder, so ValidateTable refuses a path inside one.
	if in.Runtime == Claude && inside != ClaudeManagedInside {
		return refuse("managed-settings path", "claude reads its managed settings only at %s", ClaudeManagedInside)
	}
	if !below(inside, "/etc") {
		return refuse("managed-settings path", "must lie under /etc, where the provider reads system policy")
	}
	return nil
}

// checkRecords checks the inside path of the Qargi records, which every lead
// has and the caller names. The host folder is the layout's own and no input
// (rule G1 holds across leads only if every folder a lead writes lies in that
// lead's own state: the other leads' checks refuse a source in or above it).
func (in Inputs) checkRecords() error {
	if err := CheckPath("Qargi records inside path", in.QargiRecordsInside); err != nil {
		return err
	}
	// The digest is independent of the project and of the host: it replaces
	// the project only in the rows it builds itself, so a caller-given path
	// must not depend on the project, hold a token, or touch the other
	// runtime's config folder.
	ri := in.QargiRecordsInside
	switch {
	case ri == WorkRootInside || below(ri, WorkRootInside):
		return refuse("Qargi records inside path", "must not lie in %s (the work tree's path depends on the project)", WorkRootInside)
	case strings.ContainsAny(ri, "<>"):
		return refuse("Qargi records inside path", "must not hold '<' or '>' (the digest uses them for tokens)")
	}
	// An ancestor of that folder is refused by the table (a parent comes
	// before what is bound over it, and no inside path is used twice). So is a
	// folder at or above a tmpfs, such as /var in the user mode (checkTable).
	if other := in.Runtime.Other(); other != "" && (ri == ConfigInside(other) || below(ri, ConfigInside(other))) {
		return refuse("Qargi records inside path", "must not lie in the %s config folder %s", other, ConfigInside(other))
	}
	// The records row is read-write, so in the folder of the managed settings
	// it would give the lead a writable place for managed policy, in every
	// identity mode. The folder itself and the folders above it are refused by
	// the table, as above: the row of the managed settings comes first.
	if dir := path.Dir(in.ManagedInside()); below(ri, dir) {
		return refuse("Qargi records inside path", "must not lie in %s, the folder of the managed settings", dir)
	}
	return nil
}

const gitMetaField = "git metadata folder"

// checkGitMeta refuses a git metadata folder that is not the layout's own,
// <state>/leads/<role>/gitmeta. The folder is Ataniq's copy of the tree's
// protected git files and is bound read-only by path, so it lies beside the
// lead's folders under the lead's state folder, where the lookup from the
// state root without links reaches every component of its path, and where the
// rules about another lead's state apply to it. A place the caller chooses
// could lie anywhere, above or below a folder the lead can write, and only its
// last component could be looked at. A never-mounted path that covers it is
// refused with the rows that bind it, like any source.
func (in Inputs) checkGitMeta() error {
	if !in.HasGitRows() {
		return nil
	}
	if want := in.Layout().GitMeta(); in.GitMeta != want {
		return refuse(gitMetaField, "must be %s (Layout.GitMeta): a folder elsewhere could lie in, above or beside a folder the lead can write, or have a link above it that nothing looks for", want)
	}
	return nil
}

// checkGitInfo checks the folder shown at the tree's .git/info in place of the
// entry of GitMeta, when one is named: the user mode only, an absolute, clean
// path that is neither the root nor related to the state root, and no extra
// placeholders beside it.
func (in Inputs) checkGitInfo() error {
	if in.GitInfoDir == "" {
		return nil
	}
	const field = "git info folder"
	if in.Identity != IdentityUser {
		return refuse(field, "is given for the %q mode; only %q takes one", in.Identity, IdentityUser)
	}
	if err := CheckPath(field, in.GitInfoDir); err != nil {
		return err
	}
	switch {
	case in.GitInfoDir == "/":
		return refuse(field, "must not be the file system root")
	case related(in.GitInfoDir, in.StateRoot):
		return refuse(field, "must lie outside the state root, and not above it")
	case len(in.ExtraPlaceholders) > 0:
		return refuse(field, "is given with extra placeholders, whose exclude lines are kept in the git metadata folder")
	}
	return nil
}

func (in Inputs) checkSeccomp() error {
	if in.SeccompFile == "" && in.SeccompSHA256 == "" {
		return nil
	}
	if err := CheckPath("seccomp file", in.SeccompFile); err != nil {
		return err
	}
	return checkSHA256("seccomp digest", in.SeccompSHA256)
}

// checkSHA256 refuses a value that is not 64 lower-case hex digits.
func checkSHA256(field, v string) error {
	if len(v) != 64 {
		return refuse(field, "must be 64 lower-case hex digits")
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return refuse(field, "must be 64 lower-case hex digits")
		}
	}
	return nil
}

func (in Inputs) checkPlaceholders() error {
	if len(in.ExtraPlaceholders) > maxExtras {
		return refuse("extra placeholders", "more than %d", maxExtras)
	}
	seen := map[string]bool{}
	for _, p := range in.ExtraPlaceholders {
		if err := checkRel(p.Rel); err != nil {
			return err
		}
		if seen[p.Rel] {
			return refuse("extra placeholder "+p.Rel, "is listed twice")
		}
		seen[p.Rel] = true
		if err := CheckPath("extra placeholder "+p.Rel+" source", p.Source); err != nil {
			return err
		}
	}
	return nil
}

// checkRel refuses a placeholder target that is not a clean path below the
// tree, or that is the .git folder or below it (those are bound by the
// profile itself).
func checkRel(rel string) error {
	field := "extra placeholder " + rel
	switch {
	case rel == "" || len(rel) > maxPathLen:
		return refuse("extra placeholder", "target must be 1 to %d bytes", maxPathLen)
	case hasControl(rel):
		return refuse(field, "holds a control character")
	case strings.HasPrefix(rel, "/"):
		return refuse(field, "must be relative to the tree")
	case rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || cleanRel(rel) != rel:
		return refuse(field, "must be a clean path below the tree")
	case rel == ".git" || strings.HasPrefix(rel, ".git/"):
		return refuse(field, "must not be the .git folder or below it")
	}
	return nil
}

func cleanRel(rel string) string {
	return strings.TrimPrefix(path.Clean("/"+rel), "/")
}

func (in Inputs) checkNeverList() error {
	if len(in.NeverMounted) == 0 {
		return refuse("never-mounted paths", "none given: name the owner's checkout, the real provider folders and .ssh")
	}
	if len(in.NeverMounted) > maxNever {
		return refuse("never-mounted paths", "more than %d", maxNever)
	}
	for i, p := range in.NeverMounted {
		if err := CheckPath("never-mounted path "+strconv.Itoa(i), p); err != nil {
			return err
		}
	}
	return nil
}
