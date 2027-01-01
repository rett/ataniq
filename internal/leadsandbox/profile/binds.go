package profile

import (
	"slices"
	"sort"

	"ataniq/internal/leadsandbox/sandboxnet"
)

// Kind is the kind of one row of the bind table.
type Kind string

// The kinds of rows, as bubblewrap makes them.
const (
	KindTmpfs     Kind = "tmpfs"
	KindDev       Kind = "dev"
	KindProc      Kind = "proc"
	KindRoBind    Kind = "ro-bind"
	KindRwBind    Kind = "rw-bind"
	KindSymlink   Kind = "symlink"
	KindRemountRO Kind = "remount-ro"
)

const rootInsidePath = "/"

// Source roles name where a row's source comes from, in place of a host path.
// The digest uses roles, so two hosts give the same digest.
const (
	RoleNone            = ""
	RoleHost            = "host" // the host path equals the inside path
	RoleResolv          = "resolv-conf"
	RolePasswd          = "passwd"
	RoleGroup           = "group"
	RoleProbe           = "probe"
	RoleSpec            = "spec"
	RoleAgent           = "agent"
	RoleManagedSettings = "managed-settings"
	RoleHome            = "home"
	RoleConfig          = "config"
	RoleSkills          = "skills"
	RoleInstructions    = "instructions"
	RoleGitIdentity     = "git-identity"
	RoleTree            = "tree"
	RoleGitMeta         = "git-meta"
	RoleGitInfo         = "git-info"
	RoleMirror          = "mirror"
	RoleQargi           = "qargi"
	RoleRecords         = "qargi-records"
	RoleRequests        = "requests"
	RoleMailbox         = "mailbox"
	RoleMail            = "mail"
	RolePublished       = "published"
	RoleAssignment      = "assignment"
	RoleProjection      = "projection"
	RoleExtra           = "extra-placeholder"
	RoleRenderGate      = "render-gate"
	RoleEgressSocket    = "egress-socket"

	// RoleEmptySkills and RoleEmptyInstructions are the empty folder and the
	// empty file that cover the places in the config folder where ManagedPlaces
	// puts the lead's own on the read-only root.
	RoleEmptySkills       = "empty-skills"
	RoleEmptyInstructions = "empty-instructions"

	// RoleMachineID is the file with the lead's made-up machine id and
	// RoleEmptyMnt the empty folder shown at MntInside (UserPlaces).
	RoleMachineID = "machine-id"
	RoleEmptyMnt  = "empty-mnt"
)

// Bind is one row of the bind table (the lead-hosting design, section 3.3).
type Bind struct {
	Kind Kind
	// Inside is the target path inside the sandbox.
	Inside string
	// Source is the host path (read-only and read-write binds only). It never
	// lies in or below a host folder the lead can write (the source of a
	// read-write row): bubblewrap resolves a source on the host, outside
	// every sandbox, and follows a symbolic link there, so a source the lead
	// could replace with a link would bring any folder of the owner into the
	// sandbox. ValidateTable refuses such a row.
	Source string
	// SourceRole says where Source comes from (RoleHost, RoleHome, ...).
	SourceRole string
	// Target is the link target (symlink rows only).
	Target string
	// IsDir says the target is a folder; else a file. It tells the code that
	// makes mount points what to make.
	IsDir bool
	// LeadWritable says the TARGET lies inside a folder the lead can write,
	// so its mount point is made by Ataniq before the lead's first run and
	// checked on every start, never made by bubblewrap at start. It says
	// nothing about the source, which is never in such a folder.
	LeadWritable bool
	// Within is the inside path of the lead-writable read-write bind that
	// holds the target ("" when LeadWritable is false).
	Within string
	// Optional says the row is applied only if the host has it: for a
	// read-only bind of a host path (RoleHost), only if the source exists;
	// for a symlink, only if the host has a path of the same name as Inside.
	// It is set for exactly the host rows that do not exist on every
	// distribution (see the table), never for a source Ataniq makes. The plan
	// package decides how to emit it (for bubblewrap, the row is emitted with
	// --ro-bind only when the caller says the source exists, never with
	// --ro-bind-try). It is part of the digest.
	Optional bool
}

// Binds validates the inputs and returns the bind table of the epoch's
// runtime. The other runtime's config folder never appears in it.
func (in Inputs) Binds() ([]Bind, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	return in.table(TreeInside(in.Project), MirrorInside(in.Project)), nil
}

// table builds the rows in an order valid for bubblewrap. treeInside and
// mirrorInside carry the project, so the digest can build a table that does
// not. The inputs must have passed check.
func (in Inputs) table(treeInside, mirrorInside string) []Bind {
	rt := in.Runtime
	l := in.Layout()
	cfg, _ := l.ConfigDir(rt)
	host := func(p string, dir bool) Bind {
		return Bind{Kind: KindRoBind, Inside: p, Source: p, SourceRole: RoleHost, IsDir: dir}
	}
	// hostTry is a host row that does not exist on every distribution.
	hostTry := func(p string, dir bool) Bind {
		b := host(p, dir)
		b.Optional = true
		return b
	}
	ro := func(inside, src, role string, dir bool) Bind {
		return Bind{Kind: KindRoBind, Inside: inside, Source: src, SourceRole: role, IsDir: dir}
	}
	rw := func(inside, src, role string) Bind {
		return Bind{Kind: KindRwBind, Inside: inside, Source: src, SourceRole: role, IsDir: true}
	}

	// The passwd and group files are the host's, or the sandbox's own.
	passwd, group := host(PasswdInside, false), host(GroupInside, false)
	if _, _, own := in.Identity.UserFiles(); own {
		passwd = ro(PasswdInside, in.PasswdFile, RolePasswd, false)
		group = ro(GroupInside, in.GroupFile, RoleGroup, false)
	}

	// The lead's skills and instruction file cover their places in the config
	// folder, or they lie on the read-only root and empty ones cover those
	// places, so that nothing is loaded twice.
	inConfig := []Bind{
		ro(SkillsInside(rt), in.LeadSkills, RoleSkills, true),
		ro(InstructionInside(rt), in.InstructionFile, RoleInstructions, false),
	}
	var onRoot []Bind
	if instruction, skills, ok := ManagedPlaces(rt, in.Identity); ok {
		onRoot = []Bind{
			ro(skills, in.LeadSkills, RoleSkills, true),
			ro(instruction, in.InstructionFile, RoleInstructions, false),
		}
		inConfig = []Bind{
			ro(SkillsInside(rt), in.EmptySkills, RoleEmptySkills, true),
			ro(InstructionInside(rt), in.EmptyInstruction, RoleEmptyInstructions, false),
		}
	}

	t := []Bind{{Kind: KindTmpfs, Inside: rootInsidePath, IsDir: true}}
	t = append(t, host("/usr", true))
	// /lib64 and /sbin are links to /usr only on some distributions.
	for _, l := range []struct {
		inside, target string
		optional       bool
	}{{"/bin", "usr/bin", false}, {"/lib", "usr/lib", false}, {"/lib64", "usr/lib64", true}, {"/sbin", "usr/sbin", true}} {
		t = append(t, Bind{Kind: KindSymlink, Inside: l.inside, Target: l.target, Optional: l.optional})
	}
	t = append(t,
		hostTry("/etc/ssl", true),
		hostTry("/etc/ca-certificates", true),
		host("/etc/hosts", false),
		hostTry("/etc/nsswitch.conf", false),
		passwd,
		group,
		hostTry("/etc/localtime", false),
		ro(ResolvConfInside, in.ResolvConf, RoleResolv, false),
		Bind{Kind: KindDev, Inside: "/dev", IsDir: true},
		Bind{Kind: KindProc, Inside: "/proc", IsDir: true},
		Bind{Kind: KindTmpfs, Inside: TmpInside, IsDir: true},
		ro(ProbeInside, in.ProbeBinary, RoleProbe, false),
		ro(SpecDirInside, in.SpecDir, RoleSpec, true),
		ro(AgentInside, in.AgentInstall, RoleAgent, true),
		ro(in.ManagedInside(), in.ManagedSettings, RoleManagedSettings, false),
	)
	t = append(t, onRoot...)
	t = append(t,
		rw(HomeInside, l.Home(), RoleHome),
		rw(ConfigInside(rt), cfg, RoleConfig),
	)
	t = append(t, inConfig...)
	t = append(t,
		// The git identity is bound as its folder, not as the file: a bind
		// of a single file keeps the file it was made from when the holder
		// replaces the file by rename.
		ro(GitIdentityDirInside, in.GitIdentityDir, RoleGitIdentity, true),
		rw(treeInside, in.TreeDir(), RoleTree),
	)
	// The three protected git paths keep their targets in the tree, but their
	// sources are Ataniq's copies, in a folder the lead cannot write. The
	// info folder comes from GitInfoDir when the inputs name one. A plain
	// folder without a .git has none of the three.
	var gitRel []string
	if in.HasGitRows() {
		gitRel = GitReadOnlyRel()
	}
	for _, rel := range gitRel {
		src, role := GitMetaSource(in.GitMeta, rel), RoleGitMeta
		if rel == gitInfoRel && in.GitInfoDir != "" {
			src, role = in.GitInfoDir, RoleGitInfo
		}
		t = append(t, ro(treeInside+"/"+rel, src, role, rel != ".git/config"))
	}
	for _, p := range in.ExtraPlaceholders {
		t = append(t, ro(treeInside+"/"+p.Rel, p.Source, RoleExtra, p.Dir))
	}
	t = append(t,
		ro(mirrorInside, l.Mirror(), RoleMirror, true),
		ro(QargiInside, in.QargiInstall, RoleQargi, true),
	)
	// The lead's working Qargi records: the layout's folder, at the inside
	// path the caller gives (the path Qargi's layout names).
	t = append(t, rw(in.QargiRecordsInside, l.QargiRecords(), RoleRecords))
	// The four folders of the lead's requests, mailbox, mail and of what the
	// project's coordinators publish. A bind cannot be added to a running
	// sandbox, so they are rows of every table, whether or not the lead has
	// coordinators. Their sources are the layout's, never the caller's.
	t = append(t,
		rw(RequestsInside, l.Requests(), RoleRequests),
		ro(MailboxInside, l.Mailbox(), RoleMailbox, true),
		rw(MailInside, l.Mail(), RoleMail),
		ro(CoordInside, l.Published(), RolePublished, true),
	)
	t = append(t,
		ro(AssignmentInside, in.AssignmentDir, RoleAssignment, true),
		ro(ProjectionInside, in.ProjectionDir, RoleProjection, true),
	)
	// The folder of the render broker's gate socket, only when the inputs
	// name it: read-only, so the lead can connect to the socket in it and
	// cannot make, remove or replace a file there.
	if in.RenderGateDir != "" {
		t = append(t, ro(RenderGateInside, in.RenderGateDir, RoleRenderGate, true))
	}
	// The folder of the egress proxy's socket, only under a policy whose proxy is
	// behind one: read-only, so the agent can connect and cannot put a socket of
	// its own there. The error is Validate's to report.
	if network, _ := in.NetworkPolicy(); network.ProxySocketDir() != "" {
		t = append(t, ro(network.ProxySocketDir(), in.EgressSocketDir, RoleEgressSocket, true))
	}
	// The places of the user mode come last, so that no row before them moves.
	// The two tmpfs rows are like the one of /tmp. Bubblewrap makes the folders
	// above all four on the root, which the last row makes read-only.
	if in.Identity.UserPlaces() {
		t = append(t,
			ro(MachineIDInside, in.MachineIDFile, RoleMachineID, false),
			ro(MntInside, in.EmptyMnt, RoleEmptyMnt, true),
			Bind{Kind: KindTmpfs, Inside: VarTmpInside, IsDir: true},
			Bind{Kind: KindTmpfs, Inside: RunLockInside, IsDir: true},
		)
	}
	t = append(t, Bind{Kind: KindRemountRO, Inside: rootInsidePath, IsDir: true})
	markWritable(t)
	return t
}

// markWritable sets LeadWritable and Within on every row whose target lies
// below a read-write bind of a folder the lead writes.
func markWritable(t []Bind) {
	for i := range t {
		t[i].LeadWritable, t[i].Within = false, ""
		if t[i].Kind == KindTmpfs || t[i].Kind == KindRemountRO {
			continue
		}
		for j := range t {
			if t[j].Kind == KindRwBind && j != i && below(t[i].Inside, t[j].Inside) &&
				len(t[j].Inside) > len(t[i].Within) {
				t[i].LeadWritable, t[i].Within = true, t[j].Inside
			}
		}
	}
}

// ValidateTable checks that a bind table is valid for bubblewrap: it starts
// with the root tmpfs and ends with the root remount, every row is well
// formed, no inside path appears twice, a parent comes before what is bound
// over it, a row lies only below a read-write bind or a tmpfs (never below a
// read-only bind, /dev, /proc or a symlink), no tmpfs but the root's lies at
// or below a read-write bind (bubblewrap would make its mount point on the
// host, in a folder the lead writes, where nothing looked at the name first),
// LeadWritable and Within say what they must, no row has a source that is, or
// lies below, the source of a read-write row, that is, in a host folder the lead
// can write, and the render gate row and the egress socket row, if there is one,
// are exactly what checkSocketFolder allows.
func ValidateTable(t []Bind) error {
	n := len(t)
	if n < 2 || t[0].Kind != KindTmpfs || t[0].Inside != rootInsidePath {
		return refuse("bind table", "must start with the root tmpfs")
	}
	if t[n-1].Kind != KindRemountRO || t[n-1].Inside != rootInsidePath {
		return refuse("bind table", "must end with the read-only remount of the root")
	}
	seen := map[string]int{}
	for i, b := range t {
		field := "bind " + b.Inside
		if err := checkRow(field, i, n, b); err != nil {
			return err
		}
		if i == 0 || i == n-1 {
			continue
		}
		if j, ok := seen[b.Inside]; ok {
			return refuse(field, "the inside path is already used by bind %d", j)
		}
		seen[b.Inside] = i
	}
	for i := 1; i < n-1; i++ {
		for j := 1; j < n-1; j++ {
			if i == j || !below(t[i].Inside, t[j].Inside) {
				continue
			}
			field := "bind " + t[i].Inside
			if j > i {
				return refuse(field, "is bound before its parent %s", t[j].Inside)
			}
			if t[j].Kind != KindRwBind && t[j].Kind != KindTmpfs {
				return refuse(field, "lies below %s, a %s row", t[j].Inside, t[j].Kind)
			}
		}
	}
	if i, j, ok := tmpfsInWritable(t); ok {
		return refuse("bind "+t[i].Inside, "a tmpfs lies in %s, a folder the lead can write", t[j].Inside)
	}
	want := append([]Bind(nil), t...)
	markWritable(want)
	for i := range t {
		if t[i].LeadWritable != want[i].LeadWritable || t[i].Within != want[i].Within {
			return refuse("bind "+t[i].Inside, "the lead-writable flag does not match the table")
		}
	}
	if err := checkSocketFolder(t, renderGateFolder); err != nil {
		return err
	}
	// Unlike the render gate's, this place is reserved only in a table that has
	// the row: a policy without the socket refuses nothing new.
	if slices.ContainsFunc(t, func(b Bind) bool { return b.SourceRole == RoleEgressSocket }) {
		if err := checkSocketFolder(t, egressSocketFolder); err != nil {
			return err
		}
	}
	return checkSourcesNotWritable(t)
}

// tmpfsInWritable finds the first tmpfs row, other than the root's, that lies at
// or below a read-write bind, and that bind.
func tmpfsInWritable(t []Bind) (tmpfs, writable int, ok bool) {
	for i, b := range t {
		if b.Kind != KindTmpfs || b.Inside == rootInsidePath {
			continue
		}
		for j, w := range t {
			if w.Kind == KindRwBind && (b.Inside == w.Inside || below(b.Inside, w.Inside)) {
				return i, j, true
			}
		}
	}
	return 0, 0, false
}

// socketFolder is a row that binds the folder of one socket of the host.
type socketFolder struct {
	name, role, inside string
	// socket is the socket the folder holds, in words.
	socket string
}

var (
	renderGateFolder   = socketFolder{"render gate", RoleRenderGate, RenderGateInside, "the broker's gate socket"}
	egressSocketFolder = socketFolder{"egress socket", RoleEgressSocket, sandboxnet.EgressSocketDirInside, "the egress proxy's socket"}
)

// checkSocketFolder refuses a table whose row of the socket folder is not
// exactly the one the profile makes, or that binds anything else at or below its
// place. A table has at most one row of the role, and that row is a read-only
// bind (never read-write) of a folder (never a file), at the one place inside
// and nowhere else, not optional and not inside a folder the lead can write. No
// other row lies at or below that place, and no other row has a source that is,
// lies in or contains the folder: the folder holds the socket alone, and nothing
// else of the host comes into the sandbox through it. The source itself is not
// judged here: the profile does not know the host's layout, and the caller pins
// the source.
func checkSocketFolder(t []Bind, s socketFolder) error {
	row := -1
	for i, b := range t {
		field := "bind " + b.Inside
		if b.SourceRole != s.role {
			if b.Inside == s.inside || below(b.Inside, s.inside) {
				return refuse(field, "only the %s row (%s) binds at or below %s", s.name, s.role, s.inside)
			}
			continue
		}
		switch {
		case row >= 0:
			return refuse(field, "the table has a second %s row (the first is bind %d)", s.name, row)
		case b.Kind != KindRoBind:
			return refuse(field, "the %s row must be a read-only bind, not %s", s.name, b.Kind)
		case b.Inside != s.inside:
			return refuse(field, "the %s row must bind at %s", s.name, s.inside)
		case !b.IsDir:
			return refuse(field, "the %s row binds the socket's folder, not a file", s.name)
		case b.Optional || b.LeadWritable || b.Within != "" || b.Target != "":
			return refuse(field, "the %s row is neither optional nor in a folder the lead can write", s.name)
		}
		row = i
	}
	if row < 0 {
		return nil
	}
	src := t[row].Source
	for i, b := range t {
		if i != row && b.Source != "" && related(b.Source, src) {
			return refuse("bind "+b.Inside, "the source %s is, lies in or contains the %s folder %s: the folder holds %s alone", b.Source, s.name, src, s.socket)
		}
	}
	return nil
}

// checkSourcesNotWritable refuses a row whose source is, or lies below, the
// source of a read-write row: a host folder the lead can write. bubblewrap
// follows a symbolic link in a bind source, resolved on the host outside every
// sandbox, so a source the lead can replace is a path out of the sandbox. A
// folder the lead writes is bound whole, from an Ataniq-owned parent, or its
// content is copied in. The read-write row's own source is not a problem: the
// lead cannot replace the folder it is bound to.
func checkSourcesNotWritable(t []Bind) error {
	for i, b := range t {
		if b.Source == "" {
			continue
		}
		for j, w := range t {
			if j == i || w.Kind != KindRwBind || w.Source == "" {
				continue
			}
			if b.Source == w.Source || below(b.Source, w.Source) {
				return refuse("bind "+b.Inside, "the source %s overlaps the lead-writable folder %s (%s, bound at %s): no source may lie in a folder the lead can write", b.Source, w.Source, w.SourceRole, w.Inside)
			}
		}
	}
	return nil
}

func checkRow(field string, i, n int, b Bind) error {
	if err := CheckPath(field, b.Inside); err != nil {
		return err
	}
	if b.Optional && !(b.Kind == KindSymlink || b.Kind == KindRoBind && b.SourceRole == RoleHost) {
		return refuse(field, "only a host read-only bind or a symlink can be optional")
	}
	switch b.Kind {
	case KindTmpfs, KindDev, KindProc, KindRemountRO:
		if b.Source != "" || b.Target != "" || b.SourceRole != RoleNone {
			return refuse(field, "a %s row has no source or link target", b.Kind)
		}
		if b.Kind == KindRemountRO && i != n-1 {
			return refuse(field, "the read-only remount belongs at the end")
		}
		if b.Inside == rootInsidePath && b.Kind != KindRemountRO && i != 0 {
			return refuse(field, "only the first row mounts the root")
		}
	case KindRoBind, KindRwBind:
		if b.Inside == rootInsidePath {
			return refuse(field, "binds over the root")
		}
		if err := CheckPath(field+" source", b.Source); err != nil {
			return err
		}
		if b.Target != "" || b.SourceRole == RoleNone {
			return refuse(field, "a bind has a source role and no link target")
		}
	case KindSymlink:
		if b.Source != "" || b.Target == "" || hasControl(b.Target) || len(b.Target) > maxPathLen {
			return refuse(field, "a symlink has a link target and no source")
		}
	default:
		return refuse(field, "unknown kind %q", b.Kind)
	}
	return nil
}

// HostMountPoint maps a lead-writable row to the host path where its mount
// point lies: the source of the read-write bind that holds it, plus the rest
// of the inside path. It reports false for a row that is not lead-writable.
func HostMountPoint(t []Bind, i int) (string, bool) {
	if i < 0 || i >= len(t) || !t[i].LeadWritable {
		return "", false
	}
	for _, b := range t {
		if b.Kind == KindRwBind && b.Inside == t[i].Within {
			return b.Source + t[i].Inside[len(b.Inside):], true
		}
	}
	return "", false
}

// checkTable builds the table and runs every table-level check.
func (in Inputs) checkTable() error {
	t := in.table(TreeInside(in.Project), MirrorInside(in.Project))
	if err := ValidateTable(t); err != nil {
		// The records' place is the one read-write place the inputs choose, so
		// the refusal names its key and not the tmpfs that would lie in it.
		if i, j, ok := tmpfsInWritable(t); ok && t[j].SourceRole == RoleRecords {
			return refuse("Qargi records inside path", "sources.qargi_records_inside must not be %s: the sandbox has a tmpfs at %s", t[j].Inside, t[i].Inside)
		}
		return err
	}
	never := in.neverMounted()
	state := in.Layout().StateFolders()
	var rwSrc []Bind
	for _, b := range t {
		if b.Source == "" {
			continue
		}
		if err := CheckNeverMounted(b.Source, never); err != nil {
			return refuse("bind "+b.Inside, "%s", reasonOf(err))
		}
		// The profile knows the state root: a source in another lead's
		// state (its login, its home, its tree), in the lead's holder folder,
		// in another project's mirror, in another role's mailbox, in another
		// project's published folder or in a coordinator's tree, home or login
		// is never right, whatever the caller lists as never-mounted.
		if why := state.Reason(b.Source, b.SourceRole); why != "" {
			return refuse("bind "+b.Inside, "the source %s %s", b.Source, why)
		}
		if b.Kind == KindRwBind {
			rwSrc = append(rwSrc, b)
		}
	}
	// A source that Ataniq owns and binds read-only must not be reachable
	// through a folder the lead can write, and must not contain one; two
	// writable folders must not overlap. (ValidateTable has refused a source
	// in or below a writable folder; this adds the sources above one.)
	for _, b := range t {
		if b.Source == "" {
			continue
		}
		for _, w := range rwSrc {
			if w.Inside == b.Inside {
				continue
			}
			if related(b.Source, w.Source) {
				return refuse("bind "+b.Inside, "the source %s overlaps the lead-writable folder %s (%s)", b.Source, w.Source, w.SourceRole)
			}
		}
	}
	return nil
}

func reasonOf(err error) string {
	if r, ok := err.(*Refusal); ok {
		return r.Reason
	}
	return err.Error()
}

// sortedCopy returns a sorted copy of s.
func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return c
}
