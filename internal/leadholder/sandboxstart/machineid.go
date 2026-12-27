//go:build linux

package sandboxstart

import (
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
)

// trialMachineID has the form of a lead's machine id and is nobody's: the trial
// of the spec uses it, before a start knows the host.
const trialMachineID = "11111111111141118111111111111111"

// leadMachineID makes the machine id the lead sees (profile.LeadMachineID) from
// the host's own, the project, the layout role and the workspace. It is "" and
// reads nothing for an identity that shows none. Every failure to read the
// host's file is one and the same refusal, which names no content, so that no
// record of a start can tell the host's id. A link in the file's place is
// refused like a missing file.
func (in Inputs) leadMachineID(workspace string, sys assert.System) (string, error) {
	if !profile.IdentityMode(in.Identity).UserPlaces() {
		return "", nil
	}
	host, err := sys.ReadFile(profile.HostMachineIDFile, profile.MaxMachineIDFile)
	if err != nil {
		return "", profile.ErrHostMachineID
	}
	return profile.LeadMachineID(host, in.Project, in.LayoutRole, workspace)
}
