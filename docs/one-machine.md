# An agent on your own computer

`ataniq` runs an AI agent on your computer, locked into one folder.
[Install it](../README.md#run-an-agent) first.

## What you need

- Linux on a 64-bit Intel or AMD processor, and an ordinary login, not root.
- systemd 254 or later, and the package `bubblewrap`.
- The agent's client: Claude Code, in version 2.1.351 or newer. Install it
  yourself, from its provider only, which did not make Ataniq. You need an account
  there.

## Make an agent and open it

```sh
ataniq new notes
ataniq open notes
ataniq new thesis ~/Documents/thesis
```

The agent `notes` works in the new folder `~/ataniq/notes`, and `thesis` in one of
yours. Each start checks the sandbox first, which can take a minute. Press
`Ctrl+\`, then `q` to close the window while the agent goes on, `?` for help,
`PgUp` for earlier output, or `Esc` to go back.

## Sign in

The client first asks for its colours and your sign-in. The sandbox has no
browser: mark the address that it shows with the mouse, with `Shift` held if need
be, and open it in your own browser, without line breaks. Each agent has its own
sign-in, never yours.

## See and stop your agents

```sh
ataniq list
ataniq stop notes
ataniq open notes --fresh
loginctl enable-linger
```

A stopped agent keeps its files and sign-in. Opened again, it goes on with its
last conversation, or with `--fresh` begins a new one. There `/resume` finds the
old ones. An agent also ends with a restart or a logout. The last command lets all
your background programs go on after a logout, until `loginctl disable-linger`.

## Let an agent use the web

At first this is off. You choose for each agent, from its next start on:

- `ataniq access notes web off`: neither search nor open websites
- `ataniq access notes web search`: only search
- `ataniq access notes web on`: search, and open every public website
- `ataniq access notes add example.org`: open this website too, but not
  `www.example.org`
- `ataniq access notes remove example.org`: no longer

See that, or make an agent with the web on:

```sh
ataniq access notes
ataniq new research --web on
```

**A web page can mislead an agent, and an agent that reaches the web can send out
what is in its folder.** So give the web only to an agent whose folder holds
nothing secret. After a page misled it, stop it, look at its files and begin a new
conversation.

An agent opens only https websites, and never reaches your computer or your home
network. Two known limits: your router's public address, where that answers from
inside, and public addresses that you reach through a VPN or an office network.

## Answer on your phone

```sh
ataniq phone setup
```

Tailscale gives your computer an address that only your own devices reach:

1. Install [Tailscale](https://tailscale.com/download) on the computer and the
   phone, with the same account.
2. Run the command above. It says what is missing and what to type.
3. Point the phone's camera at the code and make the passkey. If both screens show
   the same words, type yes.
4. Turn on notices there. An iPhone needs Add to Home Screen first.

Now an agent's question comes to the phone. Hold Allow for one second, or tap No.
Twelve hours without an answer count as no, and a sign-in lasts as long. The phone
also shows results and stops agents. Without a phone, the client asks on its own
screen as before.

- An answer never widens what the agent can reach.
- The computer's name becomes public in the log of certificates.
- Notices go through the phone's maker (Apple, Google or Mozilla), which learns
  the address, but never the question.
- For an address of your own, type `ataniq phone setup ADDRESS`. Its front server
  must keep the Host header and limit strangers.
- Programs of your own account could answer in your place.

## Give it work on a schedule

```sh
ataniq schedule notes add "every weekday 7:00" "Read inbox/ and write today.md"
ataniq schedule notes
```

Other times are `every day 7:00`, `every monday, friday 18:30`, `every hour`,
`every 25 minutes`, which begins again each hour, and `once 2027-03-01 9:00`.
Jobs need you signed in, or `loginctl enable-linger`.

`ataniq schedule notes show ID` has the results. What the agent says there is its
own word. A job goes on with the agent's last conversation. While it works you can
watch with `ataniq open notes`, not type.

One job runs at a time, and none while you have the agent running. A job may take
two hours, without the time it waits for you, and never more than a day longer. A
missed run is made up once.

## Use an API key

```sh
ataniq key notes set
ataniq key notes remove
```

The key replaces the sign-in. It stays outside the sandbox and the agent never
gets it, but can use all that it allows. So make one for this agent alone, with a
spending limit at the provider. The client only estimates the `--spend` of a job.

Removing the key deletes it here, not at the provider. Programs of your own account
can read its file.

## What the agent can reach

It can read and change everything in its folder, so keep secrets out, and sockets
of your programs too. It sees the programs of your system, but none of your other
files, SSH keys or windows.

On the network it reaches its provider's servers and
[what you allow](#let-an-agent-use-the-web). The provider gets what the agent
reads. A misled agent can send your files to others through the provider, and
Ataniq cannot see that.

## What nobody promises

- The agent runs under your own account. Out of the sandbox, it would reach all
  that you can.
- Nobody outside the project has audited Ataniq.
- Check the agent's files before you open or run them.
- **Run no git command in the agent's folder**, not even `git status`, and not in
  a repository that was yours before. It can run a program of the agent outside
  the sandbox. Shell prompts and editors that show git's state do it too. Use its
  commits only in a copy made with `git clone --no-local`.

## Updates

When your client is newer, the next start gives the agent a copy:

> uses version … of the client now

> Ataniq was not tested with version …

Ataniq knows a false client only in versions that it was tested with.

After an update of Ataniq, the next start updates the agent:

> was made with another version of Ataniq

Stop an agent that ran meanwhile, and open it again. Until then:

> still runs with another version of Ataniq

Restart the phone service too. Open questions then end without an answer:

```sh
systemctl --user restart ataniq-phone
```

## When Ataniq refuses

Most refusals say what to do.

> this computer is not ready for an agent

> no program "claude" in your PATH

> Ataniq needs version 2.1.351 or newer

> is not version … of the client

> does not say which version of the client

> is the home folder itself

> .git is a file

> "notes" is already open in another window

> systemd of your login does not answer

> a new Git repository in the folder

The agent starts. See [what nobody promises](#what-nobody-promises).

> "notes" did not start

At check 12, see whether you are online. At another, try once more, then report the
message.

> not what Ataniq wrote

Remove the agent and make a new one.

## Remove an agent

First end a sign-in at the provider: type `/logout` to the client. Then:

```sh
ataniq stop notes
ataniq remove notes
```

This deletes its sign-in, key, jobs and conversations, not its folder.

The package's services for the phone and the jobs are off until you use them.
Before `sudo apt remove ataniq`, remove your agents and type `ataniq phone off`.
