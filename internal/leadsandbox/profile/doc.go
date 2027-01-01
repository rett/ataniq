// Package profile is the lead sandbox profile as data. It is a proposal that
// awaits qualification and an owner decision; nothing here says the sandbox is
// qualified, safe or supported.
//
// The package describes what a sandboxed lead would see and what it would not:
// the two runtimes (claude and codex), the fixed inside paths, the host layout
// of one lead under a state root, the bind table of the lead-hosting design
// (section 3.3) as ordered data, the environment allowlist (section 3.4) with
// its values, the never-mounted check, and a digest of what defines the
// profile independent of the host and the lead.
//
// It is pure. It performs no I/O, makes no system call, reads no environment
// variable and imports only the standard library and the network package of
// this feature (sandboxnet), whose policies are constant data. Every host
// path is a string the caller gives; the checks on those strings are
// lexical, so the caller resolves symbolic links before it hands a path over,
// and the checks cannot see what a path will be at run time. Other packages of
// the feature turn this data into a launch plan, create the mount points, and
// check the result.
//
// It does not build a bubblewrap or pasta command line, it never starts a
// process, and it does not create, read or verify any file: the digests of the
// seccomp file and of the managed-settings file are taken as given and are not
// compared with the files.
//
// # No bind source the lead can write (rule G1)
//
// bubblewrap resolves a bind source on the host, outside every sandbox, and
// follows a symbolic link in it. A source that lies in a folder the lead can
// write could therefore be replaced by a link that brings a folder of the
// owner into the sandbox. So the profile holds one rule: no row of the bind
// table has a source in or below a host folder the lead can write (the home,
// the config folder, the tree, the records folder, the requests folder and the
// mail folder: the sources of the read-write rows). A folder the lead writes
// is bound whole from an Ataniq-owned parent, or its content is copied in.
// [ValidateTable] refuses a table that breaks the rule, and so does
// [Inputs.Validate].
//
// The rule moved three rows. The tree's .git/config, .git/hooks and .git/info
// are still bound read-only at their places inside, over the tree, but their
// sources are no longer the tree's own files: they are the entries config
// (a file), hooks and info (folders) of an Ataniq-owned folder, [Inputs.GitMeta],
// with the source role [RoleGitMeta]. The folder is required and must be
// [Layout.GitMeta], <state>/leads/<role>/gitmeta: beside the lead's folders, below
// the state root, and covered by the rules about another lead's state. Another
// package fills it before the lead's first run (the
// mountpoints package: a copy of the clone's config and of the regular files
// of .git/info, and an empty hooks folder).
//
// In the user mode the inputs may name another source for the info folder
// ([Inputs.GitInfoDir], the source role [RoleGitInfo]): a folder of the
// system's, outside the state root, that holds the file exclude and nothing
// else. The row stays where it is and stays read-only. The digest covers the
// role, so it tells such a profile from one without the folder, and not the
// lines of the file: the inputs of the start pin those.
//
// What this changes for the lead: the copies of config and info are read-only
// binds of files the lead cannot write, so the lead cannot change the files
// that are bound; a hook of the clone is not there, so a managed lead's tree
// has no hooks; and a change to the clone's git configuration is made by
// Ataniq, outside, in the copy (the lead-hosting design, section 3.3, leaves
// open whether the flow verbs need to write git configuration; qualification
// case S5 settles it). It does not say which configuration the lead's git
// reads: a git inside the sandbox can still be pointed at configuration the
// lead writes (through its environment, or through a .git it rebuilds in the
// tree), which lies inside the lead's own authority; the mountpoints package
// refuses a clone config that has an include or includeIf section when it
// makes the copy. The copy is never read as configuration by a tool outside
// the sandbox. The flag [Bind.LeadWritable]
// is kept for the targets: the mount points of these three rows still lie in
// the tree, and Ataniq still makes them there before the first run.
//
// # The two kinds of workspace
//
// [Inputs.Workspace] names the kind. [WorkspaceClone], the default, is the
// lead's own clone, [Layout.Tree]. [WorkspacePlain] is an ordinary folder of the
// user ([Inputs.Folder]), outside the state root. Only the input chooses: a
// clone without a .git stays a clone, and is refused by the mountpoints package.
// [PlainFolder.CheckPlace] holds the places that are refused. The folder is
// bound read-write as a whole at the same inside path, with the same role, so
// every rule about a folder the lead can write applies to it: no source of the
// table may lie in it. When it has a .git folder the caller names
// [Inputs.GitMeta], and the three .git rows are those of a clone; when it has
// none the table has no .git row. Only the one-machine mode selects this kind.
//
// # The records, requests, mailbox, mail and coordinator rows
//
// Every table has the row of the lead's working Qargi records: read-write,
// from [Layout.QargiRecords], <state>/leads/<role>/qargi, at the inside path
// the caller gives ([Inputs.QargiRecordsInside], required: Qargi's layout
// names it, and the package knows no default). The host folder is the
// layout's and no input.
//
// Every table also has four rows whose sources are the layout's, not the
// caller's (the lead-hosting design, revision 4, section 3.3):
//
//   - [RequestsInside], /ataniq/requests, read-write, from [Layout.Requests],
//     <state>/leads/<role>/requests. In this version it is only a bound
//     folder: nothing in Ataniq reads it;
//   - [MailboxInside], /ataniq/mailbox, read-only, from [Layout.Mailbox],
//     <state>/mailbox/<role>, which is Ataniq's;
//   - [MailInside], /ataniq/mail, read-write, from [Layout.Mail],
//     <state>/leads/<role>/mail, with one subfolder per feature;
//   - [CoordInside], /coord, read-only, from [Layout.Published],
//     <state>/pub/<project>, which holds only <feature>/qargi, <feature>/out
//     and <feature>/archive of the project's coordinators.
//
// A bind cannot be added to a running sandbox, so the four folders are fixed
// at the lead's start: the rows are in the table and in the digest for both
// runtimes, whether or not the lead has coordinators. The package says where
// the folders lie and how they are bound, and nothing about what is in them.
//
// # The render gate row
//
// A managed lead reaches the render broker through the broker's gate socket.
// When the inputs name the socket's host folder ([Inputs.RenderGateDir], the
// host layout's RenderSocketDir), the table has one more row, the last before
// the remount: a read-only bind of that folder, source role [RoleRenderGate],
// at [RenderGateInside], /ataniq/render. The socket is then
// [RenderGateSocketInside], /ataniq/render/render.sock, the path Qargi's gate
// connects to. A connection needs only search on the folder and write on the
// socket, which a read-only mount allows; the lead cannot make, remove or
// replace a file in the folder. Who may connect is the broker's to decide
// (its admission of the peer's control group, project and role), not the
// profile's.
//
// The row is optional: without the folder the table and the digest are what
// they were before the row existed. With it the digest changes, by the row
// and its role, not by the folder's host path. [ValidateTable] refuses a
// table whose render gate row is anything but that row (another place, a
// read-write bind, a file, an optional row, a second row), any other row at or
// below /ataniq/render, and any other row whose source is, lies in or contains
// the folder. [Inputs.Validate] also refuses a folder in or above the state
// root. The package does not know the host's layout: the caller pins the
// folder to the layout's (the holder of a managed start does), and a scratch
// start names none.
//
// # The egress socket row
//
// Under sandboxnet.PolicyProviderSocket the sandbox has no network device. The
// flag set has no --share-net, so --unshare-all gives a network namespace with
// loopback only, and the table has one more row at the place of the render gate
// row: a read-only bind of [Inputs.EgressSocketDir], source role
// [RoleEgressSocket], at the policy's ProxySocketDir, /ataniq/egress. The folder
// is bound and not the socket, so a proxy that starts again is found there.
// HTTPS_PROXY names a port of the sandbox's own loopback, where a forwarder
// inside listens. [ValidateTable] holds the row to the rules of the render gate
// row. Under every other policy the folder is refused, and the flags, the table
// and the digest are what they were.
//
// # The identity modes and the passwd file
//
// [IdentityRoot], the default, is UID and GID 0 inside; [IdentityOwner] is the
// owner's own ids; [IdentityUser] is a fixed ordinary user, [UserUID] and
// [UserGID] with the name [UserName]. In the first two the sandbox shows the
// host's /etc/passwd and /etc/group. In the user mode the fixed id would be a
// person of the host there, or nobody at all, so the two rows bind files of the
// sandbox's own ([Inputs.PasswdFile] and [Inputs.GroupFile], source roles
// [RolePasswd] and [RoleGroup]) with the fixed content of
// [IdentityMode.UserFiles]. The digest covers that content. The digest of the
// other modes is what it was before the user mode existed.
//
// The user mode also moves the lead's instruction file and its skills out of
// the config folder, for a runtime that reads managed ones beside its managed
// settings ([ManagedPlaces]). A cover in the config folder lies in a folder the
// lead can write, and a lead with a mount namespace of its own can remove it
// there; on the read-only root it cannot. The sources are the same inputs. An
// empty file and an empty folder that the starter makes
// ([Inputs.EmptyInstruction] and [Inputs.EmptySkills], source roles
// [RoleEmptyInstructions] and [RoleEmptySkills]) cover the places in the config
// folder, so that nothing is loaded twice. The digest covers the rows with
// their roles. A runtime without the two places keeps both in the config
// folder in every mode.
//
// For every runtime the user mode has four places more
// ([IdentityMode.UserPlaces]): a machine id made for the lead
// ([LeadMachineID], [Inputs.MachineIDFile], source role [RoleMachineID]), an
// empty folder at /mnt ([Inputs.EmptyMnt], [RoleEmptyMnt]), and a tmpfs at
// /var/tmp and at /run/lock. The starter makes the file and the folder.
//
// # The git identity is bound as a folder
//
// GIT_CONFIG_GLOBAL names [GitIdentityInside], /ataniq/git/config. The row
// that brings it in binds the Ataniq-owned folder that holds the file,
// [Inputs.GitIdentityDir], read-only at [GitIdentityDirInside], and the file
// has the fixed name [GitIdentityFileName] in it. A bind of a single file is a
// bind of the file that was there when the sandbox started: when the holder
// replaces the file by writing a new one and renaming it into place, the
// sandbox keeps the old one. A bind of the folder shows the new file. The
// whole folder is readable inside, so it holds the identity file alone.
//
// The managed-settings file and the instruction file stay binds of a single
// file: the design names only the identity as a folder, and the instruction
// file lies over a place inside the config folder, which is itself bound, or
// in the user mode beside the managed settings. The
// consequence is the one above: a managed-settings or instruction file that
// Ataniq replaces while the lead runs is seen at the lead's next start, not
// before.
//
// # Other state under the state root
//
// The profile knows the state root, so it refuses, whatever the caller lists
// as never-mounted, a bind source that lies in or above: another lead's state;
// the lead's own holder folder ([Layout.Holder]); another project's mirror;
// another role's mailbox; another project's published folder; and any
// coordinator's tree, home or login ([Layout.CoordsDir],
// [Layout.CoordLoginDir]). The lead's own mailbox and the project's own
// published folder are each the source of exactly one row: a source may be
// that folder only as that row, and no source may lie inside it.
// [StateFolders.Reason] holds these rules, [Inputs.Validate] applies them to
// every row, and [Inputs.CheckSource] applies them to a path that is no row
// of the table. They are lexical, like every check here: the mountpoints
// package runs them again on real paths.
//
// # What the digest covers
//
// Digest is the SHA-256 of a canonical, versioned encoding of:
//
//   - the profile Version, the runtime and its pinned version, and the
//     identity mode;
//   - the bubblewrap flag set;
//   - the bind table: every row's kind, inside path, source role, link target,
//     folder flag, lead-writable flag, holder, and whether the row is applied
//     only if the host has it (Bind.Optional), with the project replaced by a
//     token and a host path by its source role; the extra placeholders in the
//     order of their targets;
//   - every environment name, and the value of every variable whose value the
//     profile defines: the fixed values, PATH, SHELL, the config variable, the
//     git and Go variables, the four proxy variables (HTTPS_PROXY,
//     https_proxy, NO_PROXY and no_proxy) of a policy with an egress proxy,
//     the managed QARGI_LEAD naming rule and every extra variable as
//     declared;
//   - the SHA-256 of the seccomp file (or "none"), as the caller gives it;
//   - the SHA-256 of the managed-settings file, as the caller gives it;
//   - the network policy (Inputs.NetworkPolicy): its pasta arguments, its name,
//     its deny and allow lists, its fixed resolver line, and its sentinels with
//     their port. All of them are constants of the policy, so no address of a
//     host is in the digest. For a policy without a network device also that
//     fact and the folder and name of the egress socket inside;
//   - in the user mode, the content of the passwd and the group file, and the
//     name of the rule that makes the lead's machine id ([MachineIDRule]);
//   - for a plain workspace, the name of the kind. The digest of a clone is what
//     it was before the kinds existed.
//
// # What the digest does not cover
//
//   - Host paths: the state root, every source of a bind, and the path of the
//     seccomp file and of the managed-settings file on the host. A source is
//     covered by its role only, so the digest does not say what the file or
//     folder at a source holds, except for the two files whose SHA-256 the
//     caller gives.
//   - The role and the project, and the owner's ids and login name.
//   - The machine id of the user mode: it differs by host and by workspace.
//     The probe and the holder compare it with the value they expect.
//   - The values the host terminal or the lead gives: TERM, COLORTERM, LANG
//     and TZ, the lead identity (QARGI_LEAD), and USER and LOGNAME in owner
//     mode. Their names are covered.
//   - The content of the lead skills folder and of the instruction file, and
//     of the other folders and files bound from the host (the agent and Qargi
//     installs, the probe, the spec, the assignment and projection), the
//     content of the git identity file GIT_CONFIG_GLOBAL names (it can set
//     hooks and helpers that run), and the Qargi records.
//   - The content of a resolv.conf derived from the host's, which the policy
//     open uses. The fixed resolver line of drop-local/1 is covered.
//   - The card text of the network policy and its revision, which the digest of
//     the managed inputs file covers.
//   - What the package does not know: the real state of the host, and what the
//     resulting sandbox allows. The network policy is covered as data, not
//     what the network then reaches, nor whether the workload unit has the
//     filter that the deny lists are for.
//
// So a digest names a profile, not a host: it is the key a qualification
// record is kept under, and the record says what was checked.
//
// The names a profile may add to the environment are checked against a list
// of refused names, name endings and name starts (see CheckEnvName). The list
// is a starting point for the owner to review and extend: it does not claim
// to name every credential or loader override. Under a network policy with
// an egress proxy the profile also refuses an added HTTPS_PROXY, HTTP_PROXY,
// ALL_PROXY or NO_PROXY, in any case, because the policy sets the proxy
// itself.
//
// Per the owner decision R17, nested sandboxes are allowed for now: the flag
// set never contains the options that disable user namespaces.
package profile
