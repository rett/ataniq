package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"

	"ataniq/internal/buildtags"
	"ataniq/internal/launcher/brokerwire"
)

// checkExecutable opens the executable name of the layout's library folder under
// the rules of the trust root, hashes it and compares it with the pinned digest
// (digest-mismatch), then reads its build information from the same descriptor
// and applies the build rule (tagged-executable). A swap of the file between
// this check and the manager's exec needs root, which is inside the trust
// boundary.
func checkExecutable(cfg *Config, tr *trustRoot, name string) *Refusal {
	rel, err := relOf(path.Join(cfg.Layout.LibDir, name))
	if err != nil {
		return trustRefusal(err)
	}
	f, err := openTrusted(cfg.Root, rel, classExec)
	if err != nil {
		return trustRefusal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return refuse(brokerwire.CodeTrustRoot, "%s: cannot be read", rel)
	}
	h := sha256.New()
	if _, err := io.Copy(h, io.NewSectionReader(f, 0, st.Size())); err != nil {
		return refuse(brokerwire.CodeTrustRoot, "%s: cannot be read", rel)
	}
	if hex.EncodeToString(h.Sum(nil)) != tr.digests[name] {
		return refuse(brokerwire.CodeDigestMismatch, "%s: the digest is not the pinned one", name)
	}
	return buildRefusalOf(cfg.Mode, name, f, st.Size())
}

// checkPeerExecutable reads the build information of the executable of the peer
// daemon, through the configured seam, and applies the build rule.
func checkPeerExecutable(cfg *Config, f *os.File) *Refusal {
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return refuse(brokerwire.CodeTaggedExecutable, "peer executable: %s", buildtags.DetailUnreadable)
	}
	return buildRefusalOf(cfg.Mode, "peer executable", f, st.Size())
}

func buildRefusalOf(mode, what string, r io.ReaderAt, size int64) *Refusal {
	res, err := buildtags.Inspect(r, size)
	if err != nil && !errors.Is(err, io.EOF) {
		return refuse(brokerwire.CodeTaggedExecutable, "%s: %s", what, buildtags.DetailUnreadable)
	}
	if word := buildRefusal(mode, res); word != "" {
		return refuse(brokerwire.CodeTaggedExecutable, "%s: %s", what, word)
	}
	return nil
}
