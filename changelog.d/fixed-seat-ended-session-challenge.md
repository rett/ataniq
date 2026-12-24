- A phone session that ends (a logout, a new login, a revoked key) while a
  decision waits for the passkey now frees that decision's place at the desk
  at once instead of holding it for up to 5 minutes, so the next tap is not
  told that the desk is busy because of it. A decision that was already sent is
  not affected.
