// Package managedprovision holds what root writes on a host for a managed lead
// (an inputs file, a lock and a stamp per project) and the rule by which the
// holder and the starter each read it. A managed start makes nothing: it reads,
// takes the lock and checks the stamp. The files are public on the host and hold
// no token, key or private instruction; only the lock is closed to others (mode
// 0640, the project's workload group). Stage 1 is lead roles only. The file has
// two versions: version 2 adds a card member, root's words for a lead's start
// card, which the daemon of the dev launch build reads too.
//
// The inputs file is one JSON object in a canonical form (compact, a fixed order
// of members, one final LF, at most 64 KiB), so one content has one byte form and
// one digest. The inner "inputs" member is kept as the exact bytes read:
// sandboxstart decodes and judges it, and the profile's rule for agent.env and
// the placing of agent.host_path and argv[0] under the agent install.
//
// Import rule: the standard library, golang.org/x/sys/unix and the leaf packages
// leadsandbox/safefile and leadrole (which import the same two). sandboxstart
// imports this package, never the reverse. It starts no process, makes no socket
// and fixes no path: every folder comes from the caller, from internal/hostlayout.
package managedprovision
