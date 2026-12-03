package clientapi

import "encoding/json"

// DecodeRevocationReceipt checks the effect against the operation the desk
// confirmed. Only the two journal health words may reach the broker.
func DecodeRevocationReceipt(op string, raw json.RawMessage) (RevocationReceipt, error) {
	fields, ok := strictObject(raw, "effect", "journal")
	effect, _ := strictString(fields["effect"])
	journal, _ := strictString(fields["journal"])
	if !ok || (journal != "available" && journal != "unavailable") {
		return RevocationReceipt{}, ErrBadResponse
	}
	if (op == OpWindowClose && effect == "closed") || (op == OpDeskLock && effect == "locked") {
		return RevocationReceipt{Effect: effect, Journal: journal}, nil
	}
	return RevocationReceipt{}, ErrBadResponse
}
