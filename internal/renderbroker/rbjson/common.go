package rbjson

import (
	"regexp"
	"strings"
	"time"
)

var (
	identifierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	codePattern       = regexp.MustCompile(`^[A-Z_]{3,40}$`)
	decimalPattern    = regexp.MustCompile(`^[0-9]{1,9}(\.[0-9]{1,9})?$`)
	labelPattern      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func ValidIdentifier(s string) bool { return identifierPattern.MatchString(s) }
func ValidCode(s string) bool       { return codePattern.MatchString(s) }
func ValidDecimal(s string) bool    { return decimalPattern.MatchString(s) }

// ValidTime checks both the UTC seconds spelling and the calendar date.
func ValidTime(s string) bool {
	const layout = "2006-01-02T15:04:05Z"
	if len(s) != len(layout) {
		return false
	}
	_, err := time.Parse(layout, s)
	return err == nil
}

// ValidHostname accepts exact lowercase DNS hostnames in label form.
func ValidHostname(s string) bool {
	if len(s) > 253 {
		return false
	}
	for label := range strings.SplitSeq(s, ".") {
		if !labelPattern.MatchString(label) {
			return false
		}
	}
	// An all-numeric final label can designate an address.
	last := s[strings.LastIndexByte(s, '.')+1:]
	return strings.Trim(last, "0123456789") != ""
}
