- A lead's sandbox can run as a fixed ordinary user: `"identity": "user"` in the
  sandbox inputs gives the lead the id 1000 and the login name `lead` inside,
  with a passwd and a group file of the sandbox's own that hold no line of the
  host. A lead with this identity can start a sandbox of its own, which the
  default root identity cannot. A managed start accepts both. The default and
  the digests of existing inputs are unchanged.
