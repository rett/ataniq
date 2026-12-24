- The authority host's deploy guide, the known host step: a newer OpenSSH makes
  `ssh-keyscan` write a comment line that starts with `#` as well as the key,
  so the line count of the key file was wrong on a good host. The command now
  drops the comment line before it writes the file.
