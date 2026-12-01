package hookport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

// invalidateWait bounds how long Invalidate waits for a running Serve to
// return: a little above one exchange, which the port's context hook cuts
// short in any case.
const invalidateWait = exchange + 500*time.Millisecond

// SelfGroup is the control group of the holder's own leader task (L4), read
// through p (nil: the kernel) as Cgroup(os.Getpid(), "<pid>"). It refuses /
// and a group whose last element is not a service unit: a slice, a session
// scope or the user's tree would admit far more than the holder's unit.
func SelfGroup(p PeerReader) (string, error) {
	if p == nil {
		p = KernelPeers{}
	}
	pid := os.Getpid()
	b, err := p.Cgroup(pid, strconv.Itoa(pid))
	if err != nil {
		return "", fmt.Errorf("hookport: the holder's own control group cannot be read: %w", err)
	}
	group, err := ControlGroup(b)
	if err != nil {
		return "", errors.New("hookport: the holder's own control group record is not one unified-hierarchy path")
	}
	leaf := path.Base(group)
	if group == "/" || !strings.HasSuffix(leaf, ".service") || leaf == ".service" {
		return "", errors.New("hookport: the holder is not in a service unit of its own")
	}
	return group, nil
}

// Attempt is one start attempt's scratch port: the listener in its folder,
// the port and the folder's descriptor. It is opened by OpenScratch, served at
// most once and ended by Invalidate. Its methods are those of the start
// sequence's hook port (sandboxstart.HookPort) and Serve.
type Attempt struct {
	folder string
	group  string
	dir    int // the folder's descriptor, until Invalidate
	id     entry
	l      net.Listener
	port   *Port

	mu          sync.Mutex
	served      bool
	invalidated bool
	cancel      context.CancelFunc
	done        chan struct{}
}

// OpenScratch opens the scratch port of one attempt in folder (see Listen) for
// cfg, which must use the scratch rule with the holder's own group as its
// reference: cfg.Managed is refused, and a cfg.Group that is not exactly
// SelfGroup(cfg.Peers) (a parent, a sibling, a child, /) is refused before
// anything is bound. On a refusal of New the listener is closed and its socket
// unlinked. OpenScratch makes sockets, so it must be called before
// InstallFilter.
func OpenScratch(folder string, cfg Config) (*Attempt, error) {
	if cfg.Managed != nil {
		return nil, errors.New("hookport: a scratch port does not take a managed workload")
	}
	self, err := SelfGroup(cfg.Peers)
	if err != nil {
		return nil, err
	}
	if cfg.Group != self {
		return nil, errors.New("hookport: the scratch reference is not the holder's own control group")
	}
	d, err := openIntent(folder)
	if err != nil {
		return nil, err
	}
	l, id, err := listenIn(d)
	if err != nil {
		unix.Close(d)
		return nil, err
	}
	p, err := New(cfg)
	if err != nil {
		_ = l.Close()
		if rerr := removeOwn(d, "port", id); rerr != nil {
			err = errors.Join(err, rerr)
		}
		unix.Close(d)
		return nil, err
	}
	return &Attempt{folder: folder, group: self, dir: d, id: id, l: l, port: p}, nil
}

// Folder is the folder the port's socket lies in, as given to OpenScratch.
func (a *Attempt) Folder() string { return a.folder }

// Group is the control group the port admits peers in and below.
func (a *Attempt) Group() string { return a.group }

// Snapshot is the port's snapshot.
func (a *Attempt) Snapshot() Snapshot { return a.port.Snapshot() }

// Serve serves the port until ctx ends, Invalidate is called or Accept fails
// (see Port.Serve). It runs at most once and is refused after Invalidate; a
// zero Filtered is refused with nothing accepted.
func (a *Attempt) Serve(ctx context.Context, filter Filtered) error {
	if filter == (Filtered{}) {
		return errors.New("hookport: holder filter required")
	}
	a.mu.Lock()
	switch {
	case a.invalidated:
		a.mu.Unlock()
		return errors.New("hookport: the port was invalidated")
	case a.served:
		a.mu.Unlock()
		return errors.New("hookport: the port is already served")
	}
	a.served = true
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	a.cancel, a.done = cancel, done
	a.mu.Unlock()
	defer close(done)
	defer cancel()
	return a.port.Serve(ctx, a.l, filter)
}

// Invalidate ends the attempt's port: it ends serving (the port's context hook
// closes the listener and any open connection), waits at most invalidateWait
// for a running Serve to return, closes the listener and unlinks port only
// while the entry is still the one Listen proved. An entry that is no longer
// the holder's is left and named in the error. A second call does nothing and
// returns nil.
func (a *Attempt) Invalidate() error {
	a.mu.Lock()
	if a.invalidated {
		a.mu.Unlock()
		return nil
	}
	a.invalidated = true
	cancel, done := a.cancel, a.done
	a.mu.Unlock()
	var errs []error
	if cancel != nil {
		cancel()
		t := time.NewTimer(invalidateWait)
		select {
		case <-done:
		case <-t.C:
			errs = append(errs, fmt.Errorf("hookport: serving did not end within %s", invalidateWait))
		}
		t.Stop()
	}
	// Serve closed it when it ran; before Serve this is the only close.
	_ = a.l.Close()
	if err := removeOwn(a.dir, "port", a.id); err != nil {
		errs = append(errs, err)
	}
	unix.Close(a.dir)
	a.dir = -1
	return errors.Join(errs...)
}
