//go:build linux && ataniq_ownerchannel && ataniq_canary

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ataniq/internal/approval/door"
	"ataniq/internal/approval/door/doortest"
	"ataniq/internal/approval/ownerchannel"
	"ataniq/internal/approval/ownerjournal"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

func TestScratchKeyOpenFailureRefusesPublication(t *testing.T) {
	for _, tc := range []struct {
		name    string
		keysErr error
		code    record.Code
	}{
		{"directory", ownerchannel.ErrOwnerRecovery, ownerwire.CodeOwnerRecovery},
		{"locked", ownerchannel.ErrKeysUnavailable, record.CodeRequestInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, drop := scratchSettings(t, nil)
			path := keysPathOf(state)
			k, err := ownerjournal.OpenKeys(path)
			if err != nil {
				t.Fatal(err)
			}
			defer k.Close()
			_, err = k.AddFirstKey(ownerjournal.NewKey{
				CredentialID: []byte("scratch-owner-credential"), PublicKey: []byte("key"),
				Kind: "platform-passkey", PairedAt: time.Now().UTC(), Words: keyWords(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "directory" {
				if err := k.Close(); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}

			mirror := filepath.Join(filepath.Dir(drop), "mirror.git")
			feature, _ := makeMirror(t, mirror)
			suite := &countingSuite{}
			useSuite(t, suite)
			d := &countingDoor{}
			old := ownerDoorWrap
			t.Cleanup(func() { ownerDoorWrap = old })
			ownerDoorWrap = func(stand *doortest.Door) door.Door {
				d.Door = stand
				return d
			}
			svc, closeService, err := buildOwnerService(state)
			if err != nil {
				t.Fatal(err)
			}
			defer closeService()

			now := time.Now()
			const note = "ready for review"
			req, err := record.EncodeRequest(record.Request{
				Schema: record.SchemaRequest, RequestID: "rq-keys-01", Epoch: 7,
				Verb: record.VerbFeatureFinish, Argv: []string{"x"}, FeatureSHA: feature,
				NoteSHA256: record.Digest([]byte(note)), At: record.FormatTime(now),
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			st, err := svc.(*ownerchannel.Service).Submit(ctx, ownerchannel.Collected{
				Project: "project-a", Request: req, Note: note, At: now,
			})
			if err != nil || st.State != ownerchannel.RequestRefused || st.Code != tc.code || st.PendingID != "" {
				t.Fatalf("verified request: %+v, %v, want refusal %s", st, err, tc.code)
			}
			if _, err := svc.(keyOps).Keys(ctx); !errors.Is(err, tc.keysErr) {
				t.Errorf("keys: %v, want %v", err, tc.keysErr)
			}
			calls := d.seen()
			if suite.count() != 1 || calls["admit"] != 1 || calls["withdraw"] != 1 || calls["plan"] != 0 {
				t.Errorf("suite runs %d, door calls %v", suite.count(), calls)
			}
			if pins := fixtureGit(t, mirror, filepath.Join(filepath.Dir(drop), "mirror.index"), "",
				"for-each-ref", "--format=%(refname)", "refs/ataniq/pending/"); pins != "" {
				t.Errorf("merge pins after refusal: %s", pins)
			}
		})
	}
}
