- An intake record whose pass was read from the records folder of another
  account (`integrate --verifications DIR --verifications-owner UID`) now holds
  the number of that account as the optional member `verification_owner`. The
  number comes from the folder that the command opened, which belongs to exactly
  that account, so the caller cannot name another. A pass read from the
  folder of the intake record itself leaves the member out, and a record without
  it reads and is written as before; the version stays 1. A value that is no
  number of an account (`4294967295`) is refused at read and at write. It is
  information only, no proof of who ran the checks, and nothing reads it to
  decide.
