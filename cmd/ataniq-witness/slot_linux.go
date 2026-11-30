package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/durable"
	"ataniq/internal/enrollment"
)

func slotCommand(ctx context.Context, admin cp.Administration, c config, store durable.Config, cmd command, out io.Writer) error {
	read := cp.ReadRequest{Slot: c.Slot}
	rand.Read(read.Challenge[:])
	v, err := admin.Read(ctx, read)
	if err != nil {
		return err
	}
	if v.Current.Slot != c.Slot || v.Current.Epoch != c.Identity.Epoch {
		return enrollmentRefusal("challenged slot or epoch differs from configuration")
	}
	if err := cp.VerifyView(store.Pin, read, v); err != nil {
		return err
	}
	homeID, err := cp.KeyID(store.HomePin)
	if err != nil || homeID != v.Current.HomeKeyID {
		return errIdentity
	}
	if cmd.op == "slot-read" {
		if cmd.archiveOut != "" {
			path, err := transferPath(cmd.archiveOut, c)
			if err != nil {
				return err
			}
			if err := enrollment.WriteHeadArchive(path, v.Current.Head); err != nil {
				if errors.Is(err, os.ErrExist) {
					return enrollmentRefusal("archive-out already exists; choose a new file")
				}
				return errFiles
			}
		}
		_, err := fmt.Fprintln(out, enrollment.FormatArchiveHead(v.Current.Head))
		return err
	}
	if cmd.op == "slot-status" {
		return slotStatus(ctx, admin, store, v.Current, out)
	}
	if cmd.op == "slot-policy" || cmd.op == "slot-reclaim-ack" {
		return controlCommand(ctx, admin, c, store, v.Current, cmd, out)
	}
	m := cp.Mutation{Expected: v.Current}
	rand.Read(m.ID[:])
	var receipt cp.Receipt
	var intent cp.Intent
	var op string
	switch cmd.op {
	case "slot-release":
		op, intent = "release", m
		receipt, err = admin.Release(ctx, m)
	case "slot-retire":
		q := cp.Retirement{Mutation: m, DispositionDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(cmd.asked)))}
		op, intent = "retire", q
		receipt, err = admin.Retire(ctx, q)
	default:
		return cp.ErrRefused
	}
	if err != nil {
		return err
	}
	witnessID, err := cp.KeyID(store.Pin)
	if err != nil {
		return err
	}
	body, err := intent.Body(witnessID)
	if err != nil {
		return err
	}
	if err := cp.MatchReceipt(store.Pin, c.Identity.Epoch, op, body, receipt); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s_receipt_digest=%s asked=%q\n", op, cp.ReceiptDigest(receipt), cmd.asked)
	return err
}

// controlCommand runs the owner's reclaim controls, slot-policy and
// slot-reclaim-ack. They have their own revision and receipt chain and never
// change the slot's state, so the compare-and-swap is on the control position
// of a freshly challenged slot status, not on the state. A command that would
// change nothing commits nothing and says so.
func controlCommand(ctx context.Context, admin cp.Administration, c config, store durable.Config, state cp.State, cmd command, out io.Writer) error {
	slots, ok := admin.(cp.SlotAdministration)
	if !ok {
		return cp.ErrRefused
	}
	info, err := readSlotInfo(ctx, slots, store, state)
	if err != nil {
		return err
	}
	m := cp.ControlMutation{Expected: info.Position(state.Slot)}
	rand.Read(m.ID[:])
	var receipt cp.Receipt
	var intent cp.Intent
	var op string
	if cmd.op == "slot-policy" {
		on := cmd.autoReclaim == "on"
		if info.AutoReclaim == on {
			_, err = fmt.Fprintf(out, "policy_set_committed=no reason=unchanged auto_reclaim=%s asked=%q\n", cmd.autoReclaim, cmd.asked)
			return err
		}
		q := cp.PolicySet{ControlMutation: m, AutoReclaim: on}
		op, intent = "policy-set", q
		receipt, err = slots.SetPolicy(ctx, q)
	} else {
		// The acknowledgement covers the reclaims the owner read in slot-status
		// and passed back, and only those: they must be the ones on this fresh
		// read. Without them nothing is acknowledged; the command shows what it
		// would cover and the command to run.
		seen := info.Seen()
		given, set, _ := cmd.seen()
		if set && given != seen {
			return &cp.Reason{Kind: cp.ReclaimsChanged}
		}
		if !info.Hold && info.SinceAck == 0 {
			_, err = fmt.Fprintf(out, "reclaim_ack_committed=no reason=nothing-to-acknowledge %s asked=%q\n", seenFields(seen), cmd.asked)
			return err
		}
		if !set {
			if _, err := fmt.Fprintf(out, "reclaim_ack_committed=no reason=seen-values-required %s asked=%q\nrun: ataniq-witness slot-reclaim-ack --config %s --asked %s --seen-count %d --seen-digest %s\n",
				seenFields(seen), cmd.asked, shellWord(cmd.configPath), shellWord(cmd.asked), seen.Count, seenDigest(seen)); err != nil {
				return err
			}
			return errAckUnconfirmed
		}
		q := cp.ReclaimAck{ControlMutation: m, Seen: seen}
		op, intent = "reclaim-ack", q
		receipt, err = slots.AckReclaim(ctx, q)
	}
	if err != nil {
		return err
	}
	witnessID, err := cp.KeyID(store.Pin)
	if err != nil {
		return err
	}
	body, err := intent.Body(witnessID)
	if err != nil {
		return err
	}
	if err := cp.MatchReceipt(store.Pin, c.Identity.Epoch, op, body, receipt); err != nil {
		return err
	}
	name := strings.ReplaceAll(op, "-", "_")
	if op == "policy-set" {
		_, err = fmt.Fprintf(out, "%s_receipt_digest=%s auto_reclaim=%s asked=%q\n", name, cp.ReceiptDigest(receipt), cmd.autoReclaim, cmd.asked)
		return err
	}
	if ack, ok := intent.(cp.ReclaimAck); ok {
		_, err = fmt.Fprintf(out, "%s_receipt_digest=%s %s asked=%q\n", name, cp.ReceiptDigest(receipt), seenFields(ack.Seen), cmd.asked)
		return err
	}
	_, err = fmt.Fprintf(out, "%s_receipt_digest=%s asked=%q\n", name, cp.ReceiptDigest(receipt), cmd.asked)
	return err
}

// seenFields prints the reclaims an acknowledgement covers in the spelling of
// its --seen-count and --seen-digest options.
func seenFields(s cp.ReclaimsSeen) string {
	return fmt.Sprintf("seen_count=%d seen_digest=%s", s.Count, seenDigest(s))
}

func seenDigest(s cp.ReclaimsSeen) string {
	if s.Digest == "" {
		return "none"
	}
	return s.Digest
}

// errAckUnconfirmed is the refusal of a slot-reclaim-ack made without the
// reclaims the owner saw: it printed them, and acknowledged nothing.
const errAckUnconfirmed enrollmentRefusal = "nothing was acknowledged: run the command printed above, with the --seen-count and --seen-digest of the reclaims you checked"

// shellWord quotes s for the owner's shell when it needs it, so the command
// the witness prints can be run as printed.
func shellWord(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// seen is the reclaims the owner passed to slot-reclaim-ack: set says whether
// it passed any, and ok whether what it passed is well formed. The count and the
// digest come together; "none" stands for no reclaim digest yet.
func (c command) seen() (seen cp.ReclaimsSeen, set, ok bool) {
	if c.seenCount == "" && c.seenDigest == "" {
		return seen, false, true
	}
	count, err := strconv.ParseUint(c.seenCount, 10, 64)
	if err != nil || c.seenCount != strconv.FormatUint(count, 10) {
		return seen, false, false
	}
	digest := c.seenDigest
	if digest == "none" {
		digest = ""
	} else if _, err := hex.DecodeString(digest); err != nil || len(digest) != 64 || digest != strings.ToLower(digest) {
		return seen, false, false
	}
	seen = cp.ReclaimsSeen{Count: count, Digest: digest}
	return seen, true, (count == 0 || digest != "")
}
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// readSlotInfo is a freshly challenged, signed read of the slot's bookkeeping,
// checked against the pinned witness key and the configured slot and epoch.
func readSlotInfo(ctx context.Context, slots cp.SlotAdministration, store durable.Config, state cp.State) (cp.SlotInfo, error) {
	q := cp.ReadRequest{Slot: state.Slot}
	rand.Read(q.Challenge[:])
	v, err := slots.SlotStatus(ctx, q)
	if err != nil && !errors.Is(err, cp.ErrUnavailable) {
		return cp.SlotInfo{}, err
	}
	info, verr := cp.VerifySlotView(store.Pin, cp.OpSlotStatus, q, v)
	if verr != nil && !errors.Is(verr, cp.ErrUnavailable) {
		return cp.SlotInfo{}, verr
	}
	if v.Current.Slot != state.Slot || v.Current.Epoch != state.Epoch {
		return cp.SlotInfo{}, enrollmentRefusal("challenged slot or epoch differs from configuration")
	}
	return info, nil
}

// slotStatus prints the slot's reclaim bookkeeping from a freshly challenged
// signed read: what the owner needs to see before acknowledging. The last two
// fields, seen_count and seen_digest, repeat reclaims_since_ack and
// last_reclaim_receipt in the spelling of slot-reclaim-ack's options, to copy
// across as they are.
func slotStatus(ctx context.Context, admin cp.Administration, store durable.Config, state cp.State, out io.Writer) error {
	slots, ok := admin.(cp.SlotAdministration)
	if !ok {
		return cp.ErrRefused
	}
	info, err := readSlotInfo(ctx, slots, store, state)
	if err != nil {
		return err
	}
	return writeSlotStatus(out, info)
}

// writeSlotStatus prints the one line. Every identifier a home chose (the boot
// identifiers and the launch log's) is printed quoted: a record that an earlier
// witness stored may hold a space or a control character.
func writeSlotStatus(out io.Writer, info cp.SlotInfo) error {
	last := "none"
	if info.LastLaunch != nil {
		last = fmt.Sprintf("%q@%d", info.LastLaunch.LogID, info.LastLaunch.Sequence)
	}
	field := func(s string) string {
		if s == "" {
			return "none"
		}
		return s
	}
	_, err := fmt.Fprintf(out, "auto_reclaim=%s notice=%s hold=%s hold_next_claim=%s reclaims=%d reclaims_since_ack=%d cap=%d last_class=%s boot_id=%q previous_boot_id=%q last_reclaim_receipt=%s launch_logs=%d last_launch=%s lease_remaining_seconds=%d control_revision=%d control_receipt=%s %s\n",
		map[bool]string{true: "on", false: "off"}[info.AutoReclaim], map[bool]string{true: "ready", false: "not-ready"}[info.NoticeReady],
		yesNo(info.Hold), yesNo(info.HoldNext), info.Reclaims, info.SinceAck, info.Cap, field(info.LastClass), info.BootID, info.PrevBoot,
		field(info.LastDigest), info.LaunchLogs, last, int64(info.Remaining/time.Second), info.ControlRevision, field(info.ControlDigest), seenFields(info.Seen()))
	return err
}
