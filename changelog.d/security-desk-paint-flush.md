- The desk rechecks its terminal input queue after draining it so a write
  larger than the first readable count is checked again before a new prompt.
