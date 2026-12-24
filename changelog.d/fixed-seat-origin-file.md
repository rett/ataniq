- `ataniq-seat --origin-file` now follows the rules of the origin file on the
  lead host. An origin file that is a link, or that group or others can write,
  now stops the seat at its start. Before you update the seat, replace a link
  with a regular file and remove those write permissions. The first line is the
  origin, and further lines no longer stop the seat. A first line that cannot
  be read as an origin is refused with `--origin-file: the first line is not an
  origin`, in place of words that named `--origin`, a flag that was not given.
  The message holds neither the line nor the path.
