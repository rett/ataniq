package assert

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// ReleasePrefix starts the release frame (the space is part of it). See
// [ReleaseFrame].
const ReleasePrefix = "ATANIQ-PROBE-RELEASE "

// ReleaseVersion is the version of the release frame.
const ReleaseVersion = 1

// ReleaseFrameBytes is the length of every release frame of version 1: the
// prefix (21 bytes), "v1 spec=" and 64 hex digits, " report=" and 64 hex
// digits, and the newline.
const ReleaseFrameBytes = 166

// ReleaseFrame returns the release frame of one attempt: exactly
//
//	ATANIQ-PROBE-RELEASE v1 spec=SPEC report=REPORT
//
// and a newline, ReleaseFrameBytes long, where SPEC is the profile digest of
// the spec the probe was given and REPORT the SHA-256, in lower-case hex, of
// reportLine: the exact bytes the probe wrote to its report descriptor, the
// newline included. The holder makes the frame from the line it read and
// accepted, and the probe makes the same bytes from the line it wrote, so the
// frame releases this spec and this report and no other. The frame names the
// attempt; it does not authenticate anything. It carries no secret and no
// signature: what keeps another attempt's frame out is the private descriptor
// that the holder makes for one attempt and of which only the holder holds the
// write end, and a signed go is the holder's to verify, never the probe's.
//
// A spec digest that is not 64 lower-case hex digits, and a report line that
// is empty, longer than MaxReportLineBytes, does not start with ReportPrefix
// or does not hold exactly one newline, at its end, are refused with a
// *Refusal and no frame.
func ReleaseFrame(specDigest string, reportLine []byte) ([]byte, error) {
	const field = "release frame"
	if !validDigest(specDigest) {
		return nil, refuse(field, "the spec digest must be 64 lower-case hex digits")
	}
	switch {
	case len(reportLine) == 0:
		return nil, refuse(field, "the report line is empty")
	case len(reportLine) > MaxReportLineBytes:
		return nil, refuse(field, "the report line is longer than %d bytes", MaxReportLineBytes)
	case !bytes.HasPrefix(reportLine, []byte(ReportPrefix)):
		return nil, refuse(field, "the report line does not start with %q", ReportPrefix)
	case bytes.IndexByte(reportLine, '\n') != len(reportLine)-1:
		return nil, refuse(field, "the report line does not end with exactly one newline")
	}
	sum := sha256.Sum256(reportLine)
	out := make([]byte, 0, ReleaseFrameBytes)
	out = append(out, ReleasePrefix...)
	out = append(out, 'v')
	out = strconv.AppendInt(out, ReleaseVersion, 10)
	out = append(out, " spec="...)
	out = append(out, specDigest...)
	out = append(out, " report="...)
	out = hex.AppendEncode(out, sum[:])
	out = append(out, '\n')
	return out, nil
}

// ReleaseVersionBound is the version of the bound release frame, the frame of a
// managed start.
const ReleaseVersionBound = 2

// MaxBoundReleaseFrameBytes is the length of the longest bound release frame:
// the prefix (21 bytes), "v2", " epoch=" and an epoch of 20 digits, " intent="
// and 32 hex digits, " spec=" and 64, " report=" and 64, and the newline. The
// frame of a shorter epoch is shorter by as many bytes.
const MaxBoundReleaseFrameBytes = 233

// maxEpochDigits is the most decimal digits of a role epoch: 2^64-1 has 20.
const maxEpochDigits = 20

// ReleaseBinding is what one managed release binds besides the report line:
// the launch's role epoch and intent, and the plan's digest (the profile
// digest). The probe inside compares the frame with what it built itself from
// its own command line (--release-expect, the text of [ReleaseBinding.Arg])
// and its own report line, and takes nothing from the spec, which is a file in
// the workspace (CC-10 item 4). The frame names one attempt and authenticates
// nothing: what keeps another party's frame out is the connection the holder
// admitted, which only the holder writes.
type ReleaseBinding struct {
	RoleEpoch uint64
	Intent    string
	Digest    string
}

// Arg is the binding as the probe's command line gives it: EPOCH:INTENT:DIGEST,
// the epoch in decimal with no leading zero. An epoch of 0, an intent that is
// not 32 and a digest that is not 64 lower-case hex digits are refused.
func (b ReleaseBinding) Arg() (string, error) {
	if err := b.check(); err != nil {
		return "", err
	}
	return strconv.FormatUint(b.RoleEpoch, 10) + ":" + b.Intent + ":" + b.Digest, nil
}

func (b ReleaseBinding) check() error {
	const field = "release binding"
	switch {
	case b.RoleEpoch == 0:
		return refuse(field, "the role epoch is 0; an epoch is 1 or more")
	case !lowerHexOf(b.Intent, 32):
		return refuse(field, "the intent must be 32 lower-case hex digits")
	case !validDigest(b.Digest):
		return refuse(field, "the digest must be 64 lower-case hex digits")
	}
	return nil
}

// ParseReleaseBinding is the strict inverse of [ReleaseBinding.Arg]: three
// fields split at ":", an epoch of decimal digits with no sign, no space and no
// leading zero, at most 20 digits and no overflow, and the intent and the
// digest of Arg's rules. Arg of the result gives s back.
func ParseReleaseBinding(s string) (ReleaseBinding, error) {
	const field = "release binding"
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return ReleaseBinding{}, refuse(field, "has %d fields, not the three EPOCH:INTENT:DIGEST", len(parts))
	}
	e := parts[0]
	if e == "" || len(e) > maxEpochDigits || e[0] == '0' {
		return ReleaseBinding{}, refuse(field, "the role epoch must be 1 to %d decimal digits with no leading zero", maxEpochDigits)
	}
	for i := 0; i < len(e); i++ {
		if e[i] < '0' || e[i] > '9' {
			return ReleaseBinding{}, refuse(field, "the role epoch must be decimal digits only")
		}
	}
	epoch, err := strconv.ParseUint(e, 10, 64)
	if err != nil {
		return ReleaseBinding{}, refuse(field, "the role epoch does not fit 64 bits")
	}
	b := ReleaseBinding{RoleEpoch: epoch, Intent: parts[1], Digest: parts[2]}
	if err := b.check(); err != nil {
		return ReleaseBinding{}, err
	}
	return b, nil
}

// BoundReleaseFrame returns the release frame of one managed attempt: exactly
//
//	ATANIQ-PROBE-RELEASE v2 epoch=EPOCH intent=INTENT spec=DIGEST report=REPORT
//
// and a newline, at most MaxBoundReleaseFrameBytes long, where REPORT is the
// SHA-256, in lower-case hex, of reportLine: the exact bytes the probe wrote,
// the newline included. The binding is refused as [ReleaseBinding.Arg]
// refuses it, and the report line as [ReleaseFrame] refuses it, with a
// *Refusal and no frame. Version 1 ([ReleaseFrame]) is unchanged.
func BoundReleaseFrame(b ReleaseBinding, reportLine []byte) ([]byte, error) {
	const field = "release frame"
	if err := b.check(); err != nil {
		return nil, err
	}
	switch {
	case len(reportLine) == 0:
		return nil, refuse(field, "the report line is empty")
	case len(reportLine) > MaxReportLineBytes:
		return nil, refuse(field, "the report line is longer than %d bytes", MaxReportLineBytes)
	case !bytes.HasPrefix(reportLine, []byte(ReportPrefix)):
		return nil, refuse(field, "the report line does not start with %q", ReportPrefix)
	case bytes.IndexByte(reportLine, '\n') != len(reportLine)-1:
		return nil, refuse(field, "the report line does not end with exactly one newline")
	}
	sum := sha256.Sum256(reportLine)
	out := make([]byte, 0, MaxBoundReleaseFrameBytes)
	out = append(out, ReleasePrefix...)
	out = append(out, 'v')
	out = strconv.AppendInt(out, ReleaseVersionBound, 10)
	out = append(out, " epoch="...)
	out = strconv.AppendUint(out, b.RoleEpoch, 10)
	out = append(out, " intent="...)
	out = append(out, b.Intent...)
	out = append(out, " spec="...)
	out = append(out, b.Digest...)
	out = append(out, " report="...)
	out = hex.AppendEncode(out, sum[:])
	out = append(out, '\n')
	return out, nil
}

// lowerHexOf says s is exactly n lower-case hex digits.
func lowerHexOf(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
