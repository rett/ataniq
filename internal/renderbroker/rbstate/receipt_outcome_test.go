package rbstate

import (
	"bytes"
	"encoding/json"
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
	e := newAdmitEnv(t, nil)
	e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), step{err: ErrWallClock})
	r := e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, rbrecord.FetchFailed, "settled", "open")
	entry := e.entry(t)
	before, err := Summarize("renv-a", entry)
	if err != nil {
		t.Fatal(err)
	}
	// An earlier build signed and witnessed this outcome after a late fetch.
	r.Code = ptrTo(rbrecord.ProviderTimeout)
	raw, err := rbrecord.NewReceipt(e.signer, r.BrokerVersion, *r)
	if err != nil {
		t.Fatal(err)
	}
	entry.Receipts[0] = raw
	e.b.domains.Lock()
	err = e.b.commitEntry("renv-a", e.m.now, before, entry)
	e.b.domains.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	e.b.deps.Signer = verificationSigner{e.signer, t}
	if _, err := verifyChain(e.b.deps.Signer, "renv-a", *entry.Digest, entry.Receipts); err == nil {
		t.Fatal("chain verification accepted the forbidden receipt")
	}
	for _, action := range []struct {
		name string
		run  func() Answer
	}{
		{"live history", func() Answer { return e.receipts(t, 1) }},
		{"restart", e.b.Restart},
		{"history after restart", func() Answer { return e.receipts(t, 1) }},
	} {
		a := action.run()
		if code(a) != rbrecord.BrokerDown || !e.b.Down() || len(a.History)+len(a.Receipts) != 0 {
			t.Errorf("%s: got %s %s, down=%t", action.name, a.Kind, code(a), e.b.Down())
		}
	}
	if receipts := e.entry(t).Receipts; len(receipts) != 1 || !bytes.Equal(receipts[0], raw) {
		t.Error("verification changed the stored ledger")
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
					stopBy := ""
					switch shape {
					case "stop":
						r = rbrecord.Receipt{Kind: "stop", Code: r.Code, Usage: rbrecord.Usage{Source: "none"},
							StopDetail: &rbrecord.StopDetail{By: "broker", Code: code}}
						stopBy = "broker"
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
					if stops {
						stopBy = "broker"
					}
					candidate := *entry
					candidate.Receipts = nil
					wire, err := e.b.appendReceipt(config.Config, e.m.now, &candidate, r, stopBy)
					if (err == nil) != want || (wire != nil) != want {
						t.Errorf("%s %s reserved=%d: got err=%v, want signed=%t", name, shape, reserved, err, want)
					}
					if !want || err != nil {
						continue
					}
					// A first receipt cannot inherit a stop. Flip its state and sign
					// it again to distinguish an impossible outcome from a bad signature.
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
					if _, err := verifyChain(e.signer, "renv-a", *entry.Digest, []json.RawMessage{wrong}); err == nil {
						t.Errorf("%s: verified a first receipt declaring %s", name, signed.EnvelopeState)
					}
				}
			}
		}
	}
}
