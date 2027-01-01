package egressproxy

import (
	"maps"
	"slices"
	"strings"
)

// specialEnds are the last labels of the names that AnyName never lets pass.
// Such a name belongs to no public server: it means this machine, its local
// network or a network of its own, or nothing, so a local resolver could
// answer it with a place the client must not reach.
var specialEnds = map[string]bool{
	"arpa":        true, // home.arpa with it
	"corp":        true,
	"home":        true,
	"internal":    true,
	"intranet":    true,
	"invalid":     true,
	"lan":         true,
	"local":       true,
	"localdomain": true,
	"localhost":   true,
	"onion":       true,
	"private":     true,
	"test":        true,
}

// publicName tells whether AnyName lets h pass: a name as validHost takes it
// that is not special and that no address parser reads as a number. Some of
// them take hex parts, so 127.0.0.0x1 is a loopback address to them.
func publicName(h string) bool {
	if !validHost(h) {
		return false
	}
	last := h[strings.LastIndexByte(h, '.')+1:]
	if hex, ok := strings.CutPrefix(last, "0x"); ok && strings.Trim(hex, "0123456789abcdef") == "" {
		return false
	}
	return !specialEnds[last]
}

// PublicName tells whether h is an exact lower-case DNS name of a public host,
// as AnyName lets it pass.
func PublicName(h string) bool { return publicName(h) }

// SpecialEnds are the last labels that a listed host must not have either. The
// proxy does not ask this for a listed host, so the maker of the list does.
func SpecialEnds() []string { return slices.Sorted(maps.Keys(specialEnds)) }
