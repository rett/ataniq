- A read-only check of the service-user layout of an AI host,
  `deploy/ai-host/svc-users/svc-users.sh`, for the owner's sitting S5: it
  judges the accounts and groups of the managed path, the root-owned trust root
  and its digest and instance files, the runtime folders and sockets, the units,
  the polkit rules and Yama, from one listing of the host, and prints plain
  steps for each finding, never a command. It creates, changes and starts
  nothing. Agents run only its `--self-test`, which judges saved listings in
  place.
