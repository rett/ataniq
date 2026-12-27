package profile

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

// HostMachineIDFile is the host's machine id, the key of LeadMachineID.
const HostMachineIDFile = "/etc/machine-id"

// MachineIDRule names the rule of LeadMachineID. It is the first field the rule
// hashes, and it is in the profile digest in place of the id. A change of the
// rule needs a new number.
const MachineIDRule = "ataniq-lead-machine-id/1"

// machineIDLen is the length of a machine id in bytes, half its hex digits.
const machineIDLen = 16

// MaxMachineIDFile is the size of a machine id file: 32 digits and a newline.
const MaxMachineIDFile = 2*machineIDLen + 1

// ErrHostMachineID refuses a start on a host without a usable machine id. It
// never says what the file holds.
var ErrHostMachineID = errors.New("the host's machine id (" + HostMachineIDFile + ") is missing, a link, unreadable, malformed, all zero or not yet set")

// LeadMachineID makes the machine id that a lead of [IdentityUser] sees: 32
// lower-case hex digits. Its file holds them and a newline. hostFile is the
// content of the host's own file.
//
// The id is the first half of an HMAC-SHA256 whose key is the host's id and
// whose message is MachineIDRule, the project, the lead's role and the path of
// its workspace, each after its length in eight bytes. So one workspace has the
// same id at every start, two workspaces or two hosts have different ones, and
// the id does not tell the host's, which has 122 random bits. The version and
// variant bits are set as systemd sets them in the ids it makes for one
// application.
func LeadMachineID(hostFile []byte, project, role, workspace string) (string, error) {
	key, ok := parseMachineID(hostFile)
	if !ok {
		return "", ErrHostMachineID
	}
	if project == "" || role == "" || workspace == "" {
		return "", errors.New("the lead's machine id needs a project, a role and a workspace")
	}
	mac := hmac.New(sha256.New, key)
	for _, field := range []string{MachineIDRule, project, role, workspace} {
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		mac.Write([]byte(field))
	}
	id := mac.Sum(nil)[:machineIDLen]
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	return hex.EncodeToString(id), nil
}

// ValidLeadMachineID says whether s has the form of what LeadMachineID returns,
// its version and variant bits included.
func ValidLeadMachineID(s string) bool {
	id, ok := parseMachineID([]byte(s))
	return ok && len(s) == 2*machineIDLen && id[6]&0xf0 == 0x40 && id[8]&0xc0 == 0x80
}

// parseMachineID reads a machine id file: 32 lower-case hex digits that are not
// all zero, with or without the newline at the end. The word "uninitialized",
// which a host has before its first boot is done, does not pass.
func parseMachineID(b []byte) ([]byte, bool) {
	if len(b) == MaxMachineIDFile && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) != 2*machineIDLen {
		return nil, false
	}
	zero := true
	for _, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return nil, false
		}
		zero = zero && c == '0'
	}
	if zero {
		return nil, false
	}
	id, err := hex.DecodeString(string(b))
	return id, err == nil
}
