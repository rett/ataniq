- If the daemon cannot record approval for a new passkey, it now refuses
  further `admin pair --add` requests until restart, just as it does when it
  cannot record a denial.
