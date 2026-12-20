- Added an internal `--strict-delivery-v2` option for sandbox plans with a
  bound gate and an independently pinned probe. Delivery must succeed before
  the probe waits for release. Managed launches and waivers remain unchanged.
