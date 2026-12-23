- The managed lead holder now leaves time to write its final record when it is
  stopped while the lead's terminal is open. It waits 1 second for the terminal
  to end, not 2. A lead that needs longer is recorded with its stream not ended.
  A view that is dropped as too slow now gets its reason if it reads again
  within 2 s. Before, it had half a second.
- The event log of a managed lead could lack its last line `start-end` when the
  holder closed the log first. The holder now waits up to 100 ms for that line.
