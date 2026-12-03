// Package directoryid reads the byte-framed IDs written by clientapi.DirectoryTarget.ID.
package directoryid

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Lead reads the project and role only after validating all five fields.
func Lead(id string) (project, role string, ok bool) {
	rest, ok := strings.CutPrefix(id, "lead2/")
	if !ok {
		return "", "", false
	}
	var fields [5]string
	for i := range fields {
		n, after, found := strings.Cut(rest, ":")
		size, err := strconv.Atoi(n)
		if !found || err != nil || size < 0 || size > len(after) || strconv.Itoa(size) != n {
			return "", "", false
		}
		fields[i], rest = after[:size], after[size:]
		if !utf8.ValidString(fields[i]) {
			return "", "", false
		}
	}
	generation, err := strconv.ParseUint(fields[3], 10, 64)
	if rest != "" || err != nil || strconv.FormatUint(generation, 10) != fields[3] {
		return "", "", false
	}
	return fields[1], fields[2], true
}
