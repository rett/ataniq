//go:build linux && ataniq_devlaunch

package session

// Enforce the dev build's exclusion of the other trial tags.
import _ "ataniq/internal/hostlayout"

type outputPrefixObserver struct {
	// ObserveOutputPrefix receives chunks on the PTY reader until it returns
	// false. It must return promptly and must not retain the chunk.
	ObserveOutputPrefix func([]byte) bool
}

func (o *outputPrefixObserver) feed(chunk []byte) {
	if o.ObserveOutputPrefix != nil && !o.ObserveOutputPrefix(chunk) {
		o.ObserveOutputPrefix = nil
	}
}
