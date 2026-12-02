package assert

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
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
