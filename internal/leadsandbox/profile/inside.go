package profile

import "path"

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

	// The four places that only IdentityUser has (UserPlaces): a made-up
	// machine id, an empty folder that nobody can write, and two temporary
	// folders of the sandbox's own.
	MachineIDInside = "/etc/machine-id"
	MntInside       = "/mnt"
	VarTmpInside    = "/var/tmp"
	RunLockInside   = "/run/lock"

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

// ManagedInstructionInside is the place of a managed instruction file of the
// runtime inside: beside its managed settings, under the name of its
// instruction file. It is "" for a runtime without a default managed-settings
// path: the package knows no such place for it.
func ManagedInstructionInside(rt Runtime) string {
	settings := ManagedSettingsDefaultInside(rt)
	if settings == "" {
		return ""
	}
	return path.Dir(settings) + "/" + rt.InstructionFileName()
}

// ManagedSkillsInside is the place of the managed skills folder of the runtime
// inside: beside its managed settings, below a folder with the name of its
// config folder. It is "" where ManagedInstructionInside is.
func ManagedSkillsInside(rt Runtime) string {
	settings := ManagedSettingsDefaultInside(rt)
	if settings == "" {
		return ""
	}
	return path.Dir(settings) + "/" + rt.ConfigDirName() + "/" + SkillsDirName
}

// ManagedPlaces is where the sandbox shows the lead's instruction file and its
// skills when that is not the config folder: on the read-only root, beside the
// managed settings. A mount point in the config folder lies in a folder the
// lead can write, and a lead can remove it from there. It cannot remove one
// that lies on the read-only root. It is ok for IdentityUser alone, and only
// for a runtime that has the two places. Then an empty file and an empty
// folder (Inputs.EmptyInstruction and Inputs.EmptySkills) cover the places in
// the config folder.
func ManagedPlaces(rt Runtime, m IdentityMode) (instruction, skills string, ok bool) {
	instruction, skills = ManagedInstructionInside(rt), ManagedSkillsInside(rt)
	if m != IdentityUser || instruction == "" {
		return "", "", false
	}
	return instruction, skills, true
}

// GitReadOnlyRel are the paths of the work tree's .git that are bound
// read-only over the tree, relative to the tree.
func GitReadOnlyRel() []string {
	return []string{".git/config", ".git/hooks", ".git/info"}
}
