package rbrecord

// Code is a render broker response code (formats.md §10).
type Code string

const (
	Malformed                      Code = "MALFORMED"
	EnvelopeUnknown                Code = "ENVELOPE_UNKNOWN"
	BadSignature                   Code = "BAD_SIGNATURE"
	ClockRollback                  Code = "CLOCK_ROLLBACK"
	Quarantined                    Code = "QUARANTINED"
	StaleOperation                 Code = "STALE_OPERATION"
	ReleasePending                 Code = "RELEASE_PENDING"
	Retired                        Code = "RETIRED"
	OutputDamaged                  Code = "OUTPUT_DAMAGED"
	AttemptUnknown                 Code = "ATTEMPT_UNKNOWN"
	OutputUnknown                  Code = "OUTPUT_UNKNOWN"
	RateLimited                    Code = "RATE_LIMITED"
	ReceiptLimit                   Code = "RECEIPT_LIMIT"
	BrokerDown                     Code = "BROKER_DOWN"
	JobRefMismatch                 Code = "JOB_REF_MISMATCH"
	TrialRecoveryUnqualified       Code = "TRIAL_RECOVERY_UNQUALIFIED"
	EnvelopeDigestMismatch         Code = "ENVELOPE_DIGEST_MISMATCH"
	StoreStale                     Code = "STORE_STALE"
	SuccessorUnverifiable          Code = "SUCCESSOR_UNVERIFIABLE"
	SuccessorConflict              Code = "SUCCESSOR_CONFLICT"
	SuccessorNotFrozen             Code = "SUCCESSOR_NOT_FROZEN"
	SuccessorMismatch              Code = "SUCCESSOR_MISMATCH"
	SuccessorExceedsRemaining      Code = "SUCCESSOR_EXCEEDS_REMAINING"
	OwnerSignature                 Code = "OWNER_SIGNATURE"
	OwnerNamespace                 Code = "OWNER_NAMESPACE"
	OwnerPrincipal                 Code = "OWNER_PRINCIPAL"
	OwnerKey                       Code = "OWNER_KEY"
	BrokerMismatch                 Code = "BROKER_MISMATCH"
	GateKeyMismatch                Code = "GATE_KEY_MISMATCH"
	PrepaidPolicy                  Code = "PREPAID_POLICY"
	CredentialLabelUnknown         Code = "CREDENTIAL_LABEL_UNKNOWN"
	CredentialKind                 Code = "CREDENTIAL_KIND"
	CredentialPolicy               Code = "CREDENTIAL_POLICY"
	PackNotInstalled               Code = "PACK_NOT_INSTALLED"
	PackUnsupported                Code = "PACK_UNSUPPORTED"
	PackNotQualified               Code = "PACK_NOT_QUALIFIED"
	QualificationExceedsPack       Code = "QUALIFICATION_EXCEEDS_PACK"
	TrialCap                       Code = "TRIAL_CAP"
	EnvelopeExceedsPack            Code = "ENVELOPE_EXCEEDS_PACK"
	EnvelopeLifetime               Code = "ENVELOPE_LIFETIME"
	ReconcileStale                 Code = "RECONCILE_STALE"
	ReconcileNotOpen               Code = "RECONCILE_NOT_OPEN"
	ReconcileOutOfRange            Code = "RECONCILE_OUT_OF_RANGE"
	ReleaseNotQuarantined          Code = "RELEASE_NOT_QUARANTINED"
	ReleaseStale                   Code = "RELEASE_STALE"
	ReleaseCountersMismatch        Code = "RELEASE_COUNTERS_MISMATCH"
	AttemptReplay                  Code = "ATTEMPT_REPLAY"
	AlreadySettled                 Code = "ALREADY_SETTLED"
	Superseded                     Code = "SUPERSEDED"
	AttemptInFlight                Code = "ATTEMPT_IN_FLIGHT"
	RegistrationConflict           Code = "REGISTRATION_CONFLICT"
	AttemptConflict                Code = "ATTEMPT_CONFLICT"
	ReceiptFork                    Code = "RECEIPT_FORK"
	LedgerBindingMismatch          Code = "LEDGER_BINDING_MISMATCH"
	QargiStop                      Code = "QARGI_STOP"
	ReceiptCapReached              Code = "RECEIPT_CAP_REACHED"
	ReceiptSequenceGap             Code = "RECEIPT_SEQUENCE_GAP"
	PackMismatch                   Code = "PACK_MISMATCH"
	ModelNotAllowed                Code = "MODEL_NOT_ALLOWED"
	OperationMismatch              Code = "OPERATION_MISMATCH"
	RequestDigestMismatch          Code = "REQUEST_DIGEST_MISMATCH"
	HostNotAllowed                 Code = "HOST_NOT_ALLOWED"
	BodyFieldNotAllowed            Code = "BODY_FIELD_NOT_ALLOWED"
	BodyInvalid                    Code = "BODY_INVALID"
	BoundImages                    Code = "BOUND_IMAGES"
	BoundSize                      Code = "BOUND_SIZE"
	BoundReferences                Code = "BOUND_REFERENCES"
	BoundFormat                    Code = "BOUND_FORMAT"
	OutputSlotsMismatch            Code = "OUTPUT_SLOTS_MISMATCH"
	UnitMismatch                   Code = "UNIT_MISMATCH"
	CapPerCall                     Code = "CAP_PER_CALL"
	DeclaredBelowDerived           Code = "DECLARED_BELOW_DERIVED"
	EnvelopeStopped                Code = "ENVELOPE_STOPPED"
	StaleRequest                   Code = "STALE_REQUEST"
	EnvelopeExpired                Code = "ENVELOPE_EXPIRED"
	IntentOpen                     Code = "INTENT_OPEN"
	IntentClosed                   Code = "INTENT_CLOSED"
	CapCalls                       Code = "CAP_CALLS"
	CapAggregate                   Code = "CAP_AGGREGATE"
	OutputBudget                   Code = "OUTPUT_BUDGET"
	QualificationMissing           Code = "QUALIFICATION_MISSING"
	ProviderNoCredit               Code = "PROVIDER_NO_CREDIT"
	TransportRefused               Code = "TRANSPORT_REFUSED"
	WallClockSpent                 Code = "WALL_CLOCK_SPENT"
	ProviderRejected               Code = "PROVIDER_REJECTED"
	ProviderNoAnswer               Code = "PROVIDER_NO_ANSWER"
	ProviderRejectedBillingUnknown Code = "PROVIDER_REJECTED_BILLING_UNKNOWN"
	ProviderTimeout                Code = "PROVIDER_TIMEOUT"
	PollFailed                     Code = "POLL_FAILED"
	ProviderFailedBillingUnknown   Code = "PROVIDER_FAILED_BILLING_UNKNOWN"
	RestartOutcomeUnknown          Code = "RESTART_OUTCOME_UNKNOWN"
	RestartAfterAccept             Code = "RESTART_AFTER_ACCEPT"
	RedirectRefused                Code = "REDIRECT_REFUSED"
	PollURLMismatch                Code = "POLL_URL_MISMATCH"
	JobMismatch                    Code = "JOB_MISMATCH"
	ProviderMalformed              Code = "PROVIDER_MALFORMED"
	UsageUnreadable                Code = "USAGE_UNREADABLE"
	DownloadHostNotAllowed         Code = "DOWNLOAD_HOST_NOT_ALLOWED"
	OutputCountMismatch            Code = "OUTPUT_COUNT_MISMATCH"
	OutputTypeMismatch             Code = "OUTPUT_TYPE_MISMATCH"
	OutputTooLarge                 Code = "OUTPUT_TOO_LARGE"
	UsageDisagreement              Code = "USAGE_DISAGREEMENT"
	FetchFailed                    Code = "FETCH_FAILED"
	ResultExpired                  Code = "RESULT_EXPIRED"
	FetchInterrupted               Code = "FETCH_INTERRUPTED"
	OwnerReconciled                Code = "OWNER_RECONCILED"
	OwnerReopened                  Code = "OWNER_REOPENED"
	OwnerReleased                  Code = "OWNER_RELEASED"
)

// Some codes have different answers at different protocol stages.
// Membership here says only that a code is in the wire vocabulary.
var listedCodes = map[Code]struct{}{
	Malformed:                      {},
	EnvelopeUnknown:                {},
	BadSignature:                   {},
	ClockRollback:                  {},
	Quarantined:                    {},
	StaleOperation:                 {},
	ReleasePending:                 {},
	Retired:                        {},
	OutputDamaged:                  {},
	AttemptUnknown:                 {},
	OutputUnknown:                  {},
	RateLimited:                    {},
	ReceiptLimit:                   {},
	BrokerDown:                     {},
	JobRefMismatch:                 {},
	TrialRecoveryUnqualified:       {},
	EnvelopeDigestMismatch:         {},
	StoreStale:                     {},
	SuccessorUnverifiable:          {},
	SuccessorConflict:              {},
	SuccessorNotFrozen:             {},
	SuccessorMismatch:              {},
	SuccessorExceedsRemaining:      {},
	OwnerSignature:                 {},
	OwnerNamespace:                 {},
	OwnerPrincipal:                 {},
	OwnerKey:                       {},
	BrokerMismatch:                 {},
	GateKeyMismatch:                {},
	PrepaidPolicy:                  {},
	CredentialLabelUnknown:         {},
	CredentialKind:                 {},
	CredentialPolicy:               {},
	PackNotInstalled:               {},
	PackUnsupported:                {},
	PackNotQualified:               {},
	QualificationExceedsPack:       {},
	TrialCap:                       {},
	EnvelopeExceedsPack:            {},
	EnvelopeLifetime:               {},
	ReconcileStale:                 {},
	ReconcileNotOpen:               {},
	ReconcileOutOfRange:            {},
	ReleaseNotQuarantined:          {},
	ReleaseStale:                   {},
	ReleaseCountersMismatch:        {},
	AttemptReplay:                  {},
	AlreadySettled:                 {},
	Superseded:                     {},
	AttemptInFlight:                {},
	RegistrationConflict:           {},
	AttemptConflict:                {},
	ReceiptFork:                    {},
	LedgerBindingMismatch:          {},
	QargiStop:                      {},
	ReceiptCapReached:              {},
	ReceiptSequenceGap:             {},
	PackMismatch:                   {},
	ModelNotAllowed:                {},
	OperationMismatch:              {},
	RequestDigestMismatch:          {},
	HostNotAllowed:                 {},
	BodyFieldNotAllowed:            {},
	BodyInvalid:                    {},
	BoundImages:                    {},
	BoundSize:                      {},
	BoundReferences:                {},
	BoundFormat:                    {},
	OutputSlotsMismatch:            {},
	UnitMismatch:                   {},
	CapPerCall:                     {},
	DeclaredBelowDerived:           {},
	EnvelopeStopped:                {},
	StaleRequest:                   {},
	EnvelopeExpired:                {},
	IntentOpen:                     {},
	IntentClosed:                   {},
	CapCalls:                       {},
	CapAggregate:                   {},
	OutputBudget:                   {},
	QualificationMissing:           {},
	ProviderNoCredit:               {},
	TransportRefused:               {},
	WallClockSpent:                 {},
	ProviderRejected:               {},
	ProviderNoAnswer:               {},
	ProviderRejectedBillingUnknown: {},
	ProviderTimeout:                {},
	PollFailed:                     {},
	ProviderFailedBillingUnknown:   {},
	RestartOutcomeUnknown:          {},
	RestartAfterAccept:             {},
	RedirectRefused:                {},
	PollURLMismatch:                {},
	JobMismatch:                    {},
	ProviderMalformed:              {},
	UsageUnreadable:                {},
	DownloadHostNotAllowed:         {},
	OutputCountMismatch:            {},
	OutputTypeMismatch:             {},
	OutputTooLarge:                 {},
	UsageDisagreement:              {},
	FetchFailed:                    {},
	ResultExpired:                  {},
	FetchInterrupted:               {},
	OwnerReconciled:                {},
	OwnerReopened:                  {},
	OwnerReleased:                  {},
}

// Listed reports whether the broker can return c as a §10 code.
func (c Code) Listed() bool {
	_, ok := listedCodes[c]
	return ok
}
