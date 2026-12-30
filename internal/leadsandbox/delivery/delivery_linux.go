// Package delivery measures effective artifacts inside a Linux lead sandbox.
// It grants no authority and makes no assertion about the host source of a
// bind, subsequent changes, provider consumption or successful execution.
package delivery

import (
	"errors"
	"path"
	"slices"
	"strings"

	"golang.org/x/sys/unix"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/pack"
)

// Limits are inclusive. Entries count immutable files and directories
// (including implied parents below folder roots) and mutable store roots.
// Depth counts components from /. Byte limits cover immutable files only.
// Paths include the leading slash. Role, pack, build, version, registry
// and intent strings are each limited to 256 bytes before policy validation.
const (
	MaxEntries    = 4096
	MaxDepth      = 64
	MaxPathBytes  = 4095
	MaxFileBytes  = 16 << 20
	MaxTotalBytes = 64 << 20
	MaxCoreRows   = 256
	MaxRoleBytes  = 256

	helperDir = "/ataniq/hook"
)

// Evidence is the complete public result. No contents, paths, mount
// sources, document names or caller-controlled diagnostics escape.
type Evidence struct {
	Files, Folders, Stores int // Folders counts immutable bind roots only.
	Bytes                  int64
}

// ErrDelivery covers missing evidence, mismatches and measurement errors.
var ErrDelivery = errors.New("sandbox delivery verification failed")

// Verify runs in the final mount namespace as the workload, before it
// starts. Supply separately authenticated launch, selection (including all
// occupied core paths) and manifest with independent helper pin. Keep inputs,
// backing files, credentials, namespace and trusted procfs stable throughout.
// Rechecks detect changes but cannot make a filesystem snapshot atomic.
//
// Every immutable root (including each helper) and store must have its own
// mount. Under /etc, Config, Tree and /ataniq/hook only these mounts and
// exact core rows are accepted. Mounts above those paths (other than /)
// must also be core rows. Unselected optional paths must be absent.
// Ordinary siblings outside immutable folders are not inventoried. Store
// access means effective write and search permission, not a trial write or
// a guarantee of space. Store contents are never opened.
//
// Requires openat2, statx mount IDs, faccessat2 and /proc/thread-self.
// Mountinfo is limited to 4 MiB and 20000 rows. The pack limit is 12 binds.
// This API accepts inside paths only and never resolves mount source names.
// On any failure Verify returns zero evidence and ErrDelivery.
func Verify(launch lp.DeliveryIdentity, binds lp.DeliveryBinds, expected lp.DeliveryEvidence) (Evidence, error) {
	root, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return Evidence{}, ErrDelivery
	}
	defer unix.Close(root)
	return verify(root, kernel{}, launch, binds, expected)
}

func verify(root int, view mountView, launch lp.DeliveryIdentity, binds lp.DeliveryBinds, expected lp.DeliveryEvidence) (Evidence, error) {
	if !bounded(launch, binds, expected) {
		return Evidence{}, ErrDelivery
	}
	table, err := view.table()
	if err != nil {
		return Evidence{}, ErrDelivery
	}
	roots, stores, err := inventory(table, launch, binds, expected.Rows)
	// Validate the pinned inventory and the independently enumerated store
	// destinations before opening anything. Only the second comparison below
	// uses the actual filesystem observations.
	if err != nil || lp.VerifyBindDelivery(launch, binds, expected, expected, stores) != nil {
		return Evidence{}, ErrDelivery
	}
	w := newWalk(root, view, expected.Rows)
	if !absent(root, binds.Optional) {
		return Evidence{}, ErrDelivery
	}
	for _, m := range roots {
		if err := w.visit(root, m.Point[1:], m.Point, m); err != nil {
			return Evidence{}, ErrDelivery
		}
	}
	observed := lp.DeliveryEvidence{Identity: launch, Rows: w.rows}
	if lp.VerifyBindDelivery(launch, binds, expected, observed, stores) != nil ||
		!w.stable() || !absent(root, binds.Optional) {
		return Evidence{}, ErrDelivery
	}
	after, err := view.table()
	if err != nil || !slices.Equal(table, after) {
		return Evidence{}, ErrDelivery
	}
	return w.result, nil
}

func validPath(p string) bool {
	return len(p) <= MaxPathBytes && strings.Count(p, "/") <= MaxDepth &&
		path.IsAbs(p) && path.Clean(p) == p && !strings.ContainsRune(p, 0)
}

func bounded(id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) bool {
	if len(e.Rows) > MaxEntries || len(b.Declared) > 12 || len(b.Optional) > 12 ||
		len(b.Layout.CoreRows) > MaxCoreRows || !validPath(id.Config) || !validPath(id.Tree) ||
		len(id.Pack) > 256 || len(id.Version) > 256 || len(id.Builtin) > 256 ||
		len(id.RegistryID) > 256 || len(id.IntentID) > 256 || id.Transport != pack.Terminal ||
		len(id.DeclarationDigest) != 64 || len(id.ProfileDigest) != 64 || len(id.SpecDigest) != 64 ||
		e.Identity != id || b.Layout.Config != id.Config || b.Layout.Tree != id.Tree {
		return false
	}
	for _, p := range b.Layout.CoreRows {
		if !validPath(p) {
			return false
		}
	}
	for _, bind := range b.Declared {
		p := bind.Inside
		if len(p) > MaxPathBytes || len(bind.Role) > MaxRoleBytes || len(bind.Kind) > 6 {
			return false
		}
		if bind.Role == pack.TreeOverlay {
			p = id.Tree + "/" + p
		}
		if !validPath(p) {
			return false
		}
	}
	for p := range b.Optional {
		if !validPath(p) {
			return false
		}
	}
	for _, r := range e.Rows {
		if !validPath(r.Dest) || len(r.Role) > MaxRoleBytes || len(r.BindRole) > MaxRoleBytes ||
			len(r.Kind) > 6 || len(r.SHA256) != 64 {
			return false
		}
	}
	return true
}

// Start with mountinfo, never the list of selected stores. Keep each mount
// until duplicate and ancestor checks have ruled out shadowing.
func inventory(table []assert.Mount, id lp.DeliveryIdentity, b lp.DeliveryBinds, rows []lp.Measurement) ([]assert.Mount, []string, error) {
	core := map[string]bool{"/": true, id.Config: true, id.Tree: true}
	for _, p := range b.Layout.CoreRows {
		core[p] = true
	}
	store := make(map[string]bool)
	for _, bind := range b.Declared {
		if bind.Role == pack.SessionStore {
			store[bind.Inside] = true
		}
	}
	// Only top-level artifacts may have mounts. In particular a mount
	// over a file in a folder is forbidden even if the bytes agree.
	folders := make(map[string]bool)
	for _, r := range rows {
		if r.Kind == "folder" {
			folders[r.Dest] = true
		}
	}
	required := make(map[string]bool)
	for _, r := range rows {
		p := path.Dir(r.Dest)
		for p != "/" && !folders[p] {
			p = path.Dir(p)
		}
		if p == "/" {
			required[r.Dest] = true
		}
	}

	ids := make(map[int]bool)
	points := make(map[string]int)
	var roots []assert.Mount
	var stores []string
	for _, m := range table {
		p := m.Point
		if m.ID <= 0 || ids[m.ID] || !path.IsAbs(p) || path.Clean(p) != p {
			return nil, nil, ErrDelivery
		}
		ids[m.ID] = true
		relevant := false
		for _, dir := range []string{id.Config, id.Tree, "/etc", helperDir} {
			if p == "/" || p == dir || strings.HasPrefix(p, dir+"/") || strings.HasPrefix(dir, p+"/") {
				relevant = true
				break
			}
		}
		if !relevant {
			continue
		}
		if points[p] != 0 || !validPath(p) {
			return nil, nil, ErrDelivery
		}
		points[p] = m.ID
		switch {
		case core[p]:
			continue
		case store[p]:
			stores = append(stores, p)
		case required[p]:
			delete(required, p)
		default:
			return nil, nil, ErrDelivery
		}
		roots = append(roots, m)
	}
	if len(required) != 0 || points["/"] == 0 {
		return nil, nil, ErrDelivery
	}
	for _, m := range roots {
		parent := path.Dir(m.Point)
		for points[parent] == 0 {
			parent = path.Dir(parent)
		}
		if m.ParentID != points[parent] {
			return nil, nil, ErrDelivery
		}
	}
	return roots, stores, nil
}
