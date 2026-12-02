- The dev launch deploy kit also installs the release `ataniq-seat` for the dev
  seat. The helper accepts it only when the Go build information of the
  executable names the seat's command, built static, trimmed and untagged for
  linux/amd64. The kit pins it in the launcher's digests and restarts the dev
  seat's unit only when it is running.
