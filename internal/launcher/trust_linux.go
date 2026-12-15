package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
)

// rootUID is the owner every trust-root path, runtime folder and go-file must
// have. It is 0 and only a test replaces it, restoring it with t.Cleanup and
// never in parallel.
var rootUID = 0

// geteuid is the effective user id the root-only commands check. Only a test
// replaces it, under the same rules as rootUID.
var geteuid = os.Geteuid

// trustError is a path of root's trust root that fails a rule. It names the
// path relative to the root and the rule, never what the file held.
type trustError struct {
	path string
	rule string
}

func (e *trustError) Error() string { return "trust root: " + e.path + ": " + e.rule }

// trustRefusal makes the trust-root refusal of an error of this file.
func trustRefusal(err error) *Refusal {
	var te *trustError
	if errors.As(err, &te) {
		return refuse(brokerwire.CodeTrustRoot, "%s: %s", te.path, te.rule)
	}
	return refuse(brokerwire.CodeTrustRoot, "%s", err.Error())
}

// The classes of what openTrusted opens.
type fileClass int

const (
	// classConfig is a regular file of a trust-root list: at most 64 KiB, mode
	// 0644 or stricter.
	classConfig fileClass = iota
	// classExec is a regular executable: mode 0755 or stricter.
	classExec
	// classDir is a folder.
	classDir
)

// ruleMissing is the rule of a trust-root error for a name that does not exist.
const ruleMissing = "does not exist"

// errnoRule says in words what an errno of an open means for the trust root.
func errnoRule(dirfd int, name string, err error) string {
	switch {
	case errors.Is(err, unix.ENOENT):
		return ruleMissing
	case errors.Is(err, unix.ELOOP), errors.Is(err, unix.ENOTDIR):
		var st unix.Stat_t
		if dirfd >= 0 && unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return "is a symbolic link"
		}
		return "is not a folder where a folder is needed"
	}
	return "cannot be opened"
}

// checkStat holds one opened entry to the rules of the trust root: owned by
// rootUID, not group- or other-writable and, for a file of the last component,
// regular, within its size and mode, with no setuid, setgid or sticky bit.
func checkStat(fd int, rel string, isDir bool, class fileClass) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return &trustError{rel, "cannot be read"}
	}
	if int(st.Uid) != rootUID {
		return &trustError{rel, "is not owned by root"}
	}
	if st.Mode&0o022 != 0 {
		return &trustError{rel, "is group- or other-writable"}
	}
	if isDir {
		if st.Mode&unix.S_IFMT != unix.S_IFDIR {
			return &trustError{rel, "is not a folder"}
		}
		return nil
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return &trustError{rel, "is not a regular file"}
	}
	if st.Mode&(unix.S_ISUID|unix.S_ISGID|unix.S_ISVTX) != 0 {
		return &trustError{rel, "has a setuid, setgid or sticky bit"}
	}
	switch class {
	case classConfig:
		if st.Mode&0o7777&^0o644 != 0 {
			return &trustError{rel, "has a mode looser than 0644"}
		}
		if st.Size > maxConfigFile {
			return &trustError{rel, fmt.Sprintf("is over %d bytes", maxConfigFile)}
		}
	case classExec:
		if st.Mode&0o7777&^0o755 != 0 {
			return &trustError{rel, "has a mode looser than 0755"}
		}
		if st.Size > maxExecutable {
			return &trustError{rel, "is too large"}
		}
	}
	return nil
}

// relOf returns the path of a hostlayout path relative to the root: absolute
// and clean in, no leading slash out.
func relOf(abs string) (string, error) {
	if !path.IsAbs(abs) || path.Clean(abs) != abs || abs == "/" {
		return "", &trustError{abs, "is not an absolute clean path of the layout"}
	}
	return abs[1:], nil
}

// openTrusted opens rel, a clean relative path below root, component by
// component with O_NOFOLLOW. The root and every component must pass checkStat
// (a folder for all but the last, and for the last when class is classDir).
// The returned file is the opened entry. A refusal is a *trustError.
func openTrusted(root, rel string, class fileClass) (*os.File, error) {
	if rel == "" || strings.ContainsRune(rel, 0) {
		return nil, &trustError{rel, "is not a path"}
	}
	comps := strings.Split(rel, "/")
	for _, c := range comps {
		if c == "" || c == "." || c == ".." {
			return nil, &trustError{rel, "is not a clean relative path"}
		}
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, &trustError{".", errnoRule(-1, "", err)}
	}
	if err := checkStat(fd, ".", true, classDir); err != nil {
		unix.Close(fd)
		return nil, err
	}
	walked := ""
	for i, c := range comps {
		last := i == len(comps)-1
		walked = path.Join(walked, c)
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		isDir := !last || class == classDir
		if isDir {
			flags |= unix.O_DIRECTORY
		}
		next, err := unix.Openat(fd, c, flags, 0)
		if err != nil {
			rule := errnoRule(fd, c, err)
			unix.Close(fd)
			return nil, &trustError{walked, rule}
		}
		unix.Close(fd)
		if err := checkStat(next, walked, isDir, class); err != nil {
			unix.Close(next)
			return nil, err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), walked), nil
}

// readTrusted reads a whole trust-root list.
func readTrusted(root, rel string) ([]byte, error) {
	f, err := openTrusted(root, rel, classConfig)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfigFile+1))
	if err != nil || len(b) > maxConfigFile {
		return nil, &trustError{rel, "cannot be read within its size"}
	}
	return b, nil
}

// trustRoot is root's files, read: the digests, the instances and the projects.
type trustRoot struct {
	digests   map[string]string
	instances map[string]*instanceConf
	byUID     map[uint32]*instanceConf
	projects  map[string]*projectConf
}

// loadTrust reads the trust root under cfg.Root, with the rules of the
// package documentation. Every failure is a *trustError.
func loadTrust(root string, lay hostlayout.Layout) (*trustRoot, error) {
	tr := &trustRoot{instances: map[string]*instanceConf{}, byUID: map[uint32]*instanceConf{}}

	rel, err := relOf(lay.LauncherDigests)
	if err != nil {
		return nil, err
	}
	b, err := readTrusted(root, rel)
	if err != nil {
		return nil, err
	}
	if tr.digests, err = parseDigests(b); err != nil {
		return nil, &trustError{rel, err.Error()}
	}
	for _, name := range []string{lay.HolderExe, lay.ProbeExe} {
		if _, ok := tr.digests[name]; !ok {
			return nil, &trustError{rel, "no digest line for " + name}
		}
	}

	if rel, err = relOf(lay.LauncherInstances); err != nil {
		return nil, err
	}
	dir, err := openTrusted(root, rel, classDir)
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return nil, &trustError{rel, "cannot be listed"}
	}
	for _, e := range entries {
		inst16, ok := strings.CutSuffix(e.Name(), ".conf")
		if !ok || !isLowerHex(inst16, 16) {
			return nil, &trustError{rel + "/" + e.Name(), "is not an instance file name (16 lower-case hex digits and .conf)"}
		}
		file := rel + "/" + e.Name()
		b, err := readTrusted(root, file)
		if err != nil {
			return nil, err
		}
		c, err := parseInstance(inst16, b, lay)
		if err != nil {
			return nil, &trustError{file, err.Error()}
		}
		tr.instances[inst16] = c
	}
	if len(tr.instances) == 0 {
		return nil, &trustError{rel, "holds no instance file"}
	}

	if rel, err = relOf(lay.LauncherProjects); err != nil {
		return nil, err
	}
	if b, err = readTrusted(root, rel); err != nil {
		return nil, err
	}
	if tr.projects, err = parseProjects(b, lay); err != nil {
		return nil, &trustError{rel, err.Error()}
	}
	if err := checkIDs(tr.instances, tr.projects); err != nil {
		return nil, &trustError{rel, err.Error()}
	}
	for _, c := range tr.instances {
		tr.byUID[c.DaemonUID] = c
	}
	return tr, nil
}
