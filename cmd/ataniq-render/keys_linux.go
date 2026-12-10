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
	"time"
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
// read with the echo on. When it turns the echo back on, it changes only
// the echo bits it turned off, on the settings as they are then
// (restoreEcho). A line ends at a newline (dropped, with a carriage return
// before it) or at the end of the input; one longer than the longest key is
// refused, without its bytes.
//
// The key is read on the calling goroutine, so no byte is read after keyFrom
// returns and the echo is turned back on only once the reads have stopped. A
// file is read through fileReader, which waits for input in slices and sees
// an interruption between them. Streams use a private non-blocking description.
// Other readers (tests) see the interruption between bytes.
func keyFrom(ctx context.Context, in io.Reader, prompt io.Writer, label string) ([]byte, error) {
	f, ok := in.(*os.File)
	if !ok {
		return readLine(ctxReader{ctx, in}, credstore.MaxKeyBytes)
	}
	// File.Fd can switch a pollable file back to blocking mode. Control
	// borrows its descriptor without changing the flags and pins its lifetime.
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, err
	}
	var key []byte
	var readErr error
	if err := raw.Control(func(fd uintptr) {
		key, readErr = keyFromFD(ctx, int(fd), prompt, label)
	}); err != nil {
		return nil, err
	}
	return key, readErr
}

func keyFromFD(ctx context.Context, source int, prompt io.Writer, label string) (key []byte, err error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(source, &st); err != nil {
		return nil, err
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFREG {
		// Read on the caller's description so each read advances its
		// shared position, including when another reader takes a byte.
		return readLine(fileReader{ctx, source}, credstore.MaxKeyBytes)
	}
	fd, err := privateInput(source)
	if err != nil {
		return nil, fmt.Errorf("refused: could not open private non-blocking standard input (%v); nothing was read", err)
	}
	defer syscall.Close(fd)
	saved, err := getTermios(fd)
	if err != nil && !notTerminal(fd, err) {
		return nil, fmt.Errorf("refused: standard input may be a terminal whose echo cannot be turned off (%v); nothing was read", err)
	}
	if err == nil {
		// Closing this private description drops the lock after restoreEcho.
		if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, errors.New("refused: terminal is locked by another reader")
			}
			return nil, fmt.Errorf("refused: could not lock terminal: %w", err)
		}
		// Only the settings observed under the lock are ours to restore.
		saved, err = getTermios(fd)
		if err != nil {
			return nil, fmt.Errorf("refused: could not read terminal settings: %w", err)
		}
		if saved.Lflag&syscall.ECHO == 0 {
			return nil, errors.New("refused: terminal echo is already off")
		}
		quiet := saved
		quiet.Lflag &^= echoBits
		if err := putTermios(fd, &quiet); err != nil {
			return nil, fmt.Errorf("the terminal's echo could not be turned off: %v; nothing was read", err)
		}
		defer func() {
			if restoreErr := restoreEcho(fd, saved); restoreErr != nil {
				clear(key)
				key = nil
				err = errors.Join(err, fmt.Errorf("could not restore terminal echo: %w", restoreErr))
			}
		}()
		if set, err := getTermios(fd); err != nil || set.Lflag&(syscall.ECHO|syscall.ECHONL) != 0 {
			return nil, errors.New("refused: the terminal's echo is still on after it was turned off; nothing was read")
		}
		defer fmt.Fprintln(prompt)
		fmt.Fprintf(prompt, "the provider key for %s (not shown): ", label)
	}
	return readLine(fileReader{ctx, fd}, credstore.MaxKeyBytes)
}

// echoBits are the local modes key entry clears for the read: the echo of
// what is typed, of erase and kill, and of the newline.
const echoBits = syscall.ECHO | syscall.ECHOE | syscall.ECHOK | syscall.ECHONL

// restoreEcho turns back on the echo bits key entry cleared, the echoBits
// that were set in saved, on the terminal's settings as they are now, so a
// change another program made to them while the key was read stays. When
// interrupted, retry the query before falling back to the entry settings.
func restoreEcho(fd int, saved syscall.Termios) error {
	if saved.Lflag&echoBits == 0 {
		return nil
	}
	current, err := getTermios(fd)
	for retries := 0; retries < 2 && errors.Is(err, syscall.EINTR); retries++ {
		current, err = getTermios(fd)
	}
	if err != nil {
		current = saved
	}
	current.Lflag |= saved.Lflag & echoBits
	err = putTermios(fd, &current)
	for retries := 0; retries < 2 && errors.Is(err, syscall.EINTR); retries++ {
		err = putTermios(fd, &current)
	}
	return err
}

// errInterrupted ends a key entry an interruption stopped.
var errInterrupted = errors.New("interrupted: nothing was sent")

// ctxReader reads in as it is, answering errInterrupted once ctx is done.
type ctxReader struct {
	ctx context.Context
	in  io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, errInterrupted
	}
	return r.in.Read(p)
}

// pollSlice is how long fileReader waits for input before it looks at the
// interruption again.
const pollSlice = 50 * time.Millisecond

// fileReader reads the descriptor fd at most a byte at a time on the calling
// goroutine. It waits until fd is readable (ppoll) in slices of pollSlice and
// answers errInterrupted, reading nothing, once ctx is done: no read of it is
// left blocked when it returns. For streams, fd is non-blocking
// (privateInput), so when another reader of the same input took the byte
// ppoll reported, the read answers EAGAIN and the wait, with its look at the
// interruption, starts again.
type fileReader struct {
	ctx context.Context
	fd  int
}

func (r fileReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if r.ctx.Err() != nil {
			return 0, errInterrupted
		}
		ready, err := readable(r.fd, pollSlice)
		if err != nil {
			return 0, err
		}
		if !ready || r.ctx.Err() != nil {
			continue
		}
		n, err := syscall.Read(r.fd, p[:1])
		switch {
		case errors.Is(err, syscall.EINTR), errors.Is(err, syscall.EAGAIN):
			continue
		case err != nil:
			return 0, err
		case n == 0:
			return 0, io.EOF
		}
		return n, nil
	}
}

// privateInput reopens the same input with its own file status flags.
// Reject descriptors that did not grant read access in the first place.
func privateInput(source int) (int, error) {
	flags, err := fcntl(source, syscall.F_GETFL, 0)
	if err != nil {
		return -1, err
	}
	const oPath = 0x200000 // Linux O_PATH
	mode := flags & syscall.O_ACCMODE
	if flags&oPath != 0 || (mode != syscall.O_RDONLY && mode != syscall.O_RDWR) {
		return -1, syscall.EBADF
	}
	// Reopening the ptmx device allocates a different terminal.
	var number uint32
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(source), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&number)))
	switch errno {
	case 0:
		return -1, errors.New("refused: standard input is a PTY master")
	case syscall.ENOTTY:
		// Not a PTY master.
	default:
		return -1, fmt.Errorf("could not check for a PTY master: %w", errno)
	}
	return syscall.Open(fmt.Sprintf("/proc/self/fd/%d", source),
		syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC|syscall.O_NOCTTY, 0)
}

// fcntl is fcntl(2) with an integer argument.
func fcntl(fd, cmd, arg int) (int, error) {
	r, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), uintptr(cmd), uintptr(arg))
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}

// pollIn is poll(2)'s POLLIN.
const pollIn = 0x1

// readable waits up to d for fd to be readable, or to report the end of its
// input or an error, which a read then answers; an interrupted wait is not
// ready.
func readable(fd int, d time.Duration) (bool, error) {
	p := struct {
		fd      int32
		events  int16
		revents int16
	}{fd: int32(fd), events: pollIn}
	ts := syscall.NsecToTimespec(int64(d))
	n, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&p)), 1, uintptr(unsafe.Pointer(&ts)), 0, 0, 0)
	switch errno {
	case 0:
		return n > 0, nil
	case syscall.EINTR:
		return false, nil
	}
	return false, errno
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
			if errors.Is(err, errInterrupted) {
				return nil, errInterrupted
			}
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
