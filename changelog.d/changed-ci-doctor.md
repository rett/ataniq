- Each CI test job now runs `doctor` once through its Make target. A failed
  check still stops the job before testing.
