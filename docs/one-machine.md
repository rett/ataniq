# An agent on your own computer

With the command `ataniq` you run an AI agent on your computer, locked into one
folder. It works on the files there, such as notes or a program, and goes on when
you close its window.

The [README](../README.md) says which parts of Ataniq work today and how to get
them.

## What you need

- Linux on a 64-bit Intel or AMD processor, and an ordinary login of your own,
  not root.
- systemd 254 or later, and the package `bubblewrap`, which builds the sandbox.
- The agent's client: Claude Code, in version 2.1.351. You install it yourself
  from its provider, which did not make Ataniq, and need an account there.

The first command names every program that is missing.

## Make an agent and open it

```sh
ataniq new notes
ataniq open notes
```

The agent `notes` works in the new folder `~/ataniq/notes`. To use a folder that
you already have, name it:

```sh
ataniq new thesis ~/Documents/thesis
```

Each start checks the sandbox first, which can take a minute. Then the agent has
the whole window and your keys, and the last line says what you can do. Press
`Ctrl+\`, and then one of these:

| Key | What it does |
| --- | --- |
| `q` | Closes the window. The agent goes on |
| `?` | Shows help |
| `PgUp` | Shows earlier output |
| `Esc` | Goes back to the agent |

`ataniq open notes` shows the agent again.

## Sign in

The first time, you sign in on the client's own screen. The sandbox has no
browser: mark the address that the client shows with the mouse, with `Shift` held
if nothing is marked without it, and open it in your own browser. Copying by a
key of the client is blocked. If the address takes more than one line, take out
the line breaks. Every agent has its own
sign-in and never uses yours.

## See and stop your agents

```sh
ataniq list
ataniq stop notes
```

A stopped agent keeps its files and its sign-in. An agent also ends with a
restart or a logout. To let it go on after a logout:

```sh
loginctl enable-linger
```

What to do about some states in the list:

- `ended by a restart or a logout`, `stopped unexpectedly`: open it again.
- `did not start the last time`: open it again and read the reason.
- `running, but does not answer`: stop it, then open it.
- `cannot be used`: the line below the list says why.

## What the agent can reach

It can read and change everything in its folder. It sees the programs of your
system, but none of your other files, and not your keys or your desktop. It may
use half of the computer's memory.

On the network it reaches the servers of its provider and no others. It cannot
download a package, and its client is set not to search the web. The provider
gets what the agent reads, so put nothing in the folder that it must not see.
A misled agent can send your files to another account at the provider, or
have the provider pass them on. Ataniq cannot see that.

Keep no socket file in the folder: the agent could talk to the program behind it.

## What nobody promises

- The agent runs under your own account. One that broke out of the sandbox would
  reach all that you can reach.
- Nobody outside the project has audited the sandbox.
- Look at the files that the agent leaves before you open or run them, as with a
  download.
- **Run no git command in the agent's folder**, not even `git status`, and not in
  a repository that was yours before. It can run a program of the agent outside
  the sandbox. To use the agent's commits, first make a copy with
  `git clone --no-local`, and work there.

## When you update Ataniq

An update leaves your agents as they are. The next start brings each one up to
date:

> "notes" was made with another version of Ataniq and is up to date now. Its
> folder and its sign-in are as they were.

An agent that runs during the update goes on as before, but you may have to stop
it before you can see it again:

> the agent "notes" still runs with another version of Ataniq …: stop it with:
> ataniq stop notes, and open it again

A new Ataniq can need a new version of the client, and then names it. An older
Ataniq cannot use the agents of a newer one.

## When Ataniq refuses

Most refusals say what to do. Below, … stands for a part that differs.

> this computer is not ready for an agent yet, and nothing was made. What is
> missing:

A list follows, with a remedy for each item.

> there is no program "claude" in your PATH: install version 2.1.351 of it from
> its provider and try again

> … is version … of the client, and this Ataniq works with version 2.1.351 only.

The client can update itself, so yours may be too new. Install the named version
and put its folder first in your `PATH`. Ataniq makes a copy, so you can update
your own client afterwards.

> the folder … is the home folder itself: choose a folder in it

Folders whose names begin with a dot are refused too.

> …/.git is a file, so the folder is a worktree or a submodule and its repository
> lies elsewhere

Give the agent the folder of the whole repository.

> There is a new Git repository in the folder.

This is a warning, and the agent starts. Run no git command there: see
[what nobody promises](#what-nobody-promises).

> the agent "notes" did not start, because …; nothing of it is left running.

If the reason names check 12, see whether you are online: a start needs the
provider. If it names another check, the sandbox was not as it must be, and the
agent never ran. Try once more, then report the whole message to the project.

> "notes" is already open in another window. This one shows it, and you cannot
> type here.

Close the other window first.

> the systemd of your login does not answer …

Log in to the computer in the ordinary way, not with `su` or `sudo`.

> … it is not what Ataniq wrote

A file that Ataniq keeps for the agent was changed, and Ataniq does not mend it.
Remove the agent and make a new one.

## Remove an agent

First sign out on the client's own screen, to end the sign-in at the provider
too. Then:

```sh
ataniq stop notes
ataniq remove notes
```

This deletes what Ataniq keeps for the agent, with its sign-in and its
conversations, once you have typed its name. It also works for an agent that
`cannot be used`. If it is interrupted, run it again. The folder that the agent
worked in stays until you remove it yourself.
