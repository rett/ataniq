- An idle render broker verifies its authority slot every 30 minutes. A
  matching mark keeps it running, a conflicting mark halts it immediately,
  and 24 hours without verified contact still halts paid calls. Replacing a
  full anchor store or re-provisioning the witness requires fresh broker keys,
  pins and envelopes for every broker. The anchor firewall sitting now includes
  updating the signed release's no-AI ruleset digest. A release switch also
  pauses broker slot reads before startup takes a generation. After a storage
  failure, `ataniq-witness anchor-status` reports that the store is broken.
- The authority-host anchor sitting now uses one release switch that carries both the anchor-aware witness and the new firewall digest, and says to stay in the same sitting without a reboot until then. Enrolling an existing broker key is stated to be for the first adoption only.
