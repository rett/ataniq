#!/usr/bin/env python3
"""Recompute the golden constants of launches.v1.jsonl outside Go.

Run from the repository root:
    python3 -I internal/assignment/launchrec/testdata/check_golden.py

It prints the header hash, and for each record its chain hash, tuple digest and
the holder and workload unit names. The lines are the constants of
golden_test.go. The hashes use only hashlib; the tuple digest is built from the
written layout of the U1 tuple (domain, then version, authority, incarnation,
role, role epoch, intent, parent epoch and parent intent, each as a 4-byte
big-endian length and its bytes), not from any Go code.
"""
import hashlib
import json
import os
import struct

here = os.path.dirname(os.path.abspath(__file__))
with open(os.path.join(here, "launches.v1.jsonl"), "rb") as f:
    lines = f.read().split(b"\n")
assert lines[-1] == b"" and len(lines) == 5, "header, three records and a final LF"
header, records = lines[0], lines[1:4]

print("headerHash", hashlib.sha256(header).hexdigest())
for line in records:
    chain = hashlib.sha256(b"ataniq.launch.chain.v1\x00" + line).hexdigest()
    r = json.loads(line)
    parent = r["parent"]
    members = [
        "2", r["holder"]["authority"], r["holder"]["incarnation"], r["role"],
        r["role_epoch"], r["launch_intent"],
        parent["role_epoch"] if parent else "", parent["launch_intent"] if parent else "",
    ]
    data = b"ataniq.unit.v2\x00"
    for m in members:
        b = m.encode()
        data += struct.pack(">I", len(b)) + b
    digest = hashlib.sha256(data).hexdigest()
    stem = digest[:32]
    print("record", r["sequence"], "chain", chain, "digest", digest,
          "holder", "ataniq-m2-%s-holder.service" % stem,
          "workload", "ataniq-m2-%s-workload.service" % stem)
    assert r["unit"]["tuple_digest"] == digest, "the record's unit.tuple_digest differs"
    assert r["unit"]["name"] == "ataniq-m2-%s-holder.service" % stem, "the record's unit.name differs"
