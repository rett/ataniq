package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	byteorder "encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate"
	"ataniq/internal/leaddaemon"
)

// This file is the managed configuration of the daemon (S1 of run --managed):
// its members, its strict decoder, the reader that opens it from descriptors
// under a trust rule, the check that its state folder is no scratch or canary
// root, and the check of the user that runs managed. Only the dev launch
// build reads the configuration for run --managed, on the scratch machine.
// Other builds refuse that command before reading it. The configuration
// reader also serves activation draft.
//
// The config holds only what is per host. The fixed paths (the activation
// record and its files, the executables, the sockets, the desk map and the seat
// pin file) are the build's layout's (internal/hostlayout), never the config's.

// The names of the two root markers, which a managed state folder never holds:
// the canary root's and the scratch root's. They are written out here because
// the package that owns them is canary-tagged; a canary-tagged test holds them
// equal to that package's (canary_managed_linux_test.go).
const (
	managedCanaryMarkerName  = "canary-root.json"
	managedScratchMarkerName = "scratch-root.json"
)

// maxManagedConfigBytes is the longest managed configuration file.
const maxManagedConfigBytes = 16 << 10

// maxManagedUID is the highest UID the config takes: (uid_t)-1 is never a
// user's.
const maxManagedUID = 4294967294

// managedConfig is the managed configuration, member by member. The wire names
// are in the comments.
type managedConfig struct {
	Version    int    // version, the integer 1
	StateDir   string // state_dir
	RuntimeDir string // runtime_dir
	DaemonUID  uint32 // daemon_uid
	HomeUID    uint32 // home_uid
	// Instance is instance: the daemon's authority and incarnation.
	Instance activation.Instance
	// Home is home: the home's public key (public_key, 64 lower hex of the 32
	// raw bytes, as ataniq-home pins prints it), its ledger (ledger) and the
	// launch log's id (log_id), which is empty while the member is absent: the
	// launch log is made after the first activation record.
	Home homegate.HomePin
	// Witness is witness.
	Witness managedWitness
	// SeatGate is seat_gate, nil when the member is absent.
	SeatGate *managedSeatGate
}

// managedWitness is the witness the home trusts.
type managedWitness struct {
	PublicKey ed25519.PublicKey // public_key, 64 lower hex
	Slot      activation.Slot   // slot
	SlotEpoch uint64            // slot_epoch, a decimal string, at least 1
}

// managedSeatGate is the seat gate's address and the seat origin.
type managedSeatGate struct {
	Address netip.AddrPort // address
	Origin  string         // origin
}

// configError is a refusal of the config. It names the member and the rule,
// never a value.
type configError struct{ member, rule string }

func (e *configError) Error() string { return "managed config: " + e.member + ": " + e.rule }

func configRefusal(member, format string, args ...any) error {
	return &configError{member: member, rule: fmt.Sprintf(format, args...)}
}

// configMember is one member of an object of the config: its name, whether
// it may be absent, and the reader of its raw value, which gets the member's
// full name.
type configMember struct {
	name     string
	optional bool
	read     func(raw json.RawMessage, name string) error
}

func memberName(where, key string) string {
	if where == "" {
		return key
	}
	return where + "." + key
}

// decodeConfigObject reads data as one JSON object with exactly the members
// given: each one once, no other, every one that is not optional, and nothing
// after the object. where is the object's name ("" at the top).
func decodeConfigObject(data []byte, where string, members []configMember) error {
	self := where
	if self == "" {
		self = "file"
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return configRefusal(self, "expected a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return configRefusal(self, "expected a member name")
		}
		name := memberName(where, key)
		var m *configMember
		for i := range members {
			if members[i].name == key {
				m = &members[i]
			}
		}
		if m == nil {
			// The key is data of the file, and a refusal never holds a value:
			// it names the object the key is in.
			return configRefusal(self, "unknown member")
		}
		if seen[key] {
			return configRefusal(name, "duplicate member")
		}
		seen[key] = true
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return configRefusal(name, "expected a JSON value")
		}
		if err := m.read(raw, name); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return configRefusal(self, "expected the end of the object")
	}
	if _, err := dec.Token(); err != io.EOF {
		return configRefusal(self, "expected nothing after the object")
	}
	for _, m := range members {
		if !seen[m.name] && !m.optional {
			return configRefusal(memberName(where, m.name), "missing member")
		}
	}
	return nil
}

// object reads a member that is an object with the members given.
func object(members ...configMember) func(json.RawMessage, string) error {
	return func(raw json.RawMessage, name string) error { return decodeConfigObject(raw, name, members) }
}

// text reads a member that is a string, into dst, and holds it to valid with
// the rule's words.
func text(dst *string, valid func(string) bool, rule string) func(json.RawMessage, string) error {
	return func(raw json.RawMessage, name string) error {
		var s string
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
			return configRefusal(name, "expected a string")
		}
		if !valid(s) {
			return configRefusal(name, "expected %s", rule)
		}
		*dst = s
		return nil
	}
}

var canonicalUID = regexp.MustCompile(`^[1-9][0-9]{0,9}$`)

// uid reads a member that is a JSON integer in canonical form (no sign,
// fraction, exponent or leading zero) from 1 to maxManagedUID.
func uid(dst *uint32) func(json.RawMessage, string) error {
	return func(raw json.RawMessage, name string) error {
		if !canonicalUID.Match(raw) {
			return configRefusal(name, "expected an integer from 1 to %d, without sign, fraction, exponent or leading zero", maxManagedUID)
		}
		n, err := strconv.ParseUint(string(raw), 10, 64)
		if err != nil || n > maxManagedUID {
			return configRefusal(name, "expected an integer from 1 to %d, without sign, fraction, exponent or leading zero", maxManagedUID)
		}
		*dst = uint32(n)
		return nil
	}
}

func lowerHexOf(n int) func(string) bool {
	return func(s string) bool {
		if len(s) != n {
			return false
		}
		for i := 0; i < len(s); i++ {
			if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
		return true
	}
}

// configToken is the home's token rule (homegate's messages).
var configToken = regexp.MustCompile(`^[\x21-\x7e]{1,128}$`)

func isToken(s string) bool { return configToken.MatchString(s) }

// slotIdentifier is the home's rule for a member of the witness slot: 1 to
// assignment.MaxReferenceBytes bytes of printable ASCII, the space included.
func slotIdentifier(s string) bool {
	if len(s) < 1 || len(s) > assignment.MaxReferenceBytes {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func canonicalCounter(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n >= 1 && s == strconv.FormatUint(n, 10)
}

// ed25519Key decodes 64 lower hex as an Ed25519 public key, checking that the
// 32 bytes are a point of the curve, as the key's SSH form is checked.
func ed25519Key(s string) (ed25519.PublicKey, bool) {
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, false
	}
	blob := byteorder.BigEndian.AppendUint32(nil, uint32(len("ssh-ed25519")))
	blob = append(blob, "ssh-ed25519"...)
	blob = byteorder.BigEndian.AppendUint32(blob, uint32(len(b)))
	blob = append(blob, b...)
	pub, _, err := wire.LoadPublicKey("ssh-ed25519 " + base64.StdEncoding.EncodeToString(blob))
	if err != nil {
		return nil, false
	}
	return pub, true
}

// decodeManagedConfig reads the bytes of a managed configuration strictly.
// Every refusal is a *configError.
func decodeManagedConfig(data []byte) (managedConfig, error) {
	var c managedConfig
	if len(data) > maxManagedConfigBytes {
		return c, configRefusal("file", "over %d bytes", maxManagedConfigBytes)
	}
	if !utf8.Valid(data) {
		return c, configRefusal("file", "expected valid UTF-8")
	}
	var homeKey, witnessKey, slotEpoch string
	var seatSet bool
	var seat struct{ address, origin string }
	version := func(raw json.RawMessage, name string) error {
		if string(raw) != "1" {
			return configRefusal(name, "expected the integer 1")
		}
		c.Version = 1
		return nil
	}
	err := decodeConfigObject(data, "", []configMember{
		{name: "version", read: version},
		{name: "state_dir", read: text(&c.StateDir, managedConfigPath, "a clean absolute path, not the root")},
		{name: "runtime_dir", read: text(&c.RuntimeDir, managedConfigPath, "a clean absolute path, not the root")},
		{name: "daemon_uid", read: uid(&c.DaemonUID)},
		{name: "home_uid", read: uid(&c.HomeUID)},
		{name: "instance", read: object(
			configMember{name: "authority", read: text(&c.Instance.Authority, lowerHexOf(64), "64 lower hex")},
			configMember{name: "incarnation", read: text(&c.Instance.Incarnation, lowerHexOf(32), "32 lower hex")},
		)},
		{name: "home", read: object(
			configMember{name: "public_key", read: text(&homeKey, lowerHexOf(64), "64 lower hex")},
			configMember{name: "ledger", read: object(
				configMember{name: "authority", read: text(&c.Home.Ledger.Authority, lowerHexOf(64), "64 lower hex")},
				configMember{name: "store", read: text(&c.Home.Ledger.Store, isToken, "1 to 128 printable ASCII characters without a space")},
				configMember{name: "incarnation", read: text(&c.Home.Ledger.Incarnation, lowerHexOf(32), "32 lower hex")},
				configMember{name: "ledger_id", read: text(&c.Home.Ledger.LedgerID, lowerHexOf(32), "32 lower hex")},
			)},
			configMember{name: "log_id", optional: true, read: text(&c.Home.LogID, isToken, "1 to 128 printable ASCII characters without a space")},
		)},
		{name: "witness", read: object(
			configMember{name: "public_key", read: text(&witnessKey, lowerHexOf(64), "64 lower hex")},
			configMember{name: "slot", read: object(
				configMember{name: "witness", read: text(&c.Witness.Slot.Witness, slotIdentifier, "a printable ASCII identifier within the witness length limit")},
				configMember{name: "authority", read: text(&c.Witness.Slot.Authority, slotIdentifier, "a printable ASCII identifier within the witness length limit")},
				configMember{name: "store", read: text(&c.Witness.Slot.Store, slotIdentifier, "a printable ASCII identifier within the witness length limit")},
			)},
			configMember{name: "slot_epoch", read: text(&slotEpoch, canonicalCounter, "a canonical decimal string of at least 1")},
		)},
		{name: "seat_gate", optional: true, read: func(raw json.RawMessage, name string) error {
			seatSet = true
			return object(
				configMember{name: "address", read: text(&seat.address, func(string) bool { return true }, "")},
				configMember{name: "origin", read: text(&seat.origin, func(string) bool { return true }, "")},
			)(raw, name)
		}},
	})
	if err != nil {
		return managedConfig{}, err
	}
	if c.StateDir == c.RuntimeDir {
		return managedConfig{}, configRefusal("runtime_dir", "expected a folder other than state_dir")
	}
	if strings.HasPrefix(c.StateDir, c.RuntimeDir+"/") || strings.HasPrefix(c.RuntimeDir, c.StateDir+"/") {
		return managedConfig{}, configRefusal("runtime_dir", "expected neither of state_dir and runtime_dir under the other")
	}
	if c.DaemonUID == c.HomeUID {
		return managedConfig{}, configRefusal("home_uid", "expected a UID other than daemon_uid")
	}
	var ok bool
	if c.Home.PublicKey, ok = ed25519Key(homeKey); !ok {
		return managedConfig{}, configRefusal("home.public_key", "expected an Ed25519 public key")
	}
	if c.Witness.PublicKey, ok = ed25519Key(witnessKey); !ok {
		return managedConfig{}, configRefusal("witness.public_key", "expected an Ed25519 public key")
	}
	c.Witness.SlotEpoch, _ = strconv.ParseUint(slotEpoch, 10, 64) // checked above
	if seatSet {
		ap, err := leaddaemon.ParseSeatGateAddr(seat.address)
		if err != nil || ap.String() != seat.address {
			return managedConfig{}, configRefusal("seat_gate.address", "expected one IP address of this host and a port, in canonical form")
		}
		origin, _, err := leaddaemon.CanonicalSeatOrigin(seat.origin)
		if err != nil || origin != seat.origin {
			return managedConfig{}, configRefusal("seat_gate.origin", "expected https:// and a lower-case domain name, in canonical form")
		}
		c.SeatGate = &managedSeatGate{Address: ap, Origin: origin}
	}
	return c, nil
}

// errConfigUntrusted is a folder or file whose owner or mode the rule refuses.
var errConfigUntrusted = errors.New("owner or mode not trusted")

// rootOwnedConfig is the trust rule of the real config: every folder on the
// way and the file are owned by UID 0 and GID 0 and not writable by group or
// others.
func rootOwnedConfig(st unix.Stat_t) error {
	if st.Uid != 0 || st.Gid != 0 || st.Mode&0o022 != 0 {
		return errConfigUntrusted
	}
	return nil
}

// readManagedConfigFile is the production reader: the config at path, from
// the root folder, under the root rule.
func readManagedConfigFile(path string) (managedConfig, error) {
	return loadManagedConfig("/", path, rootOwnedConfig)
}

// managedConfigReader is the reader of app: its seam, or the production one.
func (a *app) managedConfigReader() func(string) (managedConfig, error) {
	if a.readManagedConfig != nil {
		return a.readManagedConfig
	}
	return readManagedConfigFile
}

func checkConfigDir(fd int, name string, rule func(unix.Stat_t) error) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("managed config: folder %s: not readable", name)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return fmt.Errorf("managed config: folder %s: not a folder", name)
	}
	if rule(st) != nil {
		return fmt.Errorf("managed config: folder %s: %v", name, errConfigUntrusted)
	}
	return nil
}

// loadManagedConfig reads the config at path below base: base and every folder
// of path are opened from the previous descriptor without following a link and
// held to rule, then the file, which must be regular, have one link, satisfy
// rule and be at most maxManagedConfigBytes, is read through its descriptor.
// After the decoding, the config's state folder (below base) must hold no
// scratch or canary root marker. A path swapped after an open changes nothing.
func loadManagedConfig(base, p string, rule func(unix.Stat_t) error) (managedConfig, error) {
	if !managedConfigPath(p) {
		return managedConfig{}, errors.New("managed config: the path is not a clean absolute path")
	}
	fd, err := unix.Open(base, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return managedConfig{}, errors.New("managed config: folder /: not openable")
	}
	if err := checkConfigDir(fd, "/", rule); err != nil {
		unix.Close(fd)
		return managedConfig{}, err
	}
	if dir := strings.Trim(path.Dir(p), "/"); dir != "" {
		for _, name := range strings.Split(dir, "/") {
			next, err := unix.Openat(fd, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
			unix.Close(fd)
			if err != nil {
				return managedConfig{}, fmt.Errorf("managed config: folder %s: missing, not a folder, or a symlink", leaddaemon.SafeText(name))
			}
			fd = next
			if err := checkConfigDir(fd, leaddaemon.SafeText(name), rule); err != nil {
				unix.Close(fd)
				return managedConfig{}, err
			}
		}
	}
	b, err := readConfigFile(fd, path.Base(p), rule)
	unix.Close(fd)
	if err != nil {
		return managedConfig{}, err
	}
	c, err := decodeManagedConfig(b)
	if err != nil {
		return managedConfig{}, err
	}
	if err := checkNoRootMarker(base, c.StateDir); err != nil {
		return managedConfig{}, err
	}
	return c, nil
}

func readConfigFile(dir int, name string, rule func(unix.Stat_t) error) ([]byte, error) {
	fd, err := unix.Openat(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("managed config: file: missing, not openable, or a symlink")
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, errors.New("managed config: file: not readable")
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return nil, errors.New("managed config: file: not a regular file with one link")
	}
	if rule(st) != nil {
		return nil, fmt.Errorf("managed config: file: %v", errConfigUntrusted)
	}
	if st.Size > maxManagedConfigBytes {
		return nil, configRefusal("file", "over %d bytes", maxManagedConfigBytes)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxManagedConfigBytes+1))
	if err != nil {
		return nil, errors.New("managed config: file: not readable")
	}
	if len(b) > maxManagedConfigBytes {
		return nil, configRefusal("file", "over %d bytes", maxManagedConfigBytes)
	}
	return b, nil
}

// checkNoRootMarker refuses a state folder (below base) that holds the scratch
// or the canary root marker, whatever its kind: a managed daemon never runs on
// such a root. A marker or a folder that does not exist is fine; any other
// failure to look is a refusal.
func checkNoRootMarker(base, stateDir string) error {
	for _, marker := range []string{managedScratchMarkerName, managedCanaryMarkerName} {
		_, err := os.Lstat(filepath.Join(base, stateDir, marker))
		switch {
		case err == nil:
			return configRefusal("state_dir", "holds the root marker %s of a scratch or canary root", marker)
		case !errors.Is(err, unix.ENOENT):
			return configRefusal("state_dir", "the place of the root marker %s cannot be checked", marker)
		}
	}
	return nil
}

// checkManagedUser is S1's check of the user: managed mode never runs as root,
// and runs only as the config's daemon_uid.
func checkManagedUser(c managedConfig, euid int) error {
	if euid == 0 {
		return errors.New("managed config: refusing to run managed as root")
	}
	if euid < 0 || uint64(euid) != uint64(c.DaemonUID) {
		return configRefusal("daemon_uid", "expected the effective user of the daemon")
	}
	return nil
}
