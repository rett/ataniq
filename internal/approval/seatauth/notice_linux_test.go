package seatauth_test

import (
	"errors"
	"io/fs"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
)

// The principal of the credentials of TestNoticeAboutFallsBackToNotice and the
// file its failing list names: neither may be in a line that Notice gets.
const (
	noticePrincipal = "principal-under-test"
	noticeListPath  = "/private/folder/of/the/keys.log"
)

// TestNoticeAboutFallsBackToNotice drives every line about a credential with
// Notice alone, with both callbacks and with neither. Each line is told once,
// to NoticeAbout with the principal when it is set and else to Notice, without
// the principal and without the text of the list's error, which can name its
// file. What the caller of the Auth is answered is the same each time.
func TestNoticeAboutFallsBackToNotice(t *testing.T) {
	src := seatSrc
	src.Principal = noticePrincipal
	writeErr := &fs.PathError{Op: "write", Path: noticeListPath, Err: syscall.ENOSPC}

	// login has a phone of the principal log in once for each counter, each of
	// them answered with its credential.
	login := func(raiseErr error, counters ...uint32) func(*testing.T, *world) string {
		return func(t *testing.T, w *world) string {
			t.Helper()
			phone, key := w.pair(noticePrincipal, nil)
			w.keys.failRaise = raiseErr
			for _, n := range counters {
				phone.SignCount = n
				got, err := w.loginWith(src, phone, w.challenge(src))
				if err != nil || got.Credential != key.ID {
					t.Fatalf("the login that reports %d: %+v, %v", n, got, err)
				}
			}
			return key.ID
		}
	}
	// confirm has the list refuse the credential of a pairing with addErr, at
	// the confirm, which answers want.
	confirm := func(addErr, want error) func(*testing.T, *world) string {
		return func(t *testing.T, w *world) string {
			t.Helper()
			ph := newPhone(t, testGate.RPID, testGate.Origin, nil)
			if _, err := w.present(src, ph.params(w.start(), true)); err != nil {
				t.Fatal(err)
			}
			w.keys.failAdd = addErr
			if _, err := w.auth.PairConfirm(w.auth.PairStatus().PendingID); !errors.Is(err, want) {
				t.Fatalf("the confirm: %v, want %v", err, want)
			}
			return ""
		}
	}
	cases := []struct {
		name  string
		drive func(*testing.T, *world) string // answers the id the line names, if it names one
		want  string
		// aboutOnly is what the line holds for NoticeAbout and not for Notice.
		aboutOnly string
	}{
		{"counter did not grow", login(nil, 5, 5), "may have been copied", ""},
		{"no room for a counter", login(seatkeys.ErrKeysFull, 5, 6), "no room left", ""},
		{"counter not kept", login(writeErr, 5), "could not be kept", noticeListPath},
		{"first credential uncertain", confirm(errors.Join(seatkeys.ErrOwnerRecovery, seatkeys.ErrFirstCredentialUncertain, writeErr), seatauth.ErrOwnerRecovery),
			seatauth.FirstCredentialRecovery, ""},
		{"owner recovery", confirm(errors.Join(seatkeys.ErrOwnerRecovery, writeErr), seatauth.ErrOwnerRecovery), "the gate needs owner recovery", ""},
		{"enrollment uncertain", confirm(errors.Join(seatkeys.ErrUncertain, writeErr), seatkeys.ErrUncertain), "the enrollment write is uncertain", ""},
		{"credential not put on the list", confirm(writeErr, seatauth.ErrKeysUnavailable), "pair the phone again", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Run("Notice alone", func(t *testing.T) {
				w := newWorld(t, func(cfg *seatauth.Config) { cfg.NoticeAbout = nil })
				id := c.drive(t, w)
				lines := w.noticed()
				if len(lines) != 1 || !strings.Contains(lines[0], c.want) || !strings.Contains(lines[0], id) {
					t.Fatalf("Notice got %q, want one line with %q and %q", lines, c.want, id)
				}
				for _, secret := range []string{noticePrincipal, noticeListPath} {
					if strings.Contains(lines[0], secret) {
						t.Errorf("Notice got %q, which holds %q", lines[0], secret)
					}
				}
			})
			t.Run("both", func(t *testing.T) {
				w := newWorld(t)
				id := c.drive(t, w)
				told := w.told()
				if len(told) != 1 || told[0].principal != noticePrincipal || !strings.Contains(told[0].line, c.want) ||
					!strings.Contains(told[0].line, id) || !strings.Contains(told[0].line, c.aboutOnly) {
					t.Fatalf("NoticeAbout got %q, want one line with %q, %q and %q", told, c.want, id, c.aboutOnly)
				}
				if lines := w.noticed(); len(lines) != 0 {
					t.Fatalf("Notice got %q as well", lines)
				}
			})
			t.Run("neither", func(t *testing.T) {
				w := newWorld(t, func(cfg *seatauth.Config) { cfg.Notice, cfg.NoticeAbout = nil, nil })
				c.drive(t, w)
				if lines, told := w.noticed(), w.told(); len(lines) != 0 || len(told) != 0 {
					t.Fatalf("told %q and %q with no callback", lines, told)
				}
			})
		})
	}
}
