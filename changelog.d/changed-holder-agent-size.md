- The managed lead holder now hashes an agent executable of up to 512 MiB
  instead of 256 MiB, because a provider's agent is one large file. Its pasta,
  bubblewrap and probe executables keep the limit of 256 MiB.
