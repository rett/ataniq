package transport

import (
	"regexp"
	"strings"
)

// HTTP media-type and parameters (RFC 9110 §§5.6 and 8.3.1). The type
// and subtype are the only capture. A quoted value can contain obs-text,
// including bytes which Go's regexp engine decodes as the replacement rune.
const (
	token        = "[!#$%&'*+.^_`|~A-Za-z0-9-]+"
	ows          = `[ \t]*`
	obsText      = `\x{80}-\x{10ffff}`
	qdtext       = `[\t !\x23-\x5b\x5d-\x7e` + obsText + `]`
	quotedPair   = `\\[\t -~` + obsText + `]`
	quotedString = `"(?:` + qdtext + `|` + quotedPair + `)*"`
	parameter    = token + `=(?:` + token + `|` + quotedString + `)`
)

var mediaType = regexp.MustCompile(`^(` + token + `/` + token + `)(?:` + ows + `;` + ows + `(?:` + parameter + `)?)*$`)

func responseMediaType(fields []string) string {
	if len(fields) == 1 {
		match := mediaType.FindStringSubmatch(strings.Trim(fields[0], " \t"))
		if match != nil {
			return strings.ToLower(match[1])
		}
	}
	return ""
}
