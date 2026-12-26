- In the dev launch build, managed leads run on over a planned restart of the
  daemon: a deploy, or a renewal of the waiver followed by a restart. The daemon
  that stops hands its running leads over in a one-use file in memory storage,
  and the next one takes back each lead that it can prove to run on as it did,
  without a new start card. It closes all others, as after any other restart, and
  logs what became of each lead and a line
  `managed-leads handed=N reattached=N closed=N`. If `kernel.yama.ptrace_scope`
  is below 2, which also refuses every start, it takes no lead back and logs
  `ptrace-floor`. A lead that was taken back
  keeps its build and still ends with the waiver that it was started under. To
  end all leads at a restart, stop them at the desk first. The new command
  `ataniqd-devlaunch lead-handover` prints which leads a build can take back, as
  `lead-handover format=1 auth=3-3`, and the running daemon logs the same of
  itself as `managed-handover format=1 auth=3-3`, at its start and every 10
  minutes.
