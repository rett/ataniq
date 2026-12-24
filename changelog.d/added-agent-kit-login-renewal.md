- The dev agent kit prints a renewal of a Claude lead's login for the owner,
  after the start, so that a lead can run longer than one login lasts:
  `renew-sign-in` checks that no managed unit is loaded on the host and makes a
  new login in a fresh folder `sign-in` of the workspace, which no bind of the
  lead's sandbox names, and lists that folder's names; any name the kit does
  not know stops the renewal, and the folder then stays until the kit knows
  it; `renew-swap` checks the new login file and the lead's
  config folder, moves only that file by rename onto the stopped lead's login
  and removes the fresh folder; `renew-end-old` ends the old login on the
  account page after the lead has started with the new one; `renew-call-off`
  ends the new login and removes the fresh folder when anything looks wrong
  before the swap. The kit runs none of them, and the update mode prints none.
  The client still never runs on a folder that a lead could write: a new login
  is made only in a fresh folder that no lead could ever write.
