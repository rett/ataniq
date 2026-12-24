//go:build linux

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
)

// The made-up values of the managed tests. Every one is obvious test bytes.
const (
	testInst16 = "0123456789abcdef"
	testHex32  = "00112233445566778899aabbccddeeff"
	testStem   = "ataniq-m2-" + testHex32
)

// mhost is the temporary root of one managed test and the deps that run the
// holder against it. Every seam the managed mode must never reach fails the
// test when it is called.
type mhost struct {
	t      *testing.T
	root   string
	errbuf *syncBuf
	// act is what the activation seam returns, and actCalls counts its calls;
	// a host with no act has no seam, and the managed mode reads the real
	// files of its (empty) root through none.
	act      *activation.State
	actCalls int
	// boot and bootErr are what the boot clock seam returns.
	boot    uint64
	bootErr error
	// dumpable records the calls of the dumpable seam, which the real
	// process never gets in a test, and dumpableErr is what it returns.
	dumpable    []bool
	dumpableErr error
	// tweak changes the deps of a run: the cases that go past the release
	// seam put their own carrier, signals, build and serving seams there.
	tweak func(d *deps)
}

func newMHost(t *testing.T) *mhost {
	t.Helper()
	// The temporary folder is resolved once, so that the test root is its own
	// real path: the holder refuses a recordings folder whose deepest existing
	// path is reached through a link (checkRecordingsFolder).
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newMHostIn(t, filepath.Join(base, "host"))
}

// newMHostIn makes the test root at root, a folder that does not exist yet.
// It empties both seams of the release for the test (no test of the package
// is parallel), so that every case of the fixture means "with the seams
// empty", the release build's composition, in every build.
func newMHostIn(t *testing.T, root string) *mhost {
	t.Helper()
	oldRelease, oldProof := managedRelease, proofOpensStart
	managedRelease, proofOpensStart = nil, nil
	t.Cleanup(func() { managedRelease, proofOpensStart = oldRelease, oldProof })
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &mhost{t: t, root: root, errbuf: &syncBuf{}}
}

// launchDir is the launch folder of an instance and a stem, as the launcher
// names it, below the test root.
func (h *mhost) launchDir(inst16, stem string) string {
	return hostJoin(h.root, hostlayout.Current().InstanceRun, inst16, holderFolder, stem)
}

// deps are the deps of a run: the managed root is the test root, and every
// seam of the scratch start fails the test when called.
func (h *mhost) deps() deps {
	never := func(what string) {
		h.t.Helper()
		h.t.Errorf("the managed mode called %s", what)
	}
	d := deps{
		stderr:   h.errbuf,
		procRoot: filepath.Join(h.root, "proc"),
		now:      time.Now,
		signals: func() (<-chan os.Signal, func()) {
			never("d.signals")
			return make(chan os.Signal), func() {}
		},
		ignoredSignals: func() ([]syscall.Signal, error) {
			never("d.ignoredSignals")
			return nil, nil
		},
		tweakSession:   func(*session.Config) { never("d.tweakSession") },
		tweakServe:     func(*serve.Config) { never("d.tweakServe") },
		beforeRoleLock: func() { never("d.beforeRoleLock") },
		build: func() (buildid.Identity, error) {
			never("d.build")
			return buildid.Identity{}, nil
		},
		managed: managedDeps{
			root: h.root,
			activation: func() activation.State {
				h.actCalls++
				if h.act == nil {
					return activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent}}
				}
				return *h.act
			},
			boottime: func() (uint64, error) { return h.boot, h.bootErr },
			dumpable: func(on bool) error { h.dumpable = append(h.dumpable, on); return h.dumpableErr },
			carrier: func() (int, error) {
				never("the launcher's carrier")
				return -1, errors.New("no carrier in this test")
			},
			listen: func(string, string, hookport.Managed) (net.Listener, error) {
				never("listen")
				return nil, errors.New("no listener in this test")
			},
			newServer: func(serve.Config) (managedServer, error) {
				never("newServer")
				return nil, errors.New("no server in this test")
			},
			filter: func() error { never("filter"); return errors.New("no filter in this test") },
			runHolder: func(context.Context, sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
				never("RunHolder")
				return sandboxstart.HolderStarted{}, errors.New("no start in this test")
			},
		},
	}
	if h.tweak != nil {
		h.tweak(&d)
	}
	return d
}

// run runs the holder with args and returns its exit status. The stderr of the
// run is h.errbuf.
func (h *mhost) run(args ...string) int {
	h.t.Helper()
	h.actCalls, h.dumpable = 0, nil
	h.errbuf.mu.Lock()
	h.errbuf.b.Reset()
	h.errbuf.mu.Unlock()
	return run(args, h.deps())
}

// stderr is what the last run wrote.
func (h *mhost) stderr() string { return h.errbuf.String() }

// refusedWith runs args and requires exit 2 and exactly one line, the refusal
// "ataniq-holder: refused: CODE: ..." that names the code, with the tree under
// the test root and the process's descriptors unchanged. It returns the line.
func (h *mhost) refusedWith(code string, args ...string) string {
	h.t.Helper()
	before, fdsBefore := treeSnapshot(h.t, h.root), openFDs(h.t)
	got := h.run(args...)
	if got != exitRefuse {
		h.t.Errorf("exit %d, want %d; stderr: %q", got, exitRefuse, h.stderr())
	}
	line := h.stderr()
	if want := "ataniq-holder: refused: " + code + ": "; !strings.HasPrefix(line, want) || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
		h.t.Errorf("stderr %q is not exactly one line that starts %q", line, want)
	}
	if diff := diffSnapshots(before, treeSnapshot(h.t, h.root)); diff != "" {
		h.t.Errorf("a refusal changed the tree: %s", diff)
	}
	if after := openFDs(h.t); after != fdsBefore {
		h.t.Errorf("the process had %d descriptors open before the run and %d after", fdsBefore, after)
	}
	return line
}

// tagRefusal is the line of a build with the ataniq_canary tag.
const tagRefusal = "ataniq-holder: refused: managed-tag: a build with the tag ataniq_canary never runs managed; nothing was read\n"

// underTag is what an untagged test file does in the build with the
// ataniq_canary tag, which refuses --managed before it reads anything: it runs
// args, requires exactly the tag refusal and returns true, and the case ends.
// In a build without the tag it does nothing and returns false.
func (h *mhost) underTag(args ...string) bool {
	h.t.Helper()
	if managedBuild {
		return false
	}
	h.refusedWith(codeManagedTag, args...)
	if h.actCalls != 0 {
		h.t.Errorf("the tag refusal read the activation record")
	}
	if h.stderr() != tagRefusal {
		h.t.Errorf("stderr %q, want %q", h.stderr(), tagRefusal)
	}
	return true
}

// treeSnapshot lists every entry below dir: its type, mode, size, link count
// and, for a regular file, its content's hash.
func treeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		desc := fmt.Sprintf("%v %o size=%d", fi.Mode().Type(), fi.Mode().Perm(), fi.Size())
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			desc += fmt.Sprintf(" nlink=%d uid=%d gid=%d", st.Nlink, st.Uid, st.Gid)
		}
		if fi.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			desc += fmt.Sprintf(" sha=%x", sha256.Sum256(b))
		}
		out[rel] = desc
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// diffSnapshots describes the first difference of two snapshots, or "".
func diffSnapshots(before, after map[string]string) string {
	for p, d := range before {
		if a, ok := after[p]; !ok {
			return "removed " + p
		} else if a != d {
			return "changed " + p
		}
	}
	for p := range after {
		if _, ok := before[p]; !ok {
			return "added " + p
		}
	}
	return ""
}

// openFDs counts the descriptors this process has open.
func openFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(ents)
}

// refusedBeforeRead is refusedWith for a refusal that comes before the
// activation record is read: the activation seam is never called.
func (h *mhost) refusedBeforeRead(code string, args ...string) string {
	h.t.Helper()
	line := h.refusedWith(code, args...)
	if h.actCalls != 0 {
		h.t.Errorf("the activation record was read %d times before a refusal that needs nothing read", h.actCalls)
	}
	return line
}

// The fixture of a whole valid launch, below the test root: a launch folder
// with its record copy, the launcher's instance file, the two executables, the
// boot identity, and the installed activation record as a State. Every value is
// made up, and every key is a fixed test seed that nobody uses.

const (
	// testAuthority is the instance's authority: testInst16 and 48 more hex.
	testAuthority = testInst16 + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testBootID    = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
)

// The test keys: the home key that signs launch records, the key of another
// home, and the owner's activation key with a second, other one.
func testHomeKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("holder fixture home key, test!!!"))
}

func testOtherHomeKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("another fixture home key, test!!"))
}

func testActKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("holder fixture act key, test!!!!"))
}

func testOtherActKey() ed25519.PrivateKey {
	return ed25519.NewKeyFromSeed([]byte("other fixture act key, test!!!!!"))
}

// sshKeyLine is the OpenSSH public key line of pub.
func sshKeyLine(pub ed25519.PublicKey) string {
	blob := binary.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = binary.BigEndian.AppendUint32(blob, uint32(len(pub)))
	blob = append(blob, pub...)
	return "ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hexOf(c byte, n int) string { return strings.Repeat(string(c), n) }

// The bytes of the two executables the fixture's activation record names.
var (
	testProbeBytes = []byte("obvious test bytes: the probe executable\n")
	testHookBytes  = []byte("obvious test bytes: the hook executable\n")
)

// actSpec shapes the installed activation record of a fixture. The zero value
// is epoch 1 of the fixture instance and scope, phase 1, signed by the
// fixture's owner key and pinned to it; a dev launch build makes it the dev
// waiver of the fixture (profileRecord, in the fixture's split files).
type actSpec struct {
	mutate         func(*activation.Record)
	signer, pinKey ed25519.PrivateKey
	// flip changes one byte of the record after it was signed.
	flip bool
	// editFile changes the encoded file before it is signed and its digest is
	// taken, for a file that Encode itself would refuse to make.
	editFile func([]byte) []byte
	// unverifiable makes a record the build's reader refuses (unverifiable,
	// in the fixture's split files): another signer, or a dev waiver's phase 3.
	unverifiable bool
}

// makeActivation builds the record of the spec for the fixture launch and
// returns the State the installed record reads as (verifyRecord, the build's
// reader) and the record's digest.
func makeActivation(t *testing.T, base launchrec.Record, s actSpec) (activation.State, string) {
	t.Helper()
	if s.unverifiable {
		unverifiable(&s)
	}
	rec := activation.Record{
		Format: activation.Format, Schema: activation.Schema, ActivationEpoch: 1,
		Instance: activation.Instance{Authority: base.Holder.Authority, Incarnation: base.Holder.Incarnation},
		Home: activation.Home{
			KeyID: "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, sha256.Size)), LedgerID: hexOf('e', 32),
			Store: "store-test", Incarnation: hexOf('d', 32),
		},
		Witness: activation.Witness{
			Slot:      activation.Slot{Witness: "witness-test", Authority: "authority-test", Store: "store-test"},
			SlotEpoch: 1, PublicKeySHA256: hexOf('c', 64),
		},
		Scope: []activation.Scope{{Home: base.Key.Home, Project: base.Key.Project}},
		Phase: 1,
		Builds: activation.Builds{
			Release: "0.0.0-test", Ataniqd: hexOf('1', 64), Holder: hexOf('2', 64), Launcher: hexOf('3', 64),
			Probe: sha256Hex(testProbeBytes), Hook: sha256Hex(testHookBytes), Home: hexOf('8', 64),
		},
		ProfileDigests: []string{hexOf('6', 64)}, ReportDigest: hexOf('5', 64),
		Providers: []activation.Provider{{Pack: "pack-test", Build: "build-test"}},
		SignedAt:  "2026-12-01T00:00:00Z",
	}
	profileRecord(&rec)
	if s.mutate != nil {
		s.mutate(&rec)
	}
	file, err := activation.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	if s.editFile != nil {
		file = s.editFile(file)
	}
	signer, pinKey := s.signer, s.pinKey
	if signer == nil {
		signer = testActKey()
	}
	if pinKey == nil {
		pinKey = testActKey()
	}
	sig, err := awire.SignNamespace(signer, activation.Namespace, file)
	if err != nil {
		t.Fatal(err)
	}
	digest := activation.Digest(file)
	if s.flip {
		file = append([]byte(nil), file...)
		file[len(file)/2] ^= 1
	}
	pin := []byte(`test namespaces="` + activation.Namespace + `" ` + sshKeyLine(pinKey.Public().(ed25519.PublicKey)) + "\n")
	v, err := verifyRecord(file, sig, pin)
	if err != nil {
		ae, ok := err.(*activation.Error)
		if !ok {
			ae = &activation.Error{Reason: activation.ReasonInvalid, Detail: err.Error()}
		}
		return activation.State{Status: activation.Invalid, Reason: ae}, digest
	}
	return activation.State{Status: activation.Valid, Verified: &v}, digest
}

// mfix is a whole valid launch below a test root.
type mfix struct {
	*mhost
	// inst16 and stem name the launch folder, dir its path, and instFile,
	// probe and hook the files of the layout.
	inst16, stem, dir     string
	instFile, probe, hook string
	// libDir and instDir are the folders of the executables and instance files.
	libDir, instDir string
	// stateDir is the launch's state folder: empty, mode 0700.
	stateDir string
	// projects is the launcher's projects file, cgroup the holder's own
	// cgroup file and scope the ptrace floor, below the test root.
	projects, cgroup, scope string
	// inputs is root's sandbox inputs file of the record's role below the
	// test root, and inputsRel the layout path the holder computes; agent
	// is the agent's file and settings the managed settings below the root.
	inputs, inputsRel, agent, settings string
	skillSuffix                        string // selects another valid provisioned skill generation
	// hookDir is the launch's hook folder: empty, mode 02750.
	hookDir string
	// base is the launch record as the fixture seals it, with no signature,
	// and line the sealed line in the launch folder.
	base launchrec.Record
	line []byte
	// digest is the installed activation record's digest.
	digest string
}

// newMFix builds the fixture below its own test root. managedOwner is the test
// user for the test.
func newMFix(t *testing.T) *mfix { return newMFixIn(t, newMHost(t)) }

// newMFixIn builds the fixture on an existing host. It does not run the holder.
func newMFixIn(t *testing.T, h *mhost) *mfix {
	t.Helper()
	old := managedOwner
	managedOwner = uint32(os.Getuid())
	t.Cleanup(func() { managedOwner = old })

	lay := hostlayout.Current()
	f := &mfix{mhost: h}
	f.base = firstLeadRecord(t)
	f.base.Signature = ""
	f.base.Holder.Authority = testAuthority
	f.base.BootID = testBootID
	f.digest = f.installActivation(actSpec{})
	f.base.ActivationDigest = f.digest
	unit, err := launchrec.DeriveUnit(f.base)
	if err != nil {
		t.Fatal(err)
	}
	f.base.Unit = unit
	f.inst16 = testInst16
	f.stem = strings.TrimSuffix(unit.Name, holderUnitSuffix)
	f.dir = h.launchDir(f.inst16, f.stem)
	f.instDir = hostJoin(h.root, lay.LauncherInstances)
	f.instFile = filepath.Join(f.instDir, f.inst16+confSuffix)
	f.libDir = hostJoin(h.root, lay.LibDir)
	f.probe = filepath.Join(f.libDir, lay.ProbeExe)
	f.hook = filepath.Join(f.libDir, lay.HookExe)

	for _, d := range []string{f.dir, f.instDir, f.libDir, filepath.Join(h.root, "proc", "sys", "kernel", "random")} {
		mkdirs(t, h.root, d)
	}
	f.writeFile(f.probe, testProbeBytes, 0o755)
	f.writeFile(f.hook, testHookBytes, 0o755)
	f.writeInstanceFile(nil)
	f.writeFile(filepath.Join(h.root, "proc", "sys", "kernel", "random", "boot_id"), []byte(testBootID+"\n"), 0o644)
	f.stateDir = filepath.Join(f.dir, stateFolderName)
	mkdirMode(t, f.stateDir, 0o700)
	h.boot = f.base.IssuedBoottimeNS

	// What the holder reads after the six checks: the projects file, its own
	// cgroup, the ptrace floor, root's inputs of the role with every source
	// they name, and the empty hook folder.
	f.projects = hostJoin(h.root, lay.LauncherProjects)
	f.writeProjects(nil)
	f.cgroup = filepath.Join(h.root, "proc", "self", "cgroup")
	mkdirs(t, h.root, filepath.Dir(f.cgroup))
	f.writeCgroup(f.ownCgroup())
	f.scope = filepath.Join(h.root, "proc", ptraceScopeFile)
	mkdirs(t, h.root, filepath.Dir(f.scope))
	f.writeFile(f.scope, []byte("2\n"), 0o644)
	f.writeInputs(nil)
	f.approveInputs()
	f.hookDir = hostJoin(h.root, lay.InstanceRun, f.inst16, hooksFolder, f.stem)
	mkdirs(t, h.root, filepath.Dir(f.hookDir))
	mkdirMode(t, f.hookDir, os.ModeSetgid|0o750)
	return f
}

// The sample ids of the workload account, and the workspace, of the fixture's
// project. The holder account is the test user's own.
const (
	testWorkloadUID = 4201
	testWorkloadGID = 4202
	testWorkspace   = "/srv/demo/ws"
)

// projectLineOf is the projects file's line of the fixture's project.
func (f *mfix) projectLineOf(project string) string {
	lay := hostlayout.Current()
	return fmt.Sprintf("project=%s holder=%s01:%d:%d workload=%s01:%d:%d workspace=%s memory=1073741824 swap=0 tasks=512",
		project, lay.HolderUserPrefix, os.Geteuid(), os.Getegid(), lay.WorkloadUserPrefix, testWorkloadUID, testWorkloadGID, testWorkspace)
}

// writeProjects writes the launcher's projects file: a comment and the line
// of the fixture's project, after edit changed the lines.
func (f *mfix) writeProjects(edit func(lines []string) []string) {
	f.t.Helper()
	lines := []string{"# the projects of the test host", f.projectLineOf("demo")}
	if edit != nil {
		lines = edit(lines)
	}
	f.writeFile(f.projects, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// ownCgroup is the holder's cgroup in the fixture: its holder unit in the
// instance's slice.
func (f *mfix) ownCgroup() string {
	slice, err := hostlayout.Current().Slice(f.inst16)
	if err != nil {
		f.t.Fatal(err)
	}
	return "/" + slice + "/" + f.base.Unit.Name
}

// writeCgroup writes the holder's cgroup file: one unified line naming cg.
func (f *mfix) writeCgroup(cg string) {
	f.t.Helper()
	f.writeFile(f.cgroup, []byte("0::"+cg+"\n"), 0o444)
}

// The bytes of the files the fixture's inputs name and hash.
var (
	testAgentBytes    = []byte("obvious test bytes: the agent\n")
	testSettingsBytes = []byte("{\"obvious\":\"test bytes\"}\n")
)

// goldenInputs reads the managed inputs golden with a start card. The golden's
// egress is a sample; the card it returns, a copy, has the text and revision
// of the network policy of a managed start, as the holder requires. When that
// policy has an egress proxy, the inner inputs name the first of its tunnel
// hosts as the provider host, in place of the golden's host under .invalid.
func goldenInputs(t *testing.T) managedprovision.Managed {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "managedprovision", "testdata", "inputs-card.golden"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		t.Fatal(err)
	}
	if policy.HasProxy() {
		const golden = `"provider_host":"provider.example.invalid"`
		if n := strings.Count(string(m.Inputs), golden); n != 1 {
			t.Fatalf("the golden holds %d times %s", n, golden)
		}
		m.Inputs = []byte(strings.Replace(string(m.Inputs), golden, `"provider_host":"`+policy.TunnelHosts()[0]+`"`, 1))
	}
	card := *m.Card
	card.Sandbox.Egress, card.Sandbox.EgressRevision = policy.CardText(), policy.CardEgressRevision()
	m.Card = &card
	return m
}

// writeInputsFile writes the project's inputs at inputsPath in the test host,
// with a versioned skill generation and the pinned files at their declared sources.
func (f *mfix) writeInputsFile(inputsPath, project string, edit func(inner map[string]any, m *managedprovision.Managed)) managedprovision.Managed {
	f.t.Helper()
	lay := hostlayout.Current()
	g := goldenInputs(f.t)
	inner := strings.ReplaceAll(string(g.Inputs), "/srv/"+g.Project+"/ws", testWorkspace)
	inner = strings.ReplaceAll(inner, `"project":"`+g.Project+`"`, `"project":"`+project+`"`)
	var obj map[string]any
	if err := json.Unmarshal([]byte(inner), &obj); err != nil {
		f.t.Fatal(err)
	}
	obj["executables"].(map[string]any)["probe"] = path.Join(lay.LibDir, lay.ProbeExe)
	sources := obj["sources"].(map[string]any)
	sources["managed_settings_sha256"] = sha256Hex(testSettingsBytes)
	m := managedprovision.Managed{
		Project: project, LayoutRole: managedprovision.LayoutRoleLead, Workspace: testWorkspace,
		Agent:         managedprovision.Agent{Argv: g.Agent.Argv, HostPath: g.Agent.HostPath, SHA256: sha256Hex(testAgentBytes), Env: g.Agent.Env},
		ProfileDigest: hexOf('6', 64),
		Card:          g.Card,
		Skills:        f.writeSkills(path.Dir(inputsPath), sources),
	}
	if edit != nil {
		edit(obj, &m)
	}
	b, err := json.Marshal(obj)
	if err != nil {
		f.t.Fatal(err)
	}
	m.Inputs = b
	raw, err := managedprovision.Encode(m)
	if err != nil {
		f.t.Fatal(err)
	}
	f.writeFile(hostJoin(f.root, inputsPath), raw, 0o644)
	return m
}

func (f *mfix) writeSkills(inputsDir string, sources map[string]any) *managedprovision.Skills {
	f.t.Helper()
	skill := []byte("obvious test bytes: the skill\n" + f.skillSuffix)
	instruction := []byte("obvious test bytes: the instructions\n")
	pack := managedprovision.ManifestPack{Name: "example", Files: []managedprovision.SkillFile{
		{Path: "SKILL.md", SHA256: managedprovision.Digest(skill), Size: int64(len(skill))},
	}}
	digest, err := managedprovision.PackDigest(pack.Files)
	if err != nil {
		f.t.Fatal(err)
	}
	manifest, err := managedprovision.EncodeManifest(managedprovision.SkillManifest{Packs: []managedprovision.ManifestPack{pack}})
	if err != nil {
		f.t.Fatal(err)
	}
	gen := path.Join(inputsDir, "lead.d/skills", managedprovision.Digest(instruction), "sets", managedprovision.Digest(manifest))
	manifestPath := path.Join(gen, "lead.skills.json")
	skillsDir, instructionPath := path.Join(gen, "packs"), path.Join(gen, "instructions.md")
	sources["lead_skills"], sources["instruction_file"] = skillsDir, instructionPath
	packDir := hostJoin(f.root, skillsDir, pack.Name)
	mkdirs(f.t, f.root, packDir)
	f.writeFile(filepath.Join(packDir, pack.Files[0].Path), skill, 0o644)
	mkdirs(f.t, f.root, hostJoin(f.root, path.Dir(instructionPath)))
	f.writeFile(hostJoin(f.root, instructionPath), instruction, 0o644)
	f.writeFile(hostJoin(f.root, manifestPath), manifest, 0o644)
	return &managedprovision.Skills{
		ManifestPath: manifestPath, ManifestSHA256: managedprovision.Digest(manifest),
		InstructionSHA256: managedprovision.Digest(instruction),
		Packs:             []managedprovision.SkillPack{{Name: pack.Name, SHA256: digest, Files: len(pack.Files)}},
	}
}

// approveInputs models bind: the home signs the hash of the approved card,
// and the launcher copies the exact envelope from the start request.
func (f *mfix) approveInputs() {
	raw, err := os.ReadFile(f.inputs)
	if err != nil {
		f.t.Fatal(err)
	}
	digest := managedprovision.Digest(raw)
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	approval, err := definition.Encode(digest, card)
	if err != nil {
		f.t.Fatal(err)
	}
	f.base.Decision.CardSHA256 = managedprovision.Digest([]byte(card))
	f.line = f.seal(nil, testHomeKey())
	f.writeRecord(f.line)
	f.writeFile(filepath.Join(f.dir, definition.FileName), approval, 0o440)
}

// writeInputs writes root's inputs file of the fixture's role at the layout's
// path below the root, and every source and executable it names outside the
// workspace, after edit changed the draft.
func (f *mfix) writeInputs(edit func(inner map[string]any, m *managedprovision.Managed)) {
	f.t.Helper()
	lay := hostlayout.Current()
	role, err := leadrole.Lead("demo")
	if err != nil {
		f.t.Fatal(err)
	}
	if f.inputsRel, err = managedprovision.PathFor(lay.SandboxInputs, role); err != nil {
		f.t.Fatal(err)
	}
	f.inputs = hostJoin(f.root, f.inputsRel)
	mkdirs(f.t, f.root, filepath.Dir(f.inputs))
	m := f.writeInputsFile(f.inputsRel, "demo", edit)
	var in struct {
		Executables map[string]string `json:"executables"`
		Sources     map[string]any    `json:"sources"`
	}
	if err := json.Unmarshal(m.Inputs, &in); err != nil {
		f.t.Fatal(err)
	}
	for _, k := range []string{"agent_install", "git_identity_dir", "qargi_install", "assignment_dir", "projection_dir"} {
		mkdirs(f.t, f.root, hostJoin(f.root, in.Sources[k].(string)))
	}
	f.settings = hostJoin(f.root, in.Sources["managed_settings"].(string))
	mkdirs(f.t, f.root, filepath.Dir(f.settings))
	f.writeFile(f.settings, testSettingsBytes, 0o644)
	for _, k := range []string{"pasta", "bwrap"} {
		p := hostJoin(f.root, in.Executables[k])
		mkdirs(f.t, f.root, filepath.Dir(p))
		f.writeFile(p, []byte("obvious test bytes: "+k+"\n"), 0o755)
	}
	f.agent = hostJoin(f.root, m.Agent.HostPath)
	mkdirs(f.t, f.root, filepath.Dir(f.agent))
	f.writeFile(f.agent, testAgentBytes, 0o755)
}

// installActivation replaces the installed record with a built one and returns
// its digest. The launch record is not changed.
func (f *mfix) installActivation(s actSpec) string {
	st, digest := makeActivation(f.t, f.base, s)
	f.act = &st
	return digest
}

// firstLeadRecord is the first lead record of the launch log vectors, decoded:
// a made-up lead launch that every member of the fixture follows.
func firstLeadRecord(t *testing.T) launchrec.Record {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "assignment", "launchrec", "testdata", "launches.v1.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(b), "\n")
	rec, err := launchrec.Decode([]byte(lines[1]))
	if err != nil {
		t.Fatal(err)
	}
	if rec.Role != "demo/lead" || rec.Decision == nil {
		t.Fatalf("the first record of the vectors is not the lead launch the fixture expects")
	}
	return rec
}

// seal changes the fixture's record with mut (when not nil), derives its unit,
// signs it with key and returns the line, with its LF.
func (f *mfix) seal(mut func(*launchrec.Record), key ed25519.PrivateKey) []byte {
	f.t.Helper()
	rec := f.base
	if mut != nil {
		mut(&rec)
	}
	unit, err := launchrec.DeriveUnit(rec)
	if err != nil {
		f.t.Fatal(err)
	}
	rec.Unit = unit
	line, err := launchrec.Seal(key, rec)
	if err != nil {
		f.t.Fatal(err)
	}
	return line
}

// writeRecord replaces launch.record in the launch folder: mode 0440, in the
// test user's group.
func (f *mfix) writeRecord(line []byte) {
	f.t.Helper()
	f.writeFile(filepath.Join(f.dir, recordFile), line, 0o440)
}

// writeInstanceFile writes the launcher's instance file: the seven keys, with
// the fixture's values, after edit changed them (the lines, in order).
func (f *mfix) writeInstanceFile(edit func(lines []string) []string) {
	f.t.Helper()
	lines := []string{
		"authority " + testAuthority,
		"incarnation " + f.base.Holder.Incarnation,
		"log-id " + f.base.LogID,
		"home-key " + sshKeyLine(testHomeKey().Public().(ed25519.PublicKey)),
		"daemon-uid 4242",
		"daemon-gid 4243",
		"daemon-cgroup /test.slice/test.service",
	}
	if edit != nil {
		lines = edit(lines)
	}
	f.writeFile(f.instFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// writeFile replaces the file at p with data and mode (made exact with chmod,
// whatever the umask).
func (f *mfix) writeFile(p string, data []byte, mode os.FileMode) {
	f.t.Helper()
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, mode); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		f.t.Fatal(err)
	}
}

// mkdirs makes dir and every missing folder between root and it, each with
// mode 0755 whatever the umask.
func mkdirs(t *testing.T, root, dir string) {
	t.Helper()
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	cur := root
	for _, c := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, c)
		if err := os.Mkdir(cur, 0o755); err != nil && !os.IsExist(err) {
			t.Fatal(err)
		}
		if err := os.Chmod(cur, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// mkdirMode makes the folder dir with exactly mode, whatever the umask.
func mkdirMode(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// lineArgs is the command line of the fixture's launch folder.
func (f *mfix) lineArgs() []string { return []string{managedFlag, launchDirFlag, f.dir} }

// intent6 is the first 6 hex of the fixture's launch intent.
func (f *mfix) intent6() string { return f.base.LaunchIntent[:6] }

// notReady is the line of the refusal a run ends in with the fixture's empty
// seams.
func (f *mfix) notReady() string {
	return fmt.Sprintf("ataniq-holder: refused: %s: launch %s epoch %d intent %s: %s\n", codeNotReady, f.base.Role, f.base.RoleEpoch, f.intent6(), managedNotReadyText)
}

// expect runs the fixture's line and requires the refusal of code, which says
// substr, with the activation record read once (every check below it is after
// it). It returns the line.
func (f *mfix) expect(code, substr string) string {
	f.t.Helper()
	out := f.refusedWith(code, f.lineArgs()...)
	if !strings.Contains(out, substr) {
		f.t.Errorf("stderr %q does not say %q", out, substr)
	}
	if f.actCalls != 1 {
		f.t.Errorf("the activation record was read %d times, want once", f.actCalls)
	}
	return out
}

// flipByte changes one byte of the file at p, keeping its mode.
func (f *mfix) flipByte(p string) {
	f.t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		f.t.Fatal(err)
	}
	b[len(b)/2] ^= 1
	f.writeFile(p, b, fi.Mode().Perm())
}

// linkInstead moves the file or folder at p aside and leaves a symbolic link to
// it at p.
func (f *mfix) linkInstead(p string) {
	f.t.Helper()
	if err := os.Rename(p, p+".real"); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Symlink(p+".real", p); err != nil {
		f.t.Fatal(err)
	}
}

// removeAllFiles removes the launch folder, the instance folder and the
// library folder: what every check after the activation record would read.
func (f *mfix) removeAllFiles() {
	f.t.Helper()
	for _, p := range []string{f.dir, f.instDir, f.libDir} {
		if err := os.RemoveAll(p); err != nil {
			f.t.Fatal(err)
		}
	}
}

// parents lists the folders strictly between the test root and the launch
// folder, from the top: the components of the layout's run folder of the
// instances, the instance's folder and "holder". Each is a folder the walk to
// the launch folder judges.
func (f *mfix) parents() []string {
	f.t.Helper()
	var out []string
	for p := filepath.Dir(f.dir); p != f.root; p = filepath.Dir(p) {
		if len(p) <= len(f.root) {
			f.t.Fatalf("the launch folder is not below the test root")
		}
		out = append([]string{p}, out...)
	}
	return out
}

// restoreModeAfter puts mode back on each folder when the test ends, so that
// t.TempDir can remove the tree after a case made folders unreadable. It runs
// before the cleanup of the test root, which the fixture registered first.
func (f *mfix) restoreModeAfter(mode os.FileMode, dirs ...string) {
	f.t.Helper()
	f.t.Cleanup(func() {
		for _, d := range dirs {
			os.Chmod(d, mode)
		}
	})
}

// installPhase replaces the installed state with a copy of the verified one
// whose phase is phase, set after activation.Verify: a state that Verify itself
// would not make, which the holder's own phase check must still refuse.
func (f *mfix) installPhase(phase int) {
	f.t.Helper()
	if f.act == nil || f.act.Verified == nil {
		f.t.Fatal("no verified activation record to copy")
	}
	v := *f.act.Verified
	v.Record.Phase = phase
	st := *f.act
	st.Verified = &v
	f.act = &st
}

// reseal installs the activation record of the spec and seals the launch
// record again with its digest, so that the launch still binds to it.
func (f *mfix) reseal(s actSpec) {
	f.t.Helper()
	digest := f.installActivation(s)
	f.line = f.seal(func(r *launchrec.Record) { r.ActivationDigest = digest }, testHomeKey())
	f.writeRecord(f.line)
}

// coordinator replaces the launch with a coordinator's of the same project,
// demo/coord/f1 under the fixture's lead launch, sealed and in its own launch
// folder, whose state folder is moved with it. It returns the command line.
func (f *mfix) coordinator() []string {
	f.t.Helper()
	mut := func(r *launchrec.Record) {
		r.Role, r.Decision = "demo/coord/f1", nil
		r.Parent = &launchrec.Parent{RoleEpoch: f.base.RoleEpoch, LaunchIntent: f.base.LaunchIntent}
		r.LaunchIntent = hexOf('c', 32)
	}
	rec := f.base
	mut(&rec)
	unit, err := launchrec.DeriveUnit(rec)
	if err != nil {
		f.t.Fatal(err)
	}
	other := f.launchDir(f.inst16, strings.TrimSuffix(unit.Name, holderUnitSuffix))
	if err := os.Rename(f.dir, other); err != nil {
		f.t.Fatal(err)
	}
	f.dir, f.stateDir = other, filepath.Join(other, stateFolderName)
	f.writeRecord(f.seal(mut, testHomeKey()))
	return f.lineArgs()
}
