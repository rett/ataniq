package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"ataniq/internal/peeradmit"
	"ataniq/internal/renderbroker/rbjson"
)

// The gate peers file (hostlayout RenderGatePeersPath) names the peers the
// broker's gate socket admits. It is root's configuration: the owner writes
// it by hand as root, and the broker only reads it, once, at its start. It is
// one JSON object of exactly two members:
//
//	{
//	  "format": "ataniq-render-gate-peers/1",
//	  "peers": [
//	    {"user": "qargi-gate", "cgroup": "/system.slice/qargi-gate.service",
//	     "below": false, "project": "alpha", "role": "gate"}
//	  ]
//	}
//
// Each peer has exactly the five members shown, every one required: the
// account the peer runs as, the control group of its unit (exactly, or with
// below true the unit and every group below it), and the project and role
// its requests must carry. The parse is the broker's strict one (formats.md
// section 2.1): a duplicate member, a number that is not an integer, an
// unknown member, a missing one or a value of another type refuses the whole
// file. An empty peers list is allowed: the gate then admits no one.
const (
	gatePeersFormat = "ataniq-render-gate-peers/1"
	// maxGatePeersBytes bounds the file a load reads.
	maxGatePeersBytes = 64 << 10
	// maxGatePeers bounds the peers of one file.
	maxGatePeers = 256
	// maxGroupBytes bounds a peer's cgroup path, as the server does.
	maxGroupBytes = 4096
)

// errGatePeers is the class of every refusal of the gate peers file.
var errGatePeers = errors.New("the gate peers file is refused")

// gatePeer is one entry of the gate peers file, its user still a name.
type gatePeer struct {
	User          string
	Cgroup        string
	Below         bool
	Project, Role string
}

// accountName is an account name the way the kits spell one: a lower-case
// letter or underscore, then up to 31 lower-case letters, digits, - or _.
var accountName = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

// loadGatePeers reads the gate peers file at path, which owner must own:
// root (0) for the service, the test's own uid in a test. The file must be a
// regular file with one link, not a symbolic link, owned by owner, with no
// group or world write bit and no setuid, setgid or sticky bit; its folder
// must be a real folder of owner that group and world cannot write, so no
// one else can replace the file. A missing file is an error that wraps
// fs.ErrNotExist.
func loadGatePeers(path string, owner uint32) ([]gatePeer, error) {
	data, err := readOwnedConfig(path, owner, maxGatePeersBytes, errGatePeers)
	if err != nil {
		return nil, err
	}
	peers, err := parseGatePeers(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errGatePeers, path, err)
	}
	return peers, nil
}

// readOwnedConfig checks the folder and opened file before reading bounded data.
func readOwnedConfig(path string, owner uint32, limit int64, class error) ([]byte, error) {
	refuse := func(path, format string, args ...any) error {
		return fmt.Errorf("%w: %s: %s", class, path, fmt.Sprintf(format, args...))
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, refuse(path, "not an absolute clean path")
	}
	dir := filepath.Dir(path)
	var dst syscall.Stat_t
	if err := syscall.Lstat(dir, &dst); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", class, dir, err)
	}
	switch {
	case dst.Mode&syscall.S_IFMT != syscall.S_IFDIR:
		return nil, refuse(dir, "the folder is not a real folder")
	case dst.Uid != owner:
		return nil, refuse(dir, "the folder is owned by user %d, not %d", dst.Uid, owner)
	case dst.Mode&0o022 != 0:
		return nil, refuse(dir, "the folder is writable by its group or others")
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, refuse(path, "a symbolic link")
		}
		return nil, fmt.Errorf("%w: %w", class, &os.PathError{Op: "open", Path: path, Err: err})
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", class, path, err)
	}
	switch {
	case st.Mode&syscall.S_IFMT != syscall.S_IFREG:
		return nil, refuse(path, "not a regular file")
	case st.Nlink != 1:
		return nil, refuse(path, "a regular file with %d links, not one", st.Nlink)
	case st.Uid != owner:
		return nil, refuse(path, "owned by user %d, not %d", st.Uid, owner)
	case st.Mode&0o022 != 0:
		return nil, refuse(path, "writable by its group or others")
	case st.Mode&0o7000 != 0:
		return nil, refuse(path, "carries a setuid, setgid or sticky bit")
	case st.Size > limit:
		return nil, refuse(path, "over %d bytes", limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", class, path, err)
	}
	if int64(len(data)) > limit {
		return nil, refuse(path, "over %d bytes", limit)
	}
	return data, nil
}

// parseGatePeers reads the content of a gate peers file.
func parseGatePeers(data []byte) ([]gatePeer, error) {
	root, err := rbjson.Parse(data)
	if err != nil {
		return nil, errors.New("not one JSON object of the strict form")
	}
	if err := exactMembers(root, "format", "peers"); err != nil {
		return nil, err
	}
	if f, ok := root["format"].(string); !ok || f != gatePeersFormat {
		return nil, fmt.Errorf("format is not %q", gatePeersFormat)
	}
	list, ok := root["peers"].([]any)
	if !ok {
		return nil, errors.New("peers is not a list")
	}
	if len(list) > maxGatePeers {
		return nil, fmt.Errorf("more than %d peers", maxGatePeers)
	}
	peers := make([]gatePeer, 0, len(list))
	seen := map[gatePeer]bool{}
	for i, v := range list {
		p, err := parseGatePeer(v)
		if err != nil {
			return nil, fmt.Errorf("peer %d: %w", i+1, err)
		}
		if seen[p] {
			return nil, fmt.Errorf("peer %d: the same as an earlier peer", i+1)
		}
		seen[p] = true
		peers = append(peers, p)
	}
	return peers, nil
}

func parseGatePeer(v any) (gatePeer, error) {
	o, ok := v.(map[string]any)
	if !ok {
		return gatePeer{}, errors.New("not an object")
	}
	if err := exactMembers(o, "below", "cgroup", "project", "role", "user"); err != nil {
		return gatePeer{}, err
	}
	var p gatePeer
	var okUser, okGroup, okProject, okRole, okBelow bool
	p.User, okUser = o["user"].(string)
	p.Cgroup, okGroup = o["cgroup"].(string)
	p.Project, okProject = o["project"].(string)
	p.Role, okRole = o["role"].(string)
	p.Below, okBelow = o["below"].(bool)
	switch {
	case !okUser || !accountName.MatchString(p.User):
		return gatePeer{}, errors.New("user is not an account name")
	case p.User == "root":
		return gatePeer{}, errors.New("user is root")
	case !okGroup || len(p.Cgroup) > maxGroupBytes || p.Cgroup == "/" || !peeradmit.ValidGroup(p.Cgroup) || hasControl(p.Cgroup):
		return gatePeer{}, errors.New("cgroup is not a clean absolute path below the root group")
	case !okBelow:
		return gatePeer{}, errors.New("below is not true or false")
	case !okProject || !rbjson.ValidIdentifier(p.Project):
		return gatePeer{}, errors.New("project is not an identifier")
	case !okRole || !rbjson.ValidIdentifier(p.Role):
		return gatePeer{}, errors.New("role is not an identifier")
	}
	return p, nil
}

// exactMembers refuses an object whose members are not exactly names.
func exactMembers(o map[string]any, names ...string) error {
	for _, n := range names {
		if _, ok := o[n]; !ok {
			return fmt.Errorf("the member %s is missing", n)
		}
	}
	if len(o) != len(names) {
		for k := range o {
			known := false
			for _, n := range names {
				known = known || k == n
			}
			if !known {
				return fmt.Errorf("unknown member %q", k)
			}
		}
	}
	return nil
}

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
