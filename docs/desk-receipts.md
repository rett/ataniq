# Recover a lost desk reply

If a start, stop or brake-stop loses its reply, **keep the desk login open**.
The daemon may already have admitted the command. A new command gets a new ID
and can cause a second effect.

1. Record the operation and the full 32-digit hexadecimal command ID shown
   with `unknown` or `uncertain`. At 24 columns join the two ID lines in
   order, without a space.
2. After a disconnect, wait for the desk to reconnect as a viewer. If
   several replies are missing, use `n next` to cycle through their IDs.
   The counter shows your position in the list. Changing the lead with
   `j` or `k` leaves the displayed command ID alone.
3. Check the displayed ID. When `r receipt` appears, press `r` once.
   You need no window or new seat approval. The lookup uses the original
   lead and launch even if the selected row has changed or disappeared.
4. Read the result for that ID. `done` and `not-done` settle the command.
   A start marked `refused` is a `not-done` result. If another ID remains,
   press `n pending` to display it before using `r` again. Check the current
   directory before deciding whether another action is appropriate.
5. With `unknown`, `uncertain`, or `Receipt unavailable.`, keep the ID.
   You can press `r` again later. A missing record, refusal or failed read
   cannot prove that the command had no effect. If the outcome remains
   unresolved, have the operator reconcile the ID against the control
   journal and launch evidence before deciding how to proceed.

## Emergency stops and session exit

While any command is unresolved, the desk withholds starts, start card
requests and ordinary stops. To brake a different lead, select it with
`j` or `k` and press `b` if offered. Enlarge the terminal if needed.
Check the lead, launch and coordinator count in the new confirmation
before pressing `y`. A brake gets its own ID. The desk blocks brakes on
each unresolved target even if its launch changes. It keeps up to eight
unresolved commands in memory. At capacity, settle a receipt before
another brake. Viewing, closing a window and locking remain available
when offered.

Reconnecting never restores a window, approval or confirmation. Exiting
discards the saved requests. After leaving the alternate screen the desk
prints the operation and full local ID for every unresolved command,
including after a failed reconnect or refresh. Keep those IDs for operator
reconciliation. A lost terminal connection can prevent you from seeing
the diagnostic, so record each ID as soon as it appears.

## What the desk reads

Only `r` sends `lead.receipt` on the authenticated control stream. The target
is the original directory ID. The parameters contain `op` and `command`.
The latter is the original versioned payload with the command ID and launch
(including the empty first launch), the window epoch for start or stop, and
the approved card ID for start. For a send (`lead.send`, dev launch build
only) it is the send's record: the same fields with `text_sha256`, the SHA-256
of the text, in place of the text, and `uncertain_id` when the send named one.
See [desk control](desk-control.md) for the command fields.

A send that shows one line `not sent: ...` without a command ID right after
`y` was refused before its admission (`send-refused`, see
[refused before admission](desk-control.md#refused-before-admission)): it has
no admission, so it is not kept as unresolved and has no receipt to read.

The daemon reads the admission for the authenticated issuer, client and
command ID. It checks the operation, target, launch, epoch and payload digest.
An absent or mismatched record yields the same refusal. A pending admission
reports `uncertain`. The read never submits the command, consumes a grant
or opens a window. Neither reconnect nor periodic refresh requests a receipt.
