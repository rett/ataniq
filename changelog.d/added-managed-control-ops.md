- The managed desk can stop the exact launch shown in its directory. A normal
  stop requires a control window. The rate-limited brake also works with the
  home offline. Both return a journaled command receipt.
  The managed desk protocol adds seat-decided start requests, single-use grants
  and recoverable start receipts. Start requests require a verified launch-policy
  judgment.
  The dev build retires the temporary root command
  `ataniqd devlaunch request-start`. Its waiver deadline applies to desk
  requests, approvals and starts.
