# Seat gate: operator guide

This guide is for the owner who sets up the phone approval path: how its parts
are started, keyed, connected and rotated, and what to look at when it does not
work. It states what the code does today. The contract the code follows, with
every limit and every failure case, is [the seat gate design](design/seat-gate.md);
this guide does not repeat it.

The seat can serve two provisional paths. The scratch owner channel uses
a STAND-IN approval door. The managed gate on the scratch machine serves
the desk's control cards and pairs the phone through root's admin socket.
The owner-channel setup and phone trial below use scratch state. For a
managed desk, use [Managed desk control](#managed-desk-control).

## What runs where

| Where | What | Build |
| --- | --- | --- |
| Lead host (scratch owner channel) | `ataniqd run --owner-channel --seat-gate ADDR` serves the gate on one TCP address. | `make ownerchannel-build` for the phone trial, or `make scratch-seat-build` for scratch leads. See [Builds with a tag](#builds-with-a-tag). |
| Lead host (scratch owner channel) | `ataniq-console --daemon DIR` starts and confirms pairing and holds the decider's place. | Untagged console. |
| Scratch machine (managed desk) | The managed daemon serves the desk, root admin socket and configured seat gate. | Daemon from `make devlaunch-build`, desk from `make desk-build`. |
| Authority host (the seat host) | `ataniq-seat`: the seat web app, which links to the gate. It listens on a Unix socket or a loopback address only. | Untagged, and static for a release: see [Deploying the seat app](../deploy/authority-host/DEPLOY.md#deploying-the-seat-app) (`CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat ./cmd/ataniq-seat`). No Makefile target builds it. |
| Authority host | `ataniq-seat-notify`, the notifier (optional): the one unit that sends the phone a push notice that cards wait. The seat tells it how many cards wait over a Unix socket. | Untagged, static, built with the seat's release: see [the README](../deploy/authority-host/README.md#the-notifier) and [Notices](#notices). |
| Authority host | Caddy on port 80, in front of the seat's socket: it keeps the Host, names the client's address and forwards. | Shipped in `deploy/authority-host/seat/` (see [the README](../deploy/authority-host/README.md#the-seat-app)); the owner writes its site file. |
| The owner's network | A front proxy that owns port 443 and the TLS for the seat origin and forwards plain HTTP to port 80 of the authority host. | The owner's own; none is shipped. |
| The owner's phone | A browser with a passkey. It talks to the seat origin only, never to the gate. | |

The seat dials each configured gate. Each TLS 1.3 link pins both keys.
The gate holds a list of seat key fingerprints, and the seat holds one
fingerprint per gate. The owner carries each fingerprint by hand from
one host to the other. A seat whose key is not pinned is refused in the
handshake and never reaches the service. The seat's only network destinations
are the gates. With notices on it also dials the notifier's local
Unix socket, which is not a network address; the push to the phone, through
Apple's push service, is the notifier's, a separate unit (see
[Notices](#notices)).

On the authority host the seat is deployed as a release: `deploy/authority-host/seat/`
holds its unit (`ataniq-seat.service`), its Caddyfile and its lists (validators,
reload, stop, health), laid over the base release. What it installs and how the
switch runs it is [the README](../deploy/authority-host/README.md#the-seat-app);
the order of the owner's steps is
[DEPLOY.md](../deploy/authority-host/DEPLOY.md#deploying-the-seat-app). A seat
started by hand on another host needs `--decision-guard` (see
[Starting](#starting)).

## Managed desk control

Only the dev launch daemon can serve a managed gate. The release daemon
refuses `run --managed CONFIG` with `managed-not-ready`. The desk login
uses a hardware SSH credential. The phone uses a separately paired passkey
for decisions.

**Pair the first phone.** With the managed gate connected to the seat, the
lead runs `ataniqd-devlaunch admin pair` as root in an unrecorded terminal
on the scratch machine. The owner scans the QR code and makes the passkey
on the phone. The lead and owner compare all eight words in order. The
lead types `yes` only if they match, or `no` to reject, and logs only the outcome.
Root can confirm the first credential alone. The managed desk has no
pairing command. The console's `P` ceremony below belongs to the scratch
owner channel.

**Decide a control card.** On the seat, configure `--seat-journal DIR`
with an absolute folder for the journal. The seat must record the displayed
card and decision before it can relay a control decision. Log in on the
phone. With `--gate`, login opens **Desk** when the gate offers control.
Desk lists the desks and pending control cards, and **Cards** lists the pending
ones under Desk requests. With `--gate-entry`, login
opens **Cards**, even for one named entry. Open `/g/FINGERPRINT/control/`
to see that gate's Desk.

| Card | What to check before approving |
| --- | --- |
| Window | Match the short code with the fixed row on your desk. Check the home, desk account, leads, launches, permitted operations and deadlines. A lead awaiting its first launch shows “no launch yet”. Approval opens that window on the requesting connection and lets it request the first start, which needs its own seat card. The seat on the authority host needs a release that reads this form. An older seat cannot display the card, so the window stays closed. |
| Start | Compare the start request's own code. Check the lead and preceding launch, definition, provider, sandbox, egress, workspace and budget. Under the dev waiver, the card displays root's description of the trial. Approve only a trial you intend to start. Approval grants one start under that window, which the desk can confirm. |
| Unlock | Check which desk was locked and why. Approval lifts that lock and restores its brake. |
| Key addition | Approve only if you are adding this key now, at the root terminal. Match the short code with the terminal and compare all eight words in order on the card, the terminal and the new device. Check the principal, passkey ID, gate fingerprint, both SHA-256 digests and the request and expiry times. The kind, model, AAGUID and backup flags are “Claimed, not proven”. An AAGUID of “none reported” is valid. If a required field is missing or a field is cut, the phone offers only Deny while the card is pending. |
| Key removal | Check the passkey ID. Approving removal of the last paired owner key requires owner recovery. |
| Renew | The seat can display and decide a replacement window for a specific epoch. The managed desk protocol has no renewal request yet. |

The page of a card shows what is asked first, then the code in a tinted
panel with the time this request ends, then the facts in named groups, and
the two buttons last. The buttons name what they decide, such as **Hold to
approve start** and **Deny start**. On a window card the time the window would
close is a group of its own, apart from the time the request ends. A window starts
nothing: each start needs its own card. A start card names its lead in the
heading and its window right below. A launch rule that is not held is marked
and says **ON** or **WRITABLE**. A card that ended says so at the top. It
keeps its code, without the instruction to compare it.

**A window, a renewal, a start or an unlock is approved by a hold, or by a tap
and a second step.** What you approve and its code stand right above the button.
Compare them first. To hold:

1. Press **Hold to approve window** and keep your finger there. The button says
   "Keep holding" and fills in a little under a second.
2. When it says "Release to approve", let go. The phone asks for your face,
   finger or passcode at once, and the decision is sent.

To stop, slide off the button before you let go. Nothing is sent, and no
passkey is asked, when you let go too early, move off the button, scroll, or
touch with a second finger, when a mouse has any button pressed but the main
one, when the page loses the screen, or when the card changed or its time ran
out. The page then says that nothing was sent. The button never approves by
itself: a hold that says "Release to approve" and is not let go for 10 seconds
is dropped. If the seat is slow, the button goes on saying "Keep holding". With a
keyboard, hold Space or Enter on the button in the same way.

To approve in two steps, tap the button (a press shorter than about a third of a
second), or press Space or Enter on it for as short a time. The page asks
"Approve this window?". Check it and tap **Approve with your passkey**. Use this
way when the phone refuses the passkey after a hold, or when you cannot hold the
button. An activation as a screen reader sends it opens the same question. No
assistive tool has been tried on a real phone.

A press between a tap and a full hold sends nothing. The page says to hold longer
or to tap. If the phone refuses the passkey at once after a hold, without asking
you, the page says "Your phone did not ask for your passkey. Nothing was sent."
and opens the two steps by itself. If it refuses later, or you cancel, the page
says "Cancelled" and that you can also tap.

Each tap, and each press longer than a tap, asks the desk for a new challenge.
One passkey gets at most 10 challenges a minute; past that the page says "Too
many tries". The seat's room at the gate is smaller, 8 calls in 80 seconds for
challenges and decisions together, so after several in a row the page can say
"The desk is busy" first. Wait a minute. A quick scroll that starts on the button
asks for none.

**Deny, and every card that adds or removes a passkey, have only the two steps.**
After you tap the button, the page asks the question again, such as "Deny this
window?", with what is asked, the target, the code, the card and its digest.
No decision is sent until you confirm there with the passkey. The confirm
button takes no tap for 0.7 seconds after it appears, so a quick second tap
decides nothing. The cards of a project have the two steps for both buttons (see
"Approve and deny").

For a desk request, approve only when both the code and the scope match
what you requested. The short code lets you compare the two screens.
Approving or denying requires a fresh passkey assertion bound to the card
digest and the decision. The phone withholds Approve if a field cannot be
shown in full. Counts and times come from the AI host.

The seat also offers **Close window**, **Lock this desk** and **Brake off
for this desk** after login. Close returns the desk to viewing. Lock ends
its current connections and blocks new windows. Brake off disables its
emergency stop. These actions need no decision card. While a control window
is open, a strip above every page's content says since when, for how many
leads and which desk, and offers the three actions. Two open windows are two
blocks. Brake off is not offered once the brake is off. The buttons are
outlined, not filled as Approve is. A window approval,
an unlock or a root break-glass window cannot start a lead. Every managed
desk start requires its own seat decision. See the
[desk guide](desk-control.md#managed-start-requests).

**Desk** lists the requests that wait first, under **Waiting for you**: each
row is a link to its card and says the kind, the card's short code, the desk,
when it was asked and when it ends. The code is the one the console shows, so
that you can find the request in the list. The list decides nothing: open the
card and compare the code there. A row whose code the desk did not send, or
sent in another form, shows none and still opens its card. The card's ID is on
its own page. **Needs attention** follows only when a desk is
locked, a brake is off or a passkey is new. Then comes each desk with its
window, its state and its own actions, and last the **Paired passkeys**.
**Unlock this desk** and **Review passkey removal** each raise a card to
decide.

### Add an owner passkey

Root starts each addition with `ataniqd admin pair --add`. On the scratch
machine the lead uses the dev launch binary as below. First the owner
and lead follow the
[deploy order](../qualification/devlaunch/README.md#the-owners-one-time-steps-on-the-scratch-machine).
The owner needs a live passkey for this gate that is off
[probation](#probation-and-recovery).

1. The lead runs `ataniqd-devlaunch admin pair --add` as root in an
   unrecorded terminal. The QR code is good for ten minutes and one use.
2. The owner scans it on the new device and registers the passkey at the
   seat origin. The credential waits up to ten minutes for confirmation.
   It cannot log in or decide anything.
3. The lead and owner compare all eight fingerprint words in order on the
   root terminal and new device. The terminal also shows the claimed kind,
   AAGUID and backup flags. The lead types `yes` only for a match and
   `no` otherwise. On `yes`
   the daemon holds the credential in memory, records `raised` and opens
   a **key-add** card for five minutes. The terminal prints the card's
   short code and waits. The key list is still unchanged.
4. The owner logs in with the existing passkey and opens **Add an owner
   passkey** on Desk. Compare the short code with the terminal and all
   eight words across the three screens. Check the details in the table
   above. The managed gate has no named seat principal. The card shows
   *this gate's owner* for that unbound owner. Deny any unexpected card.
   To approve, tap **Approve key addition**, confirm and sign with the
   existing passkey.
5. The daemon syncs `approved` in the control journal, appends the
   credential to `keys.log`, then records `applied`. Only the append makes
   the key usable.

After the card ends, the owner checks **Paired passkeys** at the seat.
On success, try the new key at login within the first day. The daemon log
records the outcome. The seat sends no completion notice. While
`admin pair --add` is waiting, root's terminal also prints the outcome.
The lead checks for `key-add: applied` and the ID, words and kind on
success, and logs only the outcome.
If the daemon voids a card before approval because the signer was revoked,
the card was invalid or the approval write failed, the seat shows that the
card ended. If the withdrawal is recorded, root's terminal and the journal
show `withdrawn`. After a failed outcome write, follow
[Interrupted additions](#interrupted-additions).

Only one pairing or addition can be open. On `pairing-open` the lead can
wait or run `ataniqd-devlaunch admin pair --add --replace` to end the
old pairing or withdraw a pending card. A decision in progress cannot be
withdrawn. A plain `pair --replace` leaves a pending card alone while a
usable owner key remains. Once all owner keys are revoked it withdraws the
card, and first pairing still requires owner recovery.
On denial the daemon records a rejection.
An unattended card expires even if the seat is offline. After denial or
expiry the lead and owner start again with a new code. For an unknown
outcome the owner first [checks the key list](#interrupted-additions).

### Before rolling back the daemon or seat

Each journal has its own one-way door. The owner uses the **installed**
binary on each host and proceeds with an older version only on exit 0
from its check. There is one exception: when the seat's check refuses only
for the permission mode of a start card, the owner may install an older
seat that knows these modes, as the last paragraphs of this section say.
If a check is missing or fails in any other way, keep or reinstall a
version that understands the records. Preserve both journals and their
markers. Never strip records or delete a marker to allow a rollback.

**Daemon.** The owner stops the daemon, prevents socket activation through
replacement and runs `ataniqd check-key-add-rollback --managed CONFIG` as
the configured daemon user with the service's absolute configuration path.
The check requires the existing daemon lock and verifies the
[sealed control journal](lead-daemon.md#managed-control-journal-recovery)
against the configured instance and daemon UID. Missing or replaced
history, a missing or mismatched seal, an inconsistent marker or any
`key-add` history blocks rollback. This also protects history from
before the first key addition. Even a denied card leaves a `raised` record.
A daemon predating `key-add` cannot open that journal. The desk, admin socket
and gate all stop, including break-glass.

Before every `key-add` record the daemon ensures the empty marker
`STATE/control/key-add.used` and syncs the file and folder. If that fails
it refuses the write. Managed startup checks marker and journal agreement
before opening for append. A missing or unexpected marker leaves control
off for owner review. Neither startup nor the rollback check repairs it.
The [enrollment rollback check](#first-enrollment-and-owner-recovery)
still applies to versions that predate enrollment.

**Seat.** The owner stops the seat and runs the installed
`ataniq-seat check-journal-rollback --seat-journal DIR` with the same
absolute journal folder the seat uses. The check reads the chain without
repairing it. It exits 1 if another writer holds the journal lock,
or for an unreadable or incomplete journal, a
marker it cannot check, the marker itself, a
`key-add` decision, a `key-probation` or `clock-back` refusal, or a decision on
a start card whose permission mode has a capital letter. Exit 2 means incorrect
usage. A seat predating those words or modes treats them as damage and refuses
all control decisions.

The seat creates the empty `key-add.used` file in the journal folder and
syncs both file and folder before relaying a decision on a `key-add` or
`key-remove` card or a request to remove a key. A removal alone can receive
a new refusal, so even a refused request can block rollback. Without a
usable journal and a synced marker the seat refuses these calls locally.
The seat also syncs the marker before recording either new refusal code
for any card or act.
On opening the journal it restores the marker if it finds a new word.

**The seat and a provider's own permission mode.** This one-way door has no
marker. `check-journal-rollback` finds it in the journal itself and prints
`refused: legacy-rollback the seat journal holds a start card with a permission mode an older seat cannot read`.
The seat writes the whole start card to its journal when the owner approves or
denies it, before the decision goes to the daemon. A card that was only raised
or shown is not in the journal. An older seat does not know a permission mode
with a capital letter, for example `acceptEdits`. It treats a journal with such
a card as damaged and refuses all control decisions. Once the owner approved or denied such a card,
install only a seat that knows these modes.

This refusal answers for a seat older than these modes. When it is the only
reason the check prints, the owner may still install a seat that knows them,
although the check exits 1. When the check also prints
`refused: legacy-rollback the seat journal holds key-add words`, the rule for
those words holds as before.

The check of an installed seat that knows these modes but was built before this
refusal says nothing about them and can exit 0 for such a journal, so do not
rely on it for these modes. The check of a still older seat cannot decode the
card: it says that the journal cannot be read in full and exits 1.

## Order of a first setup

1. Build and key both ends ([Keys](#keys)).
2. Carry each fingerprint to the other end ([The pins](#the-pins)).
3. Write the origin file on both hosts ([The origin file](#the-origin-file)).
4. Open the firewall and set up the proxy ([The firewall](#the-firewall),
   [The reverse proxy](#the-reverse-proxy)).
5. Start the daemon and the seat ([Starting](#starting)).
6. Pair the phone, log in and decide ([Pairing](#pairing),
   [Login and decisions](#login-and-decisions)).
7. Optional, on the authority host: set up the notifier and turn notices on at
   the phone ([Notices](#notices)).

To try the phone with sample cards first, without a lead, see
[Phone trial](#phone-trial).

## Keys

Each end makes its own key once. A key is never overwritten by either command.

On the lead host, as the daemon's user:

```sh
./build/owner/ataniqd seat-gate init [--state-dir DIR]
```

This makes the gate's key in `STATE/owner/gate/` (`cert.pem` and `key.pem`, the
key mode 0600, the folder 0700) and prints one line: the gate's key fingerprint,
64 lower-case hexadecimal digits. `STATE` is the state folder: `--state-dir`,
else `$XDG_STATE_HOME/ataniq`, else `$HOME/.local/state/ataniq`. If either file
is already there the command refuses and writes nothing; move the old pair away
by hand to make a new key.

On the authority host, as the seat's user:

```sh
./build/ataniq-seat gate-init --identity DIR
```

This makes the seat's key in `DIR` (`cert.pem`, `key.pem`; the key mode 0600, the
folder made 0700 when missing) and prints one line: the seat's key fingerprint.
It refuses, and writes nothing, when a file is already there.

Keep each printed line. No command prints the seat's fingerprint again.

## The pins

**At the gate**: `STATE/owner/gate/seat-pins` lists the seat keys the gate lets
in. It is a regular file (not a link) of the daemon's user, mode 0600 or
narrower, at most 4 KiB, one fingerprint per line, at most 4 pins and no
repeat. A blank line and a line that starts with `#` are skipped. The owner
writes it by hand, for example:

```sh
( umask 077; printf '%s\n' SEAT_FINGERPRINT >> STATE/owner/gate/seat-pins )
```

`ataniqd seat-gate pins [--state-dir DIR]` prints the pins as the daemon will
read them. The daemon reads the file once, at start: a change applies at the
next start. A pin alone lets a seat read cards and decide nothing.

**At the seat**: a file that holds the gate's fingerprint and nothing else but
space around it, named by `--gate-pin-file`. It must be a regular file (not a
link) of at most 1 KiB that group and other cannot write. The seat reads it once,
at start.

The identity folder of the seat (`--identity`) and the gate's folder must not be
writable by group or other.

## The origin file

The seat origin is the address of the seat app, such as `https://seat.example`.
A passkey is bound to its host, so both hosts must hold the same origin, and a
change of it means pairing every credential again.

Write it in the form every part accepts today: `https://` and a lower-case
domain name of letters, digits, dots and dashes with at least one dot, a last
label that is not a number, and no port. (The one function that makes an origin
canonical is not built yet; the three checks in use differ at the edges, listed
in [the seat origin](design/seat-gate.md#the-seat-origin).)

- **Lead host.** The owner-local file `ataniq/owner-local/seat-origin` in
  `$XDG_CONFIG_HOME` (when absolute), else in `~/.config`. The daemon reads it
  once, at start, and the console reads it once, at start. Both refuse a file
  that is a link, is not a regular file, is larger than 1 KiB or can be written
  by group or other; use mode 0600. The first line is the origin.
- **Seat host.** The seat reads the origin from `--origin-file PATH`, or takes it
  from `--origin`; give exactly one. The rules are those of the lead host: a
  regular file, not a link, of at most 1 KiB and not writable by group or others.
  The first line is the origin; the seat ignores the rest. The seat's own user
  must be able to read the file: make it root-owned with mode 0644, or owned by
  that user with mode 0600. The seat refuses to start when the file is missing,
  breaks a rule or has an empty first line. Check the file before you switch an
  authority host to a release with this seat: when it breaks a rule, the switch
  stops the services and the new seat exits 2 at its start. Keep the file to one
  line while a rollback to an older seat is possible, because an older seat takes
  the whole file as the origin and refuses to start on a second line.

Without a usable origin file the daemon still starts and its gate serves the
pairing and the reads only; the phone then says the desk does not take phone
logins. The start line says why (see [Starting](#starting)). Without an origin
the console's pairing view says "pairing origin not configured".

## The firewall

The lead host lets one port in, and only from the seat host:

- accept TCP to the gate's address and port (for example `192.0.2.10` port
  `7443`) from the seat host's address (for example `203.0.113.20`) and from no
  other source;
- nothing in the other direction is needed: the gate never dials out.

The gate is the daemon's only network listener, and it exists only with
`--seat-gate`. The daemon refuses an address that is a host name, a wildcard
(`0.0.0.0`, `[::]`), a multicast or broadcast address, one with a zone or one
with port 0, with exit code 10 before it takes a lock. The key pin keeps an
unpinned peer out of the service, but it does not replace the rule: the rule
keeps the port closed to everyone else. A lead's sandbox must not reach the port
either; no test shows that yet (see [Limits](#limits)).

## The reverse proxy

`ataniq-seat` speaks plain HTTP and never listens on a non-loopback address:
`--socket PATH` (mode `--socket-mode`, default 0660) or `--listen 127.0.0.1:PORT`
(a loopback IP literal). On the authority host the release's Caddy listens on
port 80 in plain HTTP and forwards to the seat's socket; it does not terminate
TLS. Port 443 and the TLS for the seat origin belong to the owner's front proxy
on the owner's network, which forwards to port 80 of the authority host. Caddy
takes the client's address from the front proxy's `X-Forwarded-For`. The app
depends on these rules, which the front proxy and the shipped Caddy keep
together:

- **Keep the original Host.** Every POST needs a Host equal to the origin's
  host; any other is answered 403.
- **Pass `Sec-Fetch-Site` and `Origin` through untouched.** Every POST needs
  `Origin` equal to the seat origin and `Sec-Fetch-Site: same-origin`, as a
  browser sends them; a POST without them is answered 403, and no option lets
  one through. The one difference is a plain form's post of the project pages,
  which may also come with no `Origin` header at all when `Sec-Fetch-Site`
  says `same-origin`; `Origin: null` is refused there too. A proxy that removes
  or rewrites either breaks pairing, login, decisions and the project pages.
  A proxy must not add a second `Sec-Fetch-Site` or `Content-Type` header
  either, nor a second `__Host-seat` cookie: a request with two of any of
  them is refused, whatever the first one says.
- **Overwrite the client-address header on every request.** `--socket` needs
  `--client-addr-header NAME`, the header the proxy sets to the client's address,
  because a Unix peer has no address and every client would share one limit. The
  proxy must set it itself on every request and never pass one the client sent;
  the per-source limits (5 pairing tries and 10 login challenges per source in
  15 minutes) trust it. The app reads the last comma-separated entry; a value
  that is not an IP address is ignored, and the peer's address is used instead.
  With `--listen` the option is not required; give it only when the proxy
  overwrites the header on every request.
- **No caching.** Every response carries `Cache-Control: no-store`, and the
  security headers (content security policy, HSTS, `Permissions-Policy`,
  `Referrer-Policy: same-origin`) that the passkey calls and the forms rely
  on. Do not cache and do not remove or change them. The referrer policy in
  particular must stay `same-origin`: under `no-referrer` a browser posts the
  project pages' forms with `Origin: null`, which the seat refuses, so a proxy
  that sets its own `Referrer-Policy` on the seat's site breaks every form. The
  one exception is the notices' service worker, `/sw.js`, which the seat serves
  with `Cache-Control: no-cache` so that the phone checks it for a change; the
  shipped Caddy sets `no-store` on it as on everything else, which does no harm.
  The content security policy includes `manifest-src 'self'` and
  `worker-src 'self'`, which the notices need, and `trusted-types seat-sw`,
  which names the one policy the page makes to register the worker (and no
  other); a proxy that rewrites the policy must keep them, or the Home Screen
  app and its worker are refused.
- **Allow a held request on `/api/watch`.** The live refresh polls
  `POST /api/watch`, which the seat holds for up to 25 seconds before it
  answers. The front proxy's read timeout (how long it waits for the seat's
  answer) must be above 30 seconds, and its buffering must be off for that
  path. The shipped Caddy's `write 30s` and the seat's own 30-second write
  timeout are above the 25 seconds and need no change; do not lower them. A
  proxy that cuts the request earlier makes every page poll again and again,
  each time answered by an error that the page waits out with a growing
  pause, so the page lags without saying why.
- **Pass the card list's stream on at once.** The card list reads
  `POST /api/watch/stream`, a response of type `text/event-stream` that the
  seat keeps open for up to 25 seconds and writes a few bytes to at a time
  (a heartbeat once in 10 seconds, and a hint when the cards change). Every
  proxy on the way must hand each write to the phone as it comes: no
  buffering, no compression, and the same read timeout above 30 seconds as
  for `/api/watch`. The seat sends `X-Accel-Buffering: no` and no
  `Content-Encoding`. The shipped Caddyfile has no `encode` and Caddy's
  `reverse_proxy` flushes a `text/event-stream` response as it comes, so it
  needs no change; whether both hops (the owner's front proxy and Caddy) pass
  a hint on at once is not yet qualified (see
  [the design](design/seat-gate.md#the-card-lists-hint-stream)). A proxy that
  holds the stream back costs nothing but time: the page does not get the
  stream's opening heartbeat within 8 seconds, closes the stream and falls
  back to the poll above until it is shown again.
- **No redirects.** Serve the paths as asked, with no change of host, scheme or
  path. The pairing QR carries its one-time code in the address fragment, which
  must reach the app as the desk drew it. (The app itself answers `/pair`,
  `/login` and `/cards` with a 308 to the path with a slash.)

Port 80 of the authority host must be reachable from the front proxy only: put
a firewall rule on the authority host that admits TCP port 80 from the front
proxy's address and from no other. The shipped Caddyfile trusts every private
address as a proxy (`trusted_proxies static private_ranges`) and takes the
client's address from `X-Forwarded-For`, so a client in a private range that
reaches port 80 itself chooses the address the seat's per-source limits count
and escapes them (the limits for all sources together still hold). The rule is
the owner's own (see
[the README](../deploy/authority-host/README.md#setting-the-host-up-for-it-once-by-hand),
step 6, and [DEPLOY.md](../deploy/authority-host/DEPLOY.md#deploying-the-seat-app)).

The front proxy terminates the TLS, so it sees every request, and the hop from
it to port 80 is plain HTTP on the owner's network. A taken-over proxy or seat
host is a limit of this design (see [Limits](#limits)).

A page that fails on a Host, `Origin` or `Sec-Fetch-Site` mismatch shows the
generic failure of its page ("Pairing failed", "Logging in failed", "Something
went wrong"), not a reason: look for 403 in the proxy's log.

## Starting

On the lead host, with the scratch settings in place (see
[the scratch settings](lead-daemon.md#the-scratch-settings)):

```sh
./build/owner/ataniqd run --owner-channel --seat-gate 192.0.2.10:7443
```

`--seat-gate` needs `--owner-channel` (exit 2 without it). The daemon checks the
address, the gate's key and the pin file before it takes a lock, and once the gate
listens it prints one line with the address, the gate's key fingerprint and what
it serves, never a pin (the origin file is read at start too, and a missing or
unusable one only narrows what the gate serves):

```text
ataniqd: seat gate: listening on 192.0.2.10:7443, key fingerprint <64 hex digits>, seat origin https://seat.example; it serves pair, read, login, decide, watch and genesis
ataniqd: seat gate: listening on 192.0.2.10:7443, key fingerprint <64 hex digits>; it serves pair, read, watch and genesis only: no seat origin is configured (the owner-local seat-origin file is missing or empty)
```

The first line is the one to look for. `watch` is the live refresh (see
[Live refresh](#live-refresh)); a daemon whose service cannot wait would leave
it out. `genesis` is the guided new-project interview, whose threads the daemon
keeps in `owner/genesis/` of the state folder (see
[the design](design/seat-gate.md#guided-new-project)); the line lists the
capabilities of the gate's hello, in words. Compare the printed fingerprint with the
one `seat-gate init` gave and with the seat's pin file.

On the authority host:

```sh
ataniq-seat --origin-file PATH --socket PATH --client-addr-header NAME \
  --gate 192.0.2.10:7443 --gate-pin-file PATH --identity DIR \
  --decision-guard DIR
```

For one or more named gates, use the [gate directory](#gate-directory).
The single-gate form with notices takes `--gate`, `--gate-pin-file` and
`--identity` together. With no gate
configured the seat runs unlinked, pairing and login answer
`daemon_unavailable` and no card offers a decision.

`--notify-socket PATH`, an absolute path, is optional and requires the single
`--gate` form:
it names the Unix socket of the notifier, and turns notices on (see
[Notices](#notices)). Without it the seat tells no one anything, the card list
shows nothing about notices and the notices' routes answer 404. On the authority
host, single-gate notices require the `--gate` form in `SEAT_GATE_ARGS`
and `SEAT_NOTIFY_ARGS=--notify-socket /run/seat-notify/notify.sock` in
the owner's `seat.env`.

`--decision-guard DIR` (default `/var/lib/authority-host`) is the folder the
seat asks, with `decisionguard.Check`, before it relays any decision's challenge
or any decision, and for the card page's buttons, every time. While `decisions.inhibit` is in it, or the folder
is missing, a link or not readable, nothing is relayed and every Approve or Deny
answers `decisions_inhibited` ("Decisions are paused on this host. Nothing was
sent."). That is the authority host's state folder, and it exists there. By hand
on another host, name a folder you own that exists, is a real folder (not a
link) and that the seat can read: while no `decisions.inhibit` is in it,
decisions go through, and a file of that name pauses them. The default fails
closed there, so no decision is ever relayed.

The seat prints `ataniq-seat: linking to the seat gate at ADDR`,
`ataniq-seat: decisions follow the guard in DIR` and
`ataniq-seat: serving on ADDR` to standard error. It keeps the link up in the
background and redials when it drops. Each time the link comes up it prints
what the gate's hello listed, and whether the phone then offers "New project":
`ataniq-seat: the seat gate offers pair, read, login, decide, watch and
genesis; the phone offers New project` (without `genesis`, `the phone offers no
New project`). A gate offering `chat` adds `the phone offers read-only Leads`
to this line. Restarting the seat ends every session of the phone.

On the authority host the seat is not started by hand: its unit is started by
the switch's reload list (see [the README](../deploy/authority-host/README.md#enabling-it)).
The daemon on the lead host has no unit; it is started by hand.

### Gate directory

To serve several gates at one seat, give one `--identity DIR` and repeat
`--gate-entry NAME,HOST:PORT,PIN_FILE` for each gate. Each entry supplies
its own address and pin file. The pin file follows the same rules as
`--gate-pin-file`. Give each gate a unique name of up to 32 lowercase
letters, digits or hyphens, starting with a letter or digit.

The authority-host unit reads `SEAT_GATE_ARGS` from the owner's
`/etc/authority-host/seat/seat.env`. For a single directory entry:

```ini
SEAT_GATE_ARGS="--gate-entry first,203.0.113.20:GATEPORT,/etc/authority-host/seat/gate.pin"
```

Append a space and another complete `--gate-entry NAME,ADDR:PORT,PIN_FILE`
inside the same quotes for each additional gate. Seat notices are off while
more than one gate is served. Leave `SEAT_NOTIFY_ARGS` empty or absent
with **any** entry, including a single entry, or the seat refuses to start.
The owner sets each gate's address in the unit's `IPAddressAllow=` drop-in
and allows its TCP port in the host firewall before switching the release.
See [the deployment template](../deploy/authority-host/seat.env.example).

Open `/` for the directory and log in to each instance separately. The link of
the list you are in, Cards, Projects or Leads, is marked in the row at the top,
and each gate has a group under its name. Cards,
projects and leads link to their own gate under `/g/FINGERPRINT/`, where
`FINGERPRINT` identifies the pinned gate. When one gate goes offline, its
last rows for this session stay visible as stale, with their links disabled.
The other gates remain usable. When pairing from `/pair/`, choose the gate
that issued the code.

## Pairing

For the scratch owner channel, pairing adds the phone's passkey to the
daemon's key list from the console.

1. In the console (`ataniq-console --daemon DIR`, DIR the folder that holds the daemon's socket)
   press `P`, then Enter. The console draws a QR code holding
   `https://seat.example/pair/#CODE`; the code is in the fragment and in no log.
   See [Pair a phone](terminal-console.md#pair-a-phone-when-pairing-is-configured).
2. Scan it with the phone's own browser and tap "Make a passkey". The phone
   asks for its screen lock, face or finger (user verification is required).
3. The phone shows eight numbered words, large, a row for each, and above them
   what to do with them. The console shows eight words too, and
   the line "Compare with your phone. Confirm only if they match." Compare every
   word, in order, on the desk. The words are 64 bits of the key's fingerprint.
   When they match what the phone worked out, the phone also shows the fixed
   line "When the desk has confirmed these words, log in:" and a "Log in" link
   to `/login/` on the same site. The phone is not told when the desk confirms,
   so the page does not redirect or refresh by itself: follow the link once
   the desk has confirmed (step 4).
4. On a match press `c`, then `y` a moment later. `x` rejects. The credential is
   trusted only after this confirm; until then it can neither log in nor decide.
   If the phone says, in a red frame above its words, that the words the seat
   sent do not match its own, do not
   confirm: cancel the pairing at the desk and start a new one.

The code expires by itself. The daemon burns it after five wrong tries, and the
seat allows 5 pairing tries per source in 15 minutes and 6 pairings in 11
minutes from all sources together.

## Login and decisions

**Login.** The seat starts sessions only for the credential kinds
`platform-passkey`, `vault-passkey` and `passkey`. Open `https://seat.example/login/` and tap "Log in with your
passkey". Only a paired passkey is offered. The phone asks for user
verification each time. A login decides nothing; it starts a session in the
`__Host-seat` cookie (Secure, HttpOnly, SameSite=Strict) that ends after 30
minutes idle, 12 hours at most, at logout, or when the seat restarts.
With `--gate`, login opens **Desk** (`/control/`) if the gate's last
hello offered control. Otherwise it opens **Cards** (`/cards/`). If the
first hello is still pending, the seat waits briefly and checks again.
If there is still no answer, it opens Desk, where availability is checked.
With `--gate-entry`, login always opens that entry's **Cards**.

**Cards.** Select **Cards** to see what waits, on a page headed **Now**, and open
a card's page. Two lists stand on it, each with its own result:

| List | What it holds |
| --- | --- |
| Desk requests | The control requests of the desk, as **Desk** lists them: the kind, the short code, the desk, when it was asked and when it ends. No lead is named: open the card, and compare the code there. |
| Project cards | The waiting cards of the projects. On the scratch owner channel this part carries the STAND-IN banner. |

| Beside the list's name | What it means |
| --- | --- |
| `2 waiting` or `none waiting` | The machine answered. The count includes waiting cards that are held or not listed. |
| `unavailable` | The list could not be read. That does not mean that nothing waits. Tap "Try this page again" when it is offered, or look at the desk. |
| `not offered` | This machine has no such list for the phone. A managed desk offers desk requests only, and the scratch owner channel project cards only. |

One list that is unavailable does not hide the other. "Nothing was waiting at about"
and the time of the page show only when both lists were read and are empty.
**Needs attention** shows only when there is something: a card that is held past
the day's limit, and a record whose outcome is unknown. **Recent activity** shows the latest records the machine
gave. It is no complete history, and desk requests have none here.

The project cards and the Card page update by themselves, see
[Live refresh](#live-refresh). Desk requests do not, and the page says so under
their heading. Select **Cards** again to read them. What the page then shows of
them is at most about 25 seconds old: the seat's link to the gate keeps the last
answer for 20 seconds and the app for 5 more. The seat drops both answers after an
act on the Desk page and after the decision of a desk request, so a request you
decided on the phone is gone from the next page. Only an answer that is itself slow
can make this longer, by the time that the page waited.

**Moving between pages.** Every page behind the login has a short row of links
at the top. With `--gate`, the last hello determines which links
appear beside **Cards**. Control adds **Desk**, new projects add **Projects**,
and chat adds **Leads**. If the gate disconnects, those links stay until
the next hello updates them. Before the first hello, **Desk** is visible.
The link of the part you are in is bold, has a
bar under it and is announced as the current page. With a keyboard, the first
Tab reaches "Skip to content", which jumps past the links to the page. The
status, pairing and login pages have no such row. An error page keeps the row
while you are logged in, so you can go on to another part from it. It shows the
links the seat already knows of: it does not ask the desk again, and it does not
show the banner of an open control window. **Now** shows itself with a list that
is unavailable, and is not such an error page. An error page without a live login
has no row. The row has no Log out: Log out stays at the foot of the pages that
had it (the plan page has none, as before).

**Who is speaking.** Every page keeps two voices apart, by shape and not by
colour alone. What the seat says, and what it takes from the machine, stands on
the plain ground or on a square panel. What a lead or an agent wrote stands in
a warm, strongly rounded block, with an edge on its left, and above the block
the seat says whose words they are. Nothing in such a block is the seat's, so
nothing in it approves, confirms or instructs. Your own words, in the project
pages, are quoted and marked "(your own words)".

**On a computer.** In a browser window at least about 960 pixels wide (60rem at
the default text size), the row of links becomes a column on the left that
stays in place while the page scrolls, and the page sits beside it in a
column narrow enough to read comfortably (wider for the card list and the
project list). Only the layout changes: every page shows and does the same as
on the phone. Make the window narrower, or zoom in, and the phone layout comes
back.

**A project card.** Its page reads from top to bottom as a desk card's does.
First comes what is asked, for which project and by whom. Then, large, the
binding: the digits and the words to compare with the desk, and when the card
ends. An expired card says when it expired, and a card that ended in another way
until when it could be decided. Then come the lead's note and the facts in named groups: the request, the
plan, the refs it moves, the changes, the flagged paths, how it differs from an
earlier card, and the evidence. A group that shows paths or refs says that a
lead may have chosen the names, and each name stands in the lead's block. The
decision comes last: the boxes for the flagged paths, Approve, a divider, and
Deny below it with its reason.

**Approve and deny.** A decision is made only on a card's own page, with a fresh
passkey every time. A project card has no press and hold: one tap on Approve or
Deny names the action and the card, and a second tap on the confirm button asks
the phone for one assertion (face, finger or passcode) over a challenge the daemon drew from its own record of the
card. The confirm button keeps the look of the button you tapped: Deny stays
outlined in red. The focus goes to the question, never to a button that decides,
and after Cancel back to the button you tapped. Nothing is submitted by itself, and
one assertion decides one card once.

- Approve is offered when the card may be approved, with one box to tick for
  each flagged path. A card the phone could not show whole (a path or ref too
  long) has Approve withheld, and the page says which part; approve it at the
  desk.
- Deny needs no box and takes an optional reason of up to 500 bytes.
- A decision needs no activity at the desk. It is journaled as confirmed by
  passkey.
- After the owner confirms, only a refusal says nothing was decided. Any other
  answer, or none, shows "Decision sent. Outcome unknown." with "Look again":
  the seat never sends the decision twice by itself. Read the card again before
  deciding again.

## Live refresh

What the owner sees. With the card list or a Card page open, a new card shows
up without a reload, and a card that was decided, withdrawn or replaced
(at the desk, on another phone or by the daemon) stops being offered:

- **The card list** reloads itself when the set of waiting cards changed, at
  most once every 20 seconds, and never while a field on it holds typed text.
  It hears of the change over a stream that the seat holds open (it says only
  that the cards moved, never which or how many). The poll that the Card
  page uses already answers as soon as the seat learns of a change, so the
  stream is not faster: what it changes is that the list holds no poll of
  the session's (the three held polls below are left to the Card pages and
  to lists that fell back), and that each hint names its kind, which later
  stages can add to. When the stream cannot be used (an older browser, a
  proxy that holds it back, a refusal, an error) the list falls back to that
  poll until the page is shown again; you see no difference, and the
  notices behave the same way with either. The stream is closed while the page is hidden or the phone is
  locked, and opened again a second or two after the page is shown. A hidden
  list never reloads: a change it heard of before it was hidden waits, and
  the list reloads once for it when it is shown again.
  A new card that came in through the daemon's door is seen within about 30
  seconds, the interval at which the daemon looks at the door; a decision made
  at the desk or on the phone is seen within a few seconds, and a page that
  just reloaded waits until it is 20 seconds old before it reloads again.
  Every reload is a read of the desk, and the seat's reads share 12 calls in 80
  seconds (see below); the Leads pages have a room of their own and take none
  of them. With several card lists open at once, in a busy period, the reloads
  can use all 12, and a tap of yours on a card may then be
  answered "The desk is busy" for a moment: close the lists you are not looking at.
- **A Card page** never reloads by itself, since you may be ticking boxes.
  When its card was decided elsewhere or changed, the page says "This card
  changed or was decided elsewhere. Look again." with the links "Back to the
  cards" and "Reload", and the sign-off boxes, the reason field, Approve, Deny
  and the confirm button are disabled. Reload to read the card as it is now.
  A page of a card that was already decided or ended says nothing of the kind,
  and a page that sent your decision says what became of it, not "elsewhere".
- **The status line**, under the page's text, is empty while the page is live.
  It says "Not live" when the page was made while the seat watched nothing (the
  gate does not list `watch`, or the link was not up; the page polls no more,
  so reload it), "Not live: the desk is out of reach" while the link to the
  gate is down or the gate does not answer (the page asks again every 30
  seconds), and "Session
  ended. Log in again." when the session is gone.
- A tab that is hidden asks nothing, and asks at once when it is shown again
  (the card list a second or two later, at a random moment, so that the
  tabs and phones that come back together do not ask together).
- Two limits keep the open tabs live, one for each way of asking. Up to
  three streams of one passkey are open at once, across its sessions, card
  lists and Leads pages together: a fourth is refused (a card list falls
  back to the poll, a Leads page keeps to its Refresh link), and the first
  three keep their streams. Up to three polls of one session are held at once (Card
  pages, and lists that fell back): a fourth takes the place of the oldest,
  whose page then waits 25 seconds before it asks again; with more than four
  polling tabs open the pages cannot all stay live (see "Troubleshooting").

What it costs. The seat keeps one long call at the gate for the whole seat,
whatever the number of pages and phones open: a held request that the gate
answers when the set of cards changes or after 25 seconds. The pages ask the
seat, not the gate. The gate takes 60 requests a minute on the seat's one link,
and the seat keeps a room for each kind of call within every 80 seconds: pings
6, decisions 8, pairing and login (anyone's) 12, reads 12, the Leads pages 5,
waits 5 and the new-project pages 12, 60 in all. The Leads pages' 5 hold your
ordinary path within 80 seconds, with no call to spare: the Leads page (1
call), a lead's conversation (2: the list again and the page) and one refresh
of it (2). They were first 2, taken from the reads, which had 14 and shared
them with the Leads pages, and the first lead you selected said the desk was
busy; the 3 more came from the decisions, which are rare, and from the waits.
Pairing and login keep their 12: with fewer, pairing a phone and then logging
in on it met a busy desk. A Leads page past its room says the desk is busy
without taking a card list's read. Measured with three card lists open and
reloading every 20 seconds, no reload of the lists is "busy",
with a conversation refreshed once in 10 seconds or once in 30 seconds or
without one (while the Leads pages shared the reads, a conversation refreshed
once in 10 seconds left almost half of them "busy"); the conversation's own
refreshes are "busy" instead, about three in four when refreshed that often,
and about one in three once in 30 seconds. Opening Leads, selecting a lead
and refreshing it once is never "busy" when you do it once in 80 seconds. An
idle seat sends one wait about every 25 seconds, 4 in 80 seconds, and the
waits' fifth call is for a reconnect: the seat's link lost and back at once
costs one more wait and no refusal. The card list's stream asks the gate
nothing either: it is fed by the same one wait. A page's poll, and the card
list's stream and its heartbeats, are not requests that keep the session
alive: a session still ends 30 minutes after the last page you loaded or tap
you made, however long a page stays open, and the stream ends with it. An
automatic refresh of a visible card list is the same as you reloading it:
it counts as activity, since it shows you the new cards. A hidden page does
not refresh, so a list left in a background tab or on a locked phone does
not keep the session alive.

The stream's limits, which count the card lists' and the Leads pages'
streams together: at most 3 streams open at once for one passkey, across
its sessions (one for each of three tabs), 12 opened a minute for one
passkey, and 32 open in all; and, while a stream is being opened, at most 3
openings of one passkey in progress and 8 in all. A stream past them is
refused with a `Retry-After`, and that page falls back to the poll (a Leads
page to its Refresh link). A
stream's response lasts 25 seconds at most from its request, its opening
included.

A stale offer is never what decides. Live refresh only withdraws an offer
sooner; a tap on an old page is refused by the seat or the daemon as before
("The card changed. Look at it again.").

How to tell it works.

1. Start the daemon and read its start line: it ends in "decide, watch and
   genesis", or "pair, read, watch and genesis only" without a seat origin. A
   line without `watch` means no live refresh (the daemon's service cannot wait).
2. Open `/cards/` on the phone. The status line is empty. A line "Not live"
   means the gate does not list `watch` or the link was down when the page was
   made.
3. Bring a request to the desk and watch the list; it updates without a reload
   within about 30 seconds. Decide a card at the desk: the page of that card
   shows the banner above.
4. The daemon's log (its standard error; `journalctl` if you run the daemon
   under a unit) has one line when the gate answers a wait `wait-full`, at most
   one a minute for each seat:
   `ataniqd: seat gate: seat.wait refused wait-full (peer <16 hex digits>)`.
   One at a reconnect is harmless. The seat pauses 5 seconds after it and
   shows nothing. A line every minute means the gate holds waits for the same
   seat key from somewhere else, such as a second `ataniq-seat` using the same
   identity: stop the extra one.

Behind a proxy. A held request, and a stream, last up to 25 seconds, so the
front proxy's read timeout for the seat must be above 30 seconds and its
buffering of `/api/watch` and `/api/watch/stream` must be off, so that the
answer, and each hint, reaches the phone when the seat writes it (see
[The reverse proxy](#the-reverse-proxy)). To see that the stream works, open
the card list in a desktop browser's network tools: `/api/watch/stream`
stays open and is opened again about every 25 seconds, and `/api/watch` is
not asked. A `/api/watch` every 25 seconds or so instead means the list fell
back to the poll.

## Leads

Select **Leads** after login to see which conversations the desk shares.
In the phone trial the Leads pages carry the banner "**STAND-IN** These leads
and conversations are samples held by the phone trial. No real lead is read,
and nothing here is an approval." Every sample conversation entry begins
"Sample:". Opening the directory reads only the list of leads. Open
`alpha` or `bravo` to read its conversation. The directory lists `charlie`
with its key and **Off**; on the Leads page itself it adds "Chat is off for
this lead. Turn it on at the desk."

On a wide screen **Context** and the directory sit beside the conversation.
Context shows the selected key, sharing mode, state and epoch. **Evidence &
approvals** links to **Open Cards**; it takes a third column on a wide enough
window and otherwise sits under the conversation. The **Timeline** runs below
the panes. On a phone the page opens on the lead's name and the conversation,
then Context, the directory, Evidence and Timeline. In the trial, the project grouping, gate and dated events are labelled
**STAND-IN** samples. With daemon chat the timeline shows the system entries
on the conversation page being read. On a phone, use **Conversation**,
**Evidence** and **Timeline** to jump between sections, or **Back to Leads**
to return to the directory.

The conversation opens on its most recent messages, up to 16, and ends at the
latest one: when long messages do not all fit on one page, or replies arrived
while it was read, the page reads on toward the latest message, up to twice
more. **Show earlier** goes back 16 messages and **Show later** goes on from
the page's last message, through the retained history. **Jump to newest**
opens the conversation again at its latest message. **Refresh** asks for the
recent window again. Each Leads page is one or two calls of the desk (up to
four when the conversation reads on toward its latest message), and they have a room of their own, 5 calls in 80
seconds, apart from the card lists' reads (see [What it costs](#live-refresh)):
opening Leads, selecting a lead and one refresh, with no call to spare. Past it
the page says "The desk is busy. Try
again in a minute.", and the card lists lose nothing to it. The seat reuses only the trial's sample
data, which never changes: its directory for 20 seconds and a transcript page
for 10 seconds. A real lead's directory and transcript are read again for
every page, so a lead the desk turns off shows as off on the next page. A separate
notice says "This page starts again from the oldest kept message." when the
place you asked for is no longer kept (older messages expired, or the page's
place is past the conversation the desk holds now), and another when the lead
changed epochs. The restart notice is not shown across a reset, a change of
the lead's chat setting or a fall of its epoch, where the lead may be another
under the same name.

With real leads, the daemon of `make scratch-seat-build` run as
`build/scratch-seat/ataniqd run --scratch CONFIG --owner-channel --seat-gate
IP:PORT`, the Leads pages show the replies the scratch leads wrote to their
reply folders, read only, for each lead whose chat the desk turned on with
`ataniqd chat set KEY read --config CONFIG`; every lead is off whenever the
daemon starts, and a lead turned off is refused at once. The gate's start line
is then followed by `ataniqd: seat gate: chat: replies the scratch leads wrote
to their outboxes; read only`. That daemon refuses `--trial`, so it never
serves the samples. What the owner prepares is in
[the scratch leads guide](scratch-leads.md#running-real-leads-with-the-seat).

Lead and System labels come from the seat. A lead's words stand in a warm block
with strongly round corners and an edge on its left, under a line of the seat's
own that says **Lead**, the time and "The lead's words, not checked". A system
entry stands on a square panel under **System**. A reply that calls itself
"System", or says that something is approved, is still in the lead's block (see
[Who is speaking](#login-and-decisions)). Links and markup in a reply appear
as text. Approvals are only on Cards. Sending is not built, including for a
lead whose desk setting allows sending.

### New replies without refreshing

With the conversation open at its newest message, a new reply of a lead
whose chat is on appears by itself: the page reads the conversation again,
at most once every 40 seconds, and opens at the newest message: the page
then starts with the first message after the last one you saw (**Show
earlier** goes back to those), and more new replies than fit on one page
leave **Show later**. The hint does not say which lead replied, so a
reply of another lead also reads the page again: with nothing new for this
lead, the page shows the conversation's newest messages again, as its own
address does, and keeps following. When you have scrolled away from the newest
message, or you are reading older messages, the page does not move: the
status line says "New replies." with a link **Show newest**, which loads
the page that holds the newest message, at that message. The
Leads page says "Leads changed." with a link **Refresh** when what it lists
may have changed. Nothing takes the focus, and a page never reads again
by itself while it is hidden, while a field holds typed text, while a dialog
is open or while a link or another control has the focus (after a tap on
**Conversation**, for example): it says "New replies." with **Show newest**
instead. A page shown again catches up once.

The seat learns that the chat moved from the one wait it already holds at
the gate (the gate's hello lists `wait-chat`), as a number that says only
that something it may read moved: never which lead, how much or what. A lead
whose chat is off never makes the page move, and the seat never learns of
its activity. Each read is the page's ordinary read, so the desk authorizes
it as when you tap Refresh. It costs no call of the gate beyond that read:
the directory and the page, 2 of the Leads pages' 5 calls in 80 seconds
(the 40 seconds between two reads keep one open conversation inside them),
and none of the card lists'. One following conversation fits; a refresh by
hand beside it, a second tab following a conversation, or a conversation
that read on toward its latest message can meet "The desk is busy". When a
read the page makes by itself meets it, the busy page replaces the
conversation and the page follows no more: tap **Try this page again** a
minute later. A read that the page makes by itself counts as
activity for the session, like a reload you make; a hidden page reads
nothing, so it does not keep the session alive.

The status line says "Not live" when the page cannot be told (the gate does
not list `wait-chat`, the link is down, the seat refused the page's stream,
for example a fourth open stream of your passkey, or the browser cannot read
the stream): use **Refresh**. A page that says it is not live moves no
more, even for a reply heard of before. When its stream failed, it tries
again when the page is shown again (switch away and back) or reloaded; a
page that was not live when it was made says so from the start and needs a
reload (**Refresh**). In the phone trial the samples never change, so the
pages are live and never move.

## New projects

When the daemon's gate lists `genesis` (its start line ends in `... watch and
genesis`), the card list on the phone has a "New project" button and lists the
projects in progress. Open "Projects" for the project list. If a page says
the desk is busy or unreachable, "Try this page again" reads the same page.
When a Card's decision is still on its way or its outcome is unknown, "Look
again" reads that Card. Nothing is configured for it on either host.

What "New project" does. It starts a short interview: a few rounds of one to
three multiple-choice questions about a project you want to make (what kind,
what it is for, who it is for, how it is built or published, by when). The
questions are the desk's own, from its fixed catalog, and so is the order they
come in. Each question offers its options, each with a one-line example, and,
where the question allows them, "Other" (your own words, a short note of
about 200 letters: the cap is 200 bytes, so accents and emoji take more room),
"You decide for me" and "Skip". On a question that accepts several choices,
use each of those three options on its own. Each question is a panel, how far
you are stands under the title, and above **Next** the page says that an answer
starts nothing. If the phone rejects a particular
answer, it returns to that question and marks it "Check this answer."
"You decide for me" leaves the answer to the desk. On most questions it takes the question's default; on the language, the
sign-in and where a web app runs, the desk picks a value for you, shown under
"What was decided for you" on the summary. Such an answer counts as given, so
a draft plan can be drawn from it, and the plan says "Some answers were
decided for you; you can change them from the summary." (the stored plan of a
finished brief, which cannot be changed, says "Some answers were decided for
you, and finishing accepted them."). Finishing accepts
them as your answers; the summary says so above the finish button. After the
last round you read the
summary: what you chose, what was decided for you and what was left to its
default; "Change" on a row asks that question again (a change clears the later
answers that depended on it, the page says how many, and their questions are
asked again, after the last round too, as round 6 of 6), "Looks right:
finish" saves the answers as the project's brief. You cannot edit them
afterwards. If required answers are missing, finishing also leaves the
project without a plan. "Discard this project"
(after a second page) drops it with all its answers. At most two projects are
open at once; a third "New project" says so. An open project you leave for 14
days is discarded. The card list and `/projects/` list the open ones, so after
a restart of the seat you find them again.

The plan. When every required answer is given and the desk has a plan template
for the kind of project (a web app or a one-page tool, a newsletter or an
article, a podcast or a book), the summary has "See the draft plan"; otherwise
it says how many answers are filled in, or that there is no template for this
kind yet. The plan page (`/projects/<id>/plan`) shows, in this order: "Draft
plan" (or, once finished, "Plan, revision 1"), with the project's title and
the first six digits of its id, and the lines "This plan gives no permission to
do the work. Viewing it starts nothing." and, for a draft, "This is a draft;
finishing the interview keeps it as revision 1. You can change the draft by
editing your answers.";
the first demo; what waits for you (the review points you chose, and always "Publishing, releases,
pushing code, credentials and raising any limit always wait for you, whatever
the plan says."); the outside services the work would use; where the files
live; the suggested monthly budget, which the desk does not enforce; the estimate (an
estimate, not a promise); the plan's warnings; the milestones, each a section
you open, with its tasks, their kind and size and what each waits for; your
own notes, each quoted and marked as your words, never given to a tool, with
the question it answers above it ("Do you prefer a programming language?", or
"A note" for a note of your own); and "What a charter would cover", a draft of
words only ("Draft. Not signed. It allows nothing. ..."). Open "Read the
proposed limits on the work" for the work areas, the outside services, where
it would stop for you and the line "Always
stopping for you before publishing, releases, pushing code, credentials and
raising any limit." The suggested monthly budget follows that list. To tune the
plan, go back to the summary and change an answer:
the draft is drawn again from the answers. "Looks right: finish" keeps the
brief and its plan, revision 1, which never changes afterwards; the finished
page then has "See the plan" and points you to the desk for the next step.
If there is no plan, the finished page says why: required answers were
missing, or the desk has no template for that kind of project. The short digest under the
heading ("Plan 3c3c3c3c3c3c") is the same for the draft and the kept plan of
the same answers, so you can tell they match; when some answers were decided
for you, finishing accepts them, which changes the brief, so the kept plan
has the draft's content under another digest.

What it does not do. Nothing starts: no agent is run and no agent is given the
answers, the brief or the plan, and nothing is built or published. An answer
only describes the project; it never approves anything, and the project pages
hold no approve or deny control. The plan page uses links and native disclosures. It has no button,
form or script; nothing is signed, allowed or started from it, and it is
never a card, on the card list or in a notice. The answers are kept on the desk, by the
daemon, in `owner/genesis/` of its state folder (one file per project, mode
0600), and are sent nowhere else. Never type a password, a key or a token: say
that a credential is needed instead. Text that looks like one is refused ("That
looks like a password or key. ..."), and the page never shows it back.

What it costs. The pages are plain pages with forms, and each answer is one call
of the gate. The seat keeps 12 calls in 80 seconds of the gate's rate for them;
answering a round every 5 seconds stays inside it, because an answer and the
page after it are one call. Opening the plan page is one call (two when no plan can be drawn yet, since the
thread's round is read too); reopening a draft within 10 seconds, or the kept
plan within 5 minutes, is none. Past it the page says
"The desk is busy. Try again in a minute." and nothing is sent.

## Notices

A notice is a small push that the owner's phone shows when cards are waiting and
no page of the seat is open: one line, "3 waiting". It is optional and off until
the notifier is set up and the seat is started with `--notify-socket`. It is a
hint to look and nothing else: it shows no card, has no button, and a tap opens
the card list; a decision still needs the Card page and the passkey. The design
is [Notices](design/seat-gate.md#notices).

Built and tested on loopback, not deployed and not tried on a phone yet. The
steps below are written from the code; what the iPhone itself does (its
prompts, its settings, whether it accepts the service worker's registration
under the page's Trusted Types rule) is for the phone trial to confirm.

What runs. The seat tells the notifier one number over a Unix socket (how many
cards wait); the notifier, a separate unit with its own user, holds the push key
and the phone's subscription, and sends the push to Apple's push service, which
delivers it. The notifier's setup is the owner's, once, by hand, on the
authority host: the user, the key, the contact, the unit's drop-in that allows
its one outbound path, the firewall rule and the line in `seat.env`. It is in
[the README](../deploy/authority-host/README.md#the-notifier) (what it does and
how to set it up) and in
[DEPLOY.md](../deploy/authority-host/DEPLOY.md#deploying-the-notifier) (the
order of the steps).

### When a notice is sent

The seat sends one when the number of waiting cards is above what it last told
the notifier, unless:

- a page of the seat polled in the last 60 seconds (a page that is open and
  visible is one you are looking at; a hidden tab or a phone that has put the
  page to sleep asks nothing, so close the pages and wait a minute when you
  test). The cards that page found waiting count as seen: closing the page does
  not bring a notice for them, only a card that comes after its last poll does.
  The card list's stream holds notices back too: each time the list opens
  its stream, which it does only while it is shown and again about every 25
  seconds, it holds them back for 30 seconds, and the cards it shows count
  as seen, so the list open in front of you brings no notice and closing it
  brings none for cards it showed. What the seat writes on the stream does
  not count, since a phone put to sleep can leave the stream open: a card
  that comes while the list is open but that the list has not shown yet
  (the phone locked before it reloaded) brings its notice about 30 seconds
  later;
- the count came back up after a dip, to no more than what was last told, and
  fewer than 2 minutes have passed since the last notice (a card decided and
  another asked is not a new notice at once): so with the count not rising,
  there is at most one notice every 2 minutes;
- 30 calls to the notifier were already answered in the 24 hours since the first
  of them (a call it took or refused with a code, `rate_limited` too; a call it
  did not answer, because it was down or unreachable, does not count, so an
  outage does not use up the day; at most 200 calls of any end are made in the
  same time);
- the last call failed lately: the seat waits a minute, then 2, 4, 8, 16 and at
  most 30 minutes between tries while the notifier fails, and a call it takes
  ends that;
- the seat is not live: the gate does not list `watch` (see
  [Live refresh](#live-refresh)), or the link to the desk is down ("Not live: the
  desk is out of reach"). No notice is stored for later; once the seat is live
  again the count is judged afresh, and cards still above what was told then
  bring the notice.

Restarting the seat starts the tally anew, so a restart can send one more notice
for the cards then waiting. The notifier holds a limit of its own, 30 pushes in
any hour for all subscriptions together, whatever the seat asks. When the phone cannot
be reached, Apple's push service keeps a notice for up to 1 hour (the notifier
asks it to), and a newer notice replaces an older one not yet delivered.

### Turning notices on, on the phone

1. The notifier is set up and the seat runs with `--notify-socket`. You can see
   it: the card list has a **Notices** section at its foot. Without that
   section there is no notifier configured (see "Troubleshooting").
2. On the iPhone, open the seat's address in Safari and log in as usual.
   Notices work only from the Home Screen app, so add the seat's page to the
   Home Screen (Share, then Add to Home Screen; the app is named "Seat" and
   opens on the card list), and open it from the new icon. In Safari the
   section says "Open this page from the Home Screen app to turn on notices." and
   has no button.
3. In the Home Screen app, open the card list. If it shows the login page, log in
   there, then select **Cards** if login opened Desk.
4. Tap **Enable notices** and allow the phone's prompt. The status line says
   "Working." and then "Notices are on."; the button becomes **Stop notices**.
   The permission is asked only by that tap.
5. Test it ([Testing it](#testing-it)).

The status line is the page's own (a fixed text, never one the seat or the
phone sent):

| Status line | Meaning |
| --- | --- |
| "This browser cannot show notices." | The browser lacks service workers, push or notifications. No button. |
| "Open this page from the Home Screen app to turn on notices." | The page is open in Safari, not from the Home Screen. No button. |
| "Working." | A tap is being carried out. |
| "Notices are on." / "Notices are off." | This phone's browser holds a push subscription or not. It is the browser's own state: it does not ask the notifier. |
| "Notices need your permission. Change it in the phone's settings." | The prompt was refused or dismissed, or notifications are off for the app. Allow them in the phone's notification settings for the Seat app, then tap Enable again. |
| "Could not turn on notices. Try again later." / "Could not stop notices. Try again later." | Any other failure; see "Troubleshooting". |
| "No room for another phone. Stop notices on another phone first." | The notifier holds 4 subscriptions already. |
| "Too many tries. Wait a minute." | More than 6 calls in a minute from one passkey's sessions. |
| "Session ended. Log in again." | The session is gone. |

### Turning notices off

Tap **Stop notices** on that phone: the notifier forgets the subscription and
the phone drops it ("Notices are off."). If the notifier cannot be reached the
phone keeps its subscription and you can tap again. To stop every notice from
the host, stop the notifier (`systemctl stop ataniq-seat-notify.service`) or
remove the `SEAT_NOTIFY_ARGS` line from `seat.env` and restart the seat (see
[the README's rollback](../deploy/authority-host/README.md#rollback-1)); the
phone's Notices section disappears (with the flag removed; with the notifier
only stopped it stays and its taps fail).

### Testing it

As the seat user, the only user the notifier serves, on the authority host:

```sh
sudo -u seat RELEASE/bin/ataniq-seat-notify send-test --socket /run/seat-notify/notify.sock 3
```

It prints `sent K`, how many pushes Apple's push service accepted. `sent 0` with
no phone subscribed shows only that the socket, the user check and the answer
work. With a phone subscribed, the phone shows "3 waiting". A test spends from
the notifier's 30 pushes an hour. The second test is real: close the seat's pages
on the phone, wait a minute, and bring a request to the desk; the notice follows
within about 30 seconds, the interval at which the daemon looks at its door. A
notice opens the card list. If it asks you to log in and login opens Desk,
select **Cards**.

### What a notice costs in privacy, and what a taken-over host can do

The text is encrypted to the phone, so Apple's push service reads no count. It
sees that the notifier sent a push to the phone's subscription, when, how large
it was and the push's headers (among them the contact the owner put in
`NOTIFY_SUBJECT`). A taken-over seat can fake or spam notices, up to the
notifier's 30 pushes an hour, and can fill the four subscription places so that
the phone is refused; a taken-over notifier can send the phone any push but the
phone shows only "N waiting" or "Cards are waiting" and a link to the card list.
Neither can decide a card. Every notice that is false is a reason to log in, and
the seat can turn a login into a decision (see [Limits](#limits)). The full
list is in [the design](design/seat-gate.md#what-a-taken-over-seat-or-notifier-can-do).

Not built: quiet hours (a notice comes at any hour the rules allow), an email or
other fallback when the phone cannot be reached, a notice for a single card and
question cards.

## Credential kinds

The gate stores `platform-passkey`, `vault-passkey` or `passkey` according
to the authenticator's claimed AAGUID. The seat looks up the model label
locally. A roaming hardware key such as a Nitrokey 3 with an unlisted
AAGUID still has stored kind `passkey`. The model reads `unknown` until
the table recognizes it. A model name grants no extra rights. WebAuthn
pairing never stores `security-key`. An all-zero AAGUID travels as an
empty string. The seat shows “missing” and withholds Approve on that
`key-add` card.

The owner sets the hardware key's FIDO2 PIN before pairing. Registration
requires ES256, user presence and user verification. Each assertion also
requires verification. With attestation `none`, the kind, model, AAGUID
and backup flags are “Claimed, not proven”. A compromised seat can
substitute its own credential during registration and show matching words.
The card cannot detect that swap. If the new key cannot log in, the owner
should suspect a swap and use the older key to remove the addition promptly.

The accepted-kinds policy is the optional `"kinds"` key of `owner/scratch.json`
in the state folder: a list of those three names, each at most once. Absent or
empty, every kind is accepted. A project with a nonempty list must include
`passkey` to accept that hardware key. Login and control cards accept all
three kinds. The project policy applies when a Qargi decision's challenge is
asked and when the decision is made (`kind-refused`). A name that is not a kind
refuses the settings. The policy is advisory: it does not hold against a
taken-over seat. See [the scratch settings](lead-daemon.md#the-scratch-settings).

## Rotation

Each gate holds a list of seat pins (at most 4), and the seat holds one pin
for each gate. When rotating the seat's key, perform each lead-host step on
every configured gate before proceeding.

**A seat key.**

1. On the authority host make the new key in a new folder:
   `ataniq-seat gate-init --identity NEWDIR`.
2. On the lead host add its fingerprint to `seat-pins`, beside the old one, and
   restart the daemon.
3. On the authority host restart the seat with `--identity NEWDIR`.
4. On the lead host remove the old pin and restart the daemon.

If the order is wrong: removing the old pin before the seat runs the new key, or
starting the seat on the new key before the daemon has been restarted with its
pin, leaves the seat unable to connect. Pairing and login answer "The desk could
not be reached" until the pin and the key agree and the daemon has been restarted.
Every daemon restart drops the outstanding challenges (a tap in progress says it
took too long), and the stand-in door keeps nothing across a restart. Paired
passkeys are not touched.

**The gate key.**

1. On the lead host move `cert.pem` and `key.pem` out of `STATE/owner/gate/` (keep
   `seat-pins`) and run `ataniqd seat-gate init`; note the new fingerprint.
2. On the authority host put the new fingerprint in the gate pin file.
3. Restart the daemon and the seat.

The seat cannot reach the gate between the two restarts. If only one of them is
restarted, the pinned key does not match and the seat cannot connect. Paired
passkeys are not touched: they are bound to the seat origin, not to the gate key.

**The seat origin.** A new origin is a new relying party. A credential
bound to the old origin needs the owner’s recovery ceremony before it can be
replaced for the new origin.

**An owner passkey.** On the phone’s desk control page, select the passkey by
its display ID and open its removal card. Check the ID and the last-key warning
before signing. Approve and Deny each require a fresh passkey assertion in the
`key-remove` domain. Approving removal of the last key enters owner recovery.
The scratch console’s key operations refuse removal of a live key. To cut
a seat's reads at once, remove its pin and restart the daemon.

## Builds with a tag

The following targets build the scratch owner-channel and canary binaries.
Each runs `make doctor` first and starts nothing.

- `make ownerchannel-build` builds the daemon with `ataniq_ownerchannel` alone
  into `build/owner/`: the owner channel and the gate, with the phone trial.
- `make scratch-seat-build` builds the daemon with both tags,
  `ataniq_ownerchannel` and `ataniq_canary`, into `build/scratch-seat/`: the
  owner channel and the gate with scratch mode (see
  [the scratch leads guide](scratch-leads.md)), for the owner's own trial of
  real scratch leads with the seat gate.
- `make canary-build` builds the binaries of the attended canary run with
  `ataniq_canary` alone into `build/canary/`.

All three folders are ignored by git. Each build is provisional and
unqualified, and [Scratch only](#scratch-only) holds for the two with the gate.

## Scratch only

The owner-channel phone path is for scratch state. The phone shows the STAND-IN banner on the
project cards of the card list, on a card and on its path pages: "Scratch only: the desk runs a stand-in door
on scratch state. Nothing here is a real approval." The daemon prints its own
STAND-IN banner at start. It means:

- the door behind the owner channel is a stand-in that gives no real approval;
- the owner channel is unqualified;
- the same-user limit stands until the sandbox that keeps leads off the daemon's
  user is qualified and the key list is protected: a process of the daemon's user
  outside a sandbox can read the gate key, add a pin, rewrite the origin file and
  edit the key list and the journal.

## Phone trial

The phone trial lets the owner try the phone end to end against a real daemon
on the lead host before any lead asks for anything: sample cards made on demand,
decided on the phone through the real decision path, and applied to nothing. It
is a STAND-IN rig for scratch state only, in the tagged build only
(`make ownerchannel-build`).

What is real: the daemon, the gate, the seat, the owner channel's service and
its journal, the key list and the pairing, and everything a decision goes
through: the challenge, the passkey assertion and its verification, the
decision record, the stand-in door's checks of the binding and the journal's
evidence. Nothing of that is skipped or loosened. What is a sample: the request
(no lead wrote it; its note says so) and what the host would find for it (the
merge, the suite record, named `trial-no-suite-ran-...`, the review and the
branches), made up and kept in memory. No git runs, no sandbox starts, and the
trial's settings name no mirror, drop folder, sandbox or work folder, so there is
nothing a trial card could be applied to.

On the lead host, in order (the folders are scratch folders of your own, never
the account's default state or runtime folder):

```sh
make ownerchannel-build
./build/owner/ataniqd trial init --state-dir /scratch/trial/state
./build/owner/ataniqd seat-gate init --state-dir /scratch/trial/state
# put the seat's key fingerprint in /scratch/trial/state/owner/gate/seat-pins
# (one line, mode 0600) and write the origin file (see The origin file)
./build/owner/ataniqd run --owner-channel --trial \
  --state-dir /scratch/trial/state --runtime-dir /scratch/trial/run \
  --seat-gate 192.0.2.10:7443
```

`trial init` writes `owner/scratch.json` of the state folder with `"trial": true`,
a sample project (`trial-project`), role (`trial-lead`) and target
(`refs/heads/develop`), the stand-in door and the three kinds of passkey
(`platform-passkey`, `vault-passkey`, `passkey`), so no settings are written by
hand. It refuses a state folder that is, lies inside or contains the account's
default state or runtime folder, and never overwrites settings that are there.
The daemon prints the STAND-IN banner and then

```text
ataniqd: owner channel: TRIAL: sample cards only, made by ataniqd trial submit; an approval applies nothing
```

On the authority host start the seat pinned to the printed gate fingerprint, as
in [Starting](#starting). Pair the phone at the desk
(`ataniq-console --daemon /scratch/trial/run`, see [Pairing](#pairing)) and log
in on the phone. Then, on the lead host, as the daemon's user:

```sh
./build/owner/ataniqd trial submit --socket /scratch/trial/run/daemon.sock --kind finish
./build/owner/ataniqd trial submit --socket /scratch/trial/run/daemon.sock --kind branch-prune
./build/owner/ataniqd trial submit --socket /scratch/trial/run/daemon.sock --kind finish --count 3
```

The kind is `finish` or `branch-prune` (nothing else, `prune` included). Each
prints one line per card (`card ap-...: finish trial-login-retry-1 (request
rq-trial-...)`) or per refusal (`no card: ...`, with the door's code, such as
`request-duplicate` for a second branch prune while one is open). With the card list
open on the phone a new card arrives by itself ([Live refresh](#live-refresh));
with the list closed and notices on, a notice says that cards wait
([Notices](#notices)).

- A finish card shows a sample feature, its plan (`qargi feature finish ...`,
  with the stand-in's plan token), three or four changed paths with their
  patch, and, on every other card, the `Makefile`, a flagged path that needs its
  own sign-off before Approve.
- A branch-prune card deletes two or three sample branches. The daemon takes no prune
  request from a lead yet, so the trial asks the stand-in door to plan it
  directly; it is decided like any card. One branch prune is open at a time.
- Approve or Deny with the passkey as for a real card. An approved trial card
  ends **not-applied**, with the line `applied: nothing (trial)`: the door took
  the approval, the use passed its checks, and nothing moved. An outcome that is
  unknown (the trial never makes one) keeps the host's own line, not the
  trial's. The project's daily limit counts trial approvals as any.
- The journal, `owner/journal.db` of the state folder, keeps each decision with
  the evidence of its assertion, and each outcome with the trial's line.

With `--seat-gate` the trial's gate, and no other, also serves the seat's lead
pages from STAND-IN samples (a scratch daemon's gate serves real leads'
replies instead, see [Leads](#leads)): the capability `chat` (read only, see
[the design](design/seat-gate.md#chat)). The gate's start line then ends
`... watch, genesis, chat and wait-chat` and is followed by

```text
ataniqd: seat gate: chat: STAND-IN sample leads and conversations of the phone trial, held in memory; no lead is read or reached
```

The samples are three leads held in memory: `daemon:alpha` (running, a short
conversation with a long reply marked cut, replies of several lines, a reply
that looks like markup, which a page shows as text, and restart lines),
`daemon:bravo` (stopped) and `daemon:charlie`, whose chat is off and which
shows its key and **Off**. Every lead reply and every system line begins
"Sample:" (`Sample: lead restarted, epoch 3`), and every result is marked as a
sample, so the seat shows a banner. No lead, conversation file or
other part of the daemon is read or reached, nothing is written, and nothing
can be sent: there is no way to send a message from the seat yet. Open **Leads** after login to read the samples.

`wait-chat` says the gate also offers the seat's live wait a chat cursor, a
number that changes when what the seat may read of the leads' chat changes
(see [the design](design/seat-gate.md#chat-hints-on-the-wait)). It carries no
text of a lead, and a lead whose chat is off never moves it. It is keyed by a
secret the daemon makes at each start and never sends, so its value means
nothing across a restart, and it only says that something may have changed: it
never allows a read, which the gate authorizes on every `seat.chat` call. The
samples never change, so the trial's cursor never moves while the trial runs.

`--trial` needs `--owner-channel` (exit 2 without it). The daemon refuses the
trial's settings without `--trial`, and other settings with it (exit 10), and a
state folder or a runtime folder that is, lies inside or contains the account's
default state or runtime folder (exit 10; so `--runtime-dir` is required in
practice, as the default runtime folder is one), before it takes a lock. `trial submit` makes 1 to 10 cards (`--count`, default 1) and
exits 0 when every card was made, 1 after a refusal or a failure, 2 for usage,
20 when no daemon answers, 21 unauthorized and 22 for a protocol error, which is
also the answer of a daemon not started with `--trial`. A call that stops after
some of its cards (it ended, or a sample failed) prints the lines of the cards
already made, which are on the phone, and then `stopped after N of M cards`,
exit 1. A refused request leaves nothing of its sample in the daemon's memory.
The operation needs no decider's place: it decides and applies nothing, and the
daemon's own-user check on its socket is its guard (any process of that user
can make sample cards, within the stand-in door's own caps). The stand-in door keeps
nothing across a restart: the sample cards are gone after one, and the journal
keeps what was decided. The card numbers start from the time of day (the UTC
seconds of the day times 1000, plus 1) and, when the journal holds ids of the
day, past the highest number it names, so that a restart, in the same second or
after the clock was set back, makes no card whose id the journal holds an entry
for. The plain scratch pass numbers its stand-in's cards the same way.

## Limits

The full list is [Limits that stay](design/seat-gate.md#limits-that-stay), and the
conditions before any real use are [Dogfood limits](design/seat-gate.md#dogfood-limits).
The ones an operator meets:

- A passkey assertion binds the card's digest, not what the phone showed; a
  taken-over seat host or proxy can show one card and ask for another, and can
  turn a login into a decision.
- Strangers who reach the seat can use up its limits and keep the owner from
  pairing or logging in on the phone for a while; the desk is never affected.
- The lead's sandbox must not reach the gate's port, and no qualification case
  shows it yet.
- Nothing is queued while the phone or the gate is offline.
- A held poll costs the gate nothing, but a taken-over seat can fake liveness:
  it can say that nothing changed, or that a gone card is live. The daemon still
  checks the card's binding on every decision, so a stale offer is refused, not
  taken.
- Notices (see [Notices](#notices)) are not tried on a phone. They have no quiet
  hours and no fallback when the phone cannot be reached, none for a single card
  and no question cards. A taken-over seat can fake or spam them, and each one
  is a reason to log in, which the seat can turn into a decision.

## Troubleshooting

At the daemon's start:

| What you see | Cause | What to do |
| --- | --- | --- |
| `--seat-gate needs --owner-channel` (exit 2) | The flag was given without the owner channel. | Add `--owner-channel`. |
| `--seat-gate:` and a message about the address (exit 10) | A host name, wildcard, multicast or broadcast address, an address with a zone, or port 0. | Give one IP address of the host and a port. |
| `the gate's key in ... cannot be used` (exit 10) | No key, or the folder or files are not safe. | `ataniqd seat-gate init`; the folder must not be writable by group or other. |
| `... pins no seat key, so no seat could connect`, or a message about the pin file naming a line (exit 10) | No pin, no file, a link, a mode wider than 0600, another owner, more than 4 pins, a repeat or a line that is not a fingerprint. | Fix `seat-pins`; `ataniqd seat-gate pins` shows what is read. |
| `seat gate: cannot listen on ...` (exit 18) | The port is taken or the address is not the host's. | Free the port or change ADDR. |
| `seat gate: the guided interview is not served: its thread store did not open (REASON); ...` (the daemon runs on) | The folder `owner/genesis/` of the state folder could not be used, as REASON says: `folder-link` (a link), `folder-owner` (not the daemon user's), `folder-mode` (writable by group or other), `too-many-files` (more than 64 entries), `folder-not-folder`, `folder-make`, `folder-read`, `folder-open` or `folder-replaced` (cannot be made, read or opened, or was replaced while it was opened), `file-remove` or `file-write` (an old or expired thread file cannot be removed or written), `catalog` (the build's question catalog does not load). The gate starts without the interview: its start line has no `genesis` and the phone shows no "New project"; pairing, reads, logins and decisions are served as before. | Fix or move the folder by hand, then restart the daemon; it never repairs the folder and never reads or writes in it while it is in doubt. |
| Start line says `it serves pair, read, watch and genesis only` (before the thread store, `pair, read and watch only`) | No usable origin file (missing, empty, refused or not canonical), or a service that cannot decide. | Fix the origin file and restart; the phone says the desk does not take phone logins until then. |

At the seat's start (exit 2 with a message on standard error): `--gate-pin-file:`
followed by "cannot be read, or is a link", "is writable by group or other" or "does
not hold exactly one fingerprint of 64 lower-case hex digits"; `--origin-file:`
followed by "file does not exist", "the first line is empty", "the first line is not an
origin", "ownerlocal: the file
is not a regular file" (a link too), "ownerlocal: the file is larger than 1 KiB",
"ownerlocal: the file can be written by its group or by others" or "ownerlocal: the
file cannot be read" (for example, the seat's user may not read it); `--identity:`
the key cannot be used; `--socket needs --client-addr-header`.

What the phone shows, by the code the seat's API answers:

| The phone says | Code | Likely cause | What to do |
| --- | --- | --- | --- |
| "The desk could not be reached." / "cannot be reached" | `daemon_unavailable` | The link is down: daemon not running, the firewall, a wrong address, a pin on either end that does not match, or the seat started without `--gate`. | Check the daemon's start line, the firewall and both pins. |
| "The desk did not accept this code. It may have expired or been used." | `code_refused` | The code expired, was used or was tried wrongly five times. | Start a new pairing at the desk. |
| "Too many tries. Wait a while..." | `rate_limited` | The pairing or login limits of the seat. | Wait; the limits age out. |
| "Decisions are paused on this host." (on the card page, in place of the Approve and Deny buttons) or "Decisions are paused on this host. Nothing was sent." (after a tap) | `decisions_inhibited` | The authority host's decision inhibit is there (a switch under way, a boot not yet requalified, a failure), or the `--decision-guard` folder is missing, a link or not readable. The seat logs the guard's code (`decision-guard-...`). | On the authority host, `ah-switch status` says why. On another host, check `--decision-guard`. Tap again once decisions are taken. |
| "The desk is busy. Try again in a minute." | `desk_busy` | The seat's room at the gate, or the gate's rate, is used up. | Wait a few minutes. |
| "The desk is busy. Try again in a minute." on the project pages, or on any page, and the page does not say which limit refused | `desk_busy` | One of the seat's own limits refused the call, and the seat's log (standard error; the journal of its unit) has the line that says which. `ataniq-seat: the link has no room for a call of kind KIND (USED of ROOM in the last 80 seconds); the page says the desk is busy`: the link's room at the gate for that kind of call (KIND is `public`, `read`, `chat`, `decide` or `genesis`; the card lists' reads have 12 calls in 80 seconds, the Leads pages' calls are `chat`, with 5 calls in 80 seconds of their own; the interview's is 12 calls in 80 seconds) is spent, and nothing was sent. `ataniq-seat: the project pages' limit of 30 requests a minute was reached for one credential`: the phone's pages of the projects were asked for more than 30 times in a minute, which is the app's limit for one passkey, apart from the link's room. Either line is written once in 30 seconds for what it names, and the next one ends `N more since the last line` for the refusals held back in between; no line holds a project, a card, a passkey or an answer. If neither line is in the log, the gate refused (see the daemon's log). At most every 10 minutes, after a period in which the link refused a call, it also writes `ataniq-seat: calls of the link in the last N minutes, taken/refused by kind: public T/R, read T/R, chat T/R, decide T/R, genesis T/R, wait T/R`, the calls of each kind it sent and refused in that period. | Wait a minute and tap again; the rooms come back as the 80 seconds pass. If it repeats with no one tapping fast, tell the lead, with the lines and their times. |
| No "Leads" in the menu, or "The desk does not offer lead chat." | (a page) | The connected daemon's gate does not list `chat`: only the phone trial's gate and the gate of a scratch daemon of `make scratch-seat-build` (`run --scratch CONFIG --owner-channel`) serve it (the seat's log line of the gate's offer does not end `the phone offers read-only Leads`). While the seat cannot reach the gate, a Leads page says "The desk cannot be reached. Try again in a moment." instead, with a link to try again. | Run the phone trial's gate or the scratch daemon with the gate, or use the desk; for the second page, wait and try again. |
| No "New project" on the card list, or "New projects are not offered" | (a page) | The daemon's gate does not list `genesis` (the seat's log says `the phone offers no New project`), or the seat runs without `--gate`. | Check the daemon's start line; restart the daemon with its gate. |
| "That project is not open. ..." or "No such project" | (a page) | The project was finished, discarded, or left for 14 days, or the address is not one of the seat's. | Start a new one from the card list. |
| "The desk does not take phone logins now." | `login_unavailable` | The gate is read-only: no usable origin file at the daemon. | Fix the origin file, restart the daemon. |
| "No passkey is paired with the desk yet." | `not_paired` | The key list holds no usable credential. | Pair the phone at the desk. |
| "The desk did not take this passkey." | `login_refused` | Not paired, revoked, a kind the daemon does not know, or an assertion that did not verify (often a wrong origin on one host). | Check the origin on both hosts and use a live paired key. |
| "The browser refused this site's name for a passkey." | `site_refused` (a browser error) | The origin is not a valid relying party for the phone's browser. | Check the origin and the proxy's name and certificate. |
| "Set a screen lock on this phone, then try again." | `user_verification_required` | The phone has no screen lock. | Set one. |
| "Pairing failed.", "Logging in failed.", "Something went wrong." | `failed` | A refusal with no code the page knows, including a 403 from the Host, `Origin` or `Sec-Fetch-Site` rules. | Look in the proxy's log for 403, and check [the reverse proxy](#the-reverse-proxy). |
| "This took too long, or the card changed. Look at the card and tap again.", or "... Look at the card, then try again." on a card that is approved by a hold or a tap | `challenge_stale` | The challenge expired (5 minutes), was used, or the daemon was restarted. | Tap again. |
| "The card changed. Look at it again." | `card_changed` | The card was replaced since the page was read. | Reload the card. |
| "The card's time ran out." | `card_expired` | The card expired; a new challenge cannot renew it. | Nothing to do on the phone; see the card at the desk. |
| "The card cannot be decided now. Look at it again." | `cannot_decide` | Already decided, void or in another state. | Reload the card. |
| "The phone's answer was not accepted. If this repeats, check the seat at the desk." | `assertion_refused` | The assertion did not verify. | Check the origin on both hosts and the gate key the seat has pinned. |
| "This phone's passkey is no longer paired. Use another paired key or owner recovery." | `key_revoked` | The gate reported `key-revoked` or `key-unknown` for the decision. Every session logged in with that passkey ends, on every tab and phone. | Use another live paired owner key. If none is usable, follow the owner’s recovery ceremony. |
| "A newly added key cannot approve key changes for 24 hours." | `key_probation` | The gate reported `key-probation` for an approval or a removal that would leave only newly added keys. | Use an eligible key to approve, or wait until the 24 hours have passed. |
| "The host's clock is behind its records. Nothing was added." | `clock_back` | The gate reported `clock-back` for a key addition. | Check the host clock before trying again. |
| "This project does not take decisions from this kind of passkey." | `kind_refused` | The `"kinds"` policy excludes the credential's claimed kind. | Use a paired credential accepted by the policy. |
| "Decision sent. Outcome unknown." | `outcome_unknown` | The answer was lost after the decision was sent. | Tap "Look again" and read the card; never retry blindly. |
| "The session ended. Log in again." | `session_ended` | Idle 30 minutes, 12 hours, a seat restart, or a logout. | Log in. |
| "This is too large to send." | `too_large` | The card or decision does not fit the gate's frame. | Decide at the desk. |
| Status line "Not live" | (none: the page's own) | The page was made while the seat watched nothing: the gate does not list `watch` (the daemon's start line has no `watch`), or the link was down. | Reload. Check the daemon's start line and the link. |
| Status line "Not live: the desk is out of reach" | `offline` (answer of `POST /api/watch`) | The seat's link to the gate is down, or a wait got no answer from the gate (it timed out). The watcher retries after 1 second, doubling to 30, and any answer of the gate, even a refusal, lifts it at once. The page asks again every 30 seconds. | Check the daemon, the firewall and both pins as for `daemon_unavailable`. It clears by itself once the link is back. |
| Status line "Session ended. Log in again." | `ended` (answer of `POST /api/watch`) | Idle 30 minutes without a page load or tap (a poll does not count), 12 hours, a seat restart, a logout, or a revoked key. | Log in. |
| Nothing visible, but `POST /api/watch` answers 429 in the proxy's log or the browser's tools | `rate_limited` | More than 12 polls a minute from one passkey's sessions, as more than four tabs open at once make. The page waits 60 seconds and asks again. | Close the extra tabs. |
| Nothing visible, but `POST /api/watch/stream` answers 403, 429 or 503 in the proxy's log, followed by `POST /api/watch` | (the stream's refusal: `session ended`, `too many streams`, `busy`, `not live` or `shutting down`) | The card list's stream was refused: no live session, a fourth card list of one passkey or more than 12 opens in a minute, 32 streams open on the seat, the desk out of reach, or the seat stopping. The list fell back to the poll, which says what it is on the status line. | Nothing; close the extra tabs if there are many. The list tries the stream again when it is shown again. |
| The card list updates only after about 25 seconds, and the browser's tools show `/api/watch/stream` closed by the page after about 8 seconds with nothing in it, followed by `/api/watch` | (none) | A proxy on the way buffers or compresses the stream, so the stream's opening heartbeat does not reach the page within 8 seconds and the page falls back to the poll. | Turn buffering and compression off for `/api/watch/stream` on the front proxy (see [The reverse proxy](#the-reverse-proxy)). |
| "This card changed or was decided elsewhere. Look again." | `changed` or `gone` (the card's state in the poll's answer) | The card, which was waiting when the page was read, was decided on another page or phone or at the desk, replaced, expired or withdrawn since. Not shown for a card that was already decided, ended or expired when the page was read, nor on the page whose own confirm sent the decision. | Reload, or go back to the cards. |
| A line `seat.wait refused wait-full (peer ...)` in the daemon's log | `wait-full` | The gate already holds two waits for that seat key (or the daemon's eight). Normal for a moment when the seat reconnects. Not counted against the seat. | Nothing if it stops. If it repeats every minute, look for a second `ataniq-seat` with the same identity. |

Notices (see [Notices](#notices)). The notifier's own lines are in its journal
(`journalctl -u ataniq-seat-notify.service`): fixed text and counts, never an
endpoint or a key. The seat logs one fixed line, at most one a minute, when a
call to the notifier failed: `seatapp: the notifier did not take the count;
trying again later`.

| What you see | Cause | What to do |
| --- | --- | --- |
| The card list has no Notices section, and `/sw.js` answers 404 | This is expected with any named gate entry or when the seat starts without `--notify-socket`. | For notices with one gate, configure the single `--gate` form and the notifier, then switch or restart the seat. See [the README](../deploy/authority-host/README.md#the-notifier). |
| The section is there with no button, and says "Open this page from the Home Screen app to turn on notices." | The page is open in Safari, not from the Home Screen. | Add it to the Home Screen and open it from there. |
| "Notices need your permission. Change it in the phone's settings." | The prompt was refused or dismissed, or notifications are off for the Seat app. The phone asks once. | Allow notifications for the Seat app in the phone's settings, then tap Enable notices again. |
| "Could not turn on notices. Try again later." | The seat could not reach the notifier (`unavailable`, 503 in the browser's tools), the notifier refused the subscription (`endpoint_refused`, 422: the phone's push service is not on the notifier's host list; `bad_subscription`, 400), the notifier answered with a code the seat does not know (`notifier_error`, 502), or the phone refused to register the service worker or to subscribe. | Check `systemctl status ataniq-seat-notify.service`, that `/run/seat-notify/notify.sock` is there (`seat-notify:seat-notify`, 0660). Read the notifier's journal. |
| "No room for another phone. Stop notices on another phone first." | `too_many`: the notifier holds 4 subscriptions. | Tap Stop notices on the other phone. A subscription that Apple's push service reports gone is dropped at the next push. Otherwise stop the notifier, move `subscriptions.json` aside, start it and subscribe again (see [the README's rollback](../deploy/authority-host/README.md#rollback-1)). |
| Nothing arrives, and `send-test` fails with `seatnotice: refused: unavailable` | The notifier cannot reach Apple's push service: the owner's drop-in (`egress.conf`) or the firewall rule is missing or wrong, the resolver is not allowed, or the endpoint's host is not on the notifier's list. Its journal says `notify: 0 of N pushes accepted, N failed`. | Check the drop-in's `IPAddressAllow=` lines and the firewall rule. See [the README](../deploy/authority-host/README.md#the-notifier), setup step 4. |
| Nothing arrives, the page says "Notices are on.", and the journal's `notify:` line has a count above 0 before `dropped as gone` | The subscription is gone (Apple's push service answered 404 or 410 for it), and the notifier dropped it. The page reads the phone's own subscription, so it still says on. | Tap Stop notices, then Enable notices again. |
| Nothing arrives, and `send-test` fails with `seatnotice: refused: rate_limited`, or the journal says `held back by the hourly bound` | The notifier already made its 30 pushes of the hour. | Wait; the hour ages out. |
| `send-test` fails with `seatnotice: the notifier is not reachable` or `the notifier did not answer` | The unit is not running, the socket is not there, or `send-test` was not run as the seat user (any other user is closed unread). | Run it as `seat` and check the unit. |
| The switch to a release with the notifier ended `ok`, but `systemctl status ataniq-seat-notify.service` says `activating (auto-restart)` and `send-test` says the notifier is not reachable | The notifier exits at its start and systemd restarts it every 5 seconds. The unit is `Type=simple`, so the switch's restart succeeds and its health check, which is the seat's, does not look at the notifier. A missing or unsafe key, a subscriptions file that is not as the command writes it, an unknown `--seat-user` or a bad subject. | Read `journalctl -u ataniq-seat-notify.service`, fix what it names, `systemctl restart ataniq-seat-notify.service`. See [the README](../deploy/authority-host/README.md#a-notifier-that-cannot-start). |
| Nothing arrives, `send-test` works, and cards wait | The rules did not call for a notice: a page of the seat polled in the last minute, or showed the cards that wait; the count did not rise above what was last told, or came back after a dip within 2 minutes; 30 calls were answered in the 24 hours; the last call failed lately (the wait grows to 30 minutes while the notifier fails); or the seat is not live (the gate does not list `watch`, or the link is down). | See [When a notice is sent](#when-a-notice-is-sent). Close the seat's pages on the phone, wait a minute, and bring a new request to the desk. |
| The notice reads "Cards are waiting" with no count | The push was not `{"n":N}` with N from 0 to 999 as the service worker reads it, so the worker shows its plain text. The notifier and the worker the phone holds do not agree, or the push did not come from this notifier. | Make sure the seat and the notifier are of one release. The phone's browser checks the service worker for a change when it starts it. |

### First enrollment and owner recovery

The first confirmed pairing spends bootstrap for the lifetime of the gate.
The daemon syncs the `enrolled` record in `keys.log`, then the matching private
`keys.enrolled` marker in the gate state folder, then the credential.
If the marker write fails after the record commits, confirmation immediately
answers `owner-recovery-needed` and directs the owner to recovery.
If the first credential append fails after the enrollment record and marker
have synced, bootstrap is spent. An uncertain append can leave the
credential on disk even when confirmation reports failure. Restart the
daemon so it reopens the key list and reconciles its head. Try the paired
passkey at login. On a managed seat, Desk lists the **Paired passkeys**.
On the scratch owner channel, `owner.keys` lists the keys. Use owner
recovery if no usable owner key remains. The daemon log records the write
error.
An older daemon refuses the list as soon as it contains the enrollment record.
Both copies identify the enrollment by its random 32-byte ID and time.
Rejected presentations stay in the separate `pair-rejections.log` and its head.

On a pristine list `admin pair --add` answers `not-enrolled`. The lead
uses `admin pair` as root for the first credential. After enrollment a
plain pairing answers `seat-confirm-needed`. Root must start an
[addition](#add-an-owner-passkey) and the owner must sign at the seat.
Neither mode resets enrollment. A lost enrollment marker or list,
a damaged list, an old list without enrollment evidence, or an enrollment
without a usable owner key answers `owner-recovery-needed`. In this state
card authority stops. Root retains stop-only break-glass. The scratch owner
channel reports the same recovery refusal when the key list is unusable,
including when a directory replaces `keys.log`. The owner must recover the
gate through the owner's ceremony. A lock held by another process also
prevents scratch card publication. Key operations then report `keys-unavailable`.

The scratch-machine deploy helper checks the staged daemon's help for
`check-legacy-rollback`. It refuses a candidate that lacks it with
`refused: legacy-rollback` while the gate folder holds `keys.log` or
`keys.enrolled`, before anything is renamed. It stops, runs and restores no
unit for this check. The [two journal checks](#before-rolling-back-the-daemon-or-seat)
apply independently of enrollment.

For a manual rollback to a daemon that predates enrollment checks, stop
the service and prevent socket activation throughout the replacement. As
the configured daemon user, run the **installed enrollment-aware binary**
with `ataniqd check-legacy-rollback --managed CONFIG` against the same
absolute configuration path the service uses. Proceed only on exit 0. The
check also runs in builds that refuse managed mode. It refuses a missing
state folder or daemon lock, leaves the lock file untouched, and requires a verified, empty list and head
with no marker. A marker beside an empty list can survive an interrupted
first pairing by an earlier writer. A legacy daemon would offer first
pairing again. On `owner-recovery-needed`, retain the enrollment-aware
binary and recover with the owner. A missing check or any other refusal
also stops the rollback. Preserve the gate files for reconciliation.

New credential records carry `class: owner`. A missing class is valid only in a list without an
`enrolled` record, for an unbound credential of one of the three passkey kinds. Other class or kind combinations invalidate the list. Reading an old
record does not create enrollment evidence.

For each desk act, the seat sends the display ID of the credential from the
authenticated browser session. This ID is seat-attested. The daemon checks
that it belongs to a live owner key of the seat's principal and syncs a
`seat-act` control journal entry with `seat_key_id` before dispatching the
act. The entry records authorization. The desk can still refuse a stale act.
Brake-off uses this session check.

### Probation and recovery

The first enrolled passkey is exempt, including after owner recovery.
It can approve key changes immediately. Each credential added by a
`key-add` card is on probation for **24 hours** from the `added` record's
`at` in `keys.log`. The daemon stamps it at the append. Time spent
waiting for approval does not count.

During probation the owner can use that key to log in, decide other cards
and deny a key change. Approving `key-add` or `key-remove` with it gets
`key-probation` before the signature prompt. A removal that would leave
one or more live owner keys all on probation gets the same refusal before
the card opens. Removing the very last key still enters owner recovery.

- **First key lost during probation.** The owner waits out the new key's
  probation, then uses it to remove the lost key. There is no override.
- **First key suspected compromised but still in hand.** The owner uses
  the first key to remove the new key, then removes the last key and
  performs owner recovery. Root cannot pair a replacement alone.

At commit the daemon checks probation again under the key list lock,
along with the signing key and signed live count. For an addition it
checks both digests against the held credential, rejects an already
listed ID and checks capacity again (64 keys including revoked ones).
If the daemon's wall clock precedes the newest time in either the key
list or the control journal, including the card's own `raised` record,
the addition fails with `clock-back`. A removal has no clock floor.
A failed commit check ends the card `void`. The owner sees
`key-probation` or `clock-back` for those failures. A forward clock
step can shorten probation, as can correcting a slow clock that was
still above the floor at the append.

### Interrupted additions

The daemon uses each challenge once. A replay gets `challenge-stale`,
a second approval of a claimed card gets `approval-void` and an expired
card gets `approval-expired`. None can append another key.

If the terminal reports an unknown or uncertain outcome, the owner
checks **Paired passkeys** on Desk before trying again. An uncertain
key list append stops logins and all cards until the daemon restarts.
On the scratch machine the lead restarts the daemon. Before serving the
gate the daemon checks unfinished additions against the reopened list.

| Last record | What the daemon does at start | What the owner does |
| --- | --- | --- |
| `raised` | Records `withdrawn`. The in-memory pairing and card are gone. | Start over with the lead. |
| `approved`, full credential ID and public key digests both match a listed key | Records `applied` and logs the completed addition with its ID. | Check the ID in **Paired passkeys** and try the new key at login. |
| `approved`, key absent or either digest differs | Records `void`. The daemon log says “A credential add was approved and not completed. Pair it again.” | Check **Paired passkeys** and pair again with the lead. |

The daemon never replays the approval. The journal holds digests and
has no public key to append. An unusable list leaves `approved` open
in `owner-recovery-needed`, with the admin socket and stop-only
break-glass available. The owner follows the recovery ceremony.

If any outcome write fails, the daemon refuses `pair --add`, even with
`--replace`, until it restarts. If an approval or denial write fails but
the daemon then records a withdrawal, root's terminal can show `withdrawn`
while additions remain blocked.

Check the daemon log and fix the storage failure before restarting the
daemon. At start-up it reconciles any record still open as described above.
If the control journal has reached its size limit, keep the journal and
its `key-add.used` marker. There is no rotation procedure yet, and a
restart does not free journal space.
