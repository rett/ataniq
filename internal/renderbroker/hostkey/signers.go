package hostkey

import (
	"bytes"
	"crypto/ed25519"
	"io/fs"
	"strings"
	"unicode/utf8"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	"ataniq/internal/renderbroker/rbsig"
)

// Namespaces are the fixed SSHSIG namespaces of the five owner record
// formats (formats.md section 3), in the order of its table.
var Namespaces = [...]string{"render-envelope", "render-reconcile", "render-qualify", "render-lookup", "render-release"}

// maxPinBytes is the longest render-signers file, as for the activation pin.
const maxPinBytes = 4 << 10

// Pin is the owner pin of the render-signers file: the principal and key id
// the core verifies owner records against, and the key itself.
type Pin struct {
	Owner rbsig.OwnerPin
	Key   ed25519.PublicKey
}

// SignersPath is the render-signers file of this build.
func SignersPath() string { return hostlayout.Current().RenderSignersPath }

// LoadPin reads the render-signers file at SignersPath.
func LoadPin() (Pin, error) { return LoadSigners(SignersPath()) }

// LoadSigners reads the render-signers file at path. Root must own it, it
// must be a regular file with one link that group and world cannot write,
// and path must not be a symlink. Its content must pass ParseSigners.
func LoadSigners(path string) (Pin, error) { return loadSigners(path, 0) }

func loadSigners(path string, owner uint32) (Pin, error) {
	f, st, err := openNoFollow(path, "render signers file")
	if err != nil {
		return Pin{}, err
	}
	defer f.Close()
	if err := trustSigners(st, owner); err != nil {
		return Pin{}, err
	}
	b, err := readLimited(f, maxPinBytes, "render signers file")
	if err != nil {
		return Pin{}, err
	}
	return ParseSigners(b)
}

func trustSigners(st stat, owner uint32) error {
	const what = "render signers file"
	switch {
	case !st.mode.IsRegular() || st.nlink != 1:
		return refuse(ErrUntrusted, what, "not a regular file with one link")
	case st.uid != owner:
		return refuse(ErrUntrusted, what, "owned by uid %d, not root", st.uid)
	case st.mode&(0o022|specialBits) != 0:
		return refuse(ErrUntrusted, what, "mode %v writable by group or world", st.mode&(fs.ModePerm|specialBits))
	case st.size > maxPinBytes:
		return refuse(ErrMalformed, what, "over %d bytes", maxPinBytes)
	}
	return nil
}

// ParseSigners reads a render-signers file the way the activation package
// reads its signer pin: at most 4 KiB of UTF-8 without NUL or CR, holding
// exactly one key line,
//
//	PRINCIPAL namespaces="render-envelope,render-reconcile,render-qualify,render-lookup,render-release" ssh-ed25519 BASE64 [COMMENT]
//
// Blank lines and lines that start with # are ignored. The one option lists
// each of the five namespaces exactly once, in any order, and nothing else.
// The principal is printable ASCII without a quote, and without the comma
// and the pattern characters * ? ! that ssh-keygen would read as a pattern
// list, so the pin matches exactly the principal the core compares.
func ParseSigners(pin []byte) (Pin, error) {
	const what = "render signers file"
	if len(pin) > maxPinBytes {
		return Pin{}, refuse(ErrMalformed, what, "over %d bytes", maxPinBytes)
	}
	if !utf8.Valid(pin) || bytes.ContainsAny(pin, "\x00\r") {
		return Pin{}, refuse(ErrMalformed, what, "expected UTF-8 without NUL or CR")
	}
	var line string
	for _, l := range strings.Split(string(pin), "\n") {
		if strings.Trim(l, " \t") == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if line != "" {
			return Pin{}, refuse(ErrMalformed, what, "expected exactly one key line")
		}
		line = l
	}
	if line == "" {
		return Pin{}, refuse(ErrMalformed, what, "expected exactly one key line")
	}
	if line[0] == ' ' || line[0] == '\t' {
		return Pin{}, refuse(ErrMalformed, what, "expected the key line to start with its principal")
	}
	fields := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) < 4 {
		return Pin{}, refuse(ErrMalformed, what, "expected a principal, the namespaces option, a key type and a key")
	}
	if !validPrincipal(fields[0]) {
		return Pin{}, refuse(ErrMalformed, what, "expected a principal of printable ASCII without a quote, comma or pattern character")
	}
	if !validNamespacesOption(fields[1]) {
		return Pin{}, refuse(ErrMalformed, what, "expected exactly the option namespaces= listing the five render namespaces once each")
	}
	if fields[2] != "ssh-ed25519" {
		return Pin{}, refuse(ErrMalformed, what, "expected the ssh-ed25519 key type")
	}
	pub, _, err := wire.LoadPublicKey("ssh-ed25519 " + fields[3])
	if err != nil {
		return Pin{}, refuse(ErrMalformed, what, "expected an Ed25519 key blob")
	}
	id, err := rbsig.KeyID(pub)
	if err != nil {
		return Pin{}, refuse(ErrMalformed, what, "expected an Ed25519 key blob")
	}
	return Pin{Owner: rbsig.OwnerPin{Principal: fields[0], KeyID: id}, Key: pub}, nil
}

func validPrincipal(p string) bool {
	if len(p) < 1 || len(p) > 256 {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < '!' || p[i] > '~' || strings.IndexByte(`",*?!`, p[i]) >= 0 {
			return false
		}
	}
	return true
}

func validNamespacesOption(opt string) bool {
	list, ok := strings.CutPrefix(opt, `namespaces="`)
	if !ok {
		return false
	}
	if list, ok = strings.CutSuffix(list, `"`); !ok {
		return false
	}
	names := strings.Split(list, ",")
	if len(names) != len(Namespaces) {
		return false
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if seen[n] {
			return false
		}
		seen[n] = true
	}
	for _, n := range Namespaces {
		if !seen[n] {
			return false
		}
	}
	return true
}

// Check refuses an operator configuration whose owner_pin is not exactly
// the pin of the render-signers file.
func (p Pin) Check(configured rbsig.OwnerPin) error {
	switch {
	case configured.Principal != p.Owner.Principal:
		return refuse(ErrPinMismatch, "owner_pin", "principal %q, the signers file pins %q", configured.Principal, p.Owner.Principal)
	case configured.KeyID != p.Owner.KeyID:
		return refuse(ErrPinMismatch, "owner_pin", "key_id %s, the signers file pins %s", configured.KeyID, p.Owner.KeyID)
	}
	return nil
}
