- Both managed setup kits now use `ataniqd init --managed` to prepare the
  instance identity. The daemon creates its version 3 journal on first start.
  Managed initialization refuses an existing scratch journal and preserves it.
