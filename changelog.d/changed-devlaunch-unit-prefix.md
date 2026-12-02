- Dev launch builds (`ataniq_devlaunch`, the scratch machine only) now use
  the one-use unit names every build derives, `ataniq-m2-` and 32 hex digits
  with `-holder.service` or `-workload.service`, in place of an `ataniq-dev-`
  prefix under which the dev launcher refused every start with
  `layout-mismatch`. The dev slice, accounts, paths and service units keep
  their `ataniq-dev` names. Release builds are unchanged.
