# An agent on your own computer

The command `ataniq` runs an AI agent on your computer, locked into one folder.
The [README](../README.md) says how to get Ataniq.

## What you need

- Linux on a 64-bit Intel or AMD processor, and an ordinary login, not
  root.
- systemd 254 or later, and the package `bubblewrap`.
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
the agent. Press `Ctrl+\`, and then `q` to close the window while the agent goes
on, `?` for help, `PgUp` for earlier output, or `Esc` to go back.
`ataniq open notes` shows the agent again.

## Sign in

The first time, the client asks for its colours and then your sign-in. The
sandbox has no browser: mark the address that the client shows with the mouse,
with `Shift` held if need be, and open it in your own browser. Copying by a key
of the client is blocked. Take out any line breaks. Every agent has its own
sign-in and never uses yours.

There you can also choose an account that you pay by use, at the provider's
console.

## See and stop your agents

```sh
ataniq list
ataniq stop notes
```

A stopped agent keeps its files and sign-in, and goes on with its last
conversation when you open it. For a new one:

```sh
ataniq open notes --fresh
```

The client's `/resume` finds the old ones. An agent also ends with a restart or a
logout. To let it go on after a logout:

```sh
loginctl enable-linger
```

This holds for all your background programs, until `loginctl disable-linger`.

States in the list:

- `stopped`, `ended by a restart or a logout`, `stopped unexpectedly`: open it
  again.
- `did not start the last time`: open it again and read the reason.
- `running, but does not answer`: stop it, then open it.
- `cannot be used`: the line below the list says why. You can still remove it.

## Let an agent use the web

At first this is off. You choose for each agent:

- `ataniq access notes web off`: neither search nor open websites
- `ataniq access notes web search`: search, which its provider does, but open no
  website
- `ataniq access notes web on`: search, and open every public website
- `ataniq access notes add example.org`: open this website, also with the web off

Only this exact name counts, not `www.example.org`.
`ataniq access notes remove example.org` takes it away.

A change counts from the next start. To see what `notes` may reach, or make an
agent with the web on:

```sh
ataniq access notes
ataniq new research --web on
```

With "on" the client does not ask you for each website. It may still ask before
it runs a command.

**A web page can mislead an agent, and an agent that reaches the web can send out
what is in its folder.** So give the web to an agent whose folder holds nothing
secret, and use a second agent for the rest. After a page misled it, stop it, look
at its files and begin a new conversation.

Even with the web on, an agent opens only encrypted websites (https), and never
reaches your computer itself or your home network. Two known limits: the public
address of your router, where that answers from inside, and machines with public
addresses that you reach through a VPN or an office network.

## Let it work while you are away

[An agent that works on its own](working-alone.md) can use:

- [your phone](working-alone.md#answer-on-your-phone), to ask you there
- [a schedule](working-alone.md#give-it-work-on-a-schedule), with work for set times
- [an API key](working-alone.md#use-an-api-key), in place of the sign-in

## What the agent can reach

It can read and change everything in its folder, so keep secrets out. It sees the
programs of your system, but none of your other files, SSH keys or windows. It
may use half of the memory.

On the network it reaches the servers of its provider, and no others but
[those you allow](#let-an-agent-use-the-web). The provider gets what the agent
reads. A misled agent can send your files to another account at the provider, or
have the provider pass them on. Ataniq cannot see that.

Keep no socket file in the folder: the agent could talk to its program.

## What nobody promises

- The agent runs under your own account. One that broke out of the sandbox would
  reach all that you can.
- Nobody outside the project has audited the sandbox.
- Look at the agent's files before you open or run them, as with a download.
- **Run no git command in the agent's folder**, not even `git status`, and not in
  a repository that was yours before. It can run a program of the agent outside
  the sandbox. To use the agent's commits, first make a copy with
  `git clone --no-local`, and work there. A shell prompt or an editor that shows
  git's state runs git too.

## Updates

When your client is newer than the agent's, the next start gives the agent a copy
of yours:

> "notes" uses version … of the client now, as you do.

> Ataniq was not tested with version … of the client.

Ataniq can tell a false client only for the versions that it was tested with, so
install the client from its provider only.

After an update of Ataniq the next start brings each agent up to date:

> "notes" was made with another version of Ataniq and is up to date now.

Stop an agent that ran during the update, and open it again. Until then you
may see:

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

> … is not version … of the client, although it says so.

> … does not say which version of the client it is, so it may be another program

> the folder … is the home folder itself: choose a folder in it

> …/.git is a file, so the folder is a worktree or a submodule and its repository
> lies elsewhere

> There is a new Git repository in the folder.

The agent starts. See [what nobody promises](#what-nobody-promises).

> the agent "notes" did not start, because …; nothing of it is left running.

If the reason names check 12, see whether you are online. At another, try
once more, then report the whole message.

> "notes" is already open in another window. This one shows it, and you cannot
> type here.

> the systemd of your login does not answer …

> … it is not what Ataniq wrote

Remove the agent and make a new one.

## Remove an agent

If you signed in, first type `/logout` to the client, to end the sign-in at the
provider. Then:

```sh
ataniq stop notes
ataniq remove notes
```

This deletes what Ataniq keeps for the agent, with its sign-in, key, jobs and
conversations, once you have typed its name. Its folder stays.

Remove your agents, and type `ataniq phone off`, before you uninstall Ataniq with
`sudo apt remove ataniq`.
