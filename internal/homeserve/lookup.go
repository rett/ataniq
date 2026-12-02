package homeserve

import (
	"context"

	"ataniq/internal/checkpoint"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
)

// replyReserve is the room a lookup page leaves in its frame for the reply's
// home_sig member: an SSHSIG armor of an Ed25519 signature is well under it.
const replyReserve = 2 << 10

// LookupLaunch serves lookup-launch from the log, whatever the witness view
// and the activation record (N1 section 2.4): by request ID, the stored record
// or none, or a page of the records after a sequence. A page is cut to the
// longest prefix, of one record at least, whose reply fits a frame, so a client
// that asks for 64 gets fewer rather than too-large. Each record is the stored
// line without its LF.
func (b *Backend) LookupLaunch(ctx context.Context, s homegate.Session, req homegate.LookupLaunchRequest) (homegate.LookupLaunchBody, error) {
	if b.isFenced() {
		return homegate.LookupLaunchBody{}, refusedFenced()
	}
	if req.RequestID != "" {
		line, head, found, err := b.cfg.Store.LookupLaunch(ctx, req.RequestID)
		if err != nil {
			return homegate.LookupLaunchBody{}, b.refuse(err)
		}
		body := homegate.LookupLaunchBody{Records: []homegate.Raw{}, Head: wireHead(head)}
		if found {
			body.Records = append(body.Records, trimLF(line))
		}
		return body, nil
	}
	if req.Since == nil || req.Limit == nil || *req.Limit < 1 || *req.Limit > homegate.MaxLookupLimit {
		return homegate.LookupLaunchBody{}, refusal(homegate.CodeMalformed, "lookup-launch: expected a request ID, or since with a limit of 1 to 64", false, 0)
	}
	lines, head, err := b.cfg.Store.LaunchesSince(ctx, uint64(*req.Since), int(*req.Limit))
	if err != nil {
		return homegate.LookupLaunchBody{}, b.refuse(err)
	}
	records := make([]homegate.Raw, len(lines))
	for i, line := range lines {
		records[i] = trimLF(line)
	}
	body := homegate.LookupLaunchBody{Records: records, Head: wireHead(head)}
	body.Records = records[:fitPage(req.Seq, body)]
	return body, nil
}

// fitPage returns how many records of body, one at least, fit one frame with
// the reply's seq and signature.
func fitPage(seq frame.Counter, body homegate.LookupLaunchBody) int {
	all := body.Records
	if len(all) <= 1 {
		return len(all)
	}
	room := frame.MaxFrame - replyReserve
	body.Records = []homegate.Raw{}
	base, err := frame.Marshal(homegate.LookupLaunchReplyBody{Seq: seq, LookupLaunchBody: body}, frame.MaxFrame)
	if err != nil {
		return 1
	}
	// The estimate: each record and its comma. The canonical form writes a
	// canonical line unchanged, so it is exact; the check below confirms it.
	n, size := 0, len(base)
	for n < len(all) && size+len(all[n])+1 <= room {
		size += len(all[n]) + 1
		n++
	}
	for n = max(n, 1); n > 1; n-- {
		body.Records = all[:n]
		raw, err := frame.Marshal(homegate.LookupLaunchReplyBody{Seq: seq, LookupLaunchBody: body}, frame.MaxFrame)
		if err == nil && len(raw) <= room {
			break
		}
	}
	return n
}

func wireHead(h checkpoint.LaunchHead) homegate.LaunchHead {
	return homegate.LaunchHead{Sequence: frame.Counter(h.Sequence), ChainHash: h.ChainHash}
}
