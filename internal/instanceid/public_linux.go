package instanceid

import (
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PublicView is what a state root's identity shows to another process: the
// comparable binding, the display label and the Ed25519 public key. It holds
// nothing private, and the authority is derived from the public key.
type PublicView struct {
	Identity
	PublicKey ed25519.PublicKey
}

// LoadPublic reads the public view of an existing identity without creating a
// root or a key. The private seed lives in memory only while the view is
// made.
func LoadPublic(path string) (PublicView, error) {
	root, err := OpenRoot(path, false)
	if err != nil {
		return PublicView{}, err
	}
	defer root.Close()
	return LoadPublicRoot(root)
}

// LoadPublicRoot reads the public view from a pinned root.
func LoadPublicRoot(root *os.File) (PublicView, error) {
	id, err := LoadRoot(root)
	if err != nil {
		return PublicView{}, err
	}
	var pub ed25519.PublicKey
	err = withKey(int(root.Fd()), func(key ed25519.PrivateKey, _ string) {
		pub = append(ed25519.PublicKey(nil), key.Public().(ed25519.PublicKey)...)
	})
	if err != nil {
		return PublicView{}, &os.PathError{Op: "load", Path: filepath.Join(root.Name(), FileName), Err: err}
	}
	// The key and the authority come from one file read each; a swap between
	// the two reads must not pair them.
	if AuthorityOf(pub) != id.Authority {
		return PublicView{}, &os.PathError{Op: "load", Path: filepath.Join(root.Name(), FileName), Err: fmt.Errorf("%w: key changed while loading", ErrInvalid)}
	}
	return PublicView{Identity: id, PublicKey: pub}, nil
}

// withKey reads the private key, runs use on it and clears every buffer that
// held it, whatever use does.
func withKey(root int, use func(key ed25519.PrivateKey, label string)) error {
	return withKeyObserved(root, use, nil)
}

// withKeyObserved is withKey with a view for tests: observe receives the
// buffers after they were cleared.
func withKeyObserved(root int, use func(key ed25519.PrivateKey, label string), observe func(buffers ...[]byte)) error {
	b, err := readPayload(root, FileName, magic, ed25519.SeedSize, maxLabel)
	if err != nil {
		return err
	}
	var key ed25519.PrivateKey
	defer func() {
		if observe != nil {
			observe(b, key)
		}
	}()
	defer clear(b)
	label := string(b[ed25519.SeedSize:])
	if !validLabel(label) {
		return fmt.Errorf("%w: invalid label", ErrInvalid)
	}
	key = ed25519.NewKeyFromSeed(b[:ed25519.SeedSize])
	defer clear(key)
	use(key, label)
	return nil
}

const (
	sigMagic  = "SSHSIG"
	sigKey    = "ssh-ed25519"
	sigHash   = "sha512"
	armorHead = "-----BEGIN SSH SIGNATURE-----"
	armorFoot = "-----END SSH SIGNATURE-----"
)

// ErrNamespace is returned for a namespace SSHSIG cannot carry.
var ErrNamespace = errors.New("instance signature namespace must be 1 to 64 printable ASCII characters without spaces")

// ValidNamespace reports whether ns is a usable signature namespace.
func ValidNamespace(ns string) bool {
	if len(ns) == 0 || len(ns) > 64 {
		return false
	}
	for i := 0; i < len(ns); i++ {
		if ns[i] <= ' ' || ns[i] > '~' {
			return false
		}
	}
	return true
}

// Sign signs msg with the instance key of a pinned root as an OpenSSH SSHSIG
// (PROTOCOL.sshsig, SHA-512) in the given namespace, so `ssh-keygen -Y verify
// -n NAMESPACE` accepts it, and returns the armored signature. The key is read
// for this call alone and cleared before Sign returns; no other call sees it.
func Sign(root *os.File, namespace string, msg []byte) (string, error) {
	return sign(root, namespace, msg, nil)
}

// sign is Sign with a view for tests: observe receives the key's buffers after
// they were cleared, so a test can see that they are zero.
func sign(root *os.File, namespace string, msg []byte, observe func(buffers ...[]byte)) (string, error) {
	if !ValidNamespace(namespace) {
		return "", ErrNamespace
	}
	var out string
	err := withKeyObserved(int(root.Fd()), func(key ed25519.PrivateKey, _ string) {
		out = armorSig(signSSHSIG(key, namespace, msg))
	}, observe)
	if err != nil {
		return "", &os.PathError{Op: "sign", Path: filepath.Join(root.Name(), FileName), Err: err}
	}
	return out, nil
}

func sshString(b, data []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func signSSHSIG(key ed25519.PrivateKey, namespace string, msg []byte) []byte {
	pub := key.Public().(ed25519.PublicKey)
	h := sha512.Sum512(msg)
	signed := sshString([]byte(sigMagic), []byte(namespace))
	signed = sshString(signed, nil)
	signed = sshString(signed, []byte(sigHash))
	signed = sshString(signed, h[:])
	sig := ed25519.Sign(key, signed)
	blob := sshString(sshString(nil, []byte(sigKey)), pub)
	sigBlob := sshString(sshString(nil, []byte(sigKey)), sig)
	b := binary.BigEndian.AppendUint32([]byte(sigMagic), 1)
	b = sshString(b, blob)
	b = sshString(b, []byte(namespace))
	b = sshString(b, nil)
	b = sshString(b, []byte(sigHash))
	return sshString(b, sigBlob)
}

func armorSig(blob []byte) string {
	data := base64.StdEncoding.EncodeToString(blob)
	var b strings.Builder
	b.WriteString(armorHead + "\n")
	for len(data) > 70 {
		b.WriteString(data[:70] + "\n")
		data = data[70:]
	}
	b.WriteString(data + "\n" + armorFoot + "\n")
	return b.String()
}
