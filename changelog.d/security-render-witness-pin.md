- The render broker detects a changed witness between operations and stops
  serving. A write-ahead anchor limits restart recovery to the pending witness
  save or its abandon.
