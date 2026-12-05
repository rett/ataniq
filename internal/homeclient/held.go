package homeclient

import (
	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// WithHeldLedger admits a read of the last snapshot under the key-less start
// gate. It orders use of the checkpoint and rows with snapshot replacement.
// use must not call back into the client. No home request is made.
func (c *Client) WithHeldLedger(use func(homegate.LedgerHead, map[assignment.Key]assignment.Row) error) error {
	entries, err := c.loadEntries()
	if err != nil {
		return registryRefusal(err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.refusalLocked(entries, c.cfg.Clock.BoottimeNS(), nil, nil, nil); e != nil {
		return e
	}
	rows := make(map[assignment.Key]assignment.Row, len(c.snap.Rows))
	for _, raw := range c.snap.Rows {
		var head assignment.Head
		if err := frame.Unmarshal(raw.Head, &head, frame.MaxFrame); err != nil {
			return fail(ReasonRowMissing, "a row of the snapshot does not decode")
		}
		if _, found := rows[head.Key]; found {
			return fail(ReasonRowMissing, "the snapshot has two rows for one key")
		}
		row, e := decodeRow(head, raw)
		if e != nil {
			return e
		}
		rows[head.Key] = row
	}
	return use(c.snap.Ledger, rows)
}
