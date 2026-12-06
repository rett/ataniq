- The dev agent kit lists `/root` and `/var/lib` as the never-mounted paths of a
  lead's inputs, not `/home`: the sandbox has its own home folder below that
  name, so assertions 1 and 6 could never pass with `/home` on the list. The
  dev holder's journal line now allows 720 bytes.
