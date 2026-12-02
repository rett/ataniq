package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/instanceid"
)

// Made-up values of the managed rig.
const (
	testDaemonUID    = 4242
	testCgroup       = "/system.slice/test-daemon.service"
	testIncarnation  = "00112233445566778899aabbccddeeff"
	testBoot         = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	testInvocationID = "0123456789abcdef0123456789abcdef"
)

// managedPilot is a home enrolled at a memory witness in a slot whose
// authority is the instance authority of a daemon key, as a managed home is,
// with the binding outside the state root.
type managedPilot struct {
	*pilot
	daemon     ed25519.PrivateKey
	authority  string
	bindingDir string
	// exportPath is the daemon's identity export, beside a daemon state
	// folder the home must never open.
	exportPath string
}

func newManagedPilot(t *testing.T) *managedPilot {
	t.Helper()
	path, m, witnessKey, tls := ceremonyConfig(t)
	_, daemon, err := ed25519.GenerateKey(nil)
	must(t, err)
	authority := instanceid.AuthorityOf(daemon.Public().(ed25519.PublicKey))
	m["slot"] = map[string]any{"witness": "witness", "authority": authority, "store": "store"}
	writeConfig(t, path, m)
	call(t, path, "identity-init")
	c, err := loadConfig(path, fullPhase)
	must(t, err)
	p, err := loadPairing(c)
	must(t, err)
	w, err := cp.NewMemory(c.Slot.Witness, c.Epoch, witnessKey)
	must(t, err)
	must(t, w.Grant(c.Slot, p.home.key.Public().(ed25519.PublicKey), true))
	b, err := enrollment.Enroll(t.Context(), enrollment.FileRoot{Path: c.State}, w.Administration(), c.Slot, c.Epoch, p.home.key, p.witness, nil)
	must(t, err)
	must(t, enrollment.WriteBinding(c.Binding, b))
	mp := &managedPilot{pilot: &pilot{path, c, p, b, w, tls}, daemon: daemon, authority: authority, bindingDir: filepath.Dir(c.Binding)}
	daemonDir := filepath.Join(filepath.Dir(path), "daemon")
	must(t, os.Mkdir(daemonDir, 0700))
	mp.exportPath = filepath.Join(daemonDir, "identity.json")
	mp.writeExport(t, mp.export(), true)
	return mp
}

// export is the line "ataniqd identity export" prints for the daemon key,
// without its LF.
func (m *managedPilot) export() map[string]any {
	return map[string]any{"version": 1, "authority": m.authority, "incarnation": testIncarnation,
		"store": "ataniqd", "public_key": hex.EncodeToString(m.daemon.Public().(ed25519.PublicKey))}
}

// exportLine encodes the members in the order identity export prints them.
func exportLine(t *testing.T, e map[string]any) []byte {
	t.Helper()
	line := []byte("{")
	for i, k := range []string{"version", "authority", "incarnation", "store", "public_key"} {
		v, ok := e[k]
		if !ok {
			continue
		}
		if i > 0 && len(line) > 1 {
			line = append(line, ',')
		}
		line = append(line, encode(t, k)...)
		line = append(line, ':')
		line = append(line, encode(t, v)...)
	}
	return append(line, '}')
}

func (m *managedPilot) writeExport(t *testing.T, e map[string]any, lf bool) []byte {
	t.Helper()
	line := exportLine(t, e)
	if lf {
		line = append(line, '\n')
	}
	must(t, os.WriteFile(m.exportPath, line, 0600))
	return line
}

func (m *managedPilot) pinPath() string { return filepath.Join(m.bindingDir, daemonPinName) }

// enrollArgs are the arguments of client enroll for the rig's daemon.
func (m *managedPilot) enrollArgs(extra ...string) []string {
	return append([]string{"client", "enroll", "--config", m.path, "--daemon-pin", m.exportPath,
		"--uid", strconv.Itoa(testDaemonUID), "--cgroup", testCgroup}, extra...)
}

// enrolled runs client enroll for the rig's daemon.
func (m *managedPilot) enrolled(t *testing.T) {
	t.Helper()
	cli(t, 0, m.enrollArgs()...)
}

// canonicalPin is daemon.pin as client enroll must write it, by hand.
func (m *managedPilot) canonicalPin(t *testing.T) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"authority": m.authority, "cgroup": testCgroup, "incarnation": testIncarnation,
		"public_key": hex.EncodeToString(m.daemon.Public().(ed25519.PublicKey)), "store": "ataniqd",
		"uid": testDaemonUID, "version": 1})
	must(t, err)
	return append(b, '\n')
}
