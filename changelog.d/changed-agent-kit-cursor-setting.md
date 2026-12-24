- The dev agent kit starts a Claude lead with `CLAUDE_CODE_ACCESSIBILITY=1` as
  the last entry of its environment. The client then keeps the terminal's own
  cursor visible, which the rules for a delivery into the lead's screen read. The
  environment is part of the pinned inputs, so the kit's Claude profile digest
  and its goldens change, and a lead that was provisioned before gets the
  setting only through the kit's `--update`. The stand-in is unchanged.
