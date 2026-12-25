- The dev launch deploy kit builds, installs and pins a twelfth executable, the
  release `ataniq-intake`, untagged and last in every list, so that the
  exchange runs a collector from a deployed commit that root installed. The
  dev waiver's `builds` do not change and no unit is restarted for it. The root
  helper changed: reinstall it before the next deploy, which is refused with
  `refused: helper-mismatch` until then. Once it is reinstalled, a deploy from
  a checkout without this change is refused the same way.
