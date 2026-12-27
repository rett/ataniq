package policy

import (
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

// decodeStrict decodes data into v and refuses what Go's decoder lets through
// (see package strictjson).
func decodeStrict(data []byte, v any) error {
	if err := shape.Decode(data, v); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	return nil
}
