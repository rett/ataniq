- The managed desk can stop the exact launch shown in its directory. A normal
  stop requires a control window. The rate-limited brake also works with the
  home offline. Both return a journaled command receipt.
  The managed desk protocol adds seat-decided start requests, single-use grants
  and recoverable start receipts. The dev daemon refuses a start request with
  `policy-unavailable` while the planner lacks a verified launch-policy
  judgment. Its waiver deadline applies to desk requests, approvals and starts.
