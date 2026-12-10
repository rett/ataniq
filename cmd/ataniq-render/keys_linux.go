package main

import (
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
	key, err := keyFrom(ctx, s.stdin, s.stderr, label)
	defer clear(key)
	if err != nil {
		logf("%v", err)
		return 1
	}
	if !validKey(key) {
		logf("refused: the key is not 1 to %d visible ASCII characters; nothing was sent", credstore.MaxKeyBytes)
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

// keyFrom reads one line from in, the key. When in is a terminal, it prints
// a prompt to prompt, turns the terminal's echo off for the read and turns it
// back on after it, whatever ends the read; an interruption (ctx) ends it at
// once. The echo counts as off only once the terminal's settings, read back
// after they were set, say so: a terminal that took the change without
// applying it is put back as it was and nothing is read. A file whose
// terminal settings cannot be read is read only when it is clearly not a
// terminal (notTerminal); otherwise nothing is read, since the key would be
// read with the echo on. A line ends at a newline (dropped, with
// a carriage return before it) or at the end of the input; one longer than
// the longest key is refused, without its bytes.
func keyFrom(ctx context.Context, in io.Reader, prompt io.Writer, label string) ([]byte, error) {
	if f, ok := in.(*os.File); ok {
		fd := int(f.Fd())
		saved, err := getTermios(fd)
		if err != nil && !notTerminal(fd, err) {
			return nil, fmt.Errorf("refused: standard input may be a terminal whose echo cannot be turned off (%v); nothing was read", err)
		}
		if err == nil {
			quiet := saved
			quiet.Lflag &^= syscall.ECHO | syscall.ECHOE | syscall.ECHOK | syscall.ECHONL
			if err := putTermios(fd, &quiet); err != nil {
				return nil, fmt.Errorf("the terminal's echo could not be turned off: %v; nothing was read", err)
			}
			defer putTermios(fd, &saved)
			if set, err := getTermios(fd); err != nil || set.Lflag&syscall.ECHO != 0 {
				return nil, errors.New("refused: the terminal's echo is still on after it was turned off; nothing was read")
			}
			defer fmt.Fprintln(prompt)
			fmt.Fprintf(prompt, "the provider key for %s (not shown): ", label)
		}
	}
	type line struct {
		key []byte
		err error
	}
	done := make(chan line, 1)
	go func() {
		key, err := readLine(in, credstore.MaxKeyBytes)
		done <- line{key, err}
	}()
	select {
	case l := <-done:
		return l.key, l.err
	case <-ctx.Done():
		go func() { clear((<-done).key) }()
		return nil, errors.New("interrupted: nothing was sent")
	}
}

// readLine reads in a byte at a time up to a newline or the end of the
// input, and at most max+2 bytes, so that it never reads past the line. It
// drops the newline and a carriage return before it.
func readLine(in io.Reader, max int) ([]byte, error) {
	buf := make([]byte, 0, max+2)
	var b [1]byte
	for {
		n, err := in.Read(b[:])
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			if len(buf) == cap(buf) {
				clear(buf)
				b[0] = 0
				return nil, fmt.Errorf("refused: the key is longer than %d characters; nothing was sent", max)
			}
			buf = append(buf, b[0])
			continue
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			clear(buf)
			b[0] = 0
			return nil, fmt.Errorf("the key could not be read from standard input: %v", err)
		}
	}
	b[0] = 0
	if n := len(buf); n > 0 && buf[n-1] == '\r' {
		buf[n-1] = 0
		buf = buf[:n-1]
	}
	if len(buf) == 0 {
		return nil, errors.New("refused: no key on standard input; nothing was sent")
	}
	return buf, nil
}

// getTermios reads the terminal settings keyFrom judges, and putTermios
// sets them; a test replaces either.
var (
	getTermios = termios
	putTermios = setTermios
)

// notTerminal tells whether fd, whose terminal settings could not be read
// (err), is clearly not a terminal: the query failed with ENOTTY, the
// kernel's answer for a file that is no terminal, and fd is a regular file, a
// pipe or a socket, which no terminal is. Any other failure, or a character
// device, may be a terminal.
func notTerminal(fd int, err error) bool {
	if !errors.Is(err, syscall.ENOTTY) {
		return false
	}
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) != nil {
		return false
	}
	switch st.Mode & syscall.S_IFMT {
	case syscall.S_IFREG, syscall.S_IFIFO, syscall.S_IFSOCK:
		return true
	}
	return false
}

// termios reads fd's terminal settings; it fails when fd is not a terminal.
func termios(fd int) (syscall.Termios, error) {
	var t syscall.Termios
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TCGETS, uintptr(unsafe.Pointer(&t))); errno != 0 {
		return t, errno
	}
	return t, nil
}

// setTermios sets fd's terminal settings at once.
func setTermios(fd int, t *syscall.Termios) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), syscall.TCSETS, uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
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
