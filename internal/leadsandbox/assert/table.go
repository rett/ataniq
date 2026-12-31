package assert

// Where says where an assertion is checked.
type Where string

const (
	// Inside: the probe checks it, in the sandbox, before it execs the agent.
	Inside Where = "inside"
	// Outside: the holder or the daemon checks it, on the host.
	Outside Where = "outside"
	// Both: the probe checks the inside half and the holder the outside half.
	Both Where = "both"
)

// Assertion is one row of the table of start-up assertions (the lead-hosting
// design, section 3.8).
type Assertion struct {
	// Number is the number of the assertion, 1 to 12. The design lists the
	// eleventh between 7 and 8; here it keeps its number and comes after the
	// tenth. The twelfth came with the network policies and is the last.
	Number int
	// ID is a stable name for the assertion. It is the ID of the result of
	// the inside half (or of the only half). The result of the outside half
	// of an assertion that is checked on both sides has ID+OutsideSuffix.
	ID string
	// Text is the assertion as the design words it.
	Text string
	// Where says who checks it.
	Where Where
	// Cases are the qualification cases of the design (section 7) that
	// exercise it.
	Cases []string
}

// OutsideSuffix is appended to the ID of an assertion that is checked on both
// sides, to name the result of its outside half.
const OutsideSuffix = ".outside"

// NumAssertions is the number of assertions.
const NumAssertions = 12

// The IDs of the assertions.
const (
	IDHolderHidden        = "holder-hidden"
	IDEnvironment         = "environment-exact"
	IDLoopbackUnreach     = "host-loopback-unreachable"
	IDProviderResolves    = "provider-resolves"
	IDTIOCSTIBlocked      = "tiocsti-blocked"
	IDOwnerPathsAbsent    = "owner-paths-absent"
	IDTreeGitReadOnly     = "tree-git-readonly"
	IDManagedSettings     = "managed-settings"
	IDRoleLockLingering   = "role-lock-lingering"
	IDQualificationRecord = "qualification-record"
	IDParentFolders       = "parent-folders"
	IDNetworkLimits       = "network-limits"
)

var assertions = [NumAssertions]Assertion{
	{1, IDHolderHidden, "The attach and control sockets and the holder's state are not visible inside. Under a policy without a network device no descriptor is open inside but the terminal's and the listed ones.", Both, []string{"S1"}},
	{2, IDEnvironment, "The environment inside equals the profile's allowlist. In every identity mode the five capability sets (CapInh, CapPrm, CapEff, CapBnd, CapAmb) are zero and NoNewPrivs is 1. In the identity mode user the ids inside are the fixed ones, and the passwd and group files are the sandbox's own and read-only. In that mode /etc/machine-id also holds the id made for the lead and /mnt is empty, each a read-only mount on the read-only root, and /var/tmp and /run/lock are each a tmpfs, empty at the start and writable.", Inside, []string{"S3"}},
	{3, IDLoopbackUnreach, "One host loopback port and one host abstract socket are unreachable.", Both, []string{"S2"}},
	{4, IDProviderResolves, "A provider host name resolves. Under a policy with an egress proxy the name must not resolve: the lookup fails at once.", Inside, []string{"S4"}},
	{5, IDTIOCSTIBlocked, "dev.tty.legacy_tiocsti is 0, or the seccomp filter is loaded. Under a policy without a network device the filter is loaded and refuses TIOCSTI.", Both, []string{"S7"}},
	{6, IDOwnerPathsAbsent, "The owner's real provider folders, ~/.ssh, the owner's checkout and the other runtime's config folder do not exist inside.", Inside, []string{"S1"}},
	{7, IDTreeGitReadOnly, "Before the sandbox starts, with the previous instance proven stopped, the holder's walk of 3.6 found no symlink or wrong type at any bind destination inside a lead-writable folder. Inside, the tree is the lead's own clone, and its .git/config, .git/hooks and .git/info are not writable. Where the tree is a plain folder of the user instead, the same holds for a .git that the start covers, and without one there is no .git inside.", Both, []string{"S16", "S21"}},
	{8, IDManagedSettings, "The managed-settings file is present and read-only; for claude it contains the guard hook. In the identity mode user, for a runtime with a place for them beside that file, the lead's instruction file, which is not empty, and its skills are there too, read-only and on the read-only root, and an empty file and an empty folder cover their places in the config folder.", Inside, []string{"S18"}},
	{9, IDRoleLockLingering, "The role lock is held, and lingering is on. Under a policy without a network device the role lock is held and the holder runs in the agent's own unit; lingering is reported and not required.", Outside, []string{"H7", "L3"}},
	{10, IDQualificationRecord, "A current qualification record exists for this runtime, version and profile digest. A missing or stale record blocks the start and shows as unsupported.", Outside, []string{"S11"}},
	// The case of assertion 11 is S1, by amendment H2 of the coordinator note.
	{11, IDParentFolders, "The four parent folders of 3.3 are present; /ataniq/mailbox and /coord are not writable inside, and no coordinator's tree or home is visible.", Inside, []string{"S1"}},
	// S14 is not an automated case of the qualification harness: a run with the
	// policy open, which asks for nothing, never reads as a passed case.
	{12, IDNetworkLimits, "Each denied sentinel address of the network policy refuses an empty datagram; the namespace's vsock mode is local and a vsock connection to the hypervisor and the host is refused. Under drop-local/1 the allowed address takes a datagram. Under a policy with an egress proxy there is no allowed address, raw sockets are refused, there is no DNS, and the forwarded proxy port opens a tunnel to the provider host with the policy's signature and refuses the listed refusals. Under a policy without a network device there is neither a vsock mode to read nor a forwarded port: loopback is the only device, there is no route, each denied address refuses a datagram for want of one, packet, raw and vsock sockets are refused, there is no DNS, and the proxy is asked over its Unix socket. The policy open asks for no limit.", Inside, []string{"S14"}},
}

// Assertions returns the table, in order of number. The caller may change the
// returned slice and its Cases without changing the table.
func Assertions() []Assertion {
	out := make([]Assertion, len(assertions))
	for i, a := range assertions {
		a.Cases = append([]string(nil), a.Cases...)
		out[i] = a
	}
	return out
}

// ByNumber returns the assertion with the number n (1 to 12).
func ByNumber(n int) (Assertion, bool) {
	if n < 1 || n > NumAssertions {
		return Assertion{}, false
	}
	a := assertions[n-1]
	a.Cases = append([]string(nil), a.Cases...)
	return a, true
}

// HasInside says the probe checks the assertion (Where is Inside or Both).
func (a Assertion) HasInside() bool { return a.Where == Inside || a.Where == Both }

// HasOutside says the holder checks the assertion (Where is Outside or Both).
func (a Assertion) HasOutside() bool { return a.Where == Outside || a.Where == Both }

// validResult says whether (number, id) names a result the table allows: the
// ID of the assertion, or its ID with OutsideSuffix when it is checked on both
// sides.
func validResult(number int, id string) bool {
	a, ok := ByNumber(number)
	if !ok {
		return false
	}
	return id == a.ID || (a.Where == Both && id == a.ID+OutsideSuffix)
}

// idOf returns the ID of assertion n, "" when n is not a number of the table.
func idOf(n int) string {
	if n < 1 || n > NumAssertions {
		return ""
	}
	return assertions[n-1].ID
}
