// Package sandboxforward is the way out of a sandbox that has no network
// device: inside it, a forwarder listens on a loopback port and carries each
// connection to one Unix socket, and runs the command that uses it as its
// child.
//
// The forwarder has one address, 127.0.0.1, and one target, the socket path.
// It reads nothing into what passes, logs nothing and holds no secret. It is
// no boundary: whatever in the sandbox reaches the port can also open the
// socket itself, so the peer of the socket decides what may pass.
package sandboxforward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"sync"
	"time"
)

const (
	// MaxConns is how many connections are carried at once. One more is
	// closed at once. It is more than the 64 tunnels and the 20 questions to the
	// user that the peer takes, so that questions, which can wait for hours, keep
	// no tunnel out.
	MaxConns = 96
	// DialTime bounds the dial of the socket.
	DialTime = 10 * time.Second
)

// Forwarder carries the connections of one loopback listener to one socket.
type Forwarder struct {
	ln     *net.TCPListener
	path   string
	ctx    context.Context
	cancel context.CancelFunc
	slots  chan struct{}
	mu     sync.Mutex // orders carried.Add before the Wait of Close
	// carried counts the connections being carried.
	carried sync.WaitGroup
}

// Listen listens on 127.0.0.1 at port, or at a free port when port is 0, for
// connections to carry to the socket at path. The path must be absolute. The
// socket need not exist yet: it is opened anew for each connection.
func Listen(port int, path string) (*Forwarder, error) {
	// A name that starts with @ would be an abstract socket, not a file.
	if !filepath.IsAbs(path) {
		return nil, errors.New("sandboxforward: the socket path is not absolute")
	}
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("sandboxforward: no port %d", port)
	}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return nil, fmt.Errorf("sandboxforward: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Forwarder{ln: ln, path: path, ctx: ctx, cancel: cancel, slots: make(chan struct{}, MaxConns)}, nil
}

// Addr is the address listened on.
func (f *Forwarder) Addr() net.Addr { return f.ln.Addr() }

// Serve accepts and carries connections until Close.
func (f *Forwarder) Serve() {
	var pause time.Duration
	for {
		client, err := f.ln.AcceptTCP()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			// A shortage of descriptors or memory passes; keep listening.
			pause = min(max(2*pause, 5*time.Millisecond), time.Second)
			select {
			case <-f.ctx.Done():
				return
			case <-time.After(pause):
			}
			continue
		}
		pause = 0
		select {
		case f.slots <- struct{}{}:
		default:
			client.Close()
			continue
		}
		f.mu.Lock()
		if f.ctx.Err() != nil {
			f.mu.Unlock()
			client.Close()
			return
		}
		f.carried.Add(1)
		f.mu.Unlock()
		go f.carry(client)
	}
}

// Close stops listening, cuts every connection and waits until they ended.
func (f *Forwarder) Close() error {
	f.mu.Lock()
	f.cancel()
	f.mu.Unlock()
	err := f.ln.Close()
	f.carried.Wait()
	return err
}

// carry copies both ways between client and a new connection to the socket
// until both directions ended. The end of one direction is passed on as a
// half-close. A failure of the client cuts both. A failure of the socket ends
// only its direction, so that what the socket sent before still arrives.
func (f *Forwarder) carry(client *net.TCPConn) {
	defer f.carried.Done()
	defer func() { <-f.slots }()
	defer client.Close()
	dialer := net.Dialer{Timeout: DialTime}
	conn, err := dialer.DialContext(f.ctx, "unix", f.path)
	if err != nil {
		return
	}
	socket := conn.(*net.UnixConn)
	defer socket.Close()
	cut := func() {
		client.Close()
		socket.Close()
	}
	defer context.AfterFunc(f.ctx, cut)()

	sent := make(chan struct{})
	go func() {
		defer close(sent)
		readErr, writeErr := pump(socket, client)
		switch {
		case readErr != nil:
			cut()
		case writeErr != nil:
			// Closing a TCP connection with unread input resets it, and the
			// reset can destroy a reply the client has not read yet.
			if _, err := io.Copy(io.Discard, client); err != nil {
				cut()
			}
		default:
			socket.CloseWrite()
		}
	}()
	if _, writeErr := pump(client, socket); writeErr != nil {
		cut()
	} else {
		client.CloseWrite()
	}
	<-sent
}

// pump copies src to dst until src ends or either fails, and answers which
// failed. Both errors are nil at the end of src.
func pump(dst io.Writer, src io.Reader) (readErr, writeErr error) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return nil, werr
			}
		}
		if err == io.EOF {
			return nil, nil
		}
		if err != nil {
			return err, nil
		}
	}
}
