package gatehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// The code of an error of the service is read from the word the error itself
// carries, and only from the closed set serviceWords; the refusals and the
// cancelled and expired calls come before the word, as they did before it was
// the error's own.
func TestServiceWord(t *testing.T) {
	// answered is the code and the log line of one seat.pair call whose port
	// answers err.
	answered := func(t *testing.T, err error) (string, []string) {
		t.Helper()
		h, lb := newHandler(t, &fakePort{err: err})
		_, herr := h.Handle(context.Background(), seat, ownerwire.OpSeatPair, validParams(t, ownerwire.OpSeatPair))
		return codeOfErr(herr), lb.all()
	}
	t.Run("OutsideSetFails", func(t *testing.T) {
		// Words of the gate that are not the service's, and words that are
		// not words of the gate at all.
		for _, w := range []string{ownerwire.CodeGenesisBusy, ownerwire.CodeChatOff, CodeUnknownOp, CodeNotPinned,
			CodeTooManyRefusals, CodeFailed, CodeDeadline, string(record.CodeApprovalVoid), "marker-word", "Keys-Full", " keys-full"} {
			code, lines := answered(t, coded(w))
			if code != CodeFailed {
				t.Errorf("%q: code %q", w, code)
			}
			if len(lines) != 1 || !strings.Contains(lines[0], errServiceWord.Error()) {
				t.Errorf("%q: log %q does not hold the fixed cause", w, lines)
			}
			// The word is not in the log line (the handler's own words that the
			// line holds, the operation and the code, are told apart by
			// removing them first).
			if len(lines) == 1 {
				rest := strings.NewReplacer("seat.pair", "", "refused "+CodeFailed, "").Replace(lines[0])
				if w != "" && strings.Contains(rest, w) {
					t.Errorf("%q: the log holds the word: %q", w, lines[0])
				}
			}
		}
	})
	t.Run("EmptyWordFails", func(t *testing.T) {
		code, lines := answered(t, coded(""))
		if code != CodeFailed || len(lines) != 1 || !strings.Contains(lines[0], errServiceWord.Error()) {
			t.Errorf("code %q, log %q", code, lines)
		}
	})
	t.Run("RecordBeforeWord", func(t *testing.T) {
		code, _ := answered(t, errors.Join(coded("door-unavailable"), &record.Error{Code: record.CodeApprovalVoid}))
		if code != string(record.CodeApprovalVoid) {
			t.Errorf("code %q", code)
		}
		// A refusal the handler does not pass on is failed, whatever the
		// word beside it says.
		code, _ = answered(t, errors.Join(coded("door-unavailable"), &record.Error{Code: record.CodeNotDecider}))
		if code != CodeFailed {
			t.Errorf("code %q", code)
		}
	})
	t.Run("ContextBeforeWord", func(t *testing.T) {
		code, _ := answered(t, fmt.Errorf("%w: %w", coded("keys-full"), context.Canceled))
		if code != CodeUnavailable {
			t.Errorf("a cancelled call: code %q", code)
		}
		code, _ = answered(t, fmt.Errorf("%w: %w", coded("keys-full"), context.DeadlineExceeded))
		if code != CodeDeadline {
			t.Errorf("an expired call: code %q", code)
		}
	})
	t.Run("WrappedWordFound", func(t *testing.T) {
		code, lines := answered(t, fmt.Errorf("x: %w", coded("keys-full")))
		if code != "keys-full" {
			t.Errorf("code %q", code)
		}
		// keys-full has no cause in the log.
		if len(lines) != 1 || strings.Contains(lines[0], "keys-full: ") {
			t.Errorf("log %q", lines)
		}
		// The first word found wins, as the service wraps its sentinel first.
		code, _ = answered(t, fmt.Errorf("%w: %w", coded("assertion-invalid"), coded("keys-full")))
		if code != "assertion-invalid" {
			t.Errorf("two words: code %q", code)
		}
	})
	t.Run("NoWordKeepsItsCause", func(t *testing.T) {
		_, lines := answered(t, errors.New("marker cause"))
		if len(lines) != 1 || !strings.Contains(lines[0], "marker cause") || strings.Contains(lines[0], errServiceWord.Error()) {
			t.Errorf("log %q", lines)
		}
	})
}
