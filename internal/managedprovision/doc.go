// Package managedprovision holds what root writes on a host for a managed lead
// (an inputs file, a lock and a stamp per project) and the rule by which the
// holder and the starter each read it. A managed start makes nothing: it reads,
// takes the lock and checks the stamp. The files are public on the host and hold
// no token, key or private instruction; only the lock is closed to others (mode
// 0640, the project's workload group). When root's remove kit has removed a
// project, it leaves the empty mark lead.removed in the project's folder
// (CheckRemoved); no start reads it, and it says that the project is removed only
// while no inputs file is there (InputsAbsent). Stage 1 is lead roles only. Decode
// accepts three versions. Version 2 adds root's start-card words. Version 3 also pins
// the instruction file and a canonical skill manifest. A nil Skills value
// reports that the skills are not pinned. Verification of their contents is
// the responsibility of a later consumer.
//
// The inputs file is one JSON object in a canonical form (compact, a fixed order
// of members, one final LF, at most 64 KiB), so one content has one byte form and
// one digest. The inner "inputs" member is kept as the exact bytes read:
// sandboxstart decodes and judges it, and the profile's rule for agent.env and
// the placing of agent.host_path and argv[0] under the agent install.
//
// EncodeCommitted and DecodeCommitted handle an offline version 4 candidate.
// It wraps the exact version 3 file with a static manifest digest. Approval
// covers the wrapper, while the manifest can pin just the version 3 file.
// The managed start path does not accept the wrapper.
//
// Import rule: the standard library, golang.org/x/sys/unix and the leaf packages
// leadsandbox/safefile and leadrole (which import the same two). sandboxstart
// imports this package, never the reverse. It starts no process, makes no socket
// and fixes no path: every folder comes from the caller, from internal/hostlayout.
package managedprovision
