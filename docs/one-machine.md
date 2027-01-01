# An agent on your own computer

The command `ataniq` runs an AI agent on your computer, locked into one folder.
The [README](../README.md) says how to get Ataniq.

## What you need

- Linux on a 64-bit Intel or AMD processor, and an ordinary login of your own,
  not root.
- systemd 254 or later, and the package `bubblewrap`, which builds the sandbox.
- The agent's client: Claude Code, in version 2.1.351 or newer. You install it
  yourself from its provider, which did not make Ataniq, and need an account
  there.

## Make an agent and open it

```sh
ataniq new notes
ataniq open notes
```

It works in the new folder `~/ataniq/notes`. To use one of yours, name it:

```sh
ataniq new thesis ~/Documents/thesis
```

Each start checks the sandbox first, which can take a minute. Then you type to
the agent. Press `Ctrl+\`, and then one of these:

| Key | What it does |
| --- | --- |
| `q` | Closes the window. The agent goes on |
| `?` | Shows help |
| `PgUp` | Shows earlier output |
| `Esc` | Goes back to the agent |

`ataniq open notes` shows the agent again.

## Sign in

The first time, the client asks for its colours and then your sign-in. The
sandbox has no browser: mark the address that the client shows with the mouse,
with `Shift` held if need be, and open it in your own browser. Copying by a key
of the client is blocked. Take out any line breaks. Every agent has its own
sign-in and never uses yours.

## See and stop your agents

```sh
ataniq list
ataniq stop notes
```

A stopped agent keeps its files and sign-in, and goes on with your last
conversation. For a new one:

```sh
ataniq open notes --fresh
```

The client's `/resume` finds the old ones. An agent also ends with a restart or a
logout. To let it go on after a logout:

```sh
loginctl enable-linger
```

This holds for all your background programs, until `loginctl disable-linger`.

Some states in the list:

- `stopped`, `ended by a restart or a logout`, `stopped unexpectedly`: open it
  again.
- `did not start the last time`: open it again and read the reason.
- `running, but does not answer`: stop it, then open it.
- `cannot be used`: the line below the list says why.

## What the agent can reach

It can read and change everything in its folder, so keep secrets out. It sees the
programs of your system, but none of your other files, SSH keys or windows. It
may use half of the computer's memory.

On the network it reaches the servers of its provider and no others. It cannot
download a package, and its client is set not to search the web. The provider
gets what the agent reads. A misled agent can send your files to another account at the provider, or
have the provider pass them on. Ataniq cannot see that.

Keep no socket file in the folder: the agent could talk to its program.

## What nobody promises

- The agent runs under your own account. One that broke out of the sandbox would
  reach all that you can reach.
- Nobody outside the project has audited the sandbox.
- Look at the agent's files before you open or run them, as with a download.
- **Run no git command in the agent's folder**, not even `git status`, and not in
  a repository that was yours before. It can run a program of the agent outside
  the sandbox. To use the agent's commits, first make a copy with
  `git clone --no-local`, and work there. A shell prompt or an editor that shows
  git's state runs git too.

## Updates

An agent runs a copy of the client. When yours is newer, the next start brings
the agent to your version. It never goes back to an older one, and keeps its copy
when yours cannot be used.

> "notes" uses version … of the client now, as you do.

> Ataniq was not tested with version … of the client.

Ataniq can tell a false client only for the versions that it was tested with.
For all others it trusts your installation: install the client from its provider
only.

After an update of Ataniq the next start brings each agent up to date:

> "notes" was made with another version of Ataniq and is up to date now.

An agent that runs during the update goes on as before, but you may have to stop
it before you can see it again:

> the agent "notes" still runs with another version of Ataniq …: stop it with:
> ataniq stop notes, and open it again

An older Ataniq cannot use the agents of a newer one.

## When Ataniq refuses

Most refusals say what to do. Below, … stands for varying words.

> this computer is not ready for an agent yet, and nothing was made. What is
> missing:

> there is no program "claude" in your PATH: install version 2.1.351 or newer of
> it from its provider and try again

> … is version … of the client, and Ataniq needs version 2.1.351 or newer.

Install a newer one and put its folder first in your `PATH`.

> … is not version … of the client, although it says so.

> … does not say which version of the client it is, so it may be another program

Install the client again from its provider.

> the folder … is the home folder itself: choose a folder in it

> …/.git is a file, so the folder is a worktree or a submodule and its repository
> lies elsewhere

> There is a new Git repository in the folder.

The agent starts. Run no git command there: see
[what nobody promises](#what-nobody-promises).

> the agent "notes" did not start, because …; nothing of it is left running.

If the reason names check 12, see whether you are online: a start needs the
provider. At another check, the sandbox was not as it must be, and the agent
never ran. Try once more, then report the whole message.

> "notes" is already open in another window. This one shows it, and you cannot
> type here.

> the systemd of your login does not answer …

Log in to the computer, not with `su` or `sudo`.

> … it is not what Ataniq wrote

A file that Ataniq keeps for the agent was changed, and Ataniq does not mend it.
Remove the agent and make a new one.

## Remove an agent

If you signed in, first type `/logout` to the client, to end the sign-in at the
provider too. Then:

```sh
ataniq stop notes
ataniq remove notes
```

This deletes what Ataniq keeps for the agent, with its sign-in and its
conversations, once you have typed its name. It also works for an agent that
`cannot be used`. The folder that the agent worked in stays until you remove it.

Remove your agents before you uninstall Ataniq with `sudo apt remove ataniq`.
