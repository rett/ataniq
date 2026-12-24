# The render broker

The render broker, `ataniq-render`, holds the paid generator API keys of a host
and enforces the budget envelopes the owner signs, for the Qargi gates of the
managed leads. A lead never holds a key. Its gate sends the broker a signed
launch, the broker checks it against the owner's envelope, meters it, makes the
provider call with the key it holds and keeps the outputs and a signed receipt
of every step. There is one meter per host, and it lives in the broker.

This page is the operator and developer guide. The wire and record formats,
the admission order and the test vectors are the shared specification
(revision 19, vendored byte for byte under
`internal/renderbroker/testdata/render-broker/`: `formats.md` and `vectors/`).
That text is not edited here, and this page does not repeat it.

The broker is provisional and unqualified, and no release contains it. The
program and its witness are built only by `make devlaunch-build`, for the
scratch machine (`ataniq-render-devlaunch` and
`ataniq-render-witness-devlaunch`), and `make managed-build` leaves them out.
The install kit already writes the accounts, folders and units of the release
names, and never starts them.

### Upgrading the dev witness

Revision 19 requires a version 2 witness document. Each registration records
the accepting owner pin in the witness. A quarantine entry with no summary
has a null pin. A missing version, an older version or a malformed pin keeps
the broker down. With a version 1 document the render witness unit itself
fails to open its state. Every broker request returns `BROKER_DOWN` and the
broker writes nothing, including a generation increment.

After installing the binaries, the dev deploy helper runs `try-restart` on
services it found active, with the render witness, the broker and the egress
proxy last. The witness exits if it restarts against version 1 state. With
`Type=exec`, the restart can return success before the witness opens its
state. The deploy's smoke check can then fail after installation, or the
deploy can report success and the witness can fail just afterwards.

On scratch, the lead logs each root command. Follow the
[Restored AI host](#restored-ai-host) procedure with the dev names in this order.

1. On scratch, the lead stops the gate and operator sockets
   (`ataniq-dev-render.socket` and `ataniq-dev-render-operator.socket`).
   The lead then stops `ataniq-dev-render.service`, followed by
   `ataniq-dev-render-witness.socket` and `ataniq-dev-render-witness.service`.
   If the relay is in use, the lead stops `ataniq-dev-render-anchor-relay.service`.
   The lead keeps the machine running without a reboot until step 5.
2. Before the deploy, the owner installs or renews the dev waiver. The lead
   runs the deploy with the render units stopped. The helper skips their
   restarts, and it skips the waiver window check only when the egress proxy's
   service is stopped too. The lead checks that the deploy prints
   `pin waiver written`. This does not prove the dev waiver is current.
   An expired waiver causes a start refusal at step 5.
3. **Only with remote anchoring on**, the owner retires the old anchor slot
   on the authority host with `anchor-retire` and the saved fingerprint.
4. On scratch, the lead moves both the broker and witness state folders
   aside intact. Keep both as evidence. Never delete them.
5. The lead starts the relay if in use, then the witness socket and service,
   the gate and operator sockets, and the broker service. The witness and
   broker each refuse to start if the waiver is absent or expired. With
   remote anchoring on, the first broker start logs the new instance key
   and exits with `unknown-key`. The broker stays down until the lead
   restarts it in step 7 after enrollment. The lead reads the new instance
   public key and fingerprint from the broker journal.
6. **Only with remote anchoring on**, the owner enrolls the new instance
   key on the authority host and compares the returned fingerprint with
   the broker journal's `broker_key_id`.

   With or without remote anchoring, the owner re-pins the new fingerprint
   as `broker_key_id` on Qargi's side.
7. On scratch, the lead restarts the broker and re-provisions the operator
   configuration. The owner re-enters the provider credentials, and the lead
   restarts the broker to load them.
8. The owner signs a new envelope for the new instance key. On scratch, the
   lead registers it with `ataniq-render-devlaunch register FILE`.

If startup finds a witnessed envelope missing from the store, the witness
records `STORE_MISSING_ENVELOPE`. Restoring the entry leaves it quarantined
until the owner releases it. Before startup records the loss, replacing a
missing successor returns `SUCCESSOR_CONFLICT`.

## Where the code is

| Part | Package or command | What it does |
| --- | --- | --- |
| Core | `internal/renderbroker/{rbjson,rbsig,rbrecord,rbpack,rbstate,rbvector}` | The pure logic: canonical JSON, SSHSIG and Ed25519, records and codes, pack rules, the store and the three-step write, and the vector checker. Every vector passes against in-memory fakes. It takes the host through the injected interfaces of `rbstate.Deps` and never touches a file, a socket or a process (`TestCoreFence`). |
| Host keys | `internal/renderbroker/hostkey` | The broker's instance key and the owner pin file. |
| Store | `internal/renderbroker/diskstore` | The store and the witness domain as files, with an atomic commit point. |
| Witness | `internal/renderbroker/witnessd`, `cmd/ataniq-render-witness` | The witness process and the broker's client. |
| Sockets | `internal/renderbroker/ipc` | The gate socket, root's operator socket and the `enter_key` request. |
| Client | `internal/renderbroker/client` | One exchange with either socket: the hello checked against the broker's account, one request, one reply, under the server's bounds. Record files pass through unchanged. |
| Transport | `internal/renderbroker/transport` | The provider client: Varlink name resolution, exact-name pinning, refusal of local addresses. |
| Packs | `internal/renderbroker/packfs` | The root-owned packs folder, read by a no-follow walk. |
| Credentials | `internal/renderbroker/credstore` | The provider keys the owner entered. |
| Egress proxy | `internal/egressproxy`, `ataniq-render egress` | The managed leads' CONNECT proxy to a fixed list of names on port 443. It refuses before any dial, so a refused name is never resolved. It holds no key and no credential. It serves only the managed network policy's list, and refuses to serve while that policy has no egress proxy ([below](#the-egress-proxy)). |
| Service | `cmd/ataniq-render` | `ataniq-render serve`: assembles the parts and serves the sockets. The same program holds root's operator commands and the receipts read ([below](#operator-commands)). |

## Accounts

All names come from `internal/hostlayout`. The release names are shown; the dev
launch layout adds `-dev` to the accounts and the group (`ataniq-render-dev`,
`ataniq-render-witness-dev`, `ataniq-render-egress-dev`,
`ataniq-render-anchor-relay-dev` and `ataniq-render-gate-dev`) and names its
folders `ataniq-devlaunch-render...`.

| Account or group | Is | Rules |
| --- | --- | --- |
| `ataniq-render` | The broker's system account, with its own group | No login shell, no home folder (its passwd home is `/`), no supplementary group. The broker refuses to run as root or as any other account. |
| `ataniq-render-witness` | The witness's system account, with its own group | The same rules. The broker refuses to start when the witness's account is root or its own. |
| `ataniq-render-egress` | The egress proxy's system account, with its own group | The same rules. The proxy refuses to run as root or as any other account. |
| `ataniq-render-anchor-relay` | The anchor relay's system account, with its own group | The same rules. The relay refuses to run as root or as any other account, and refuses to start when the broker's account is root or its own. |
| `ataniq-render-gate` | The gate group | It has no member, ever. The group that owns the broker's run folder is what lets a process reach the gate socket. |

**The per-start supplementary group.** A managed workload gets the gate group
as one supplementary group of its unit at each start, from the launcher, and
only when root's managed inputs file of its lead names the gate folder in
`sources.render_gate_dir` (see
[the lead sandbox guide](lead-sandbox.md#the-file-system-view)). Nobody joins
the group by hand, and the read-only service-user check refuses any member of
it ([service users](../deploy/ai-host/svc-users/README.md)). Holding the group
only lets a process connect: the broker admits a peer by the gate peers file,
below.

## Folders and files

The install kit (phase base) makes the accounts, the state and run folders and
the units ([INSTALL.md](../deploy/ai-host/svc-users/INSTALL.md#the-render-brokers-units)).
The relay unit admits TCP only from the authority address in the host's names
file. Before starting it, the owner provisions its TLS identity, writes the
anchor pins and restricts the firewall to that peer and port.
Everything else here is the broker's own or root's configuration, which the
owner writes on an AI host and the lead writes on the scratch machine.

| Path (release names) | Owner and mode | Holds |
| --- | --- | --- |
| `/var/lib/ataniq-render` | `ataniq-render`, 0700 | The broker's state folder. It holds `broker.key` (the instance key), `store/` (the store domain, and the output bodies), `witness-anchor` (the last witness mark and any pending write) and `credentials/` (one file per provider key). Every file is 0600 and every folder 0700, none a link. |
| `/var/lib/ataniq-render-witness` | `ataniq-render-witness`, 0700 | The witness's state folder: `witness/` (the witness domain) and `journal` (its append-only hash chain). The broker cannot read or write it. |
| `/run/ataniq-render` | `root:ataniq-render-gate`, 0750 | The gate socket `render.sock`, 0660. |
| `/run/ataniq-render-operator` | `root:root`, 0711 | The operator socket `operator.sock`, 0600. The broker searches the folder to check the socket by its path and cannot list or write it. |
| `/run/ataniq-render-witness` | `root:ataniq-render`, 0750 | The witness socket `witness.sock`, 0660, owned by the witness account. |
| `/etc/ataniq/render-signers` | root, no group or world write | The owner pin. Root writes it by hand: the owner on an AI host, the lead on the scratch machine (dev names only). |
| `/etc/ataniq/render-packs` | root, 0755 | The installed packs, one folder per pack. Root installs them by hand: the owner on an AI host, the lead on the scratch machine (dev names only). The kit makes the folder empty. |
| `/etc/ataniq/render-gate-peers` | root, 0644 | The gate peers file. Root writes it by hand: the owner on an AI host, the lead on the scratch machine (dev names only). |
| `/usr/lib/ataniq/ataniq-render`, `/usr/lib/ataniq/ataniq-render-witness` | root | The executables. |

The state folders lie directly in `/var/lib`. The run folders come from
`tmpfiles.d`, not from the socket units, so each exists with its owner, group
and mode before its socket can start.

**Packs.** A pack names the hosts a job may reach and the pricing rules
(`generator-rules/1`). The broker loads every pack of the folder at its start
through a no-follow walk, and refuses the whole folder, so it never runs on a
partly loaded set, when any entry is a link, a special file, a mount point, a
file with a second link, not owned by root, or writable by group or others, or
when two names of one folder differ only in ASCII case or two packs have one
digest. A change to a pack takes a restart.

**The gate peers file** is one JSON object, `{"format":
"ataniq-render-gate-peers/1", "peers": [...]}`. Each peer has exactly the five
members `user`, `cgroup`, `below`, `project` and `role`: the account the peer
runs as, the control group of its unit (exactly, or with `below` true the unit
and every group below it), and the project and role its requests must carry.
A duplicate, unknown or missing member refuses the whole file. An empty list
admits no one. The broker reads it once, at its start.

A managed lead's workload unit has a new name at every launch, so an entry for
a lead names its workload account and its instance slice with `below` true, not
one unit. The recipe is in
[INSTALL.md](../deploy/ai-host/svc-users/INSTALL.md#the-render-brokers-units)
and, for the dev files, in
[the dev kit's README](../qualification/devlaunch/README.md#the-gate-peers-entry-of-a-lead).

## Sockets

| Socket | Path | Who connects | Serves |
| --- | --- | --- | --- |
| Gate | `/run/ataniq-render/render.sock` | A gate peer: a process of a listed account, whose control group, project and role match the peer's entry, and which the walk of `internal/peeradmit` admits | The gate's signed requests (launch, execute, status, complete, receipts, output, stop), and the owner-signed records (register, reconcile, lookup, release) and import. Root is never a gate peer. |
| Operator | `/run/ataniq-render-operator/operator.sock` | Root alone | The qualify, operator and `enter_key` requests, and the owner-signed records and import. |
| Witness | `/run/ataniq-render-witness/witness.sock` | The broker's account alone | The witness's read, genesis, prepare, commit and generation requests. |

The system manager makes all three (socket activation) and the programs
inherit them. A program checks the descriptor and the folders and never binds,
creates, changes or removes a file there. If the client cannot set the
connection deadline, it closes the socket and clears the encoded request
before sending any bytes. A connection carries one exchange:
the server reads the peer's credentials before it reads or writes a byte, sends
a hello with its own, reads one request, answers it and closes. A request is a
frame of a 4-byte length and canonical JSON, and a signed record travels as the
base64 of its exact bytes, so the broker judges the bytes the client sent.

## Keys

**The broker's key.** The broker makes its instance key, an Ed25519 key that
signs receipts and registration acknowledgements, on its first start, in its
state folder, and never overwrites it. At that start it prints once, to the
journal, the text the owner pins on Qargi's side:

```
ataniq-render: made the broker's instance key; pin it on qargi's side as broker_key_id:
broker_key_id SHA256:...
broker_public_key ssh-ed25519 ...
```

Read the pin from the journal after the first start. The broker also prints it
when a challenged read finds that its existing key has no authority slot.
Enrolling an existing key is only for the first adoption of the anchor. After an
anchor store replacement or a witness re-provisioning, never enroll an existing
key: start over with a new key, as described under the anchor's capacity.
The key is made before the broker looks for the owner pin, so the line is
printed even when that first start then stops because the pin file is missing.

The broker makes the key only for a new broker, whose store and witness are
both empty, and so only once it has reached its witness. When the key file is
missing but the store or the witness holds state, the broker refuses to start.
Once the [witness anchor check](#the-witness) passes, it reports a missing key
(`refused: the instance key is missing while the store holds state; the owner
restores it`, or the same about the witness) and makes no key: it never starts
under a new identity that Qargi has not pinned. Only the owner restores
`broker.key` and decides what follows.

**The owner pin.** `/etc/ataniq/render-signers` names the one owner key that
may sign the five owner records. It is one key line, and no other line but
blank ones and comments:

```
PRINCIPAL namespaces="render-envelope,render-reconcile,render-qualify,render-lookup,render-release" ssh-ed25519 BASE64 [COMMENT]
```

The option lists the five namespaces once each and nothing else, the key is
`ssh-ed25519`, the file is at most 4 KiB, owned by root, not writable by group
or others and not a link. The first store keeps the pin it was made with, and
the broker refuses to start when the file's pin is not the store's
`owner_pin`. A pin rotation is an operator change, not an edit of the file
alone ([formats.md](../internal/renderbroker/testdata/render-broker/formats.md),
section 1, "Order rule for rotations").

**The namespaces.** Every SSHSIG namespace the repository signs or verifies is
in one table, with its owner package, in `tests/namespace_registry_test.go`
(owner decision D7). The five `render-*` namespaces belong to
`internal/renderbroker/rbstate`. A namespace that is not in the table, or that
two packages use for different records, fails `./tests/ -run NamespaceRegistry`.

## The witness

The witness is a separate process under its own account and in its own state
folder. It holds the witness domain of the specification: per envelope, the
witnessed summary (digest, receipt head, counters, stops), the quarantine, the
pending release and the retirement, and globally the instance generation, the
clock floor and the policy. The broker's three-step write goes through it: the
witness records a prepared summary, the broker commits its store, and the
witness marks the summary committed. The broker takes no external action, such
as a provider call, before the entry is committed. The witness has no network
and one peer, the broker, and it refuses any change that would rewrite
history (the rules are listed in `internal/renderbroker/witnessd/doc.go`).

The broker and witness speak `render-witness/2`. At genesis the witness
records the broker instance's Ed25519 public key in its journal. A version
mismatch gives `ErrVersion`. An older dev witness journal without a genesis
key gives `ErrBrokerKey` and requires a fresh dev store and witness.

When a prepare advances a receipt head, the broker sends the receipts added
since the last committed head and the owner records they cite. The witness
checks each envelope binding, sequence, digest link and broker signature.
It independently verifies the owner's signature on each registration,
reconciliation and release. For a registration it hashes the supplied
configuration against its witnessed digest and takes the accepting pin
from that configuration. Before retiring a predecessor it checks the signed
successor against its own entries, including the predecessor's digest,
committed spend and any successor already bound to it. Reconciliations and
releases use the pin the witness recorded at registration, including after
an owner key rotation. For a settlement the witness follows the signed
receipt chain back to the attempt's latest receipt and frees its reservation.
It walks the stops from the witnessed base, reading any lift from the
reconciliation record whose digest the receipt names. The resulting head,
cumulative counters and stops must match the proposed summary. The same
checks apply when a pending release first proposes its final summary.
A failed proof leaves both the journal and witness document unchanged.

Before each witness save, the broker syncs the intended document digest to
`witness-anchor`. After the witness acknowledges the save, the broker records
the new head and clears the pending digest. At startup a version 1 anchor
counts as having no pending write. The next save writes version 2.

The running broker pins the journal sequence, head and document digest. A
witness that diverges from that pin gives `ErrForeign`, and requests answer
`BROKER_DOWN` until restart. At restart the broker accepts the anchored mark,
one pending write matching its recorded digest, or that write's abandon back
to the anchored document. Any other extension gives `ErrAhead`.

**Restores.**

- A restore of the broker's store alone leaves the witness ahead of the store.
  The startup checks find the store stale, or a witnessed envelope fenced, and
  quarantine it.
- A restore of the witness's folder alone leaves it behind the anchor the
  broker keeps in its own state folder. Startup then reports `ErrBehind` and
  the broker stays down.
- If the store holds state and `witness-anchor` is missing, startup stops with
  `refused: the witness anchor is missing while the store holds state; the owner decides what follows`.
  The first witness save writes the anchor before the first store save. If
  that start was interrupted between the saves, the store is still empty and
  startup can finish even if the anchor was removed.
- With the remote anchor configured, restoring matching copies of both folders
  succeeds only if the local journal still contains the authority's last
  accepted sequence and head. A shorter journal or a different head at that
  sequence gives `ErrBehind`. Wiping both folders and keeping the key fails
  the same check against the key's enrolled slot. The refusal precedes store
  cleanup, key creation and the next generation.
  If the check refuses a restored broker, preserve both folders and follow
  the start-over procedure in the [anchor sitting](#anchor-sitting).

The local file anchor still protects each witness exchange. The authority
anchor covers the journal through its last accepted advance. A restore newer
than that mark can forget the spend since the advance. With the link available,
the ordinary spend window is up to 30 minutes, plus delivery time. The window
is zero for an acknowledged registration, stop lift, release or successor
binding and for the generation of a serving broker. Each requires an accepted
advance before the owner receives success or the first gate connection is
served. The broker serializes advances and retries an uncertain delivery with
the identical signed record and predecessor.

Every 30 minutes an idle broker makes a challenged read of its slot. If the
verified mark differs from its accepted mark, it halts and logs both marks.
An accepted advance or a verified read matching the accepted mark starts a
new 24-hour period. During an outage the spend window grows until the next
accepted advance or the end of that period. At the limit the broker halts and new
paid calls answer `BROKER_DOWN`. An owner operation whose local commit could
not be confirmed also answers `BROKER_DOWN`. Retries continue in the
background. A signed refusal, including `anchor-behind` or
`anchor-conflict`, halts the broker immediately. The journal reports the
previous accepted and proposed marks. A challenged read also reports the
current authority mark when available. A halted broker needs a restart.

Each receipt declares the state after its decision. A stop stays unresolved
until a signed owner decision names its code and sequence. A stopped refusal
requires a preceding stop. Reopening requires an unresolved stop, and the
envelope opens only when the owner lifts the last one. History and retired
status report the state derived from the signed chain. A gate refuses a stop
list that disagrees with that chain, even if the witness holds the same list.

A forbidden receipt invalidates its envelope's chain even if an earlier broker
signed it and the witness committed it. At run time history, launch replay and
import answer `STORE_STALE`. Output answers `OUTPUT_DAMAGED`. At startup a
forbidden code or status yields `LEDGER_BINDING_MISMATCH`. An inconsistent
stop transition in an otherwise matching entry yields `STORE_INCONSISTENT`.
If the store loads, startup quarantines just the envelope with the forbidden
receipt or inconsistent stop. The broker continues serving healthy envelopes.

If a referenced envelope or output file is missing or its size or SHA-256
digest disagrees with the reference, the whole store fails to load
(`ErrDamaged`). At run time every operation that loads the domains answers
`BROKER_DOWN`. At startup the broker exits with `the store: ...` before it
can check any envelope.

Only a missing `store/root` file reads as an empty store. If `broker.key`
survives and the witness holds exactly the first document for this
configuration, startup finishes creating the store. For any other nonempty
witness it refuses with `refused: the store is empty but the witness holds a
broker's state: the store was lost or moved, and the owner decides what follows`.
The check that fences individual missing envelope IDs runs only after the
store loads.

The store and `broker.key` share a state folder. If that folder loses all its
contents while the witness holds state, startup stops at the key check with
`refused: the instance key is missing while the witness holds state; the owner restores it`.

The broker remembers one verified chain per envelope, keyed by the broker
signing key ID, envelope ID and canonical entry digest. The digest covers the
receipts and owner records. A successful walk or a committed writer transition
updates the memo. Every gate decision still compares the store and policy with
the witness. Reads check their required witnessed bindings before serving.

The owner preserves both domains and compares the provider's billing with the
last committed witnessed head and counters. If the store alone was damaged, a
valid store matching the current witness can support an owner-signed release
after recovery. If the witness committed the forbidden receipt, the owner can
register a signed successor under section 7.5 with the predecessor's committed
spend, including open reservations. The retired ledger retains the evidence.

## The anchor relay

`ataniq-render anchor-relay` runs on the AI host as `ataniq-render-anchor-relay`
(`ataniq-render-anchor-relay-dev` on scratch). The broker submits a signed
record or challenged read over a Unix socket. The relay checks the broker UID
and holds up to four connections for 25 seconds each. The authority witness
polls over mutually pinned TLS 1.3 and takes at most one request per poll.
The relay holds its TLS key. Only the broker can sign a record and only the
authority witness can sign its receipt. The relay can delay or withhold signed
bytes long enough to cause a refused start or a running broker halt. A plain
restart clears either once delivery resumes and the marks agree. The relay
can never make the broker accept a lower or forged mark. After a timeout the
broker client can submit the exact signed record again to recover its receipt.
A fresh read binds the held record to its challenge.

The relay reads `render-anchor-pins` in the build's configuration directory.
Root owns the file and its directory, and only root may write either.
The JSON object contains `authority_key` (an OpenSSH Ed25519 public key line),
`witness_tls_pin` (the lowercase hex SHA-256 of the witness TLS SPKI),
`epoch` (a positive decimal string), `listen` (local IP and TCP port),
`identity_dir` (absolute directory containing the relay's `cert.pem` and
`key.pem`) and `socket` (an absolute path in the relay's runtime directory).
The release runtime directory is `/run/ataniq-render-anchor-relay`, the dev
directory is `/run/ataniq-devlaunch-render-anchor-relay`. The relay owns
the directory. Its setgid bit and the broker's group give the broker access
to the mode 0660 socket. The authority host pins the relay's TLS identity
in the witness's anchor peer configuration.

### Anchor sitting

The owner does these steps as root on the named host. The examples use the
release unit names. Start the units only once a reviewed release has supplied
the render executables and the broker's ordinary configuration is in place.

1. **AI host.** In the root-owned host copy of the release names file, set
   `AUTHORITY_IP` to the authority witness's literal source IP and
   `ANCHOR_LISTEN_PORT` to the relay's unprivileged TCP port. If phase base
   ran before the relay existed, follow the [manual upgrade procedure](../deploy/ai-host/svc-users/INSTALL.md#upgrades-are-not-this-kits).
   Run phase base from the installed kit only if it has never run on this
   host. Read the plan, substitute its digest for `HEX`, apply it, then
   reload the units.

   ```sh
   sh install.sh --run --names NAMES_FILE --phase base
   sh install.sh --run --names NAMES_FILE --phase base --confirm HEX
   systemctl daemon-reload
   ```

2. **AI host.** Provision the relay's `cert.pem` and `key.pem` and write the
   six fields of `/etc/ataniq/render-anchor-pins` described above. Set the
   file to root:root, mode 0644. Its `listen` is `HOME_ADDRESS:ANCHOR_PORT`
   on this host. Pin the authority's signing key, epoch and witness TLS
   identity here. Record the relay's own TLS public-key fingerprint for the
   authority host. Allow inbound TCP to this port only from `AUTHORITY_IP`.
   [Relay identity and pin file](../deploy/ai-host/svc-users/INSTALL.md#the-anchor-relay)

3. **Authority host.** Follow the witness sitting to switch releases, configure
   the poll, allow its outbound port and initialize the anchor with the
   witness stopped. Start the witness. If you already have the broker's
   public key line and fingerprint, complete enrollment and check the slot
   now. For a new broker, return for enrollment after the next step. Enroll
   an existing broker key only when adopting the anchor for the first time,
   never after an anchor store replacement or witness re-provisioning.
   [Render-broker anchor](authority-host-witness.md#render-broker-anchor)

4. **AI host.** Start the relay first, then the broker. Read the broker's
   journal from this start.

   ```sh
   systemctl start ataniq-render-anchor-relay.service
   systemctl start ataniq-render.service
   journalctl -u ataniq-render.service
   ```

   For an unenrolled key the journal shows `broker_key_id FINGERPRINT`,
   `broker_public_key ssh-ed25519 BASE64` and `anchor witness refused: unknown-key`.
   With empty broker and local witness state, this first start makes the
   permanent key after the authority answers. On the authority host, finish
   the enrollment and status steps with those values. Pin the verified
   fingerprint as `broker_key_id` on Qargi's side. Back on the AI host,
   restart the broker. It serves calls once the authority accepts its new
   generation.

   ```sh
   systemctl restart ataniq-render.service
   ```

**Outage.** If the broker cannot reach the authority witness at start, it
stays down. The slot read and generation advance share a 90-second deadline.
On expiry the journal shows `refused: anchor-unavailable`. A plain broker
restart once the authority host is reachable is the whole recovery. After
24 hours without verified contact with the authority (an accepted advance or
an idle read verifying the accepted mark), the running broker logs
`refused: anchor-stale`. New paid calls stop with `BROKER_DOWN` until a
restart finds the authority witness.

#### Restored AI host

A local journal that lacks the authority's held sequence
and head gives `refused: anchor-behind`. The authority itself can refuse an
advance with `anchor-behind` for a lower sequence or generation, or
`anchor-conflict` for a conflicting sequence or predecessor. Fence any other
writer using the key and compare the journaled marks with the authority's
slot status. After a conflict, restart only the broker whose journal contains
the held mark. If the broker is behind the authority's anchor, the only way
forward is to start over. There is no command that accepts restored state.

1. Fence the services on the AI host so socket activation cannot start them
   while you move their state.

   ```sh
   systemctl stop ataniq-render.socket ataniq-render-operator.socket
   systemctl stop ataniq-render.service
   systemctl stop ataniq-render-witness.socket ataniq-render-witness.service
   ```

2. On the authority host retire the old slot using its saved fingerprint.

   ```sh
   ataniq-witness anchor-retire --config CONFIG --slot FINGERPRINT
   ```

3. On the AI host, as root, move both old state directories aside intact.
   Choose a new `EVIDENCE_DIR` outside both directories on the same filesystem.
   Never delete evidence. Start the witness socket, then the gate and
   operator sockets. Start the broker so it makes a new key with fresh state.

   ```sh
   mkdir -m 0700 EVIDENCE_DIR
   mv /var/lib/ataniq-render /var/lib/ataniq-render-witness EVIDENCE_DIR/
   systemctl start ataniq-render-witness.socket
   systemctl start ataniq-render.socket ataniq-render-operator.socket
   systemctl start ataniq-render.service
   journalctl -u ataniq-render.service
   ```

4. On the authority host, the owner enrolls the new instance key. The owner
   compares the returned fingerprint with the broker journal's `broker_key_id`.
   On Qargi's side, the owner re-pins the matching fingerprint as `broker_key_id`.
   On the AI host, the owner restarts the broker, provisions its operator
   configuration and re-enters the credentials. The owner restarts the broker
   to load them. The owner signs new envelopes for the new key and registers
   each with `ataniq-render register FILE`.

**Other start refusals.** For `refused: anchor-config`, fix the named pin
file and its ownership and restart. A retired key also gets `unknown-key`
and needs a new identity. A signed `malformed` refusal means the authority
could not validate the record. Check the signing identity, epoch and software
versions before restarting.

**Capacity.** Allow one anchor record per start and per owner event
(registration, stop lift, release or successor binding), and at most one per
30 minutes otherwise. The authority store holds 175,200 accepted advances
across all slots, equivalent to 48 per day for ten 365-day years. Starts and
owner events consume that allowance too. At the limit a new advance gets
`anchor witness refused: capacity`. Retiring a slot frees no space.

When replacing a full store or re-provisioning the authority witness with a
new signing key or higher epoch, **start every broker over**. An empty slot
has no mark against which to check an old broker's journal.

1. Fence all brokers, record their slot status and retire the old slots on
   the authority host before taking the old witness out of service. Preserve
   its stopped anchor journal and tip together.
2. Initialize a new anchor store. On each AI host update
   `render-anchor-pins` with the verified authority key, epoch and TLS pin.
   Restart the relay to load the pins.
3. Follow the restored-AI-host steps above for each broker. Preserve both
   local state directories, start with fresh state to make a new broker key,
   enroll the new key in the new store and re-pin it on Qargi's side. Restart
   the broker, check that its new slot advances and re-issue its envelopes.

## The egress proxy

`ataniq-render egress` is the CONNECT proxy of the managed leads. It tunnels a
lead's TLS connections to a fixed list of host names on port 443, and nothing
else, without decrypting them. It holds no key and no credential: it sees only
the TLS bytes.

- It takes one request per connection: `CONNECT host:443`, where the host is
  byte-equal to a listed name, in lower case and without a trailing dot. It
  answers 405 to any other method, 403 to an unlisted name, an IP literal or
  another port, 400 to a malformed request, 431 to a header block over 4096
  bytes, 408 to one not complete within 10 seconds and 503 to a connection
  beyond the 64 that one account may hold open at once, beyond the 512 of all
  accounts together, or whose account the kernel does not name, which is also
  the answer when the client had already closed its side. It writes the 503 and
  closes at once, without reading what the client sent, so a client that
  already sent its request can see a reset in place of the signed 503.
- It decides every one of these refusals before it dials, so a refused name is
  never resolved. Only then does it dial the listed name. A dial that fails or
  does not finish within the dial time answers 502.
- Every answer, the `200` included, carries the header `Ataniq-Egress` with the
  proxy's signature.
- After the `200` the first TLS record must be one ClientHello with exactly one
  server name, equal to the CONNECT host, and without the
  `encrypted_client_hello` extension. Any other first record closes both sides.
  The record goes upstream unchanged. Then the bytes are copied both ways, with
  half-close, until both directions end or no byte moves for 15 minutes. A
  tunnel has no total time limit.
- It takes exactly one inherited listening IPv4 socket, named
  `ataniq-render-egress` in `LISTEN_FDNAMES`, on the configured address and
  port, and refuses any other. Once it holds that socket it unsets
  `LISTEN_PID`, `LISTEN_FDS` and `LISTEN_FDNAMES`. It refuses to run as root
  or as any account but its own, `ataniq-render-egress`.
- One proxy serves every managed lead and counts for each local account. A
  lead's connections come from pasta, which runs as the lead's own workload
  account, and the proxy asks the kernel at each accept which account owns the
  client's end. So one lead cannot take the connections of another lead, of
  another start's check or of the daemon's check before a card, and cannot use
  up their refusal lines. All leads still share the 512, which eight accounts
  at their limit fill, and the one process with its one accept queue: when it
  stops, every tunnel ends.
- The lookup needs an `AF_NETLINK` socket and the host's own account numbers, so
  the proxy's unit allows that family and has no user namespace of its own. It
  also needs the kernel's `tcp_diag`, which the kernel loads by itself on first
  use. Where it cannot be loaded (the running kernel's module files are gone
  after a kernel update, for example), every connection is refused with
  `reason=caller`, so no managed lead starts and a running one opens no new
  connection. A reboot into the installed kernel repairs it.

It writes one journal line per tunnel and one per refusal. It never logs
headers, content or ClientHello bytes.

```
tunnel host=H port=443 up=N down=M seconds=S uid=U end=E
refused reason=R uid=U host=H
refused-held count=K uid=U
```

`up` and `down` count the bytes sent to the upstream and to the lead. `uid` is
the number of the local account that owns the client's end; a line without a
known account has no `uid`. `end` is `client-closed` or `upstream-closed` (the
side that closed first, when both directions ended), `idle` or `shutdown` (the
proxy ended the tunnel, also after one side had half-closed), `no-hello` (no
whole first record arrived within 10 seconds, as when a probe closes after the
`200`), `sni-mismatch`, `ech` or `not-tls`. `reason` is `method`, `not-listed`,
`port`, `literal`, `malformed`, `oversized`, `header-time`, `dial`, `busy` (the
account holds its 64), `full` (all accounts together hold the 512) or `caller`
(the kernel did not name the account, so the line names none either). A refusal
line names only the host of a CONNECT request, escaped to printable ASCII and
cut to 64 bytes. A request with any other method names no host, since its
target can carry a path and a query. The `malformed`, `oversized`, `busy`,
`full` and `caller` lines name no host either, nor does a `header-time` line
that came before the request line. The refusal lines and the lines of tunnels
that ended before an accepted ClientHello (`no-hello`, `not-tls`,
`sni-mismatch` and `ech`) share one budget for each account: at most 10 of its
lines are written a minute. The rest are counted in one `refused-held` line for
that account when the minute ends. The connections without a known account
share one such budget and count. A tunnel that carried an accepted ClientHello
is always logged.

**The managed policy.** The command serves only the host list, the signature
and the listen address of the managed network policy, the one policy of every
managed start. Today that policy is `provider-only/1`, which has one. In a build
whose managed policy has no egress proxy, the command checks its running image
and its account and then refuses to serve with
`refused: the managed network policy NAME has no egress proxy`, before it
touches any descriptor. A managed policy with a proxy whose list is not ready
is refused the same way, with
`refused: the managed network policy NAME is not ready`. The tunnels that end
before an accepted ClientHello share the refusal lines' budget (above).

## The transport

The broker sends a provider request only through its own client, and the client
keeps these rules:

- **Exact names.** A request goes only to a host that is in both the
  environment allowlist and the pack's hosts for the step (`service.hosts` for
  submit and poll, `download_hosts` for a fetch). The envelope's own host lists
  are applied by the core first. The environment allowlist is not a control
  of its own: `ataniq-render serve` builds it, at its start, from the hosts of
  the installed packs it loaded (the hosts of every step and the download
  hosts), so it holds exactly what the packs name and adds nothing to them. A
  pack that fails to load adds no host. Which hosts the broker may reach is
  therefore decided by the installed packs alone.
- **Resolved over Varlink only.** Names are resolved through
  systemd-resolved's Varlink socket, never through Go's resolver or a resolver
  on a local address. Without resolved the transport fails closed. The
  connection goes to the resolved address while the TLS server name and the
  certificate check stay on the host name.
- **No private or own addresses.** At dial time a destination must be global
  unicast and outside every special-purpose range (private, shared, loopback,
  link-local, documentation, multicast, reserved, unique local, and the IPv6
  forms that carry an IPv4 address), and must not be an address of one of this
  host's own interfaces. The broker's unit adds a narrower rule at the network
  layer: its `IPAddressDeny=` denies only local and private ranges (localhost,
  link-local, multicast, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`,
  `100.64.0.0/10` and `fc00::/7`). It does not add the packs' host rule at the
  network layer, so the unit lets the broker reach any other address, and only
  the broker's own client keeps it to the packs' hosts.
- **No redirects, no retries, no reuse.** A 3xx comes back as it is and the
  core refuses it. The client keeps no cookie jar, ignores the proxy
  environment, retries nothing and reuses no connection.
- Submit, poll and fetch carry the operation's absolute elapsed deadline through
  dispatch, credential lookup, pacing and the HTTP exchange. A submit refused
  before connecting because of host pinning, resolution, address policy or the
  dial hook returns `TRANSPORT_REFUSED`. A submit whose budget expires before
  dispatch returns `WALL_CLOCK_SPENT`. Both release the reservation and count
  the call, including on trial envelopes.
- A submit interrupted in flight returns `PROVIDER_NO_ANSWER`. An interrupted
  poll returns `POLL_FAILED`. Both keep the reservation and record a null HTTP
  status. A deadline spent between polls returns `PROVIDER_TIMEOUT` and keeps
  the last status received. A complete but malformed JSON response that needs
  interpretation returns `PROVIDER_MALFORMED` and stops the envelope.
  A fetch checks the slot's media type first. It requires one Content-Type
  field containing a single valid
  HTTP media type allowed for the slot. Type and subtype are tokens. Each
  parameter has a token name, an equals sign and a token or quoted value.
  Spaces and tabs may surround the field value or a semicolon. Whitespace
  around the equals sign is invalid. Missing, repeated, list-valued or malformed
  fields yield `OUTPUT_TYPE_MISMATCH` and prevent publication of that slot.
  The transport decides a disallowed type from the headers before reading the
  body. With an allowed type, observing the first byte past the
  limit yields `OUTPUT_TOO_LARGE`, including when that read also fails.
  An interrupted in-limit output yields `FETCH_FAILED` and publishes nothing.
- **The key on submit and poll only.** The provider key goes in the header of a
  submit or a poll and never on a fetch of a result.

## Entering a provider key

A provider key enters the broker only from root, through the operator socket,
as an `enter_key` request with two members, `label` (the credential's label, an
identifier of section 2.5 of the specification) and `key` (1 to 4096 visible
ASCII bytes). Root sends one with `ataniq-render key enter LABEL`
([below](#operator-commands)). The install kit never writes or asks for a key.

The server answers the request itself and never hands it to the broker core.
A halt before the credential write answers `BROKER_DOWN` and leaves the
previous key in place. Before rotating the key, the broker sets a write deadline
of at most two seconds for the reply prefix. A deadline setup failure closes
the connection. If the store keeps the key, the broker attempts the `ok` prefix
before releasing the halt fence. A slow write can commit after the reply
deadline has expired. The key file
has the label as its name and mode 0600 in the state folder's `credentials`
directory. The server answers `KEY_LABEL` or `KEY_INVALID` for a bad label or key, `KEY_STORE` when the store
could not keep it and `KEY_NO_STORE` when the broker has none. The key never
reaches a reply, an error or a log line: the request is read into a value that
prints as `[withheld]`. The client encodes the key directly into its request
bytes. The server accepts the `key` member only as a top-level JSON string.
A non-string value or a nested `key` member, including one inside an array
element, causes the splitter to clear and refuse the whole frame before general
parsing. For a valid string the server clears the received frame before calling
the store and clears the decoded key when the request ends.
If a frame read fails, the reader clears any partial body before returning the error.

**A key takes effect after a restart.** The broker chooses its transport at its
start: until a key is on file it sends no provider request, and logs
`no provider key is on file`. Restart the broker after the first key enters.
At each start the broker checks every key file as a send would read it (type,
owner, mode 0600, one link, not a symbolic link, size and content), and a key
file that fails refuses the start with its label and the reason
(`refused: the credential store in DIR: the key under LABEL: ...`), never the
key.

**A missing key file.** A launch whose envelope names a label with no key file
on file is refused `CREDENTIAL_POLICY` at admission. The broker checks again
just before it sends, so a key file removed while the broker runs gives the
same refusal at send: nothing was sent, the launch's units are released and the
call is counted. The broker asks the credential store whether the file is there
and does not read the key.

## Operator commands

The broker's program also holds the commands that talk to a running broker.
Each opens one connection, checks that the hello comes from the broker's
account (`ataniq-render`, or `ataniq-render-dev` for the dev build, which
names its program `ataniq-render-devlaunch`), sends one request and prints
the answer. All but `receipts` are root's: they use the operator socket or
read the broker's state folder, and refuse any other account before they
connect.

| Command | Socket | What it does |
| --- | --- | --- |
| `ataniq-render key enter LABEL` | Operator | Reads the provider key from standard input and sends it under `LABEL`. Standard input must be a pipe or regular file. A terminal is refused before reading. The key never goes in an argument. |
| `ataniq-render key list` | None | Prints the labels of the keys on file, one per line, from the `credentials` folder of the state folder. It never opens a key file and never creates the folder. |
| `ataniq-render operator FILE` | Operator | Sends an operator change. |
| `ataniq-render register FILE` | Operator | Sends a signed `render-envelope/1` and prints the answer's kind, the envelope state and the registration (the file's envelope id and the ledger head). |
| `ataniq-render reconcile FILE` | Operator | Sends a signed `render-reconcile/1`. |
| `ataniq-render release FILE` | Operator | Sends a signed `render-release/1`. |
| `ataniq-render lookup FILE` | Operator | Sends a signed `render-job-lookup/1` and prints the attempt, the plain provider job id (or `none recorded`), the vendor, the key label, the owner-declared terms without their URL and the audit sequence. |
| `ataniq-render receipts PROJECT ROLE REQUEST...` | Gate | Reads an envelope's receipts, one page per request file, and prints one line per receipt, the envelope state and a count. |

The server accepts `qualify` and `import`, but no shipped command sends a
`render-qualify/1` record or an import. With the shipped commands and a new
store, only `qualification-trial` envelopes can be admitted. The initial
limit per trial envelope is 4 calls and 4 aggregate units. An ordinary
envelope without a covering qualification answers `PACK_NOT_QUALIFIED` at
registration. If an already registered envelope loses its covering
qualification, admission answers `QUALIFICATION_MISSING`.

**Configuring a new store.** A new store has no key entries or installed
packs. Registration checks the key label first (`CREDENTIAL_LABEL_UNKNOWN`),
then the pack name and digest (`PACK_NOT_INSTALLED`). Entering the provider
key saves its bytes. Root sets its policy separately with
`ataniq-render operator FILE`. To replace the whole key-entry map and keep
the rest of the configuration, give the file this shape. Use the label on
the envelope and the owner's declared terms.

```json
{
  "key_entries": {
    "trial": {
      "kind": "api-key", "prepaid": true, "auto_top_up": false,
      "terms": {
        "url": "https://example.org/terms", "plan_tier": "prepaid",
        "declared_on": "2026-12-01"
      }
    }
  }
}
```

To set `installed_packs`, send a whole configuration under `config`. Map the
pack name to `sha256:` followed by the lowercase hex SHA-256 digest of its
`skill-manifest/1` text. Put the pack in the packs folder before starting
the broker. The broker reads that folder once at startup.

To compute the digest, make a file called `ROWS` outside the pack. For
each regular file in the pack, write one line. Separate the three fields
with tabs. Use its path relative to the pack (without `./`), the hex hash from
`sha256sum < FILE`, and `1` if the owner's execute bit is set or `0` if
clear. End each line with LF. Run `LC_ALL=C sort ROWS | sha256sum` to hash
the rows in byte order. Put `sha256:` before the hex result in the configuration.

For a new store, copy the principal and key ID, in that order, from the
first start's journal line `made the first store, owner pin PRINCIPAL KEY_ID`.
Use the version of the build that made the store (`0.0.0-dev` unless set
at build time). An operator change does not check the version against the build.

Check `owner_pin` before sending the file. The operator change accepts a
mistyped pin as a rotation and answers `ok` without checking the signers
file. The next start checks the pin against that file.
If you sent the wrong pin, send another operator change with the correct pin
before any restart. A mismatch prevents startup, and the operator command
needs the broker running. Keep every key entry and limit still in use.
This example includes the initial limits.

```json
{
  "config": {
    "owner_pin": {"principal": "PRINCIPAL", "key_id": "KEY_ID"},
    "version": "VERSION",
    "installed_packs": {"PACK": "sha256:PACK_DIGEST_HEX"},
    "key_entries": {
      "trial": {
        "kind": "api-key", "prepaid": true, "auto_top_up": false,
        "terms": {
          "url": "https://example.org/terms", "plan_tier": "prepaid",
          "declared_on": "2026-12-01"
        }
      }
    },
    "limits": {
      "decision_burst": 10, "decisions_per_minute": 60,
      "evidence_bytes_per_envelope": 1048576, "future_skew_seconds": 60,
      "history_page": 100, "launch_freshness_seconds": 300,
      "max_envelope_lifetime_seconds": 604800, "max_receipts_per_envelope": 4096,
      "output_bytes_per_envelope": 268435456, "receipt_reserve": 64,
      "trial_max_calls": 4, "trial_max_units": 4
    }
  }
}
```

Registration verifies the owner signature before waiting for either the
envelope or its predecessor. It uses the configured pin for a new envelope
and the accepting pin for an existing one. After taking both locks in ID
order, it rechecks the slot and witness before acting.

**Record files.** A command sends the file's bytes unchanged: the broker alone
judges the record, white space included. The file must be a regular file, not
a link, of at most 3 MiB less 4 KiB. The owner signs the record elsewhere;
the commands sign nothing.

**What they print.** A command prints only the fields named here, each checked
against its own form first. Whatever fails its form prints as `[withheld]`.

- The answer's kind and code print when the specification or the server names
  them, and the envelope state when it is `open` or `stopped`; any other kind,
  code or state prints as `[withheld]`.
- An identifier prints when it matches the specification's identifier grammar
  exactly (section 2.5: 1 to 64 lowercase letters, digits and hyphens,
  not starting with a hyphen): the envelope id of a
  registration, the attempt of a lookup and of each receipt line, and the key
  label of a lookup. A value of any other shape (mixed case, an underscore or
  another mark, or longer than 64 bytes), which is how a provider key looks, is
  withheld, so a key a faulty broker put in such a field does not reach the
  terminal. Where the operator's own record names a value, the command prints
  it in preference to the broker's: `register` the `id` of the file's
  envelope, `lookup` the file's `attempt_id`. A record that names none (or
  none of the grammar) leaves the broker's answer to print under the same
  rule.
- Free text, which is the vendor and the plan tier of a lookup (the
  specification gives them no grammar), prints when it is of the identifier
  grammar, or when it is plain text: 1 to 64 letters, digits, spaces and
  `. , ( ) + - _`, starting with a letter or digit, holding no host name and
  nothing shaped like a credential (six digits or more, or a long run of
  letters and digits), and not a value the credential store would accept as a
  key (a value without a space). Anything else prints as `[withheld]`.
- A receipt line holds the receipt's sequence, kind, attempt, status, code,
  envelope state and cumulative meter. A lookup's terms line holds the plan
  tier (free text), the source when it is `owner-declared` and the declared
  date when it is a date.

No command prints a record, a URL or a key. The broker answers no URL and no
credential by the specification, and the commands do not rely on that alone.

**The job id.** `lookup` is the one command that prints a provider value: the
plain provider job id, which the owner decided it shows (the specification
shows it through the owner lookup alone). The id is printed as it is when it is
1 to 256 bytes of visible ASCII and holds no `://`, so that a provider cannot
make the terminal act or put a URL in front of the owner; any other id prints
as `[withheld]`. A lookup of an attempt with no job id prints `none recorded`.
The job reference, the envelope digest and the terms' URL are never printed.

**Exit status.** A command exits 0 when the broker did what was asked: an `ack`
for `register`, a `receipt` or a stored one for `reconcile` and `release`, `ok`
for `operator` and `key enter`, a lookup and every page of the ledger. A
refusal prints `refused: CODE` (or `refused by the socket: CODE` for the
socket's own codes, such as `KEY_INVALID`) and exits 1. So does any other
answer, such as a registration conflict's stop receipt, which is printed and
followed by `not done:`. A wrong use prints the usage and exits 2. Local
failures, such as an unreadable file or a socket that does not admit the
account, go to standard error with exit 1.

**Entering a key.** Run `systemd-ask-password 'Key:' | ataniq-render key enter LABEL`
or `ataniq-render key enter LABEL < FILE`. The command refuses terminal input
before prompting or reading. Supply exactly one line of 1 to 4096 visible
ASCII characters followed by EOF. The final newline (LF or CRLF) is optional.
For a pipe, close the writing end after supplying the key. Two entries sharing
one pipe are unsupported. A regular file is read in one bounded read at its
current position. The command checks the key before sending it and clears its
copy afterwards. The key never reaches an argument, output, error or log line.
Restart the broker after the first key enters.

**Receipts.** `render-receipts/1` is a gate request: the gate's key signs
it, and only a gate peer reaches the gate socket, so `receipts` runs as a gate
peer's account inside its unit, never as root. `PROJECT` and `ROLE` are the
binding of that peer's entry in the gate peers file. Each `REQUEST` file holds
one signed page request. The command sends the first file, and sends the
next only when it asks from the sequence the broker said comes next and names
the same envelope. When the ledger goes on past the last file, the command
prints what it read, names the sequence to sign a request from, and exits 1.
The pages must continue one another: a page whose sequences skip, repeat or
lack their receipts stops the read.

## Starting and stopping

The kit installs the units. The witness and the broker use socket activation.
At the owner's release activation sitting, compare both render executable
hashes with the published checksums and sign them in the same record as the
six managed executable hashes. Install the record, signature and signer pin
with the permissions in [The activation record](lead-daemon.md#the-activation-record).

**Upgrade step.** If the host has an older six-hash activation record or
has no record, install both render executables before drafting. The owner
must draft and sign a new record with both render hashes. Stop the render
sockets, broker, witness and anchor relay. Install the record, signature and
signer pin, then start the render units. A unit started mid-install refuses
once and stays failed.

On each start, the broker, render witness and anchor relay hash their own
running executable through an open descriptor for `/proc/self/exe`. Each
compares its hash with its member of the verified activation record. The relay
uses the broker hash because it runs as `ataniq-render anchor-relay`. A
missing or invalid record, a missing render pair, an unreadable executable
or a hash mismatch gives `refused: activation-render-hash` before any of
them opens state, keys or sockets. Release verification requires the
signature and signer pin. A dev build checks its waiver after the dev host
checks. The line before the refusal code gives the cause as `record absent`,
`record invalid: REASON`, `render pair absent`, `hash mismatch` or `running executable
unreadable`. The operator commands are outside this check.

This self-check catches a stale, mismatched or wrongly installed build.
A deliberately replaced binary can omit the check. A peer check, in which
each side hashes the other's executable, is planned.

After checking its account, the broker reads the root-owned
`render-anchor-pins`. A release build refuses a missing or invalid file with
`anchor-config` and the path. On scratch, a dev build with a missing file
logs `remote anchor is off` and uses only its file anchor. A present invalid
file refuses the dev start too.

With pins configured, the broker signs a fresh challenge through the relay,
verifies the reply under the pinned authority key and checks that the local
witness journal contains the held mark. It does this before opening the store
or letting instance-key creation run. On a first start without a key, an
in-memory identity first verifies that the authority can answer. Only empty
local domains permit making the permanent key and printing its pin. That key
gets its own challenged slot read. Enroll it at the authority after
`unknown-key`, then start the broker again.

The broker checks its owner pin, domains, packs, credentials, gate peers and
inherited sockets. It takes its generation, submits that generation's local
journal mark and waits for the authority's signed receipt before writing
startup recovery decisions or serving either socket. The remote read and
advance share a 90-second startup deadline. An outage gives
`anchor-unavailable` and leaves the broker down. A signed refusal reports
its reason immediately. A later ordinary restart repeats the checks.

The release gate socket specifies `Accept=no` and
`Service=ataniq-render.service`. After a refused start the next gate
connection can activate the service again. The service sets `Restart=no`, so
it does not restart itself on exit. Neither unit sets a custom start limit.
Systemd's manager start-rate limits and socket trigger limits can stop rapid
repeated activations. A failure spaced by the full anchor timeout can recur on
subsequent connections without reaching a rate limit.

On `SIGTERM` the broker stops accepting, gives in-flight exchanges a grace
period, closes their connections and waits for operations before closing its
stores.

**The units' network and families.** The broker's service unit allows
`AF_UNIX`, `AF_INET`, `AF_INET6` and `AF_NETLINK`: `AF_NETLINK` is the family
through which the transport's dial-time check reads the host's own addresses
(`net.InterfaceAddrs`), and without it that check fails under the unit. The
witness's unit has `PrivateNetwork=yes` and allows `AF_UNIX` only. The broker's
`IPAddressDeny=` is described under [the transport](#the-transport).

**A write that fails after a send takes the broker down.** From the moment an
operation hands a request to the provider client, any failure of its writes (a
store that cannot be loaded, a clock behind the floor, a receipt that cannot be
signed, a failed save) halts the broker: the process keeps its sockets, every
broker operation answers `BROKER_DOWN` and nothing more is served, because the
request may have reached the provider and a refusal would release the units of
a call it received. Only the next start decides that attempt, from durable
evidence, as an uncertain outcome (`RESTART_OUTCOME_UNKNOWN` or
`RESTART_AFTER_ACCEPT`) with its reservation kept.

Before the provider send, a failed load of the store or witness answers
`BROKER_DOWN`. The operator sees the same answer as for a halt, but the next
request tries the load again. A clock or signing failure before the send also
keeps its own answer without halting the broker. Once a write sends its first
save to the witness, any failed witness exchange or store save halts the
broker, even if no provider request went out. This applies to registration
(including a successor), stop, reconcile, release, import, qualification,
operator changes, a lookup's audit write and admission.

A halt stops writes as well as requests. A request waiting for an envelope or
the write lock also answers
`BROKER_DOWN` after a halt, without issuing a handle or returning receipts.
The socket rechecks the halt before writing the first byte of every reply,
including refusals and output. A reply still waiting to start becomes
`BROKER_DOWN`.
An operation whose request was out when another operation halted
the broker writes nothing of the answer (no receipt, no counter change) and
answers `BROKER_DOWN`, and the next start books that attempt
`RESTART_OUTCOME_UNKNOWN`.

**Every request is checked against the witnessed clock floor.** Each request
to the provider (the submit, every poll and every fetch) reads the clock just
before it is sent and compares that reading with the witness's clock floor,
the one floor for every envelope, which another envelope's write may have
raised while the operation ran. A write raises it once the witness has taken
the write: a write still on its way to the witness, or one that failed, does
not. The writes are ordered by one write lock: an operation reads the clock
for its checks and for each of its writes only once it holds that lock, and
lets it go only while a provider request is out, so another envelope's write
can never raise the floor between a reading and the check or the write that
uses it. A clock that moves forward is therefore never behind the floor; only
a clock that really moved back answers `CLOCK_ROLLBACK`, or takes the broker
down after a request went out. The wall-clock budget ends `wall_clock_seconds`
after the operation's first valid reading. Each subsequent reading can shorten
the elapsed deadline, including the reading when the job becomes ready.
The elapsed deadline starts at the first monotonic sample, even when the
first wall reading is invalid. Elapsed time consumes the budget during a clock
correction or while a handle waits for completion. An earlier elapsed-clock
reading leaves time already spent charged to the operation. A reading behind the floor
sends nothing. A launch whose admission already committed answers
`admitted CLOCK_ROLLBACK` and keeps its reservation. Once the clock
recovers, execute can send that admission. A rollback after a request
went out takes the broker down. A completion refused before it sends or settles keeps its handle.
The handle retains the latest clock readings and the remaining budget from
that refused completion. Retry it after the clock recovers. An immediate or
deferred launch refused before sending stays admitted to this process. An
execute request on that attempt shares its original deadline and can spend
only the time remaining after earlier executions. The reading that refused a
submit is charged even if the refusal receipt could not be written.
Each request samples both clocks after acquiring the state lock for dispatch,
so time spent waiting for a credential write consumes its budget.
The submit also judges the envelope's validity window at its own
reading, after the send-time recheck's slower steps (the key check, the pack
load): an envelope that expired while they ran is refused at send with
`ENVELOPE_EXPIRED`, and nothing is sent.

**Stopping in an emergency.** Stop the gate and operator sockets first, then
the service, then remove the key and revoke it at the provider:

1. `systemctl stop` the gate socket unit and the operator socket unit
   (`ataniq-render.socket` and `ataniq-render-operator.socket` with the
   release names), so that nothing can start the service again;
2. `systemctl stop` the service (`ataniq-render.service`). The gate is
   socket-activated: stopping the service alone leaves the gate socket
   listening, and a lead that has opted in to the gate starts the service again
   with its next connection;
3. remove the key file of the label from the `credentials` folder of the state
   folder (`ataniq-render key list` shows the labels);
4. revoke the key at the provider: removing the file revokes nothing.

The witness may stay up. Do not remove either state folder
([the known limits](#known-limits)). With the dev names the units are the
`ataniq-dev-render...` ones, and the lead stops them on the scratch machine.

## Known limits

The broker is provisional, and these are what it does not do yet. None is a
reason to rely on it for more than the scratch machine.

- Registration and successor binding trust the policy configuration digest
  the broker writes to the witness. A compromised broker can write a digest
  for a configuration whose owner pin it controls, then register an envelope
  or sign a successor under that pin. The witness still checks the predecessor
  and its spend. Reconciliation and release of an existing envelope still
  require the owner key matching the pin recorded when that envelope was accepted.
- **The shipped commands support only trial envelopes on a new store.**
  Root must configure the key entries and installed packs before registering
  a trial. Its default caps are 4 calls and 4 aggregate units. The server
  supports qualification and import, but neither has a shipped command.
  See [Operator commands](#operator-commands) for the configuration and the
  refusals at registration and admission.
- A halt waits for a credential store write already under way. A stalled
  filesystem sync can extend that wait indefinitely. If the reply deadline
  expires during the write, the key may change without an acknowledgement.
  `key list` shows only the label across rotations. To resolve which key is
  installed, the owner runs `ataniq-render key enter LABEL` again with the
  intended key on standard input and waits for `ok`.
- **A failed witness write needs a witness restart.** If one journal append
  or witness document save fails, the witness keeps running and answers
  `DOWN` to every call, including reads. Its service unit has `Restart=no`.
  The broker halts. Restarting it while the witness is in this state fails.
  Root must restart the witness service unit first, then the broker.
- **An interrupted policy change can leave the witness ahead of the store.**
  If the witness took an operator change or qualification before the store
  saved it, the next broker start logs `recovered STORE_STALE`. Launches,
  reads and owner records that reach the policy check answer `STORE_STALE`.
  In either case, run `ataniq-render operator FILE` with the witnessed
  configuration. The resulting configuration digest must match the witness
  or the change answers `STORE_STALE`. On a match, the same step restores the
  store's qualifications from the witness. The server also accepts a matching
  witnessed qualification record in canonical JSON. Recovery requires the first
  witnessed bytes, including the signature. No shipped command sends one.

  After an interrupted pin rotation, startup first checks the signers file
  against the pin still in the store. If the file already has the new pin,
  the refusal starts with `refused: the operator configuration's owner_pin is
  not the pin of`, followed by the signers file path and the mismatch. Put
  the old pin back in the file, start the broker, send the witnessed
  configuration, then set the new pin in the file again.
- **Damaged or lost store files can stop the whole broker.** A missing or
  damaged referenced envelope or output file prevents all envelopes from
  loading. With the store root missing and the witness past its first
  document, startup refuses even if the instance key survives. Losing the
  key along with the store stops startup at the earlier key check whenever
  the witness holds state. See [the witness](#the-witness) for the refusals.
- **Recovery needs the original pack.** If an attempt is ready to settle or
  has settled with output still to publish, startup needs the pack with the
  digest in its envelope to build the recovery receipt. Removing that pack
  or changing its digest makes the next start fail for every envelope. Put
  the original pack back in the packs folder and start the broker again.
- **A broker holding its key can sign a false receipt.** The witness verifies
  that the signed receipts extend the witnessed chain and state the proposed
  counters and stops. It checks the digest of each cited owner record.
  The truth of a receipt and the owner's authorship of a record remain
  outside those checks.
- **The witness applies none of the broker's policy checks.** Whether an
  admission fits an envelope's budget, limits, packs and time is judged by the
  broker alone. The witness only holds the history those checks leave.
- **The authority store is the rollback boundary.** Restoring the authority
  store together with matching broker and local-witness copies can erase
  evidence of later advances. The broker has no independent mark beyond that
  store. With the dev anchor switched off, matching local copies alone can
  roll back the broker. See [the witness](#the-witness).
- **The envelope lock is held across the whole provider operation.** An
  operation on an envelope (a launch, an execution, a completion) holds that
  envelope's lock while it calls the provider, for up to the launch's
  `wall_clock_seconds`, at most 3600 s. An operator command on the same
  envelope (`register`, `reconcile`, `release`, `lookup`) and a receipts read
  wait for the lock, so a waiting operator command stalls until the operation
  ends. Other envelopes are not held across a provider request, but every
  operation that writes holds the broker's one write lock while it checks and
  writes (the clock floor under [starting and stopping](#starting-and-stopping)),
  so a slow key check or a slow save on one envelope delays the checks and
  writes of the others.
- **The witness document is capped at 32 MiB, and envelopes are never
  removed.** The witness refuses a document over 32 MiB and refuses a change
  that removes a witnessed envelope. An envelope that expired or was retired
  stays in both domains, and no command removes it.

## Dev launch builds

The dev builds, `ataniq-render-devlaunch` and `ataniq-render-witness-devlaunch`,
check their host before anything else, as every dev launch executable does.
Each prints the dev mark line (`DEV LAUNCH MODE`, the build mark and the sunset
date) to the journal at every invocation, and then refuses, with a
`hostlayout: refused: CODE: MARKER: DETAIL` line, in this order:

- a production marker on the host (`production-host`): the authority host's
  folders, the production activation record, its signature or signers file, a
  production launcher instance, a production executable or the roster anchor,
  or its own executable under the production folder;
- its own executable when it is not its own dev name in
  `/usr/lib/ataniq-devlaunch` (`outside-dev-trust-root`);
- for the broker only, a start at or after the dev sunset
  (`devlaunch-sunset`).

Every dev service start requires a live waiver. The witness checks the waiver
on `serve`. At or after `not_after` it prints `activation: record invalid:
waiver-expired`. If the waiver is still in its time window at the dev sunset,
the witness prints `activation: record invalid: devlaunch-sunset`. In both
cases the next line is `ataniq-render-witness: refused: activation-render-hash`.
Even if the broker is still running, its witness cannot restart after waiver
expiry until the owner renews the waiver. Renewal cannot extend the build's sunset.

A refused start opens no state, key, socket or switch. The release builds have
none of these checks.

**The stand-in switch.** A dev broker reads one more file at its start,
`/etc/ataniq-devlaunch/render-standin`. Only a dev build reads it; the release
build has no switch. Root writes it as a plain file it owns, with one link, not
a symbolic link, not writable by group or others and with no setuid, setgid or
sticky bit, holding `on` or `off` (one newline after it is allowed). An absent
switch is `off`. Any other text or file refuses the start
(`refused: the stand-in switch PATH: REASON`). When it is `on` the broker sends
every submit, poll and fetch to the stand-in provider. It answers in the
broker's own process without sending a request or using a key. The broker
charges the signed envelope and signs ordinary receipts with its real instance
key. The receipts carry no stand-in mark. Only the startup journal line
identifies the switch setting.

```
ataniq-render: DEV LAUNCH: the stand-in switch /etc/ataniq-devlaunch/render-standin is on: the stand-in provider answers every provider request for the packs NAMES; nothing is sent and no key is used
```

Never register a real-key envelope while the switch is on. Keep stand-in and
real envelopes in separate stores. Start with a fresh store and its own empty
witness when going real.

Change the switch only with no attempt open, then restart the broker to read
it. On restart an admitted or accepted attempt still awaiting its receipt
becomes uncertain (`RESTART_OUTCOME_UNKNOWN` or `RESTART_AFTER_ACCEPT`,
respectively). Its reservation stays held for reconciliation. A ready attempt
settles from stored evidence, and a settled attempt can publish stored bytes.
Startup itself sends no provider request. A later recovery poll or refetch
for a qualified attempt uses the newly selected transport, even for a job ID
or result address saved under the old setting. A trial refuses that recovery
with `TRIAL_RECOVERY_UNQUALIFIED`.

## The sandbox gate

A managed lead reaches the gate at `/ataniq/render/render.sock` inside its
sandbox. The row is opt-in: root's managed inputs file of the lead names the
host layout's gate folder in `sources.render_gate_dir`, and the holder then
binds that folder read-only at `/ataniq/render`. With the same opt-in the
launcher adds the gate group to that start's unit. Neither the bind nor the
group admits the lead: the gate peers file decides that. See
[the lead sandbox guide](lead-sandbox.md#the-file-system-view).

## Who runs what

The rules are those of [AGENTS.md](../AGENTS.md#builds-and-host-permissions);
this is what they mean here.

- No release target builds the pair. `make devlaunch-build` does, into
  `build/devlaunch/`, for the scratch machine only, and an agent may run that
  build. The lead alone deploys the dev build there with
  the dev deploy kit in `qualification/devlaunch/` ([deploy kit](../qualification/devlaunch/README.md)).
  The deploy kit installs the two executables and records their hashes (in the
  launcher's digests file and in the dev waiver's `builds`); it never enables
  or starts a unit, and restarts a dev unit only when it was already running.
  Each service checks its running executable against the waiver at startup.
- No agent runs a file of `build/devlaunch/`, and none runs a program of the
  managed path. Ordinary tests never start the broker or the witness as a
  service, never use a real systemd or the real resolver, and use private
  sockets in temporary folders.
- The install kit's `--run` is the owner's, as root, on an AI host (the lead's
  on the scratch machine, with the dev names). On an AI host the owner alone
  writes the signers file, the gate peers file and the packs, installs the
  executables, enters a provider key and starts the units. On the scratch
  machine the lead writes the dev signers, packs and gate peers files (dev
  names only) and starts and stops the dev render units, each step logged. The
  owner keeps the owner pin key, which signs the owner's records, and types
  `ataniq-render key enter` there: the lead never holds or enters a provider
  key.
- The operator commands are root's on the host of the broker they reach; no
  agent runs them on a host, and the owner types `key enter`. Their tests run
  against a fake broker on temporary sockets and need no root.
- Targeted checks: `./internal/renderbroker/... ./cmd/ataniq-render/...
  ./cmd/ataniq-render-witness/...` after the doctor check, `./tests/ -run
  NamespaceRegistry` for the namespace table, and the install, deploy and
  service-user checks named in AGENTS.md for their kits.
