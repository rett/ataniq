- The read-only service-user check now judges the render gate group and the
  three render run folders. It refuses a missing `ataniq-render-gate` group
  and any member of it, a service account or any other, since a workload gets
  the group per start and nobody joins it, and it refuses a run folder that is
  missing or has another owner, group or mode.
