package profile

import (
	"slices"
	"strconv"
)

// ForbiddenFlags are bubblewrap options the plan must never pass. The owner
// decision R17 allows nested sandboxes for now, so neither option that
// disables user namespaces is passed; the probe makes the session, so
// bubblewrap's own is not used either.
func ForbiddenFlags() []string {
	return []string{"--disable-userns", "--assert-userns-disabled", "--new-session"}
}

// flagSet is the bubblewrap flag set under a network policy with pasta.
// --share-net follows --unshare-all because bubblewrap runs inside the network
// namespace pasta made.
func flagSet(uid, gid string) []string {
	return []string{
		"--die-with-parent", "--unshare-all", "--share-net", "--unshare-user",
		"--uid", uid, "--gid", gid,
		"--cap-drop", "ALL", "--clearenv",
	}
}

// Flags validates the inputs and returns the bubblewrap flag set: UID and GID
// 0 for IdentityRoot, the fixed UserUID and UserGID for IdentityUser, the
// owner's ids for IdentityOwner. Under a network policy without a network device
// --share-net is not in it, so --unshare-all gives the sandbox a new network
// namespace, which has loopback only. The optional
// --seccomp option is not in it: the plan adds it, with a descriptor, only
// when SeccompEnabled says a reviewed BPF file is named.
func (in Inputs) Flags() ([]string, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	return in.flags(strconv.FormatUint(uint64(in.OwnerUID), 10), strconv.FormatUint(uint64(in.OwnerGID), 10)), nil
}

// flags is the flag set of the identity mode and the network policy. The ids
// are used for IdentityOwner only.
func (in Inputs) flags(ownerUID, ownerGID string) []string {
	flags := in.Identity.fixedFlags()
	if in.Identity == IdentityOwner {
		flags = flagSet(ownerUID, ownerGID)
	}
	// The error is Validate's to report.
	if network, _ := in.NetworkPolicy(); network.NoDevice() {
		flags = slices.DeleteFunc(flags, func(f string) bool { return f == "--share-net" })
	}
	return flags
}

// fixedFlags is the flag set of a mode whose ids are constants: IdentityUser,
// else UID and GID 0.
func (m IdentityMode) fixedFlags() []string {
	if m == IdentityUser {
		return flagSet(strconv.Itoa(UserUID), strconv.Itoa(UserGID))
	}
	return flagSet("0", "0")
}
