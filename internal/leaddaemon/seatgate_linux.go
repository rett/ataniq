//go:build linux && ataniq_ownerchannel

package leaddaemon

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"

	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerchannel"
	"ataniq/internal/genesis/thread"
	"ataniq/internal/seatgate"
)

// This file is the seat gate of the daemon: the TCP listener on which the seat
// app of the authority host reaches the owner channel's service, through
// package seatgate (pinned-key TLS and strict frames) and the handler of
// package gatehost. The generic listener, with the address, origin and pin
// readers, is in seatgate_listen_linux.go, built in every Linux build; this
// file is the composition over the handler of package gatehost and the owner
// channel's service, built with the ataniq_ownerchannel tag only, and the
// command opens it only when the owner asks for it (run --owner-channel
// --seat-gate ADDR). The gate serves the pairing call and the reads of the
// cards (gatehost.Caps) and, when the seat origin is configured and the
// service can decide, a login and a decision from the phone as well
// (gatehost.DecidingCaps). When the service can wait for a change of the
// pending cards (gatehost.WaitPort, as the owner channel's service does), it
// serves the capability watch too (gatehost.CapWatch), the seat's long wait
// that lets the phone's pages refresh by themselves. When the gate has a
// folder for the guided new-project interview (SeatGate.GenesisDir), it opens
// the thread store there and serves the capability genesis (gatehost.CapGenesis),
// the interview's one operation, seat.genesis. A thread store that does not
// open is logged and leaves the interview out: the gate serves the rest. When
// the gate is given a chat port (SeatGate.Chat: the command gives one to the
// phone trial, the STAND-IN sample leads of package chat/standin, and, in a
// build with the canary tag too, to a scratch daemon, its leads' replies
// through [LeadChat]), it serves the capability chat (gatehost.CapChat), the
// seat's read-only view of the leads' conversations, seat.chat; every other
// gate serves no chat.

// GenesisDirName is the name of the thread store's folder in the owner folder
// of the state folder: the guided new-project interview's threads, one file
// each (package genesis/thread).
const GenesisDirName = thread.DirName

// SeatGate is the gate of one daemon: where it listens, the key it shows, the
// seat keys it lets in and the seat origin. The pins and the origin are read
// once, when the daemon starts: a change of either file takes effect at the
// next start.
type SeatGate struct {
	// Addr is where the gate listens; see [ParseSeatGateAddr]. Required.
	Addr netip.AddrPort
	// Identity is the gate's key. Required.
	Identity seatgate.Identity
	// Pins are the fingerprints of the seat keys the gate lets in, 1 to
	// [MaxSeatPins] of them, each valid. Required.
	Pins []string
	// Origin is the seat origin in its canonical form (see
	// [CanonicalSeatOrigin]), read once when the daemon started, or "" when
	// none is configured. Only with an origin, and a service that can
	// decide, does the gate serve a login and a decision from the phone.
	Origin string
	// NoOrigin says, for the start line, why there is no origin: the file
	// is missing, refused, or holds no canonical origin. It holds nothing
	// of the file.
	NoOrigin string
	// GenesisDir is the folder of the thread store of the guided new-project
	// interview, or "" for a gate that serves none. The gate opens the store
	// there when it starts (making the folder, mode 0700, if it is not there;
	// package genesis/thread refuses a link, a folder that is not the daemon
	// user's and one open to writing) and closes it when it stops, after the
	// requests in flight ended. A store that cannot be opened is logged, in
	// one line of fixed words with the store's reason word, and the gate
	// starts without it: it does not serve genesis (the phone then shows no
	// "New project"), and nothing in the folder is read or written. The rest
	// of the gate, and the daemon, are not stopped for it.
	GenesisDir string
	// Chat is the chat port of the gate, or nil for a gate that serves no
	// chat. With one the gate serves the capability chat, last in its hello,
	// and seat.chat, the seat's read-only view of the leads' conversations,
	// with or without an origin: a read decides nothing. The command gives
	// one to the phone trial (run --owner-channel --trial), the STAND-IN
	// sample leads of package chat/standin, and, in a build with both tags,
	// to a scratch daemon (run --scratch CONFIG --owner-channel), the
	// read-only view of its leads' replies ([LeadChat], which the scratch
	// mode binds); the two exclude each other, and every other daemon serves
	// no chat.
	Chat gatehost.ChatPort
	// ChatNote, when set and the gate serves chat, is a line the gate writes
	// after its start line, to say what the chat port is (the trial's says it
	// serves samples, a scratch daemon's that it serves the leads' replies).
	ChatNote string
	// Log receives the gate's lines: the one start line, the handler's
	// refusals and a stop that did not go as asked; nil discards them. No
	// line holds a pin.
	Log func(format string, a ...any)
	// Listen opens the listener; nil means net.Listen.
	Listen func(network, address string) (net.Listener, error)
}

func (g *SeatGate) logf(format string, a ...any) {
	if g.Log != nil {
		g.Log(format, a...)
	}
}

// Start opens the gate's listener and serves the gate on it with svc until
// the returned stop is called. It refuses a gate without a valid identity,
// with no pin, more than [MaxSeatPins] or one that is not a fingerprint, an
// origin that is not canonical, and an address that cannot be listened on.
//
// The gate serves the capabilities pair and read. It serves login and decide
// as well only when it has an origin and svc can decide from the phone (it
// is a gatehost.SeatPort, as the owner channel's service is), and watch when
// svc can wait (a gatehost.WaitPort, as the owner channel's service is), with
// or without an origin: a wait decides nothing. It serves genesis, the guided
// new-project interview, when the gate has a GenesisDir whose thread store
// opens, with or without an origin: an answer decides nothing either. A store
// that does not open is not an error of the start: the gate logs it and
// serves the rest without genesis. It serves chat when it was given a chat
// port (SeatGate.Chat), with or without an origin: a read decides nothing. The
// calls of login and decide are bound to the gate's own key fingerprint and
// checked against the origin and its host, the relying party id. It writes one line once the
// gate listens, which names the address, the gate's key fingerprint, the
// origin when it serves login and decide, and what it serves (the
// capabilities of the handler's hello, in its order: watch, genesis and chat
// among them when it serves them), with why it serves no login and decide only
// when it does not; never a pin. With chat and a ChatNote it writes the note
// as a second line.
//
// Stop stops accepting, lets the requests in flight finish for the server's
// shutdown grace, closes every connection and returns once the server has
// ended, or after a bound when it does not end (it is logged); it may be
// called more than once. A listener that fails while the daemon runs ends the
// gate and is logged; the daemon goes on without it.
func (g *SeatGate) Start(svc gatehost.Port) (stop func(), err error) {
	l := SeatGateListener{Addr: g.Addr, Identity: g.Identity, Pins: g.Pins, Log: g.Log, Listen: g.Listen}
	if err := l.Check(); err != nil {
		return nil, err
	}
	pins := make([][]byte, len(g.Pins))
	for i, p := range g.Pins {
		pins[i] = []byte(p)
	}
	var opts []gatehost.Option
	var store *thread.Store
	if g.GenesisDir != "" {
		s, err := thread.Open(g.GenesisDir, thread.Options{Log: g.Log})
		if err != nil {
			g.logf("seat gate: the guided interview is not served: its thread store did not open (%s); the phone offers no New project until the folder is fixed and the daemon restarted",
				storeReason(err))
		} else {
			store = s
			opts = append(opts, gatehost.WithGenesis(store))
		}
	}
	if g.Chat != nil {
		opts = append(opts, gatehost.WithChat(g.Chat))
	}
	closeStore := func() {
		if store != nil {
			_ = store.Close()
		}
	}
	var h *gatehost.Handler
	var serves string
	seat, canDecide := svc.(gatehost.SeatPort)
	// The handler lists watch when its service can wait (gatehost.New),
	// genesis when it was given the thread store and chat when it was given
	// the chat port; the start line says what it lists.
	switch {
	case g.Origin == "":
		why := g.NoOrigin
		if why == "" {
			why = "no seat origin is configured"
		}
		h, err = gatehost.New(svc, pinnedIn(pins), g.Log, opts...)
		if err == nil {
			serves = "; it serves " + capWords(h.Caps()) + " only: " + why
		}
	case !canDecide:
		h, err = gatehost.New(svc, pinnedIn(pins), g.Log, opts...)
		if err == nil {
			serves = "; it serves " + capWords(h.Caps()) + " only: this service cannot take a decision from the phone"
		}
	default:
		origin, rpID, cerr := CanonicalSeatOrigin(g.Origin)
		if cerr != nil || origin != g.Origin {
			closeStore()
			return nil, errors.New("seat gate: the seat origin is not in its canonical form")
		}
		gate := ownerchannel.Gate{Instance: g.Identity.Fingerprint(), Origin: origin, RPID: rpID}
		h, err = gatehost.NewDeciding(svc, seat, gate, pinnedIn(pins), g.Log, opts...)
		if err == nil {
			serves = ", seat origin " + origin + "; it serves " + capWords(h.Caps())
		}
	}
	if err != nil {
		closeStore()
		return nil, fmt.Errorf("seat gate: %w", err)
	}
	lstop, err := l.Serve(h, h.Caps(), serves)
	if err != nil {
		closeStore()
		return nil, err
	}
	if g.Chat != nil && g.ChatNote != "" {
		g.logf("seat gate: %s", SafeText(g.ChatNote))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			lstop()
			closeStore()
		})
	}, nil
}

// storeReason is the reason word of a thread store that did not open (see
// thread.OpenError), or "unknown" for an error of another kind: one of the
// store's fixed words, never anything of the folder's path.
func storeReason(err error) string {
	var oe *thread.OpenError
	if errors.As(err, &oe) && oe.Reason != "" && strings.Trim(oe.Reason, "abcdefghijklmnopqrstuvwxyz-") == "" {
		return oe.Reason
	}
	return "unknown"
}

// capWords says a capability list in words, as the start line does: "pair and
// read", "pair, read and watch", "pair, read, login, decide, watch, genesis
// and chat".
func capWords(caps []string) string {
	switch len(caps) {
	case 0:
		return "nothing"
	case 1:
		return caps[0]
	}
	return strings.Join(caps[:len(caps)-1], ", ") + " and " + caps[len(caps)-1]
}
