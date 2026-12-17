# Recover a lost desk reply

If a start, stop or brake-stop loses its reply, **keep the desk login open**.
The daemon may already have admitted the command. A new command gets a new ID
and can cause a second effect.

1. Record the operation and the full 32-digit hexadecimal command ID shown
   with `unknown` or `uncertain`. At 24 columns join the two ID lines in
   order, without a space.
2. After a disconnect, wait for the desk to reconnect as a viewer. When
   `r receipt` appears, press `r` once. You need no window or new seat
   approval. The lookup uses the original lead and launch even if the
   selected row has changed or disappeared.
3. Read the result for that ID. `done` and `not-done` settle the command.
   A start marked `refused` is a `not-done` result. Check the current
   directory before deciding whether another action is appropriate.
4. With `unknown`, `uncertain`, or `Receipt unavailable.`, keep the ID.
   You can press `r` again later. A missing record, refusal or failed read
   cannot prove that the command had no effect. If the outcome remains
   unresolved, have the operator reconcile the ID against the control
   journal and launch evidence before deciding how to proceed.

The desk keeps one unresolved command in memory. It withholds new starts,
start card requests, stops and brake-stops while that command is unresolved.
You can still view leads, close a window or lock the desk when offered.
Reconnecting never restores a window, approval or confirmation. Quitting
or losing the login discards the saved request. If the desk exits with an
unknown-outcome diagnostic, keep the ID it prints for operator reconciliation.

## What the desk reads

Only `r` sends `lead.receipt` on the authenticated control stream. The target
is the original directory ID. The parameters contain `op` and `command`.
The latter is the original versioned payload with the command ID and launch
(including the empty first launch), the window epoch for start or stop, and
the approved card ID for start. See [desk control](desk-control.md) for
the command fields.

The daemon reads the admission for the authenticated issuer, client and
command ID. It checks the operation, target, launch, epoch and payload digest.
An absent or mismatched record yields the same refusal. A pending admission
reports `uncertain`. The read never submits the command, consumes a grant
or opens a window. Neither reconnect nor periodic refresh requests a receipt.
