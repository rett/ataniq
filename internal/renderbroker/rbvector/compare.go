package rbvector

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

var outboundFields = fields{"op": enum("submit", "poll", "fetch"), "method": str, "url": str,
	"auth_header": nullable(str), "content_type": nullable(str), "body_sha256": nullable(str)}

func signed(format string) rule {
	return func(v any) error {
		obj, ok := v.(Object)
		if !ok || obj["format"] != format {
			return fmt.Errorf("expected %s", format)
		}
		// The vector grammar includes both new send-time refusal codes.
		// Validate the remaining fields with the shared record schema.
		// Keep the original code and signature for the wire comparison.
		if format == "render-receipt/1" && (obj["code"] == "TRANSPORT_REFUSED" || obj["code"] == "WALL_CLOCK_SPENT") {
			obj = maps.Clone(obj)
			obj["code"] = nil
		}
		wire, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		_, err = rbrecord.Decode(wire)
		return err
	}
}

var counters = fields{"calls": num, "settled": num, "reserved_open": num}

func lookup(v any) error {
	obj, _ := v.(Object)
	if _, ok := obj["predecessor"]; ok {
		return fields{"predecessor": ref.check, "spent": counters.check, "witnessed": fields{
			"counters": counters.check, "head": nullable(fields{"sequence": num, "sha256": str}.check),
			"stops": array(fields{"sequence": num, "code": str}.check),
		}.check}.check(v)
	}
	return fields{"attempt_id": str, "audit_sequence": num, "envelope_sha256": str, "job_id": nullable(str),
		"job_ref": nullable(str), "key_label": str, "recorded": boolean, "vendor": str,
		"terms": fields{"declared_on": str, "plan_tier": str, "source": str, "url": str}.check}.check(v)
}

var answerFields = fields{
	"answer": enum("qualified", "ack", "admitted", "pending", "polling", "receipt", "stored", "history", "output", "lookup", "error", "crash", "recovered", "ok", "restored"),
	"handle": nullable(str), "code": nullable(str), "envelope_state": nullable(str),
	"ack": nullable(signed("render-registration/1")), "receipts": array(signed("render-receipt/1")),
	"history": nullable(array(signed("render-receipt/1"))), "returned": array(num), "next_sequence": nullable(num),
	"outbound": array(outboundFields.check), "lookup": nullable(lookup),
	"output": nullable(fields{"body_b64": str, "media_type": str, "sha256": str, "size": num, "slot": str}.check),
}

func checkAnswer(v any) error { return answerFields.check(v) }

// Compare compares entire wire objects. In particular, missing, null and []
// remain distinct on unsigned replies, and array order and signatures count.
func Compare(want, got []byte) error {
	w, err := rbjson.Canonicalize(want)
	if err != nil {
		return fmt.Errorf("expected answer: %w", err)
	}
	g, err := rbjson.Canonicalize(got)
	if err != nil {
		return fmt.Errorf("actual answer: %w", err)
	}
	if bytes.Equal(w, g) {
		return nil
	}
	i := 0
	for i < min(len(w), len(g)) && w[i] == g[i] {
		i++
	}
	start := max(0, i-30)
	return fmt.Errorf("canonical byte %d: want %s, got %s", i, w[start:min(len(w), i+80)], g[start:min(len(g), i+80)])
}

func compareObjects(want Object, got any) error {
	w, err := json.Marshal(want)
	if err != nil {
		return err
	}
	g, err := json.Marshal(got)
	if err != nil {
		return err
	}
	return Compare(w, g)
}
