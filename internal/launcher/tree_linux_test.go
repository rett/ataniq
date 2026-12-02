package launcher

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// The made-up values of the fixtures. No host, user, path or secret.
const (
	tAuthority    = "8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e8f3a1c5e"
	tInst16       = "8f3a1c5e8f3a1c5e"
	tIncarnation  = "2b6094e12b6094e12b6094e12b6094e1"
	tLogID        = "d462b91ed462b91ed462b91ed462b91e"
	tDaemonUID    = 2001
	tDaemonGID    = 2001
	tDaemonCgroup = "/system.slice/ataniqd.service"
	tHolderUID    = 2101
	tWorkloadUID  = 2201
	tProject      = "p"
	tWorkspace    = "/work/p"
)

// testKey is the fixture home key: a fixed seed, test only.
func testKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("launcher fixture home key, test!"))
}

// otherTestKey is a second key, for records signed by another signer.
func otherTestKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("another fixture key, test only!!"))
}

// sshLine renders pub as the home-key line of an instance file.
func sshLine(pub ed25519.PublicKey) string {
	blob := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(pub)))
	blob = append(blob, pub...)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob)
}

// setRootUID makes the test's own user the owner the launcher demands, until
// the test ends. A test that does this never runs in parallel with another.
func setRootUID(t *testing.T) {
	t.Helper()
	old := rootUID
	rootUID = os.Geteuid()
	t.Cleanup(func() { rootUID = old })
}

func sum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// tree is a host in a folder of the test: root's trust-root files at the
// release layout's paths below a private root, the folders around them and
// two executables.
type tree struct {
	t    *testing.T
	root string
	lay  hostlayout.Layout
}

// newTree makes the host of a test with the modes the launcher demands: the
// instance file, one project, the digests and the holder and starter
// executables (any bytes that are not an ELF file or the dev mark).
func newTree(t *testing.T) *tree {
	t.Helper()
	setRootUID(t)
	tr := &tree{t: t, root: t.TempDir(), lay: hostlayout.Current()}
	if err := os.Chmod(tr.root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{
		tr.lay.LibDir, path.Dir(tr.lay.LauncherDigests), tr.lay.LauncherInstances, "/var/lib", "/run",
		path.Join(tr.lay.InstanceRun, tInst16, "holder"), path.Join(tr.lay.InstanceRun, tInst16, "hook"),
	} {
		tr.dir(d, 0o755)
	}
	tr.writeInstance(tr.instanceText())
	tr.writeProjects(tr.projectsText())
	tr.install(tr.lay.HolderExe, []byte("holder bytes"))
	tr.install(tr.lay.ProbeExe, []byte("starter bytes"))
	return tr
}

func (tr *tree) abs(p string) string { return filepath.Join(tr.root, p) }

// holderPath and probePath are the layout paths of the two installed
// executables; goFile is the absolute path of a unit's go-file; instRun is a
// layout path below the instances' run folder.
func (tr *tree) holderPath() string { return path.Join(tr.lay.LibDir, tr.lay.HolderExe) }
func (tr *tree) probePath() string  { return path.Join(tr.lay.LibDir, tr.lay.ProbeExe) }
func (tr *tree) goFile(unit string) string {
	return tr.abs(path.Join(tr.lay.LauncherRun, goFolderName, unit))
}
func (tr *tree) instRun(parts ...string) string {
	return path.Join(append([]string{tr.lay.InstanceRun}, parts...)...)
}

// names puts the account names of a release projects text in the layout's.
func (tr *tree) names(text string) string {
	return strings.NewReplacer("ataniq-h", tr.lay.HolderUserPrefix, "ataniq-w", tr.lay.WorkloadUserPrefix).Replace(text)
}

// dir makes the folder p (a layout path) and every folder above it below the
// root, each with the mode.
func (tr *tree) dir(p string, mode os.FileMode) {
	tr.t.Helper()
	cur := tr.root
	for _, c := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		cur = filepath.Join(cur, c)
		if err := os.Mkdir(cur, mode); err != nil && !os.IsExist(err) {
			tr.t.Fatal(err)
		}
		if err := os.Chmod(cur, mode); err != nil {
			tr.t.Fatal(err)
		}
	}
}

// write writes the file p (a layout path) with the mode, replacing one.
func (tr *tree) write(p, content string, mode os.FileMode) {
	tr.t.Helper()
	full := tr.abs(p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	os.Remove(full)
	if err := os.WriteFile(full, []byte(content), mode); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(full, mode); err != nil {
		tr.t.Fatal(err)
	}
}

func (tr *tree) instancePath() string {
	return path.Join(tr.lay.LauncherInstances, tInst16+".conf")
}

// instanceKV returns the members of the instance file in file order.
func (tr *tree) instanceKV() [][2]string {
	return [][2]string{
		{"authority", tAuthority}, {"incarnation", tIncarnation}, {"log-id", tLogID},
		{"home-key", sshLine(testKey().Public().(ed25519.PublicKey))},
		{"daemon-uid", fmt.Sprint(tDaemonUID)}, {"daemon-gid", fmt.Sprint(tDaemonGID)},
		{"daemon-cgroup", tDaemonCgroup},
	}
}

func (tr *tree) instanceText() string {
	var b strings.Builder
	for _, kv := range tr.instanceKV() {
		b.WriteString(kv[0] + " " + kv[1] + "\n")
	}
	return b.String()
}

// instanceWith returns the instance text with one value replaced.
func (tr *tree) instanceWith(key, value string) string {
	var b strings.Builder
	for _, kv := range tr.instanceKV() {
		if kv[0] == key {
			kv[1] = value
		}
		b.WriteString(kv[0] + " " + kv[1] + "\n")
	}
	return b.String()
}

func (tr *tree) writeInstance(text string) {
	tr.t.Helper()
	tr.write(tr.instancePath(), text, 0o644)
}

func (tr *tree) projectsText() string {
	return tr.names(fmt.Sprintf("# the projects of the host\nproject=%s holder=ataniq-h01:%d:%d workload=ataniq-w01:%d:%d workspace=%s memory=1073741824 swap=0 tasks=512\n",
		tProject, tHolderUID, tHolderUID, tWorkloadUID, tWorkloadUID, tWorkspace))
}

func (tr *tree) writeProjects(text string) {
	tr.t.Helper()
	tr.write(tr.lay.LauncherProjects, tr.names(text), 0o644)
}

// install writes the executable name into the library folder and pins it.
func (tr *tree) install(name string, content []byte) {
	tr.t.Helper()
	tr.write(path.Join(tr.lay.LibDir, name), string(content), 0o755)
	tr.pin(name, content)
}

// digestOf is the digest line of every pinned name, by name.
func (tr *tree) pins() map[string]string {
	out := map[string]string{}
	b, err := os.ReadFile(tr.abs(tr.lay.LauncherDigests))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if s, n, ok := strings.Cut(l, "  "); ok {
			out[n] = s
		}
	}
	return out
}

// pin sets the digest line of name to the digest of content, and writes the
// file.
func (tr *tree) pin(name string, content []byte) {
	tr.t.Helper()
	p := tr.pins()
	p[name] = sum(content)
	tr.writePins(p)
}

func (tr *tree) writePins(p map[string]string) {
	tr.t.Helper()
	names := make([]string, 0, len(p))
	for n := range p {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(p[n] + "  " + n + "\n")
	}
	tr.write(tr.lay.LauncherDigests, b.String(), 0o644)
}
