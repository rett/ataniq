package egressproxy

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

const (
	sockDiagByFamily = 20 // SOCK_DIAG_BY_FAMILY, which syscall does not name
	tcpEstablished   = 1  // TCP_ESTABLISHED

	callerIdentity = 36 // the ports and addresses of an inet_diag_sockid
	callerMessage  = 72 // the size of an inet_diag_msg

	// callerTime bounds the wait for the kernel's answer.
	callerTime = time.Second
)

// kernelCaller answers the number of the account that owns the client's end
// of the accepted connection c. It asks the kernel, through a sock_diag
// netlink socket of its own, for the one TCP socket whose source is c's
// client and whose destination is c's proxy end. Both ends must be IPv4
// loopback addresses: only then is the client's end a socket of this host.
//
// Only an established socket has a caller. For a socket that its process
// closed or that waits out its time the kernel can report the number 0,
// which then names no account, and where the client's socket is gone its
// lookup can answer a socket of another account that listens on the
// client's port.
//
// Two live clients are refused as well: one that reached the proxy through
// an IPv6 socket, over the IPv4-mapped form of the address, and one that
// bound its socket to a device, which the lookup does not find. So a client
// on this host can choose to have no account, and whoever sets a limit by
// account must give a connection without one no place.
//
// The number is read once, when the connection was accepted. It is of the
// account that opened the socket; that account can pass the descriptor on to
// another. The kernel writes it as the reader's user namespace sees it, so
// the proxy must see the host's account numbers: its unit must not run in a
// user namespace of its own, where all foreign accounts look like one.
func kernelCaller(c net.Conn) (uint32, error) {
	client, ok := loopbackEnd(c.RemoteAddr())
	proxy, ok2 := loopbackEnd(c.LocalAddr())
	if !ok || !ok2 {
		return 0, errors.New("egressproxy: the caller is not on an IPv4 loopback connection")
	}
	answer, err := askKernel(callerRequest(client, proxy))
	if err != nil {
		return 0, fmt.Errorf("egressproxy: the caller lookup failed: %w", err)
	}
	return parseCaller(answer, client, proxy)
}

// loopbackEnd is a as an IPv4 loopback address with a port.
func loopbackEnd(a net.Addr) (netip.AddrPort, bool) {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return netip.AddrPort{}, false
	}
	ap := tcp.AddrPort()
	addr := ap.Addr().Unmap()
	if !addr.Is4() || !addr.IsLoopback() || ap.Port() == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(addr, ap.Port()), true
}

// askKernel sends one sock_diag request and answers the one datagram the
// kernel sends back, within callerTime.
func askKernel(request []byte) ([]byte, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, syscall.NETLINK_INET_DIAG)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	deadline := time.Now().Add(callerTime)
	for {
		err = syscall.Sendto(fd, request, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK})
		if err == nil {
			break
		}
		if err != syscall.EINTR || !time.Now().Before(deadline) {
			return nil, err
		}
	}
	answer := make([]byte, 4096)
	for {
		// A receive timeout of 0 would wait without end.
		left := max(time.Until(deadline), time.Millisecond)
		timeout := syscall.NsecToTimeval(left.Nanoseconds())
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &timeout); err != nil {
			return nil, err
		}
		n, from, err := syscall.Recvfrom(fd, answer, 0)
		// The receive timeout switches the automatic restart off.
		if err == syscall.EINTR && time.Now().Before(deadline) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if sender, ok := from.(*syscall.SockaddrNetlink); !ok || sender.Pid != 0 {
			return nil, errors.New("the answer is not from the kernel")
		}
		return answer[:n], nil
	}
}

// callerRequest is the sock_diag request for the client's socket of the
// connection from client to proxy: an nlmsghdr and an inet_diag_req_v2.
func callerRequest(client, proxy netip.AddrPort) []byte {
	const size = syscall.NLMSG_HDRLEN + 56
	b := make([]byte, 0, size)
	b = binary.NativeEndian.AppendUint32(b, size)
	b = binary.NativeEndian.AppendUint16(b, sockDiagByFamily)
	b = binary.NativeEndian.AppendUint16(b, syscall.NLM_F_REQUEST) // one socket, no dump
	b = binary.NativeEndian.AppendUint32(b, 1)                     // sequence
	b = binary.NativeEndian.AppendUint32(b, 0)                     // port

	b = append(b, syscall.AF_INET, syscall.IPPROTO_TCP, 0, 0)
	b = binary.NativeEndian.AppendUint32(b, ^uint32(0)) // every state
	b = appendIdentity(b, client, proxy)
	b = binary.NativeEndian.AppendUint32(b, 0)             // finds a socket bound to no device
	return binary.NativeEndian.AppendUint64(b, ^uint64(0)) // no cookies
}

// appendIdentity appends the ports and addresses of an inet_diag_sockid for
// the client's socket: its source is the client, its destination the proxy.
func appendIdentity(b []byte, client, proxy netip.AddrPort) []byte {
	b = binary.BigEndian.AppendUint16(b, client.Port())
	b = binary.BigEndian.AppendUint16(b, proxy.Port())
	for _, end := range []netip.AddrPort{client, proxy} {
		b = append(b, end.Addr().AsSlice()...)
		b = append(b, make([]byte, 12)...)
	}
	return b
}

// parseCaller is the account number in the kernel's answer to callerRequest,
// if the answer is the established socket from client to proxy. Its errors
// hold no byte of the answer but the errno.
func parseCaller(answer []byte, client, proxy netip.AddrPort) (uint32, error) {
	messages, err := syscall.ParseNetlinkMessage(answer)
	if err != nil || len(messages) != 1 || messages[0].Header.Seq != 1 {
		return 0, errors.New("egressproxy: the caller lookup got no single answer to its request")
	}
	body := messages[0].Data
	switch messages[0].Header.Type {
	case syscall.NLMSG_ERROR:
		if len(body) < 4 {
			return 0, errors.New("egressproxy: the caller lookup got a cut error")
		}
		errno := syscall.Errno(-int32(binary.NativeEndian.Uint32(body)))
		if errno == syscall.ENOENT {
			return 0, fmt.Errorf("egressproxy: the caller is unknown: the kernel knows no such socket, or it has no tcp_diag and could not load it: %w", errno)
		}
		return 0, fmt.Errorf("egressproxy: the caller lookup got an error: %w", errno)
	case sockDiagByFamily:
	default:
		return 0, errors.New("egressproxy: the caller lookup got a message of another type")
	}
	if len(body) < callerMessage {
		return 0, errors.New("egressproxy: the caller lookup got a cut answer")
	}
	if body[0] != syscall.AF_INET || !bytes.Equal(body[4:4+callerIdentity], appendIdentity(nil, client, proxy)) {
		return 0, errors.New("egressproxy: the caller lookup got another socket")
	}
	if body[1] != tcpEstablished {
		return 0, errors.New("egressproxy: the caller's socket is not established")
	}
	return binary.NativeEndian.Uint32(body[64:]), nil
}
