- Before installing a managed daemon that predates enrollment checks, run
  `ataniqd check-legacy-rollback --managed CONFIG` with the installed daemon
  and the service stopped. A spent bootstrap marker blocks rollback even when
  the old daemon would see an empty key list.
