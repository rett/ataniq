package rbstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

type verificationSigner struct {
	Signer
	t *testing.T
}

func (s verificationSigner) Sign([]byte) (rbsig.EdSignature, error) {
	s.t.Fatal("verification tried to sign the forbidden receipt")
	return rbsig.EdSignature{}, nil
}

func TestStoredReceiptOutcome(t *testing.T) {
	for _, damage := range []string{"witnessed", "store only"} {
		t.Run(damage, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			timedOut(t, e, "job-1")
			pending := e.status(t, "att-1", nil, true)
			if pending.Handle == nil {
				t.Fatal("missing deferred poll handle")
			}
			e.m.transport.script(ready("job-1", resultURL), fetched("image/png", outputPNG))
			e.provided(t, e.b.Complete(e.pollHandle(t)), 2, "", "settled", "open")
			e.freeze(t, "renv-a")
			release := sealRelease(t, e.k1, e.releaseRecord(t))
			e.released(t, e.b.Release(release), release, 3, "open", 1)
			notice := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
			e.qargiStop(t, e.b.Stop(notice), notice, 4, "OUTPUT_MISMATCH", nil)
			reopen := e.k1.sign(t, e.reopenRecord(t, rbrecord.QargiStop, 4), reconcileNamespace, "sha512")
			e.appended(t, e.b.Reconcile(reopen), 5, rbrecord.OwnerReopened, nil, "open")
			conflict := e.sealed(t, e.k1, "renv-a", func(r map[string]any) { r["work_item"] = "work-item-2" })
			e.conflict(t, e.b.Register(conflict), 6)
			launch := e.sealedLaunch(t, "att-2", "intent-2", nil)
			refusal := e.b.Launch(launch, false)
			r := e.appended(t, refusal, 7, rbrecord.EnvelopeStopped, nil, "stopped")
			entry := e.entry(t)
			// Reproduce an authentic but forbidden outcome at the head. All
			// earlier links, the published output and the replay indices are valid.
			r.Code = ptrTo(rbrecord.ProviderTimeout)
			raw, err := rbrecord.NewReceipt(e.signer, r.BrokerVersion, *r)
			if err != nil {
				t.Fatal(err)
			}
			// Outcome validation precedes re-signing even a correctly signed receipt.
			if _, err := verifyChain(verificationSigner{e.signer, t}, "renv-a", *entry.Digest, []json.RawMessage{raw}); !errors.Is(err, errReceiptOutcome) {
				t.Fatalf("outcome verification: %v", err)
			}
			if damage == "witnessed" {
				e.commit(t, "renv-a", func(e *Entry) { e.Receipts[len(e.Receipts)-1] = raw })
			} else {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
					s.Envelopes["renv-a"].Receipts[len(entry.Receipts)-1] = raw
				})
			}
			var ledger [][]byte
			for _, raw := range e.entry(t).Receipts {
				ledger = append(ledger, raw)
			}
			for _, tc := range []struct {
				name string
				run  func() Answer
				code rbrecord.Code
			}{
				{"history", func() Answer { return e.receipts(t, 1) }, rbrecord.StoreStale},
				{"published output", func() Answer { return e.output(t, "att-1", "intent-1-image-1") }, rbrecord.OutputDamaged},
				{"launch replay", func() Answer { return e.b.Launch(launch, false) }, rbrecord.StoreStale},
				{"deferred completion", func() Answer { return e.b.Complete(*pending.Handle) }, rbrecord.StoreStale},
				{"status catch-up", func() Answer { return e.status(t, "att-2", nil, false) }, rbrecord.StoreStale},
				{"registration replay", func() Answer { return e.b.Register(conflict) }, rbrecord.StoreStale},
				{"stop replay", func() Answer { return e.b.Stop(notice) }, rbrecord.StoreStale},
				{"reconcile replay", func() Answer { return e.b.Reconcile(reopen) }, rbrecord.StoreStale},
				{"release replay", func() Answer { return e.b.Release(release) }, rbrecord.ReleaseStale},
				{"matching import", func() Answer { return e.b.Import("renv-a", ledger) }, rbrecord.StoreStale},
				{"foreign import", func() Answer { return e.b.Import("renv-a", nil) }, rbrecord.StoreStale},
			} {
				t.Run(tc.name, func(t *testing.T) {
					a := e.unchanged(t, tc.run)
					want(t, a, "error", tc.code)
					if e.b.Down() || len(a.Receipts)+len(a.History)+len(a.Returned)+len(a.Output) != 0 {
						t.Fatalf("down=%t or returned evidence: %+v", e.b.Down(), a)
					}
				})
			}
			other := e.sealed(t, e.k1, "renv-b", nil)
			e.ackOf(t, e.b.Register(other), "open")
			want(t, e.b.Restart(), "recovered", rbrecord.Quarantined)
			s, w := e.m.docs(t)
			e.ackOf(t, e.b.Register(other), "open")
			we := w.Envelopes["renv-a"]
			if we.Quarantine == nil || *we.Quarantine != string(rbrecord.LedgerBindingMismatch) ||
				!bytes.Equal(s.Envelopes["renv-a"].Receipts[len(ledger)-1], raw) {
				t.Fatal("startup did not preserve and quarantine the damaged chain")
			}
			want(t, e.b.Launch(launch, false), "error", rbrecord.Quarantined)
			want(t, e.receipts(t, 1), "error", rbrecord.StoreStale)
			e.retires(t, "renv-s", e.successor(t, "renv-s", we.Current.Counters, nil))
		})
	}
}

func TestImportForbiddenPresentedReceipt(t *testing.T) {
	e := newAdmitEnv(t, nil)
	delivered(t, e)
	entry := e.entry(t)
	r := verifiedBy[*rbrecord.Receipt](t, e.signer, entry.Receipts[0])
	r.Code = ptrTo(rbrecord.ProviderTimeout)
	raw, err := rbrecord.NewReceipt(e.signer, r.BrokerVersion, *r)
	if err != nil {
		t.Fatal(err)
	}
	e.appended(t, e.b.Import("renv-a", [][]byte{raw}), 2, rbrecord.LedgerBindingMismatch, nil, "stopped")
	e.history(t, e.receipts(t, 1), 0, 1, 2)
}

type observedStore struct {
	Store
	onLoad func()
}

func (s observedStore) LoadStore() ([]byte, error) {
	s.onLoad()
	return s.Store.LoadStore()
}

func TestReceiptDomainSnapshot(t *testing.T) {
	e := newAdmitEnv(t, nil)
	delivered(t, e)
	for _, op := range []struct {
		name string
		run  func() Answer
	}{
		{"history", func() Answer { return e.receipts(t, 1) }},
		{"output", func() Answer { return e.output(t, "att-1", "intent-1-image-1") }},
		{"restart", e.b.Restart},
	} {
		t.Run(op.name, func(t *testing.T) {
			observed := false
			original := e.b.deps.Store
			defer func() { e.b.deps.Store = original }()
			e.b.deps.Store = observedStore{original, func() {
				observed = true
				if e.b.domains.TryLock() {
					e.b.domains.Unlock()
					t.Error("read the store without holding domains")
				}
			}}
			if a := op.run(); a.Kind == "error" || !observed {
				t.Fatalf("answer %s, store read=%t", code(a), observed)
			}
		})
	}
}

// Exercise the signing entry point with each §10 code, each receipt shape,
// and both an open and a discharged reservation on every attempt shape.
func TestReceiptOutcomeTable(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", []byte("output")))
	settled := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, "", "settled", "open")
	config, _ := e.m.docs(t)
	entry := e.entry(t)
	// The table's stopped refusal and reopening require a real preceding stop.
	stopped := *entry
	stopped.Receipts = nil
	if _, err := e.b.stopReceipt(config.Config, e.m.now, &stopped, rbrecord.ReceiptFork,
		rbrecord.StopDetail{By: "broker", AtSequence: ptrTo(int64(1))}); err != nil {
		t.Fatal(err)
	}
	owners := map[string]rbrecord.Digest{}
	for shape, record := range map[string]map[string]any{
		"reconciled": e.settleRecord(t, "att-1", 0, false),
		"reopened":   e.reopenRecord(t, rbrecord.ReceiptFork, 1),
	} {
		wire := e.k1.sign(t, record, reconcileNamespace, "sha512")
		digest := recordDigest(t, wire)
		entry.OwnerRecords[digest] = wire
		owners[shape] = rbrecord.Digest(digest)
	}
	// Independently transcribe the yes rows of §10.
	stoppingCodes := strings.Fields(`REGISTRATION_CONFLICT ENVELOPE_DIGEST_MISMATCH ATTEMPT_CONFLICT
		RECEIPT_FORK LEDGER_BINDING_MISMATCH QARGI_STOP RECEIPT_CAP_REACHED RECEIPT_SEQUENCE_GAP
		PACK_MISMATCH MODEL_NOT_ALLOWED OPERATION_MISMATCH REQUEST_DIGEST_MISMATCH HOST_NOT_ALLOWED
		BODY_FIELD_NOT_ALLOWED BODY_INVALID BOUND_IMAGES BOUND_SIZE BOUND_REFERENCES BOUND_FORMAT
		OUTPUT_SLOTS_MISMATCH UNIT_MISMATCH CAP_PER_CALL DECLARED_BELOW_DERIVED REDIRECT_REFUSED
		POLL_URL_MISMATCH JOB_MISMATCH PROVIDER_MALFORMED USAGE_UNREADABLE DOWNLOAD_HOST_NOT_ALLOWED
		OUTPUT_COUNT_MISMATCH OUTPUT_TYPE_MISMATCH OUTPUT_TOO_LARGE USAGE_DISAGREEMENT`)
	for _, row := range []struct{ allowed, codes string }{
		{"stop", `REGISTRATION_CONFLICT ENVELOPE_DIGEST_MISMATCH ATTEMPT_CONFLICT RECEIPT_FORK
			LEDGER_BINDING_MISMATCH QARGI_STOP RECEIPT_CAP_REACHED`},
		{"refused", `RECEIPT_SEQUENCE_GAP PACK_MISMATCH MODEL_NOT_ALLOWED OPERATION_MISMATCH
			REQUEST_DIGEST_MISMATCH HOST_NOT_ALLOWED BODY_FIELD_NOT_ALLOWED BODY_INVALID BOUND_IMAGES
			BOUND_SIZE BOUND_REFERENCES BOUND_FORMAT OUTPUT_SLOTS_MISMATCH UNIT_MISMATCH CAP_PER_CALL
			DECLARED_BELOW_DERIVED ENVELOPE_STOPPED STALE_REQUEST ENVELOPE_EXPIRED INTENT_OPEN
			INTENT_CLOSED CAP_CALLS CAP_AGGREGATE OUTPUT_BUDGET PROVIDER_NO_CREDIT PROVIDER_REJECTED`},
		{"unsupported", `CREDENTIAL_POLICY PACK_NOT_INSTALLED QUALIFICATION_MISSING`},
		{"uncertain", `PROVIDER_NO_ANSWER PROVIDER_REJECTED_BILLING_UNKNOWN PROVIDER_TIMEOUT POLL_FAILED
			PROVIDER_FAILED_BILLING_UNKNOWN RESTART_OUTCOME_UNKNOWN RESTART_AFTER_ACCEPT
			POLL_URL_MISMATCH JOB_MISMATCH PROVIDER_MALFORMED USAGE_UNREADABLE`},
		{"uncertain settled", `REDIRECT_REFUSED`},
		{"settled", `DOWNLOAD_HOST_NOT_ALLOWED OUTPUT_COUNT_MISMATCH OUTPUT_TYPE_MISMATCH OUTPUT_TOO_LARGE
			USAGE_DISAGREEMENT FETCH_FAILED RESULT_EXPIRED FETCH_INTERRUPTED`},
		{"reconciled", `OWNER_RECONCILED`},
		{"reopened", `OWNER_REOPENED`},
		{"release", `OWNER_RELEASED`},
		{"unsigned", `MALFORMED ENVELOPE_UNKNOWN BAD_SIGNATURE CLOCK_ROLLBACK QUARANTINED STALE_OPERATION
			RELEASE_PENDING RETIRED OUTPUT_DAMAGED ATTEMPT_UNKNOWN OUTPUT_UNKNOWN RATE_LIMITED
			RECEIPT_LIMIT BROKER_DOWN JOB_REF_MISMATCH TRIAL_RECOVERY_UNQUALIFIED STORE_STALE
			SUCCESSOR_UNVERIFIABLE SUCCESSOR_CONFLICT SUCCESSOR_NOT_FROZEN SUCCESSOR_MISMATCH
			SUCCESSOR_EXCEEDS_REMAINING OWNER_SIGNATURE OWNER_NAMESPACE OWNER_PRINCIPAL OWNER_KEY
			BROKER_MISMATCH GATE_KEY_MISMATCH PREPAID_POLICY CREDENTIAL_LABEL_UNKNOWN CREDENTIAL_KIND
			PACK_UNSUPPORTED PACK_NOT_QUALIFIED QUALIFICATION_EXCEEDS_PACK TRIAL_CAP
			ENVELOPE_EXCEEDS_PACK ENVELOPE_LIFETIME RECONCILE_STALE RECONCILE_NOT_OPEN
			RECONCILE_OUT_OF_RANGE RELEASE_NOT_QUARANTINED RELEASE_STALE RELEASE_COUNTERS_MISMATCH
			ATTEMPT_REPLAY ALREADY_SETTLED SUPERSEDED ATTEMPT_IN_FLIGHT`},
		{"settled", "(success)"},
		{"unsigned", "UNLISTED"},
	} {
		for _, name := range strings.Fields(row.codes) {
			code := rbrecord.Code(name)
			for _, shape := range []string{"refused", "unsupported", "uncertain", "settled", "stop", "reconciled", "reopened", "release"} {
				for _, reserved := range []rbrecord.Count{0, *settled.Units.Derived} {
					r := *settled
					units := *r.Units
					units.Reserved, units.Settled = reserved, 0
					r.Units, r.Outputs, r.Status, r.Code = &units, nil, &shape, &code
					if name == "(success)" {
						r.Code = nil
					}
					switch shape {
					case "stop":
						r = rbrecord.Receipt{Kind: "stop", Code: r.Code, Usage: rbrecord.Usage{Source: "none"},
							StopDetail: &rbrecord.StopDetail{By: "broker", Code: code}}
					case "reconciled":
						r.Kind, r.Status, r.OwnerRecordSHA256 = "reconcile", ptrTo("settled"), &r.Envelope.SHA256
					case "reopened", "release":
						r = rbrecord.Receipt{Kind: "release", Code: r.Code, Usage: rbrecord.Usage{Source: "none"},
							OwnerRecordSHA256: &settled.Envelope.SHA256}
						if shape == "reopened" {
							r.Kind = "reconcile"
						}
					case "refused", "unsupported":
						r.Delivery = nil
					case "uncertain":
						if code != rbrecord.UsageUnreadable {
							r.Delivery = nil
						}
					}
					if r.Units == nil && reserved != 0 {
						continue
					}
					want := slices.Contains(strings.Fields(row.allowed), shape) && (shape == "uncertain") == (reserved > 0)
					stops := slices.Contains(stoppingCodes, name)
					candidate := *entry
					candidate.Receipts = nil
					if code == rbrecord.EnvelopeStopped || shape == "reopened" {
						candidate.Receipts = slices.Clone(stopped.Receipts)
						candidate.Stopped = slices.Clone(stopped.Stopped)
					}
					if digest, ok := owners[shape]; ok {
						r.OwnerRecordSHA256 = &digest
					}
					wire, err := e.b.appendReceipt(config.Config, e.m.now, &candidate, r)
					if (err == nil) != want || (wire != nil) != want {
						t.Errorf("%s %s reserved=%d: got err=%v, want signed=%t", name, shape, reserved, err, want)
					}
					if !want || err != nil {
						continue
					}
					// Flip the state and sign again to isolate a bad transition.
					if code == rbrecord.EnvelopeStopped {
						stops = true
					}
					signed := verifiedBy[*rbrecord.Receipt](t, e.signer, wire)
					if (signed.EnvelopeState == "stopped") != stops {
						t.Errorf("%s: wrong state %s", name, signed.EnvelopeState)
					}
					signed.EnvelopeState = "stopped"
					if stops {
						signed.EnvelopeState = "open"
					}
					wrong, err := rbrecord.NewReceipt(e.signer, signed.BrokerVersion, *signed)
					if err != nil && shape == "stop" {
						continue // §4.7 already rejects an open stop receipt.
					}
					if err != nil {
						t.Fatal(err)
					}
					candidate.Receipts[len(candidate.Receipts)-1] = wrong
					if _, err := e.b.chainStops("renv-a", &candidate); err == nil {
						t.Errorf("%s: verified a receipt declaring %s", name, signed.EnvelopeState)
					}
				}
			}
		}
	}
}
