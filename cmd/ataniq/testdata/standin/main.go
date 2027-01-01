// Command standin stands for the client in the end-to-end test of ataniq. It
// runs on the agent's terminal and tells the test what the sandbox looks like
// from inside.
//
// It takes lines of the form "TOKEN VERB ARGUMENT..." and answers each in one
// line, "=TOKEN RESULT". When it starts it adds a line to the file "started" in
// its folder, so that the test knows of every process that ever ran.
//
// With the command line of a job it takes one question from the file of the job
// instead, and ends with the answer.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// limit bounds each question to the network.
const limit = 15 * time.Second

func main() {
	var random [4]byte
	rand.Read(random[:]) // which never fails
	id := hex.EncodeToString(random[:])
	if err := add("started", id); err != nil {
		fmt.Println("the stand-in cannot write in its folder:", reason(err))
	}
	if len(os.Args) > 1 && os.Args[1] == "-p" {
		os.Exit(job(id, os.Args[1:]))
	}
	fmt.Printf("stand-in %s is ready\n", id)
	for in := bufio.NewScanner(os.Stdin); in.Scan(); {
		if f := strings.Fields(in.Text()); len(f) > 1 {
			fmt.Printf("=%s %s\n", f[0], answer(id, f[1], f[2:]))
		}
	}
}

func answer(id, verb string, args []string) string {
	switch {
	case verb == "id":
		return id
	case verb == "say":
		return strings.ToUpper(strings.Join(args, " "))
	case verb == "write" && len(args) > 1:
		return outcome("written", add(args[0], strings.Join(args[1:], " ")))
	case verb == "ask" && len(args) > 1:
		return ask(args[0], strings.Join(args[1:], " "))
	case verb == "wait" && len(args) == 0:
		time.Sleep(time.Hour) // longer than the test, which ends it
		return "nobody ended the wait"
	case verb == "trace" && len(args) > 1:
		return trace(args[0], args[1:])
	case verb == "variable" && len(args) == 1:
		return os.Getenv(args[0])
	case verb == "folder" && len(args) == 1:
		return outcome("made", os.MkdirAll(args[0], 0o700))
	case verb == "arguments" && len(args) == 0:
		return fmt.Sprintf("%q", os.Args[1:])
	case verb == "look" && len(args) == 1:
		_, err := os.Lstat(args[0])
		return outcome("it is there", err)
	case verb == "connect" && len(args) == 2:
		conn, err := net.DialTimeout(args[0], args[1], limit)
		if err == nil {
			conn.Close()
		}
		return outcome("connected", err)
	case verb == "lookup" && len(args) == 1:
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		found, err := net.DefaultResolver.LookupHost(ctx, args[0])
		return outcome("found "+strings.Join(found, " "), err)
	case verb == "vsock" && len(args) == 0:
		fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err == nil {
			unix.Close(fd)
		}
		return outcome("the socket opened", err)
	case verb == "key" && len(args) == 1:
		id, err := strconv.Atoi(args[0])
		if err != nil {
			return "not a question"
		}
		_, err = unix.KeyctlBuffer(unix.KEYCTL_READ, id, make([]byte, 64), 0)
		return outcome("read", err)
	case verb == "keylink" && len(args) == 1:
		ring, err := strconv.Atoi(args[0])
		if err != nil {
			return "not a question"
		}
		_, err = unix.KeyctlInt(unix.KEYCTL_LINK, ring, unix.KEY_SPEC_SESSION_KEYRING, 0, 0)
		return outcome("linked", err)
	case verb == "tunnel" && len(args) == 1:
		return tunnel(args[0])
	}
	return "not a question"
}

// tunnel asks the proxy of the environment for a tunnel to target and shakes
// hands there. It sends no request through it.
func tunnel(target string) string {
	proxy, err := url.Parse(os.Getenv("HTTPS_PROXY"))
	if err != nil || proxy.Host == "" {
		return "failed: HTTPS_PROXY names no proxy"
	}
	conn, err := net.DialTimeout("tcp", proxy.Host, limit)
	if err != nil {
		return outcome("", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(limit))
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	head, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	// Which of the two it is depends on how much of the request the other end read.
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
		return "the connection was closed without an answer"
	}
	if err != nil {
		return outcome("", err)
	}
	if head.StatusCode != http.StatusOK {
		return fmt.Sprintf("the proxy refused with %d", head.StatusCode)
	}
	host, _, err := net.SplitHostPort(target)
	if err != nil {
		return outcome("", err)
	}
	return outcome("tunnel and TLS handshake done", tls.Client(conn, &tls.Config{ServerName: host}).Handshake())
}

func outcome(good string, err error) string {
	if err != nil {
		return "failed: " + reason(err)
	}
	return good
}

// reason is the kernel's own word where there is one: the whole error can be too
// long for a line of the terminal.
func reason(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return err.Error()
}

// add adds a line to a file in the working folder.
func add(file, line string) error {
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, line)
	return errors.Join(err, f.Close())
}
