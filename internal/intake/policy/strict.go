package policy

import (
	"encoding/hex"
	"errors"
	"fmt"

	"ataniq/internal/intake/strictjson"
)

// shape is the form of a policy file: the keys of each object of the format,
// by the place of the object, "" for the file itself and "gates[]" for one
// gate. Every key is required and is matched byte for byte. The format needs a
// depth of three (the file, the gates, one gate).
var shape = strictjson.Shape{
	Keys: map[string][]string{
		"": {"version", "project", "role", "template_sha256", "fetch", "screen",
			"ordinary", "owner_first", "targets", "small", "gates"},
		"fetch":   {"max_source", "max_staged", "max_mirror", "timeout_seconds"},
		"screen":  {"max_commits", "max_blob_bytes", "login_names", "markers_hex"},
		"small":   {"max_commits", "max_paths", "max_patch_bytes", "max_file_bytes"},
		"gates[]": {"name", "command"},
	},
	MaxDepth: 4,
}

// markersShape is the form of a file that [ParseMarkers] reads.
var markersShape = strictjson.Shape{Keys: map[string][]string{"": {"markers_hex"}}, MaxDepth: 2}

// ParseMarkers reads a list of markers that stands in a file of its own,
// {"markers_hex": [..]}, as strictly as [Parse]. The rules for the list are
// those of the policy's list, and it holds at least one marker.
func ParseMarkers(data []byte) ([][]byte, error) {
	if len(data) > MaxFileBytes {
		return nil, fmt.Errorf("policy: the file has more than %d bytes", MaxFileBytes)
	}
	var f struct {
		MarkersHex []string `json:"markers_hex"`
	}
	if err := markersShape.Decode(data, &f); err != nil {
		return nil, fmt.Errorf("policy: %w", err)
	}
	if len(f.MarkersHex) == 0 {
		return nil, errors.New("policy: no marker")
	}
	return decodeMarkers(f.MarkersHex)
}

// decodeMarkers checks a list of markers and returns their bytes. An error
// names a marker by its place in the list.
func decodeMarkers(list []string) ([][]byte, error) {
	if len(list) > MaxMarkers {
		return nil, fmt.Errorf("policy: more than %d markers", MaxMarkers)
	}
	var markers [][]byte
	for i, m := range list {
		b, err := hex.DecodeString(m)
		if err != nil || len(b) < MinMarkerBytes || len(b) > MaxMarkerBytes {
			return nil, fmt.Errorf("policy: marker %d is not hex of %d to %d bytes", i+1, MinMarkerBytes, MaxMarkerBytes)
		}
		markers = append(markers, b)
	}
	return markers, nil
}

// decodeStrict decodes data into v and refuses what Go's decoder lets through
// (see package strictjson).
func decodeStrict(data []byte, v any) error {
	if err := shape.Decode(data, v); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	return nil
}
