- The start card of a provider lead uses the vocabulary of the launch policy.
  The permission mode can have capital letters, so the card shows a provider's
  own mode name, for example `acceptEdits`. The provider's name and the class
  stay lower case. Update the seat and the daemon together: an older seat
  refuses a card whose mode has a capital. After such a card was decided, the
  seat cannot go back to an older build without its journal reading as damaged.
  In the dev launch build, `admin define` and every start refuse a card whose
  provider name or build is not the runtime or version that the inputs file
  states (`card-provider` in the journal), or whose mode is in no argument of
  the agent (`card-mode`). They do not check the executable or judge the other
  arguments.
