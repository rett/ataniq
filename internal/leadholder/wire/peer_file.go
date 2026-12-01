package wire

import (
	"bytes"
	"encoding/json"
	"strings"
)

// PeerFileName is the root-written file of a managed launch folder that names
// the holder's one control peer, the enrolled daemon (N2 §3.5). ControlFolderName
// is the holder's socket folder inside that launch folder.
const (
	PeerFileName      = "peer"
	ControlFolderName = "ctl"
	MaxPeerFile       = 2048 // bytes, the whole file
)

const (
	// peerFileVersion is the one version of the file there is.
	peerFileVersion = 1
	// maxPeerCgroup is the most bytes of a cgroup path in the file;
	// maxCgroupElement the most in one element of it (the kernel's own limit
	// for a file name).
	maxPeerCgroup    = 1024
	maxCgroupElement = 255
	// cgroupElementChars is what an element may hold. A backslash is there
	// because systemd writes a unit name's escapes as \x2d.
	cgroupElementChars = alnum + `._@:-\`
)

// EnrolledPeer is the content of the peer file: who the managed holder's one
// control peer is, as the launcher knows it. N2 §3.5 names the daemon's UID and
// cgroup; the GID is added because the holder must check the group of ctl/ and
// of its sockets, and only the launcher knows the daemon's group.
//
// The file is one JSON object in a fixed form (see [EncodeEnrolledPeer]); a
// peer file that is not exactly that form is refused, so two files that mean
// the same thing are the same bytes.
type EnrolledPeer struct {
	Version uint16 `json:"version" wire:"required"` // 1
	UID     uint32 `json:"uid" wire:"required"`     // the daemon's user
	GID     uint32 `json:"gid" wire:"required"`     // the daemon's group: the group of ctl/
	Cgroup  string `json:"cgroup" wire:"required"`  // the daemon unit's cgroup, e.g. /system.slice/ataniqd.service
}

func (p EnrolledPeer) validate() error {
	if p.Version != peerFileVersion {
		return invalidf("peer file version is %d, want %d", p.Version, peerFileVersion)
	}
	if p.UID == 0 {
		return invalidf("peer file uid is 0")
	}
	if p.GID == 0 {
		return invalidf("peer file gid is 0")
	}
	return checkPeerCgroup(p.Cgroup)
}

// checkPeerCgroup checks the path of the daemon unit's cgroup: absolute and
// clean, not the root, at most 1024 bytes, every element 1 to 255 bytes of
// letters, digits and . _ @ : - \, every element but the last a slice and the
// last a service (the daemon runs as a unit in a slice). The text is never
// put in an error.
func checkPeerCgroup(c string) error {
	if len(c) < 2 || len(c) > maxPeerCgroup {
		return invalidf("peer file cgroup is %d bytes, want 2 to %d", len(c), maxPeerCgroup)
	}
	if c[0] != '/' {
		return invalidf("peer file cgroup is not an absolute path")
	}
	// Clean, as path.Clean says it: no empty element (a doubled or a trailing
	// slash), no "." and no "..". The element check below refuses all three, as
	// none of them ends in .slice or .service.
	elems := strings.Split(c[1:], "/")
	for i, e := range elems {
		if !charsIn(e, 1, maxCgroupElement, cgroupElementChars) {
			return invalidf("peer file cgroup element %d is not 1 to %d bytes of letters, digits and . _ @ : - \\", i+1, maxCgroupElement)
		}
		suffix := ".slice"
		if i == len(elems)-1 {
			suffix = ".service"
		}
		if !strings.HasSuffix(e, suffix) {
			return invalidf("peer file cgroup element %d does not end in %s", i+1, suffix)
		}
	}
	return nil
}

// EncodeEnrolledPeer encodes a peer file: the JSON object with its members in
// the order of [EnrolledPeer], no white space, and exactly one newline at the
// end. A value that [DecodeEnrolledPeer] would refuse is refused.
func EncodeEnrolledPeer(p EnrolledPeer) ([]byte, error) {
	if err := p.validate(); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf) // Encode ends the object with one newline
	enc.SetEscapeHTML(false)
	if err := enc.Encode(p); err != nil {
		return nil, invalidf("%v", err)
	}
	return buf.Bytes(), nil
}

// DecodeEnrolledPeer decodes a peer file. Only the canonical form is
// accepted: at most [MaxPeerFile] bytes, the object and exactly one final
// newline, no other white space, every member present once and no other, and
// the bytes of the value's own encoding. A decoded peer file proves nothing
// about who wrote it.
func DecodeEnrolledPeer(b []byte) (EnrolledPeer, error) {
	if len(b) > MaxPeerFile {
		return EnrolledPeer{}, invalidf("peer file is over %d bytes", MaxPeerFile)
	}
	body, ok := bytes.CutSuffix(b, []byte{'\n'})
	if !ok || bytes.HasSuffix(body, []byte{'\n'}) {
		return EnrolledPeer{}, invalidf("peer file does not end in exactly one newline")
	}
	var p EnrolledPeer
	if err := decodeMessage(&p, body); err != nil {
		return EnrolledPeer{}, err
	}
	canon, err := EncodeEnrolledPeer(p)
	if err != nil {
		return EnrolledPeer{}, err
	}
	if !bytes.Equal(canon, b) {
		return EnrolledPeer{}, invalidf("peer file is not in the canonical form")
	}
	return p, nil
}
