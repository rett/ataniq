package localagent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path"
	"reflect"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	// network is the policy of every agent: no device, and one socket out.
	network = sandboxnet.PolicyProviderSocket
	// noPasta stands in the inputs for a program that this mode does not run.
	// Their format wants a path. Nothing is there, so a start that would run it
	// is refused.
	noPasta = "/nonexistent/pasta"

	recordsInside = "/ataniq/records"
	startSeconds  = 60
	inputsFile    = "inputs.json"

	instructions = `You work in one folder of the user, inside a sandbox made by Ataniq.
You cannot see the user's other files. You reach your provider and nothing else
on the network, so web tools, downloads and package installs do not work.
`
)

// Tools are the two programs of a start, by their real paths.
type Tools struct {
	Bwrap string // bubblewrap, which a client is asked for its version in too
	Probe string // Ataniq's probe
}

// Agent is an agent as it was made or loaded. With [ErrOutdated] only the fields
// down to ClientSHA256 are set.
type Agent struct {
	Name   string
	Folder string // the user's folder it works in
	Access Access // what it may reach; a running one can still have another: see SetAccess
	SignIn SignIn // as for Access: see SetKey

	// State holds inputs.json, and has room for the epoch and the locks.
	State string
	// HolderState is the folder of the holder's own state.
	HolderState string
	// Runtime is the folder of the holder's sockets, and Egress that of the
	// proxy's. See MakeRuntimeFolders.
	Runtime string
	Egress  string

	ClientVersion string
	ClientSHA256  string

	// Inputs is what inputs.json holds. The next three are what the holder adds
	// to it.
	Inputs        sandboxstart.Inputs
	Argv          []string // without Continue: see CommandLine
	Env           []profile.EnvVar
	ProfileDigest string
	// Continue is the client's word for going on with its last conversation.
	Continue string

	// Profile is the sandbox profile of the agent: that of Inputs, but with the
	// user's folder as the workspace, which inputs.json cannot say.
	Profile profile.Inputs

	gitID string // of the .git that the record knows
}

func layout(state, name string) profile.Layout {
	return profile.Layout{StateRoot: state, Role: name + "-lead", Project: name}
}

// place is the folder and the places it is judged by.
func (s *Store) place(folder string) profile.PlainFolder {
	return profile.PlainFolder{Dir: folder, Home: s.home, RuntimeDir: s.runtime, SettingsDir: s.config}
}

// given are the files that Ataniq writes for the agent's sandbox, by their path
// below the agent's State.
func (s *Store) given(r record) (map[string][]byte, error) {
	filter, err := filterBytes()
	if err != nil {
		return nil, err
	}
	settings := s.client.settingsFor(r.ClientVersion, r.Access)
	if r.SignIn == APIKey {
		settings = s.client.withKey(settings)
	}
	return map[string][]byte{
		"settings.json":   settings,
		"instructions.md": []byte(r.Access.instructions()),
		"git/config":      []byte("[user]\n\tname = " + r.Name + "\n\temail = " + r.Name + "@invalid\n"),
		"filter.bpf":      filter,
	}, nil
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// places is what follows from the record in every version of Ataniq, so that a
// running agent of another version can still be found and stopped.
func (s *Store) places(r record) Agent {
	l := layout(s.state, r.Name)
	return Agent{
		Name: r.Name, Folder: r.Folder, Access: r.Access, SignIn: r.SignIn,
		State: path.Join(s.state, "agents", r.Name), HolderState: l.Holder(),
		Runtime:       sandboxstart.RuntimeFolder(s.runtimeRoot(), l.Role),
		Egress:        path.Join(s.runtime, "egress", r.Name),
		ClientVersion: r.ClientVersion, ClientSHA256: r.ClientSHA256,
	}
}

func (s *Store) runtimeRoot() string { return path.Join(s.runtime, "local") }

// agent is all that follows from the record. Only the paths of the tools are not
// in it.
func (s *Store) agent(r record, files map[string][]byte, tools Tools) (Agent, error) {
	policy, err := sandboxnet.LookupPolicy(network)
	if err != nil {
		return Agent{}, err
	}
	l := layout(s.state, r.Name)
	a := s.places(r)
	a.gitID = r.GitID
	own := a.State
	// The runtime folder cannot be in this list: the start binds files from it.
	never := []string{s.home + "/.ssh", s.home + "/.gnupg", path.Join(s.state, keysDir)}
	for _, rt := range profile.Runtimes() {
		never = append(never, s.home+"/"+rt.ConfigDirName())
	}
	a.Argv = []string{profile.AgentInside + "/bin/" + s.client.Program}
	a.Continue = s.client.Continue.Word
	a.Env = s.client.envWith(r.SignIn)
	a.Inputs = sandboxstart.Inputs{
		Version: sandboxstart.InputsVersion,
		Project: l.Project, LayoutRole: l.Role, StateRoot: s.state, RuntimeRoot: s.runtimeRoot(),
		Runtime: s.client.Program, RuntimeVersion: r.ClientVersion,
		Identity:    string(profile.IdentityUser),
		Executables: sandboxstart.Executables{Pasta: noPasta, Bwrap: tools.Bwrap, Probe: tools.Probe},
		Sources: sandboxstart.Sources{
			AgentInstall:    path.Join(s.state, s.client.dir(), r.ClientVersion),
			ManagedSettings: own + "/settings.json", ManagedSettingsSHA256: sum(files["settings.json"]),
			ManagedMarker: s.client.marker(),
			LeadSkills:    own + "/skills", InstructionFile: own + "/instructions.md",
			GitIdentityDir: own + "/git",
			// This mode has no Qargi. The profile binds these for every lead, so
			// they are there and empty.
			QargiInstall: own + "/qargi", QargiRecordsInside: recordsInside,
			AssignmentDir: own + "/assignment", ProjectionDir: own + "/projection",
			Seccomp: &sandboxstart.Seccomp{File: own + "/filter.bpf", SHA256: sum(files["filter.bpf"]), ReviewedBPF: true},
		},
		NeverMounted:     never,
		ProviderHost:     policy.TunnelHosts()[0],
		Terminal:         sandboxstart.Terminal{Term: "xterm-256color", ColorTerm: "truecolor", Lang: "C.UTF-8"},
		TimeLimitSeconds: startSeconds,
	}
	if a.Profile, err = s.profile(a, r.Git); err != nil {
		return Agent{}, err
	}
	a.ProfileDigest, err = a.Profile.Digest()
	return a, err
}

// profile makes the profile of a's Inputs with the user's folder in place of the
// clone. It takes every source from the bind table that the start itself makes
// of the inputs, so that the two cannot name different ones.
func (s *Store) profile(a Agent, git bool) (profile.Inputs, error) {
	in := a.Inputs
	in.Network, in.AgentArgv, in.AgentEnv = network, a.Argv, a.Env
	in.EgressSocketDir = a.Egress
	uid, gid := uint32(os.Geteuid()), uint32(os.Getegid())
	if err := sandboxstart.TrialValidate(in, uid, gid); err != nil {
		return profile.Inputs{}, err
	}
	binds, err := sandboxstart.BindTable(in, uid, gid)
	if err != nil {
		return profile.Inputs{}, err
	}
	src := map[string]string{}
	for _, b := range binds {
		src[b.SourceRole] = b.Source
	}
	p := profile.Inputs{
		StateRoot: in.StateRoot, Role: in.LayoutRole, Project: in.Project,
		Workspace: profile.WorkspacePlain, Folder: s.place(a.Folder),
		Runtime: profile.Runtime(in.Runtime), RuntimeVersion: in.RuntimeVersion,
		Identity:     profile.IdentityUser,
		AgentInstall: src[profile.RoleAgent], ProbeBinary: src[profile.RoleProbe], SpecDir: src[profile.RoleSpec],
		ManagedSettings: src[profile.RoleManagedSettings], ManagedSettingsSHA256: in.Sources.ManagedSettingsSHA256,
		LeadSkills: src[profile.RoleSkills], InstructionFile: src[profile.RoleInstructions],
		EmptySkills: src[profile.RoleEmptySkills], EmptyInstruction: src[profile.RoleEmptyInstructions],
		GitIdentityDir: src[profile.RoleGitIdentity],
		QargiInstall:   src[profile.RoleQargi], QargiRecordsInside: in.Sources.QargiRecordsInside,
		AssignmentDir: src[profile.RoleAssignment], ProjectionDir: src[profile.RoleProjection],
		ResolvConf: src[profile.RoleResolv], PasswdFile: src[profile.RolePasswd], GroupFile: src[profile.RoleGroup],
		MachineIDFile: src[profile.RoleMachineID], EmptyMnt: src[profile.RoleEmptyMnt],
		Network:         network,
		EgressSocketDir: a.Egress,
		SeccompFile:     in.Sources.Seccomp.File, SeccompSHA256: in.Sources.Seccomp.SHA256,
		NeverMounted: in.NeverMounted,
		Term:         in.Terminal.Term, ColorTerm: in.Terminal.ColorTerm, Lang: in.Terminal.Lang, TZ: in.Terminal.TZ,
		ExtraEnv: a.Env,
	}
	if git {
		p.GitMeta = p.Layout().GitMeta()
	}
	return p, p.Validate()
}

// compose is write for an agent that reaches its provider only, with the .git that
// is in the folder now.
func (s *Store) compose(name, folder string, git bool, client pin, tools Tools) (Agent, record, map[string][]byte, error) {
	return s.write(chosen(name, folder, git, client, Access{}), tools)
}

// chosen is a record with what does not follow from anything else.
func chosen(name, folder string, git bool, client pin, access Access) record {
	r := record{
		Name: name, Folder: folder, Git: git, Access: access,
		ClientVersion: client.version, ClientSHA256: client.sha256,
	}
	if git {
		r.GitID = gitID(folder)
	}
	return r
}

// write is all that this version of Ataniq writes for an agent: the record r with
// what follows from it, and the files by their path below the agent's State.
func (s *Store) write(r record, tools Tools) (Agent, record, map[string][]byte, error) {
	r.Version, r.Revision, r.Files = recordVersion, s.revision, map[string][]string{}
	files, err := s.given(r)
	if err != nil {
		return Agent{}, record{}, nil, err
	}
	a, err := s.agent(r, files, tools)
	if err != nil {
		return Agent{}, record{}, nil, err
	}
	r.ProfileDigest = a.ProfileDigest
	if files[inputsFile], err = inputsBytes(a.Inputs); err != nil {
		return Agent{}, record{}, nil, err
	}
	for rel, data := range files {
		r.Files[rel] = []string{sum(data)}
	}
	return a, r.sealed(), files, nil
}

func inputsBytes(in sandboxstart.Inputs) ([]byte, error) {
	b, err := json.MarshalIndent(in, "", "  ")
	return append(b, '\n'), err
}

// checkInputs reads inputs.json as the start does, and refuses one that is not
// what follows from the record.
func (a Agent) checkInputs() error {
	file := a.State + "/" + inputsFile
	got, err := sandboxstart.ReadInputs(file)
	if err != nil {
		return refuse(err, "the start inputs of the agent %q cannot be used: %v", a.Name, err)
	}
	if !reflect.DeepEqual(got, a.Inputs) {
		return refuse(nil, "the file %s of the agent %q is not what Ataniq wrote for it: it was changed, or your home, state or runtime folder is another one now", file, a.Name)
	}
	return nil
}
