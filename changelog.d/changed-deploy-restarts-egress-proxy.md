- The dev launch deploy kit restarts a running egress proxy service on the new
  executable, after the render units, and never touches its socket unit. While
  the service runs, a deploy needs a live dev waiver, as for the render
  services. The root helper changed: reinstall it before the next deploy, which
  is refused with `refused: helper-mismatch` until then.
