// Package localagent keeps the agents of one user on one machine: what
// "ataniq new" writes, and what it refuses. It has no command and starts no
// agent.
//
// An agent has a name and one folder of the user's to work in. [Open] finds the
// user's places, [Store.New] makes an agent, [Store.Load] reads one back and
// checks it, and [Store.List] names them all. The state root is ataniq/local in
// the user's state folder. Below it:
//
//	lock                         held while an agent is made
//	agents/NAME.json             the agent's record; without it there is no agent
//	agents/NAME/                 what Ataniq gives the sandbox, and inputs.json
//	leads/NAME-lead/             the agent's own folders; home and config hold its login
//	clients/PROGRAM/VERSION/     a copy of the client, with no write permission
//	clients/PROGRAM.json         what was learnt of the user's own client
//	mirrors, mailbox, pub        empty folders that the sandbox profile asks for
//	keys/NAME                    the agent's API key, if it has one; never mounted
//
// Everything is made without following a link. New writes the record last and
// never replaces one, so an interrupted New leaves no agent, and the next New
// with the name goes on from there. It refuses to go on over a folder that holds
// anything but Ataniq's own files.
//
// The record names the SHA-256 of every file that Ataniq wrote for the agent, and
// has one of itself. With them [Store.Renew] brings an agent of an older Ataniq up
// to date, and tells its files from changed ones, which it leaves alone. It does
// the same when bubblewrap or Ataniq's probe has moved, and when the user's own
// client is newer than the agent's. An agent of a newer Ataniq is refused.
//
// The record also says whether the folder had a .git, and which. [Store.RenewGit]
// fits an agent to one that came, went or was made anew.
//
// It says too what the agent may reach besides its provider: nothing, unless
// [Store.SetAccess] was called. The client's settings and the agent's instructions
// follow from that, and the profile digest with them. The network helper reads it
// with [Store.Helper], and [Agent.HelperDigest] tells the helper which one was meant.
//
// And it says how the client signs in: with the user's subscription, or after
// [Store.SetKey] with an API key. The key is in its own file and nowhere else, and
// only the network helper reads it ([Store.Key]). The sandbox gets a placeholder
// and the address of the helper, which puts the key into the requests. So the agent
// can use the key at the provider, and cannot read it.
//
// [Store.Remove] deletes an agent, and never the folder that it works in. After it
// and after a Renew, copies of the client that no record names are deleted.
//
// The checks here find a mistake or a damaged file. They do not hold off the
// user's other programs, which can write all of this.
//
// # Every start
//
// The starter calls [Store.Load], which reads the client's copy again and
// compares it with the record, and [Agent.MakeRuntimeFolders]. It calls
// [Agent.CheckFolder] before the mount points are prepared and before every
// start, because the user can change the folder in between.
//
// [Store.HasConversation] says whether the client can go on with a conversation.
// The starter asks once for each start and tells the holder only yes or no.
// [Agent.CommandLine] has the two forms of the command line for an agent on a
// screen.
//
// # A job
//
// A job is a run without a screen. [Store.WriteJob] puts what the user wants into
// agents/NAME/assignment/job.md. The sandbox of every agent has that folder, and
// cannot write there. [Agent.JobCommandLine] tells the client to read the file, and
// says nothing else of the job, because every user of the machine can read a command
// line. When the holder has ended, [Agent.JobResult] reads from its final record how
// the job ended, and the client's answer if that fits on one screen.
//
// # The client
//
// client.json holds what is the provider's: the name of the program, its usual
// places, its managed settings, its rules for the web, how it goes on with its last
// conversation, how it does a job, and how it uses an API key. No Go file of core
// may name a provider. The settings turn off connectors, remote control, updates and
// telemetry, and the web tools that the agent's [Access] does not allow. Without an
// API key they restrict none of the client's ways to sign in, because the provider's
// terms forbid that. Ataniq copies the client unchanged.
//
// The settings have one hook. When the client would ask the user for permission, it
// sends the question to the network helper too, and the first answer counts. When
// the helper gives none, the client does as it would without the hook.
//
// An agent runs the client in the version 2.1.351 or a newer one. For a version
// that Ataniq was tested with, the SHA-256 is built in, and another file that says
// it is that version is refused. For any other version, nobody but the user's
// installation says that the file is the client. Its SHA-256 goes into the agent's
// record when the copy is made, and every start compares the copy with it.
//
// The version is the file's name, as the provider's installer makes it. A file
// with another name is run with --version, for each new agent and after each change
// of the file, in a sandbox of its own that is thrown away. A file that an agent
// could have changed is neither read nor run. The answer is not proof of anything: the version decides what is
// compared and what is written into the settings, and never what the agent may do.
package localagent
