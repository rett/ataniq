//go:build linux

package enrollment

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"ataniq/internal/checkpoint"
)

// The document stores the installation record in declaration order, using Go's
// compact JSON encoding (including padded base64 for byte slices). Version 2
// pins filesystem identifiers and inodes, version 1 device numbers and inodes.
type bindingFile struct {
	Version int     `json:"version"`
	Binding Binding `json:"binding"`
}

// ValidateBinding authenticates the original enrollment and checks the named
// ledger's root, inode and header. The ledger can already contain events.
func ValidateBinding(b Binding) error {
	if !utf8.ValidString(b.RootPath) || !filepath.IsAbs(b.RootPath) || b.RootPath != filepath.Clean(b.RootPath) {
		return refuse(Insecure, errors.New("invalid ledger root path"))
	}
	if bytes.Equal(b.HomePin, b.WitnessPin) {
		return checkpoint.ErrRefused
	}
	q, err := b.request()
	if err != nil {
		return err
	}
	body, err := q.Body("")
	if err != nil {
		return err
	}
	if err = checkpoint.MatchReceipt(b.WitnessPin, b.Epoch, "enroll", body, b.Receipt); err != nil {
		return err
	}

	f, err := (FileRoot{b.RootPath}).openRoot()
	if err != nil {
		return err
	}
	defer f.close()
	r, live, err := f.readLedger()
	if err != nil {
		return err
	}
	if err = live.match(b.Identity); err != nil {
		return err
	}
	header := make([]byte, len(q.HeaderBytes))
	if _, err = io.ReadFull(r, header); err != nil || !bytes.Equal(header, q.HeaderBytes) {
		return refuse(IdentityMismatch, err)
	}
	return f.check()
}

// EncodeBinding validates the binding against the ledger before encoding it as
// version 2. It refuses a binding with a version 1 pin.
func EncodeBinding(b Binding) ([]byte, error) {
	if b.Identity.version1 {
		return nil, refuse(EnrollmentFailed, errOldCeremony)
	}
	if err := ValidateBinding(b); err != nil {
		return nil, err
	}
	return json.Marshal(bindingFile{2, b})
}

// DecodeBinding accepts an exact document of version 1 or 2, whose pin has the
// form of that version, and verifies the pin against the ledger.
func DecodeBinding(raw []byte) (Binding, error) {
	var doc bindingFile
	if err := exactJSON(raw, &doc); err != nil {
		return Binding{}, err
	}
	if doc.Version != doc.Binding.Identity.version() {
		return Binding{}, checkpoint.ErrRefused
	}
	if err := ValidateBinding(doc.Binding); err != nil {
		return Binding{}, err
	}
	return doc.Binding, nil
}

// documentParent opens the destination through real directories. Root-owned
// sticky temporary directories can contain an owner's private directory.
func documentParent(path string) (*fileLedger, error) {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || path == "/" {
		return nil, refuse(Insecure, errors.New("invalid document path"))
	}
	dir, err := openDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	// The filesystem root is the anchor for the walk. Verify each child.
	components := append(dir.parents, dir.dir)
	for _, f := range components[1:] {
		var st syscall.Stat_t
		if err = syscall.Fstat(int(f.Fd()), &st); err != nil || (st.Uid != 0 && int(st.Uid) != os.Geteuid()) || (st.Mode&0022 != 0 && st.Mode&syscall.S_ISVTX == 0) {
			return nil, errors.Join(refuse(Insecure, errors.New("unprotected document directory")), err, dir.close())
		}
	}
	return dir, nil
}

func outsideRoot(path, root string) error {
	if root == "/" || path == root || strings.HasPrefix(path, root+"/") {
		return refuse(Insecure, errors.New("binding must live outside the ledger root"))
	}
	return nil
}

// WriteBinding exclusively publishes and syncs a mode-0600 binding in a
// separately protected restore domain. An existing destination is preserved.
// A version 1 binding is never written. Where a document already exists, the
// answer is os.ErrExist as for any binding, so that a repeated finalize of an
// enrolled version 1 home still recognises its own.
func WriteBinding(path string, b Binding) error {
	if b.Identity.version1 {
		return oldBindingAt(path, b)
	}
	raw, err := EncodeBinding(b)
	if err != nil {
		return err
	}
	if err = outsideRoot(path, b.RootPath); err != nil {
		return err
	}
	return publishDocument(path, raw)
}

// oldBindingAt answers for a version 1 binding without writing one. Finalize
// refuses an unfinished version 1 ceremony, and ValidateBinding verifies the
// enrollment receipt, so the enrollment is finished when no file exists here.
func oldBindingAt(path string, b Binding) error {
	if err := ValidateBinding(b); err != nil {
		return err
	}
	if err := outsideRoot(path, b.RootPath); err != nil {
		return err
	}
	dir, err := documentParent(path)
	if err != nil {
		return err
	}
	defer dir.close()
	raw, err := dir.readOptional(filepath.Base(path))
	if err != nil {
		return err
	}
	if raw == nil {
		return refuse(EnrollmentFailed, errOldBinding)
	}
	if err = dir.dir.Sync(); err != nil {
		return err
	}
	return os.ErrExist
}

func publishDocument(path string, raw []byte) error {
	dir, err := documentParent(path)
	if err != nil {
		return err
	}
	defer dir.close()
	if err = dir.publish(filepath.Base(path), func(*os.File) ([]byte, error) { return raw, nil }); err != nil {
		// A retry can find the name just after a previous link succeeded
		// but before its directory sync. Confirm durability before reporting
		// an existing document that the caller may accept as its own.
		if errors.Is(err, os.ErrExist) {
			if syncErr := dir.dir.Sync(); syncErr != nil {
				return syncErr
			}
		}
		return err
	}
	return dir.checkPath()
}

// ReadBinding checks file ownership and mode before parsing the installation record.
func ReadBinding(path string) (Binding, error) {
	dir, err := documentParent(path)
	if err != nil {
		return Binding{}, err
	}
	defer dir.close()
	raw, err := dir.readOptional(filepath.Base(path))
	if err != nil {
		return Binding{}, err
	}
	if raw == nil {
		return Binding{}, os.ErrNotExist
	}
	b, err := DecodeBinding(raw)
	if err != nil {
		return Binding{}, err
	}
	if err = outsideRoot(path, b.RootPath); err != nil {
		return Binding{}, err
	}
	if err = dir.checkPath(); err != nil {
		return Binding{}, err
	}
	return b, nil
}
