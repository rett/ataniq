- With `--provider-host` the dev unit proof also asks the egress proxy for a
  tunnel to a name that is not listed, `egress-refusal-check.invalid`. The new
  case `net-proxy-refusal` passes only on status 403 with the policy's signature.
  The judged case `net-loopback-other-port` replaces the observation
  `net-dns-other-port`, which could come out only one way. It shows that the
  sandbox does not reach another port of the host's loopback address.
