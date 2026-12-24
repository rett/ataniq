- The managed daemon now writes to its log that a passkey may have been copied,
  when a login or a control decision reports a sign counter that did not grow.
  The use is still not refused. It also logs a counter it could not keep and a
  confirmed pairing whose passkey could not be put on the key list. These lines
  were dropped before.
