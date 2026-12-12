package rbstate

import (
	"encoding/json"
	"errors"
	"fmt"

	"ataniq/internal/renderbroker/rbrecord"
)

// add takes the signed bytes from the candidate entry. For a release,
// after is the final summary in the pending plan.
func (ev *Evidence) add(id string, before, after *Summary, entry *Entry) error {
	var old int64
	if before != nil && before.Head != nil {
		old = before.Head.Sequence
	}
	if after.Head == nil || after.Head.Sequence <= old {
		return nil
	}
	end := after.Head.Sequence
	if old < 0 || end > int64(len(entry.Receipts)) {
		return fmt.Errorf("envelope %s: receipts (%d, %d] outside stored chain", id, old, end)
	}
	receipts := entry.Receipts[old:end:end]
	for i, raw := range receipts {
		var receipt rbrecord.Receipt
		if err := json.Unmarshal(raw, &receipt); err != nil {
			return fmt.Errorf("envelope %s receipt %d: %w", id, old+int64(i)+1, err)
		}
		if digest := namedRecord(&receipt); digest != "" {
			record, ok := entry.OwnerRecords[digest]
			if !ok {
				return fmt.Errorf("envelope %s receipt %d: missing owner record %s", id, old+int64(i)+1, digest)
			}
			if ev.OwnerRecords == nil {
				ev.OwnerRecords = make(map[string]json.RawMessage)
			}
			ev.OwnerRecords[digest] = record
			if receipt.Kind == "reconcile" {
				var rec rbrecord.Reconcile
				if err := json.Unmarshal(record, &rec); err != nil {
					return err
				}
				if rec.Attempt != nil {
					n := int64(rec.Attempt.PriorReceipt.Sequence)
					if n >= 1 && n <= old {
						if ev.Prior == nil {
							ev.Prior = map[string][]json.RawMessage{}
						}
						ev.Prior[id] = entry.Receipts[n-1 : old : old]
					}
				}
			}
		}
	}
	if ev.Receipts == nil {
		ev.Receipts = make(map[string][]json.RawMessage)
	}
	ev.Receipts[id] = receipts
	return nil
}

// WitnessRefusal is a definitive rejection of a prepare, before any write.
type WitnessRefusal rbrecord.Code

func (e WitnessRefusal) Error() string { return string(e) }
func WitnessRefusalCode(err error) (rbrecord.Code, bool) {
	var refused WitnessRefusal
	if errors.As(err, &refused) {
		return rbrecord.Code(refused), true
	}
	return "", false
}
