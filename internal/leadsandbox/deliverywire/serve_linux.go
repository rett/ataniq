package deliverywire

import (
	"bytes"
	"context"
	"encoding/json"
	"os"

	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/evidencelink"
)

// MarshalBootstrap consumes the workload key from NewRequest for transfer
// with the same trusted context over the private evidence link. Clear the
// returned bytes after the attempt, including on child start failure.
func MarshalBootstrap(expected Context, key Key) ([]byte, error) {
	k, err := key.Take()
	if err != nil {
		return nil, err
	}
	defer clear(k[:])
	if !expected.valid() {
		return nil, ErrRefused
	}
	return append(expected.canonical(), k[:]...), nil
}

// ServeDelivery takes ownership of the inherited peer in the trusted probe,
// in the final workload namespace with workload credentials, before any exec.
// Supply the same stable, original LF-terminated bytes written to the holder.
// The private pair is the trust boundary for provisioning the measurement key.
// A failure (including cancellation) permits no retry or release.
func ServeDelivery(ctx context.Context, peer *os.File, probeLine []byte) error {
	return serve(ctx, peer, probeLine, delivery.Verify)
}

func serve(ctx context.Context, peer *os.File, probeLine []byte, verify measure) error {
	return evidencelink.Serve(ctx, peer, func(ctx context.Context, bootstrap, request []byte) (evidencelink.Response, error) {
		w, err := importWorkload(bootstrap)
		if err != nil {
			return evidencelink.Response{}, err
		}
		if err := ctx.Err(); err != nil {
			return evidencelink.Response{}, err
		}
		reply, err := w.respond(request, probeLine, verify)
		if err != nil {
			return evidencelink.Response{}, err
		}
		return evidencelink.Response{Reply: reply, ProbeLine: probeLine}, nil
	})
}

// The bootstrap is canonical Context JSON followed by the 32-byte key.
// Neither value is taken from the request authenticated by Respond.
func importWorkload(bootstrap []byte) (Workload, error) {
	defer clear(bootstrap)
	var expected Context
	n := len(bootstrap) - len(secret{}.raw)
	if n <= 0 || json.Unmarshal(bootstrap[:n], &expected) != nil {
		return Workload{}, ErrRefused
	}
	if !bytes.Equal(expected.canonical(), bootstrap[:n]) {
		return Workload{}, ErrRefused
	}
	key, err := ImportKey(bootstrap[n:])
	if err != nil {
		return Workload{}, err
	}
	return NewWorkload(expected, key)
}
