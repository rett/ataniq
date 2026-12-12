- The render broker keeps the reservation if any provider address reached
  a dial, even when a later address fails the socket policy check. A local
  address refused before a connection attempt releases the reservation.
