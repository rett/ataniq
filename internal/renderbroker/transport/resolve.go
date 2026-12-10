package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"time"
)

// Names are resolved only through systemd-resolved's Varlink interface: one
// call of io.systemd.Resolve.ResolveHostname on a fresh connection to its
// socket. A Varlink message is a JSON object terminated by a NUL byte. A
// missing socket, a failed call, an error reply, an empty or malformed
// address list all fail closed: nothing is dialled.

// ResolvedSocket is systemd-resolved's Varlink socket.
const ResolvedSocket = "/run/systemd/resolve/io.systemd.Resolve"

// The address families of a ResolveHostname reply.
const (
	afInet  = 2
	afInet6 = 10
)

// maxReply bounds a Varlink reply.
const maxReply = 256 << 10

type resolveCall struct {
	Method     string        `json:"method"`
	Parameters resolveParams `json:"parameters"`
}

type resolveParams struct {
	Name string `json:"name"`
}

type resolveReply struct {
	Error      string `json:"error"`
	Parameters struct {
		Addresses []struct {
			Family  int   `json:"family"`
			Address []int `json:"address"`
		} `json:"addresses"`
	} `json:"parameters"`
}

// resolve answers the addresses resolved holds for name, through the Varlink
// socket at path.
func resolve(ctx context.Context, path, name string) ([]netip.Addr, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrResolver, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	}
	call, err := json.Marshal(resolveCall{Method: "io.systemd.Resolve.ResolveHostname",
		Parameters: resolveParams{Name: name}})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrResolver, err)
	}
	if _, err := conn.Write(append(call, 0)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrResolver, err)
	}
	msg, err := readMessage(bufio.NewReader(conn))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrResolver, err)
	}
	return parseReply(msg)
}

// readMessage reads one NUL-terminated Varlink message, without the NUL.
func readMessage(r *bufio.Reader) ([]byte, error) {
	var msg []byte
	for {
		chunk, err := r.ReadSlice(0)
		msg = append(msg, chunk...)
		if len(msg) > maxReply {
			return nil, fmt.Errorf("reply longer than %d bytes", maxReply)
		}
		switch err {
		case nil:
			return msg[:len(msg)-1], nil
		case bufio.ErrBufferFull:
			continue
		default:
			return nil, err
		}
	}
}

// parseReply answers the addresses of a ResolveHostname reply.
func parseReply(msg []byte) ([]netip.Addr, error) {
	var reply resolveReply
	dec := json.NewDecoder(bytes.NewReader(msg))
	if err := dec.Decode(&reply); err != nil || dec.More() {
		return nil, fmt.Errorf("%w: malformed reply", ErrResolver)
	}
	if reply.Error != "" {
		return nil, fmt.Errorf("%w: %s", ErrResolver, reply.Error)
	}
	if len(reply.Parameters.Addresses) == 0 {
		return nil, fmt.Errorf("%w: no address", ErrResolver)
	}
	out := make([]netip.Addr, 0, len(reply.Parameters.Addresses))
	for _, a := range reply.Parameters.Addresses {
		want := map[int]int{afInet: 4, afInet6: 16}[a.Family]
		if want == 0 || len(a.Address) != want {
			return nil, fmt.Errorf("%w: malformed address", ErrResolver)
		}
		raw := make([]byte, want)
		for i, b := range a.Address {
			if b < 0 || b > 255 {
				return nil, fmt.Errorf("%w: malformed address", ErrResolver)
			}
			raw[i] = byte(b)
		}
		addr, _ := netip.AddrFromSlice(raw)
		out = append(out, addr)
	}
	return out, nil
}
