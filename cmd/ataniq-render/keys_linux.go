package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"unsafe"

	"ataniq/internal/renderbroker/client"
	"ataniq/internal/renderbroker/credstore"
	"ataniq/internal/renderbroker/rbjson"
)

// The key commands: key enter LABEL sends the provider key the owner types
// on standard input in an enter_key request on the operator socket; key list
// prints the labels of the keys on file from the credential store's folder,
// and never opens a key file.

// enterKey reads the key from standard input (keyFrom), checks it is of the
// store's form, sends it under label and prints the broker's answer. The key
// never reaches an argument, an output, an error or a log line, and its
// bytes are cleared once sent. A label that is not an identifier is refused
// without being printed, since it may be a key typed in the wrong place.
func enterKey(ctx context.Context, label string, s streams, c *client.Client, logf func(string, ...any)) int {
	if !rbjson.ValidIdentifier(label) {
		logf("refused: the label is not an identifier ([a-z0-9][a-z0-9-]{0,63}); the key is read from standard input, never from an argument")
		return 1
	}
	key, err := keyFrom(s.stdin)
	defer clear(key)
	if err != nil {
		logf("%v", err)
		return 1
	}
	err = c.EnterKey(ctx, label, key)
	var r *client.Refusal
	switch {
	case errors.As(err, &r):
		fmt.Fprintln(s.stdout, r.Error())
		return 1
	case err != nil:
		logf("%v", err)
		return 1
	}
	fmt.Fprintf(s.stdout, "ok: the key under %s is on file; restart the broker for it to take effect\n", label)
	return 0
}

// validKey tells whether key is 1 to MaxKeyBytes visible ASCII bytes (0x21
// to 0x7e), the credential store's rule.
func validKey(key []byte) bool {
	if len(key) == 0 || len(key) > credstore.MaxKeyBytes {
		return false
	}
	for _, c := range key {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

// keyFrom reads one bounded key from a file or a pipe. The extra bytes
// allow a CRLF terminator and distinguish an oversized input from EOF.
func keyFrom(in io.Reader) ([]byte, error) {
	const limit = credstore.MaxKeyBytes + 3
	buf := make([]byte, limit)
	if f, ok := in.(*os.File); ok {
		var settings syscall.Termios
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TCGETS, uintptr(unsafe.Pointer(&settings)))
		if errno != syscall.ENOTTY {
			return nil, errors.New("refused: use systemd-ask-password 'Key:' | ataniq-render key enter LABEL or ataniq-render key enter LABEL < FILE")
		}
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		switch {
		case info.Mode().IsRegular():
			// One read advances the shared file description atomically. Refuse
			// a short read too, even if another reader consumed the rest.
			pos, err := f.Seek(0, io.SeekCurrent)
			if err != nil {
				return nil, err
			}
			size := info.Size() - pos
			if size >= limit {
				return nil, fmt.Errorf("refused: the key is longer than %d characters", credstore.MaxKeyBytes)
			}
			n, err := f.Read(buf)
			if (err != nil && err != io.EOF) || int64(n) != size {
				clear(buf)
				return nil, errors.New("refused: could not read the complete key file")
			}
			return keyLine(buf[:n])
		case info.Mode()&os.ModeNamedPipe == 0:
			return nil, errors.New("refused: key entry requires a pipe or a regular file")
		}
	}
	n, err := io.ReadFull(in, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		clear(buf)
		return nil, errors.New("refused: could not read the key from standard input")
	}
	return keyLine(buf[:n])
}

func keyLine(buf []byte) ([]byte, error) {
	key := buf
	if bytes.HasSuffix(key, []byte("\n")) {
		key = bytes.TrimSuffix(key[:len(key)-1], []byte("\r"))
	}
	if !validKey(key) {
		clear(buf)
		return nil, fmt.Errorf("refused: expected one line of 1 to %d visible ASCII characters", credstore.MaxKeyBytes)
	}
	return key, nil
}

// listKeys prints the labels of the keys on file, one a line, from the
// credentials folder of the broker's state folder stateDir, read as the
// credential store reads it (credstore Labels): the state folder and the
// credentials folder must be real folders of the broker's account
// (brokerUID) that no one else may enter, the credentials folder exactly
// 0700; a leftover temporary file is not a label; any other name that is not
// a label is refused. It never opens a key file and never creates the
// credentials folder: a missing one holds no key.
func listKeys(w io.Writer, stateDir string, brokerUID uint32) error {
	const dirFlags = syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	sfd, err := syscall.Open(stateDir, dirFlags, 0)
	if err != nil {
		return fmt.Errorf("the state folder %s: %s", stateDir, folderReason(err, stateDir))
	}
	defer syscall.Close(sfd)
	if err := checkKeyFolder(sfd, brokerUID, func(perm uint32) bool { return perm&0o077 == 0 }); err != nil {
		return fmt.Errorf("the state folder %s: %v", stateDir, err)
	}
	where := stateDir + "/" + credstore.DirName
	fd, err := syscall.Openat(sfd, credstore.DirName, dirFlags, 0)
	if errors.Is(err, syscall.ENOENT) {
		fmt.Fprintln(w, "no key is on file")
		return nil
	}
	if err != nil {
		return fmt.Errorf("the credentials folder %s: %s", where, folderReason(err, where))
	}
	dir := os.NewFile(uintptr(fd), where)
	defer dir.Close()
	if err := checkKeyFolder(fd, brokerUID, func(perm uint32) bool { return perm == 0o700 }); err != nil {
		return fmt.Errorf("the credentials folder %s: %v", where, err)
	}
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return fmt.Errorf("the credentials folder %s: not listable", where)
	}
	var labels []string
	for _, name := range names {
		if stem, ok := strings.CutSuffix(name, ".new"); ok && rbjson.ValidIdentifier(stem) {
			continue
		}
		if !rbjson.ValidIdentifier(name) {
			return fmt.Errorf("the credentials folder %s: holds a name that is not a label", where)
		}
		labels = append(labels, name)
	}
	if len(labels) == 0 {
		fmt.Fprintln(w, "no key is on file")
		return nil
	}
	slices.Sort(labels)
	for _, label := range labels {
		fmt.Fprintln(w, label)
	}
	return nil
}

// folderReason says why the folder at path did not open: a no-follow open of
// a link to a folder fails as "not a folder", so the entry is looked at.
func folderReason(err error, path string) string {
	var st syscall.Stat_t
	switch {
	case errors.Is(err, syscall.ELOOP),
		errors.Is(err, syscall.ENOTDIR) && syscall.Lstat(path, &st) == nil && st.Mode&syscall.S_IFMT == syscall.S_IFLNK:
		return "a link"
	case errors.Is(err, syscall.ENOTDIR):
		return "not a folder"
	case errors.Is(err, syscall.ENOENT):
		return "missing"
	}
	return "not openable: " + err.Error()
}

// checkKeyFolder refuses a descriptor that is not a folder of uid whose
// permission bits pass permOK, or that carries setuid, setgid or sticky.
func checkKeyFolder(fd int, uid uint32, permOK func(uint32) bool) error {
	var st syscall.Stat_t
	switch {
	case syscall.Fstat(fd, &st) != nil:
		return errors.New("no status")
	case st.Mode&syscall.S_IFMT != syscall.S_IFDIR:
		return errors.New("not a folder")
	case st.Uid != uid:
		return fmt.Errorf("owned by user %d, not the broker's account %d", st.Uid, uid)
	case st.Mode&0o7000 != 0 || !permOK(st.Mode&0o777):
		return fmt.Errorf("mode %#o", st.Mode&0o7777)
	}
	return nil
}
