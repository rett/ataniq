//go:build linux && (ataniq_canary || ataniq_devlaunch)

// Package injectbridge joins the holder's session to the injection library.
// It is compiled only with the canary tag or the dev launch tag, never in a
// release build.
//
// The library (package inject) delivers one message through three interfaces
// it asks its holder to implement: Session, Locked and View. The holder's
// session (package session) offers the same three things in types of its own,
// because it imports neither the library nor its parser. This package is the
// adapter between them, and the only place the two meet:
//
//   - [Bridge] is the library's Session over one session.Session. Its
//     WithInputLock is the session's WithFence; inside it the library is given
//     a Locked over session.Fenced, and inside Frozen a View over
//     session.FenceView. Every promise the library's interfaces make is kept
//     by the session's fence (see session/fence_linux.go); the bridge adds no
//     lock, no goroutine, no wait and no write of its own, and it passes every
//     error on unchanged, so that an ended context is still found with
//     errors.Is and a session error is still the session's.
//   - [Hook] is the session's handler for the OSC 7501 status protocol: it
//     answers the support query with the library's reply and gives every
//     payload to the tracker whose status the View reports. It is installed
//     before the agent starts (session.Config.OSC), with the tracker and the
//     clock that then go into [Config].
//   - [WireResult] is the one mapping from the library's result to the words
//     of the control wire.
//   - [Deliverer] delivers one message for the control server: it checks the
//     header, runs the library's fence once and maps the result. Its method
//     set is the control server's deliverer; this package does not import the
//     server. One made by [NewRemovingDeliverer] also remembers what it pasted
//     last and gives it to the fence with the next message, so that the fence
//     may take that text out of the composer first; the managed holder makes
//     this one, and the canary's holder the one of [NewDeliverer], which asks
//     for no removal.
//   - [Counts] reads the tracker's totals for the holder's counters.
//   - [SnapshotOf] is the View's conversion of the pane's text snapshot, for
//     the holder's screen recorder, which reads the screen outside a fence.
//
// The package starts nothing. It keeps no state beyond the tracker it is given
// and the last paste of a removing deliverer, which is in memory only, is never
// printed, and goes with the deliverer.
package injectbridge
