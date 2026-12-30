package managedprovision

import "bytes"

// The offline version 4 candidate embeds the complete version 3 file,
// including its LF immediately before the wrapper's closing brace. Match
// the framing literally so no JSON normalization can change the projection.
const (
	committedPrefix   = `{"version":4,"static_manifest_sha256":"`
	committedBody     = `","body":`
	committedSuffix   = "}\n"
	zeroSHA256        = "0000000000000000000000000000000000000000000000000000000000000000"
	committedOverhead = len(committedPrefix + zeroSHA256 + committedBody + committedSuffix)
)

// EncodeCommitted wraps a canonical version 3 body and the SHA-256 of an
// external static manifest. The manifest can pin Digest(body) without a
// circular dependency on its own hash. Ordinary Decode refuses this format.
func EncodeCommitted(body []byte, manifestSHA256 string) ([]byte, error) {
	if len(body) > MaxBytes-committedOverhead {
		return nil, invalid("committed definition exceeds %d bytes", MaxBytes)
	}
	if err := validateCommitted(body, manifestSHA256); err != nil {
		return nil, err
	}
	raw := make([]byte, 0, committedOverhead+len(body))
	raw = append(raw, committedPrefix+manifestSHA256+committedBody...)
	raw = append(raw, body...)
	return append(raw, committedSuffix...), nil
}

// DecodeCommitted checks approval of the whole wrapper before returning
// the exact version 3 projection and the digest of the external manifest.
// It neither reads the manifest nor authorizes a managed start.
func DecodeCommitted(raw []byte, approvedSHA256 string) (body []byte, manifestSHA256 string, err error) {
	if len(raw) > MaxBytes || approvedSHA256 == zeroSHA256 || Digest(raw) != approvedSHA256 {
		return nil, "", invalid("committed definition exceeds the size limit or lacks matching approval")
	}
	rest, prefix := bytes.CutPrefix(raw, []byte(committedPrefix))
	rest, suffix := bytes.CutSuffix(rest, []byte(committedSuffix))
	hash, body, found := bytes.Cut(rest, []byte(committedBody))
	if !prefix || !suffix || !found {
		return nil, "", invalid("committed definition has invalid framing")
	}
	manifestSHA256 = string(hash)
	if err := validateCommitted(body, manifestSHA256); err != nil {
		return nil, "", err
	}
	return bytes.Clone(body), manifestSHA256, nil
}

func validateCommitted(body []byte, manifestSHA256 string) error {
	if len(manifestSHA256) != 64 || !lowerHex64(manifestSHA256) || manifestSHA256 == zeroSHA256 {
		return invalid("static manifest digest is invalid")
	}
	m, err := Decode(body)
	if err != nil {
		return err
	}
	if m.Skills == nil {
		return invalid("committed definition requires version 3")
	}
	// Decode checks syntax but permits all-zero digests in earlier formats.
	if m.Agent.SHA256 == zeroSHA256 || m.ProfileDigest == zeroSHA256 ||
		m.Skills.ManifestSHA256 == zeroSHA256 || m.Skills.InstructionSHA256 == zeroSHA256 {
		return invalid("committed definition contains a zero digest")
	}
	for _, pack := range m.Skills.Packs {
		if pack.SHA256 == zeroSHA256 {
			return invalid("committed definition contains a zero pack digest")
		}
	}
	return nil
}
