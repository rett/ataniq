package hostkey

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/rbsig"
)

// KeyFile is the name of the instance key file in the broker's state folder.
const KeyFile = "broker.key"

// tempKeyFile is the name a new key is written under before it is linked to
// KeyFile. A leftover one is removed at the next start.
const tempKeyFile = KeyFile + ".new"

// Key is the broker's Ed25519 instance key. It implements the core's Signer
// (rbstate.Signer, an alias of rbrecord.Signer).
type Key struct {
	priv ed25519.PrivateKey
	id   string
}

// KeyDir is the broker state folder of this build, where the key lives.
func KeyDir() string { return hostlayout.Current().RenderStateDir }

// Open loads the instance key from KeyDir, creating it on the first start.
// created tells whether this call made the key; the caller then prints
// PinText for the owner.
func Open() (key *Key, created bool, err error) { return LoadOrCreate(KeyDir()) }

// LoadOrCreate loads the instance key from dir/KeyFile, or creates it there
// when no key file exists. dir must exist, be a folder (not a symlink) of
// mode 0700 owned by the running uid. An existing key file is never
// overwritten: one that is a symlink, not a regular file with one link, not
// owned by the running uid, readable or writable by group or world, or not
// exactly the 32-byte seed is refused.
func LoadOrCreate(dir string) (key *Key, created bool, err error) {
	return loadOrCreate(dir, uint32(os.Getuid()))
}

func loadOrCreate(dir string, uid uint32) (*Key, bool, error) {
	if err := checkKeyDir(dir, uid); err != nil {
		return nil, false, err
	}
	// Two starts may overlap. The lock makes the second wait until the
	// first has created the key, so it loads that key and reports created
	// false, and neither removes or links the other's temporary name.
	unlock, err := lockKeyDir(dir, uid)
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	// A crash while creating can leave the temporary name, alone or linked
	// to the key file. The folder is the broker's own, so remove it.
	if err := os.Remove(filepath.Join(dir, tempKeyFile)); err == nil {
		if err := syncDir(dir); err != nil {
			return nil, false, refuse(ErrUntrusted, "key folder", "not synced")
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, false, refuse(ErrUntrusted, "key folder", "leftover %s not removable", tempKeyFile)
	}
	path := filepath.Join(dir, KeyFile)
	k, err := readKey(path, uid)
	if !errors.Is(err, fs.ErrNotExist) {
		return k, false, err
	}
	return createKey(dir, uid)
}

// checkKeyDir refuses a key folder that is missing, a symlink, not a folder,
// not owned by uid or not exactly mode 0700.
func checkKeyDir(dir string, uid uint32) error {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return refuse(ErrMissing, "key folder", "%s does not exist", dir)
	}
	if err != nil {
		return refuse(ErrUntrusted, "key folder", "no status")
	}
	st, ok := statOf(fi)
	if !ok {
		return refuse(ErrUntrusted, "key folder", "no owner in its status")
	}
	return trustKeyDir(st, uid)
}

// lockKeyDir takes an exclusive flock on the key folder itself, waiting for
// another start that holds it, and returns the call that drops it. The
// folder opened is checked again as checkKeyDir checks it, so the lock is on
// the trusted folder and no name in it is made for the lock.
func lockKeyDir(dir string, uid uint32) (unlock func(), err error) {
	d, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, refuse(ErrUntrusted, "key folder", "not openable for the lock")
	}
	defer func() {
		if err != nil {
			d.Close()
		}
	}()
	fi, err := d.Stat()
	if err != nil {
		return nil, refuse(ErrUntrusted, "key folder", "no status")
	}
	st, ok := statOf(fi)
	if !ok {
		return nil, refuse(ErrUntrusted, "key folder", "no owner in its status")
	}
	if err := trustKeyDir(st, uid); err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return nil, refuse(ErrUntrusted, "key folder", "not lockable: %v", err)
	}
	// Closing the folder drops the lock.
	return func() { d.Close() }, nil
}

func trustKeyDir(st stat, uid uint32) error {
	switch {
	case st.mode&fs.ModeSymlink != 0:
		return refuse(ErrUntrusted, "key folder", "a symlink")
	case !st.mode.IsDir():
		return refuse(ErrUntrusted, "key folder", "not a folder")
	case st.uid != uid:
		return refuse(ErrUntrusted, "key folder", "owned by uid %d, not the running uid %d", st.uid, uid)
	case st.mode&(fs.ModePerm|specialBits) != 0o700:
		return refuse(ErrUntrusted, "key folder", "mode %v, want 0700", st.mode&(fs.ModePerm|specialBits))
	}
	return nil
}

func trustKeyFile(st stat, uid uint32) error {
	switch {
	case !st.mode.IsRegular() || st.nlink != 1:
		return refuse(ErrUntrusted, "key file", "not a regular file with one link")
	case st.uid != uid:
		return refuse(ErrUntrusted, "key file", "owned by uid %d, not the running uid %d", st.uid, uid)
	case st.mode&(0o077|specialBits) != 0:
		return refuse(ErrUntrusted, "key file", "mode %v open to group or world", st.mode&(fs.ModePerm|specialBits))
	}
	return nil
}

// readKey reads and checks the key file. A missing file wraps
// fs.ErrNotExist.
func readKey(path string, uid uint32) (*Key, error) {
	f, st, err := openNoFollow(path, "key file")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := trustKeyFile(st, uid); err != nil {
		return nil, err
	}
	seed, err := readLimited(f, ed25519.SeedSize, "key file")
	if err == nil && len(seed) != ed25519.SeedSize {
		err = refuse(ErrMalformed, "key file", "%d bytes, want %d", len(seed), ed25519.SeedSize)
	}
	if err != nil {
		return nil, err
	}
	return newKey(seed), nil
}

func newKey(seed []byte) *Key {
	priv := ed25519.NewKeyFromSeed(seed)
	id, _ := rbsig.KeyID(priv.Public().(ed25519.PublicKey))
	return &Key{priv: priv, id: id}
}

// createKey writes a fresh seed under the temporary name, makes it durable
// and links it to KeyFile. The caller holds the folder lock. link(2) never
// replaces an existing name, so a key that appeared meanwhile wins and is
// loaded instead.
func createKey(dir string, uid uint32) (*Key, bool, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, false, err
	}
	tmp := filepath.Join(dir, tempKeyFile)
	if err := writeSeed(tmp, seed); err != nil {
		os.Remove(tmp)
		return nil, false, refuse(ErrUntrusted, "key file", "not creatable: %v", err)
	}
	if createHook != nil {
		createHook()
	}
	linkErr := os.Link(tmp, filepath.Join(dir, KeyFile))
	removeErr := os.Remove(tmp)
	if err := syncDir(dir); err != nil {
		return nil, false, refuse(ErrUntrusted, "key folder", "not synced")
	}
	if linkErr != nil && !errors.Is(linkErr, fs.ErrExist) {
		return nil, false, refuse(ErrUntrusted, "key file", "not linkable: %v", linkErr)
	}
	if removeErr != nil {
		return nil, false, refuse(ErrUntrusted, "key folder", "%s not removable", tempKeyFile)
	}
	k, err := readKey(filepath.Join(dir, KeyFile), uid)
	if err != nil {
		return nil, false, err
	}
	created := linkErr == nil && bytes.Equal(k.priv.Seed(), seed)
	return k, created, nil
}

// createHook, when set, is called once the new seed is written under the
// temporary name and before it is linked. It is nil outside the tests.
var createHook func()

func writeSeed(path string, seed []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(seed); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// KeyID is the OpenSSH SHA256 fingerprint of the public key, the way the
// vectors compute key ids (rbsig.KeyID). The owner pins it as broker_key_id.
func (k *Key) KeyID() string { return k.id }

// Sign signs message, the canonical record bytes, with the instance key.
func (k *Key) Sign(message []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(k.priv, message)
}

// Public returns a copy of the public key.
func (k *Key) Public() ed25519.PublicKey {
	return bytes.Clone(k.priv.Public().(ed25519.PublicKey))
}

// Verify checks that sig is this key's signature over message: the alg, the
// key id and the Ed25519 signature (rbsig.VerifyEd25519).
func (k *Key) Verify(message []byte, sig rbsig.EdSignature) error {
	return rbsig.VerifyEd25519(k.Public(), message, sig)
}

// PublicLine is the public key as one OpenSSH line, "ssh-ed25519 BASE64".
func (k *Key) PublicLine() string {
	const keyType = "ssh-ed25519"
	blob := binary.BigEndian.AppendUint32(nil, uint32(len(keyType)))
	blob = append(blob, keyType...)
	blob = binary.BigEndian.AppendUint32(blob, ed25519.PublicKeySize)
	blob = append(blob, k.Public()...)
	return keyType + " " + base64.StdEncoding.EncodeToString(blob)
}

// PinText is what the broker prints for the owner to pin: the fingerprint
// as broker_key_id and the public key that verifies receipts.
func (k *Key) PinText() string {
	return "broker_key_id " + k.id + "\nbroker_public_key " + k.PublicLine() + "\n"
}
