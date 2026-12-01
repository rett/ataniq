package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/homegate"
	"ataniq/internal/homeproject"
	"ataniq/internal/instanceid"
	"golang.org/x/sys/unix"
)

// The enrolled daemon's pin lives in the installation binding directory,
// outside the state root, beside binding, launches.head and retired.
const (
	daemonPinName = "daemon.pin"
	// maxPinBytes bounds the pin file the daemon exports and daemon.pin.
	maxPinBytes = 4 << 10
	// maxToken is the longest gate token: an incarnation or a control group.
	maxToken = 128
)

// exportedPin is the line "ataniqd identity export" prints, its members in
// the order it prints them.
type exportedPin struct {
	Version     int    `json:"version"`
	Authority   string `json:"authority"`
	Incarnation string `json:"incarnation"`
	Store       string `json:"store"`
	PublicKey   string `json:"public_key"`
}

// storedPin is daemon.pin: one line of canonical JSON, the members in byte
// order, and a LF. The control group is the daemon unit's, which the gate
// requires of every peer; the daemon's export has no member for it.
type storedPin struct {
	Authority   string `json:"authority"`
	Cgroup      string `json:"cgroup"`
	Incarnation string `json:"incarnation"`
	PublicKey   string `json:"public_key"`
	Store       string `json:"store"`
	UID         uint32 `json:"uid"`
	Version     int    `json:"version"`
}

// daemonPin is the decoded daemon.pin: what the gate checks of a peer.
type daemonPin struct {
	homegate.DaemonPin
	Cgroup string
}

func (s storedPin) encode() []byte {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // strings and numbers always encode
	}
	return append(b, '\n')
}

// gateToken reports whether s is a token of the gate's protocol: 1 to 128
// bytes from 0x21 through 0x7e.
func gateToken(s string) bool {
	if len(s) == 0 || len(s) > maxToken {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func lowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}

// checkDaemonUID accepts a user ID that is not root and not the home's own.
func checkDaemonUID(uid uint64) error {
	if uid == 0 || uid == uint64(os.Geteuid()) || uid > 1<<32-2 {
		return errors.New("uid: expected the daemon account's user ID, not root and not the home account's")
	}
	return nil
}

// checkCgroup accepts the absolute, clean path of a unit's control group that
// is a gate token and not the root group.
func checkCgroup(s string) error {
	if !filepath.IsAbs(s) || filepath.Clean(s) != s || s == "/" || !gateToken(s) {
		return errors.New("cgroup: expected the daemon unit's control group: a clean absolute path of 1 to 128 printable ASCII bytes without spaces, not /")
	}
	return nil
}

// enrollArguments checks the user ID and the control group of client enroll
// before any file is read.
func enrollArguments(cmd command) (storedPin, error) {
	uid, err := strconv.ParseUint(cmd.uid, 10, 32)
	if err != nil || strconv.FormatUint(uid, 10) != cmd.uid {
		return storedPin{}, errors.New("uid: expected a canonical decimal user ID")
	}
	if err := checkDaemonUID(uid); err != nil {
		return storedPin{}, err
	}
	if err := checkCgroup(cmd.cgroup); err != nil {
		return storedPin{}, err
	}
	return storedPin{UID: uint32(uid), Cgroup: cmd.cgroup}, nil
}

// checkIdentity checks the daemon's identity members against the ledger:
// version 1, the daemon store word, a public key whose authority is the
// pinned one and the ledger's, and an incarnation that is a gate token.
func checkIdentity(version int, authority, incarnation, store, publicKey, ledgerAuthority string) (ed25519.PublicKey, error) {
	if version != 1 {
		return nil, errors.New("daemon_pin: version is not 1")
	}
	if store != homeproject.DaemonStore {
		return nil, fmt.Errorf("daemon_pin: store is not %s", homeproject.DaemonStore)
	}
	if !lowerHex(publicKey, 2*ed25519.PublicKeySize) {
		return nil, errors.New("daemon_pin: public_key is not 64 lowercase hex digits")
	}
	key, _ := hex.DecodeString(publicKey) // checked above
	if _, err := cp.KeyID(key); err != nil {
		return nil, errors.New("daemon_pin: public_key is not an Ed25519 public key")
	}
	if authority != instanceid.AuthorityOf(key) {
		return nil, errors.New("daemon_pin: authority is not the authority of public_key")
	}
	if authority != ledgerAuthority {
		return nil, errors.New("daemon_pin: authority is not the ledger's (the slot's authority): this home serves another daemon")
	}
	// The daemon's exporter always writes its 16-byte incarnation as 32
	// lowercase hex digits (internal/instanceid); any other token is one the
	// enrolled daemon could never present.
	if !lowerHex(incarnation, 32) {
		return nil, errors.New("daemon_pin: incarnation is not 32 lowercase hex digits")
	}
	return ed25519.PublicKey(key), nil
}

// decodeExport reads the one line "ataniqd identity export" prints, strictly:
// exactly its members, in its order and form, and at most a trailing LF.
func decodeExport(raw []byte, ledgerAuthority string) (exportedPin, error) {
	var e exportedPin
	line, _ := bytes.CutSuffix(raw, []byte("\n"))
	var version json.RawMessage
	err := decodeObject(line, "daemon_pin", map[string]field{
		"version": {&version, false}, "authority": {&e.Authority, false}, "incarnation": {&e.Incarnation, false},
		"store": {&e.Store, false}, "public_key": {&e.PublicKey, false},
	})
	if err != nil {
		return e, err
	}
	if string(version) != "1" {
		return e, errors.New("daemon_pin: version is not 1")
	}
	e.Version = 1
	canonical, err := json.Marshal(e)
	if err != nil || !bytes.Equal(canonical, line) {
		return e, errors.New("daemon_pin: not the one line ataniqd identity export prints")
	}
	_, err = checkIdentity(e.Version, e.Authority, e.Incarnation, e.Store, e.PublicKey, ledgerAuthority)
	return e, err
}

// decodeStoredPin reads daemon.pin: only its canonical form, with every member
// checked as client enroll checked it.
func decodeStoredPin(raw []byte, ledgerAuthority string) (daemonPin, error) {
	var s storedPin
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil || !bytes.Equal(s.encode(), raw) {
		return daemonPin{}, errors.New("daemon.pin: not a daemon pin in its canonical form")
	}
	key, err := checkIdentity(s.Version, s.Authority, s.Incarnation, s.Store, s.PublicKey, ledgerAuthority)
	if err == nil {
		err = checkDaemonUID(uint64(s.UID))
	}
	if err == nil {
		err = checkCgroup(s.Cgroup)
	}
	if err != nil {
		return daemonPin{}, fmt.Errorf("daemon.pin: %w", err)
	}
	return daemonPin{homegate.DaemonPin{UID: s.UID, Authority: s.Authority, Incarnation: s.Incarnation,
		Store: s.Store, PublicKey: key}, s.Cgroup}, nil
}

// present reports whether name exists in the directory, without following
// a symlink.
func present(dir *os.File, name string) (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return false, nil
	}
	return err == nil, err
}

// readDaemonPin reads daemon.pin from the binding directory dir. Absent is
// the refusal that names client enroll.
func readDaemonPin(dir *os.File, ledgerAuthority string) (daemonPin, error) {
	ok, err := present(dir, daemonPinName)
	if err != nil {
		return daemonPin{}, fmt.Errorf("daemon.pin: %w", err)
	}
	if !ok {
		return daemonPin{}, errors.New("daemon.pin: no enrolled daemon: run client enroll")
	}
	raw, err := readRegular(dir, daemonPinName, maxPinBytes, true)
	if err != nil {
		return daemonPin{}, fmt.Errorf("daemon.pin: %w", err)
	}
	return decodeStoredPin(raw, ledgerAuthority)
}

// replaceFile writes name in the directory as a private 0600 file through a
// temporary file, a sync, a rename and a sync of the directory, so that the
// name holds the old bytes or the new ones whatever happens.
func replaceFile(dir *os.File, name string, data []byte) (err error) {
	fd, tmp := int(dir.Fd()), name+".tmp"
	if err := unix.Unlinkat(fd, tmp, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	n, err := unix.Openat(fd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(n), tmp)
	defer func() {
		if err != nil {
			err = errors.Join(err, unix.Unlinkat(fd, tmp, 0))
		}
	}()
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = unix.Renameat(fd, tmp, fd, name); err != nil {
		return err
	}
	return syncDirectory(fd)
}

// clientEnroll writes the daemon's pin, from the line its identity export
// printed and the user ID and control group of its unit, into daemon.pin. It
// holds the exclusive installation lock and calls no witness.
func clientEnroll(cmd command, c config, pin storedPin, out io.Writer) error {
	if !bindingOutsideState(c) {
		return errors.New("binding: client enroll requires the installation binding outside the state root")
	}
	d, err := lockInstallation(c.Binding, true)
	if err != nil {
		return err
	}
	defer d.Close()
	retired, err := isRetired(c)
	if err != nil {
		return err
	}
	if retired {
		return errRetired
	}
	key, err := loadHomeKey(c)
	if err != nil {
		return err
	}
	home := key.Public().(ed25519.PublicKey)
	clear(key)
	_, b, err := bindingStatus(c, home)
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New("binding: client enroll requires a finalized enrollment")
	}
	raw, err := readTransfer(cmd.daemonPin, maxPinBytes)
	if err != nil {
		return fmt.Errorf("daemon_pin: %w", err)
	}
	e, err := decodeExport(raw, b.Header.Authority)
	if err != nil {
		return err
	}
	pin.Authority, pin.Incarnation, pin.Store, pin.PublicKey, pin.Version = e.Authority, e.Incarnation, e.Store, e.PublicKey, 1
	line := pin.encode()
	old, err := present(d, daemonPinName)
	if err != nil {
		return fmt.Errorf("daemon.pin: %w", err)
	}
	if old {
		current, err := readRegular(d, daemonPinName, maxPinBytes, true)
		if err == nil && bytes.Equal(current, line) {
			_, err = fmt.Fprintln(out, "daemon pin unchanged")
			return err
		}
		if !cmd.replace {
			return errors.New("daemon.pin: another daemon is enrolled; pass --replace to replace its pin")
		}
	}
	if err := replaceFile(d, daemonPinName, line); err != nil {
		return fmt.Errorf("daemon.pin: %w", err)
	}
	_, err = fmt.Fprintf(out, "daemon_pin authority=%s incarnation=%s uid=%d\n", pin.Authority, pin.Incarnation, pin.UID)
	return err
}
