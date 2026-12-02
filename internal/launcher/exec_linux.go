package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"

	"ataniq/internal/activation"
	"ataniq/internal/buildtags"
	"ataniq/internal/launcher/brokerwire"
)

// checkExecutable opens the executable name of the layout's library folder under
// the rules of the trust root, hashes it and compares it with the pinned digest
// (digest-mismatch), then reads its build information from the same descriptor
// and applies the build rule (tagged-executable). It returns the hash it
// computed, which the activation record's builds are compared with after every
// other check. A swap of the file between this check and the manager's exec
// needs root, which is inside the trust boundary.
func checkExecutable(cfg *Config, tr *trustRoot, name string) (string, *Refusal) {
	rel, err := relOf(path.Join(cfg.Layout.LibDir, name))
	if err != nil {
		return "", trustRefusal(err)
	}
	f, err := openTrusted(cfg.Root, rel, classExec)
	if err != nil {
		return "", trustRefusal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", refuse(brokerwire.CodeTrustRoot, "%s: cannot be read", rel)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, st.Size())); err != nil {
		return "", refuse(brokerwire.CodeTrustRoot, "%s: cannot be read", rel)
	}
	hash := hex.EncodeToString(h.Sum(nil))
	if hash != tr.digests[name] {
		return "", refuse(brokerwire.CodeDigestMismatch, "%s: the digest is not the pinned one", name)
	}
	if ref := buildRefusalOf(cfg.Mode, name, f, st.Size()); ref != nil {
		return "", ref
	}
	return hash, nil
}

// checkPeerExecutable reads the build information of the executable of the peer
// daemon, through the configured seam, and applies the build rule; then it
// hashes the same descriptor from its first byte (build-mismatch for a file
// over maxExeBytes) and returns the hash, which the activation record's
// builds.ataniqd is compared with. The descriptor is the peer's own, opened
// through its pidfd.
func checkPeerExecutable(cfg *Config, f *os.File) (string, *Refusal) {
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", refuse(brokerwire.CodeTaggedExecutable, "peer executable: %s", buildtags.DetailUnreadable)
	}
	if ref := buildRefusalOf(cfg.Mode, "peer executable", f, st.Size()); ref != nil {
		return "", ref
	}
	hash, err := hashExe(f)
	switch {
	case errors.Is(err, errTooLarge):
		return "", refuse(brokerwire.CodeBuildMismatch, "builds.%s: executable too large", activation.ExeAtaniqd)
	case err != nil:
		return "", refuse(brokerwire.CodeBuildMismatch, "builds.%s: executable not readable", activation.ExeAtaniqd)
	}
	return hash, nil
}

// buildRefusalOf reads the build information of the size bytes of r and
// applies the build rule of mode. Every error of the read refuses with
// "unreadable", in both modes and before the rule is applied, an error that
// wraps the end of the file included: a zero Result is never judged, so
// nothing read is never a clean build.
func buildRefusalOf(mode, what string, r io.ReaderAt, size int64) *Refusal {
	res, err := buildtags.Inspect(r, size)
	if err != nil {
		return refuse(brokerwire.CodeTaggedExecutable, "%s: %s", what, buildtags.DetailUnreadable)
	}
	if word := buildRefusal(mode, res); word != "" {
		return refuse(brokerwire.CodeTaggedExecutable, "%s: %s", what, word)
	}
	return nil
}
