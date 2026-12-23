- The managed lead holder now leaves time to write its final record when it is
  stopped while the lead's terminal is open. It waits 1 second for the terminal
  to end, not 2. A lead that needs longer is recorded with its stream not ended.
