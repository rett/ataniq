- The dev profile's guard hook gives each tool call of an agent that a managed
  Claude lead started to Qargi's guard, and denies the call when that guard refuses
  it, fails or is missing. The managed settings turn off the hooks in an agent's own
  file, so nothing checked such a call before.
