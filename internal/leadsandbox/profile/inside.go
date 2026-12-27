package profile

// Inside paths: the same for every epoch and both runtimes, because providers
// key their state by path (the lead-hosting design, section 3.3).
const (
	HomeInside       = "/home/lead"
	WorkRootInside   = "/work"
	ProbeInside      = "/ataniq/probe"
	SpecDirInside    = "/ataniq/spec"
	SpecFileName     = "spec.json"
	AgentInside      = "/ataniq/agent"
	QargiInside      = "/ataniq/qargi"
	MirrorRootInside = "/ataniq/mirror"
	AssignmentInside = "/ataniq/assignment"
	ProjectionInside = "/ataniq/projection"
	RequestsInside   = "/ataniq/requests"
	MailboxInside    = "/ataniq/mailbox"
	MailInside       = "/ataniq/mail"
	CoordInside      = "/coord"
	TmpInside        = "/tmp"
	ResolvConfInside = "/etc/resolv.conf"
	PasswdInside     = "/etc/passwd"
	GroupInside      = "/etc/group"

	// GitIdentityDirInside is where the folder that holds the git identity
	// file is bound, and GitIdentityFileName the fixed name of the file in
	// it. The folder is bound, not the file: see the package documentation.
	GitIdentityDirInside = "/ataniq/git"
	GitIdentityFileName  = "config"

	// ClaudeManagedInside is the managed-settings path of claude. The
	// lead-hosting design names no path for codex.
	ClaudeManagedInside = "/etc/claude-code/managed-settings.json"

	// RenderGateInside is where the folder of the render broker's gate
	// socket is bound, read-only, when the inputs name it
	// (Inputs.RenderGateDir): the row of a managed start whose lead reaches
	// the broker. Nothing else is ever bound at or below it.
	// RenderGateSocketName is the name of the gate socket in that folder, the
	// file the broker's socket unit listens on.
	RenderGateInside     = "/ataniq/render"
	RenderGateSocketName = "render.sock"
)

// RenderGateSocketInside is the render broker's gate socket inside, the path
// Qargi's gate connects to: the socket RenderGateSocketName in the folder
// bound at RenderGateInside. It exists only in a sandbox whose table has the
// render gate row.
const RenderGateSocketInside = RenderGateInside + "/" + RenderGateSocketName

// GitIdentityInside is the git identity file inside, which GIT_CONFIG_GLOBAL
// names: the file GitIdentityFileName in the folder bound at
// GitIdentityDirInside.
const GitIdentityInside = GitIdentityDirInside + "/" + GitIdentityFileName

// SpecFileInside is the probe spec file inside.
const SpecFileInside = SpecDirInside + "/" + SpecFileName

// TreeInside is the lead's work tree inside: /work/<project>.
func TreeInside(project string) string { return WorkRootInside + "/" + project }

// MirrorInside is the exchange mirror inside: /ataniq/mirror/<project>.git.
func MirrorInside(project string) string { return MirrorRootInside + "/" + project + ".git" }

// ConfigInside is the runtime's config folder inside: /home/lead/.claude or
// /home/lead/.codex. It is "" for an invalid runtime.
func ConfigInside(rt Runtime) string {
	if !rt.Valid() {
		return ""
	}
	return HomeInside + "/" + rt.ConfigDirName()
}

// SkillsInside is the lead skills folder inside the runtime's config folder.
func SkillsInside(rt Runtime) string {
	if !rt.Valid() {
		return ""
	}
	return ConfigInside(rt) + "/" + SkillsDirName
}

// InstructionInside is the user-level instruction file inside the runtime's
// config folder.
func InstructionInside(rt Runtime) string {
	if !rt.Valid() {
		return ""
	}
	return ConfigInside(rt) + "/" + rt.InstructionFileName()
}

// ManagedSettingsDefaultInside is the default managed-settings path inside.
// Only claude has one; for codex it is "" and the caller must give a path.
func ManagedSettingsDefaultInside(rt Runtime) string {
	if rt == Claude {
		return ClaudeManagedInside
	}
	return ""
}

// GitReadOnlyRel are the paths of the work tree's .git that are bound
// read-only over the tree, relative to the tree.
func GitReadOnlyRel() []string {
	return []string{".git/config", ".git/hooks", ".git/info"}
}
