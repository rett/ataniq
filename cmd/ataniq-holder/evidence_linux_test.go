//go:build linux

package main

import (
	"bytes"
	"errors"
	"testing"

	"ataniq/internal/leadholder/session"
)

const evidenceDiagnostic = "ataniq-holder: cannot confirm that the final record and event log are durable\n"

func TestEvidenceOutcomeServed(t *testing.T) {
	const serviceDiagnostic = "ataniq-holder: the attach and control service ended with an error\n"
	private := errors.New("private path\nprivate detail")
	for _, tc := range []struct {
		name                        string
		serveErr, finalErr, syncErr error
		want                        int
		diag                        string
	}{
		{"clean", nil, nil, nil, exitOK, ""},
		{"final", nil, private, nil, exitFail, evidenceDiagnostic},
		{"log sync", nil, nil, private, exitFail, evidenceDiagnostic},
		{"service", private, nil, nil, exitFail, serviceDiagnostic},
		{"all", private, private, private, exitFail, serviceDiagnostic + evidenceDiagnostic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			code := servedOutcome(holderOut{&buf}, tc.serveErr, tc.finalErr, tc.syncErr)
			if code != tc.want || buf.String() != tc.diag {
				t.Fatalf("exit %d, stderr %q, want %d, %q", code, buf.String(), tc.want, tc.diag)
			}
		})
	}
}

type evidenceSession struct {
	closed bool
	reads  int
	err    error
}

func (s *evidenceSession) Close() error {
	s.closed = true
	return nil
}

func (s *evidenceSession) Final() (session.FinalRecord, error) {
	s.reads++
	if !s.closed {
		return session.FinalRecord{}, session.ErrNotOver
	}
	// The record is available even if a later sync failed.
	return session.FinalRecord{Version: session.FinalVersion}, s.err
}

func TestEvidenceOutcomeManaged(t *testing.T) {
	private := errors.New("sync failed on private path\nprivate detail")
	for _, tc := range []struct {
		name  string
		prior int
		err   error
		want  int
		diag  string
	}{
		{"clean", exitOK, nil, exitOK, ""},
		{"sync failure", exitOK, private, exitFail, evidenceDiagnostic},
		{"serve-ended", exitRefuse, nil, exitRefuse, ""},
		{"serve-ended and sync failure", exitRefuse, private, exitRefuse, evidenceDiagnostic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			s := &evidenceSession{err: tc.err}
			code := closeManagedSession(s, holderOut{&buf}, tc.prior)
			if !s.closed || s.reads != 1 || code != tc.want || buf.String() != tc.diag {
				t.Fatalf("closed %t, Final calls %d, exit %d, stderr %q, want true, 1, %d, %q",
					s.closed, s.reads, code, buf.String(), tc.want, tc.diag)
			}
		})
	}
}
