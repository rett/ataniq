- The install kit makes the egress proxy's own account and its socket and
  service units. The socket admits only 127.0.0.1, and the service denies local
  and private addresses. The kit starts neither. A host's own copy of a names
  file needs the three new `RENDER_EGRESS_` names, and `svc-users.sh --check`
  reports the account as missing until phase base has run again. The proxy
  refuses to run as any other account.
