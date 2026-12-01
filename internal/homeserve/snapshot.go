package homeserve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"slices"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// Snapshot serves the rows of the keys asked for ("all", or a list), the
// ledger and launch log heads, the latest launch of each role, the witness view
// and the activation (N1 section 2.5). It is
// served whatever the view's age, and without a view at all, so the daemon's
// catch-up runs whenever the home answers (N1 section 2.8). With a nonce, and a
// read left in the bucket, the view is a fresh read bound to the connection's
// challenge of the nonce.
func (b *Backend) Snapshot(ctx context.Context, s homegate.Session, req homegate.SnapshotRequest) (homegate.SnapshotBody, error) {
	if b.isFenced() {
		return homegate.SnapshotBody{}, refusedFenced()
	}
	all := string(req.Keys) == `"all"`
	var asked []assignment.Key
	if !all {
		if err := frame.Unmarshal(req.Keys, &asked, frame.MaxFrame); err != nil || asked == nil {
			return homegate.SnapshotBody{}, refusal(homegate.CodeMalformed, `keys: expected "all" or an array of keys`, false, 0)
		}
	}
	var nonce []byte
	if req.Nonce != "" {
		n, err := hex.DecodeString(req.Nonce)
		if err != nil || len(n) != 32 {
			return homegate.SnapshotBody{}, refusal(homegate.CodeMalformed, "nonce: expected 32 bytes of lower-case hex", false, 0)
		}
		nonce = n
	}

	// The witness first, so the ledger and log below are at least as new as
	// the view.
	var (
		view           enrollment.WitnessRead
		bound, hasView bool
	)
	if nonce != nil {
		var err error
		if view, bound, hasView, err = b.read(ctx, s.Challenge(nonce)); err != nil {
			return homegate.SnapshotBody{}, err
		}
	} else {
		view, hasView = b.cfg.Store.LastWitnessView()
	}

	ledger, err := b.cfg.Store.Ledger()
	if err != nil {
		return homegate.SnapshotBody{}, b.refuse(err)
	}
	keys := asked
	if all {
		keys = ledger.Keys()
	}
	rows, err := snapshotRows(ledger, keys)
	if err != nil {
		return homegate.SnapshotBody{}, err
	}
	lines, head, err := b.cfg.Store.LatestLaunches(ctx)
	if err != nil {
		return homegate.SnapshotBody{}, b.refuse(err)
	}
	latest := make(map[string]homegate.Raw, len(lines))
	for _, line := range lines {
		r, err := launchrec.Decode(line)
		if err != nil {
			return homegate.SnapshotBody{}, refusal(homegate.CodeHomeClosed, "a latest launch record does not decode", true, 0)
		}
		if _, dup := latest[r.Role]; dup {
			return homegate.SnapshotBody{}, refusal(homegate.CodeHomeClosed, "two latest launches name one role", true, 0)
		}
		latest[r.Role] = homegate.Raw(trimLF(line))
	}
	at := ledger.Checkpoint()
	return homegate.SnapshotBody{
		Ledger:       homegate.LedgerHead{Sequence: frame.Counter(at.Sequence), Digest: at.Digest},
		Rows:         rows,
		LaunchLog:    wireHead(head),
		LatestLaunch: latest,
		Witness:      b.wireView(view, hasView, bound),
		// No activation record is read yet: nothing managed may start.
		Activation: homegate.Activation{Present: false, Digest: ""},
	}, nil
}

// snapshotRows returns the rows of keys, sorted by key and without a repeat. A
// key with no row is left out. The envelope is empty in stage 1.
func snapshotRows(ledger assignment.Ledger, keys []assignment.Key) ([]homegate.SnapshotRow, error) {
	keys = slices.Clone(keys)
	slices.SortFunc(keys, compareKeys)
	keys = slices.Compact(keys)
	rows := make([]homegate.SnapshotRow, 0, len(keys))
	for _, k := range keys {
		row, ok := ledger.Row(k)
		if !ok {
			continue
		}
		head, err := frame.Marshal(row.Head, frame.MaxFrame)
		if err != nil {
			return nil, refusal(homegate.CodeHomeClosed, "a row's head does not encode", true, 0)
		}
		holder, err := frame.Marshal(row.Holder, frame.MaxFrame)
		if err != nil {
			return nil, refusal(homegate.CodeHomeClosed, "a row's holder does not encode", true, 0)
		}
		rows = append(rows, homegate.SnapshotRow{Head: head, Holder: holder, PublicDigest: row.PublicDigest, Envelope: ""})
	}
	return rows, nil
}

func compareKeys(a, b assignment.Key) int {
	return cmp.Or(cmp.Compare(a.Home, b.Home), cmp.Compare(a.Project, b.Project), cmp.Compare(a.Role, b.Role))
}

func trimLF(line []byte) []byte {
	return bytes.Clone(bytes.TrimSuffix(line, []byte("\n")))
}
