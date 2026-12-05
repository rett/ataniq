package homeclient

import (
	"context"

	"ataniq/internal/assignment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// WithFreshHeldLedger repeats the authenticated launch check on the open
// connection. It holds the bind lane from the fetch through use, so another
// check cannot replace the fetched snapshot before WithHeldLedger locks it.
func (c *Client) WithFreshHeldLedger(ctx context.Context, use func(homegate.LedgerHead, map[assignment.Key]assignment.Row) error) error {
	if e := c.acquire(ctx, false); e != nil {
		return e
	}
	defer c.release(false)
	c.mu.Lock()
	conn, sess := c.conn, c.session
	c.mu.Unlock()
	if conn != nil && !ended(conn) {
		if err := c.check(ctx, conn, sess); err != nil {
			return err
		}
	}
	// With no live connection the admission check reports its reason and
	// never calls use. Only LaunchCheck can connect, under this same lane.
	return c.WithHeldLedger(use)
}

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
