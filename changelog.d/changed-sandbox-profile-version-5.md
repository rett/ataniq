- The sandbox profile is version 5 and names its network policy. Managed starts
  use `drop-local/1`: IPv4 only, one fixed resolver line and DNS through the
  host's stub resolver, so the host needs a resolver at `127.0.0.53`. Scratch,
  canary and qualification starts keep `open`, the network they had. Every
  pinned profile digest must be made again, and a managed inputs file needs the
  policy's egress text and egress revision on its card: the holder, the starter
  and the prepare step refuse an older card. The policy lists the addresses to
  deny, and the address filter that the launcher sets on the lead's systemd unit
  blocks them.
