- With `--provider-host` the dev unit proof also asks the egress proxy for a
  tunnel to a name that is not listed, `egress-refusal-check.invalid`. The new
  case `net-proxy-refusal` passes only on status 403 with the policy's signature.
