// Package rbpack implements the render broker's pack formats.
package rbpack

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
)

// ManifestEntry describes an entry observed by a no-follow walk of a pack.
// Type is "file", "dir", "symlink", or a special file type. Mode holds the
// stored Unix permission bits. Only regular files contribute content.
type ManifestEntry struct {
	Path    string
	Type    string
	Mode    uint32
	Content []byte
}

// BuildManifest returns the skill-manifest/1 text and its sha256: digest.
// The caller acquires the root and entries without following links and checks
// opened handles against the listing. This function checks the root spelling
// and the supplied entries, which must include empty directories.
func BuildManifest(root string, entries []ManifestEntry) ([]byte, string, error) {
	if root == "" {
		return nil, "", errors.New("ROOT_INVALID")
	}
	for component := range strings.SplitSeq(root, "/") {
		if component == ".." {
			return nil, "", errors.New("ROOT_INVALID")
		}
	}

	paths := make(manifestPaths)
	var files []ManifestEntry
	for _, e := range entries {
		switch e.Type {
		case "symlink":
			return nil, "", errors.New("LINK")
		case "dir", "file":
			if err := paths.add(e.Path, e.Type == "file"); err != nil {
				return nil, "", err
			}
		default:
			return nil, "", errors.New("SPECIAL_FILE")
		}
		if e.Type == "file" {
			files = append(files, e)
		}
	}
	if len(files) == 0 {
		return nil, "", errors.New("EMPTY_PACK")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	var text bytes.Buffer
	for _, f := range files {
		fmt.Fprintf(&text, "%s\t%x\t%d\n", f.Path, sha256.Sum256(f.Content), (f.Mode&0o100)>>6)
	}
	return text.Bytes(), fmt.Sprintf("sha256:%x", sha256.Sum256(text.Bytes())), nil
}

// CheckManifestText validates skill-manifest/1 bytes without access to the pack.
func CheckManifestText(text []byte) error {
	if len(text) == 0 {
		return errors.New("EMPTY_PACK")
	}
	body, ok := strings.CutSuffix(string(text), "\n")
	if !ok {
		return errors.New("manifest lacks final LF")
	}
	paths := make(manifestPaths)
	var previous string
	for line := range strings.SplitSeq(body, "\n") {
		path, fields, ok := strings.Cut(line, "\t")
		hash, exec, hasExec := strings.Cut(fields, "\t")
		if !ok || !hasExec || len(hash) != sha256.Size*2 || strings.Trim(hash, "0123456789abcdef") != "" || (exec != "0" && exec != "1") {
			return errors.New("invalid manifest row")
		}
		if err := paths.add(path, true); err != nil {
			return err
		}
		if path < previous {
			return errors.New("manifest paths out of order")
		}
		previous = path
	}
	return nil
}

// Each folded prefix records its original spelling. An implied directory can
// appear once as a listed entry, before or after any of its children.
type manifestPaths map[string]struct {
	spelling string
	file     bool
	listed   bool
}

func (paths manifestPaths) add(path string, file bool) error {
	if path == "." || !fs.ValidPath(path) {
		return errors.New("PATH_INVALID")
	}
	for i := 0; i < len(path); i++ {
		c := path[i]
		if c < ' ' || c > '~' || strings.IndexByte("\"\\<>&", c) >= 0 {
			return errors.New("PATH_INVALID")
		}
	}
	if strings.Count(path, "/") >= 32 {
		return errors.New("PATH_TOO_DEEP")
	}
	folded := strings.ToLower(path)
	end := 0
	for component := range strings.SplitSeq(path, "/") {
		end += len(component)
		prefix, key := path[:end], folded[:end]
		listed := end == len(path)
		isFile := listed && file
		node, ok := paths[key]
		if ok {
			switch {
			case node.spelling != prefix:
				return errors.New("CASE_COLLISION")
			case node.file != isFile:
				return errors.New("FILE_DIRECTORY_CLASH")
			case node.listed && listed:
				return errors.New("DUPLICATE_PATH")
			}
		}
		node.spelling = prefix
		node.file = isFile
		node.listed = node.listed || listed
		paths[key] = node
		end++ // slash before the next component
	}
	return nil
}
