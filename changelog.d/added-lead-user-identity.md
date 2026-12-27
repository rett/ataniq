- A lead's sandbox can run as a fixed ordinary user: `"identity": "user"` in the
  sandbox inputs gives the lead the id 1000 and the login name `lead` inside,
  with a passwd and a group file of the sandbox's own that hold no line of the
  host. A lead with this identity can run the nested bubblewrap sandboxes its
  tools start, which fail under the default root identity's UID 0; a bare nested
  namespace starts in either mode. A managed start accepts both. For Claude this
  identity also shows the lead's instruction file and skills on the sandbox's
  read-only root, as managed ones, where the lead cannot remove or replace them.
  The default and the digests of existing inputs are unchanged.
