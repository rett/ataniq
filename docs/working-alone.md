# An agent that works on its own

This page follows the [guide](one-machine.md). You need an agent, here `notes`, that
you have opened once.

Three things let it work while you are away: your phone, a schedule and an API key.
Each works without the others. Together they do this:

```sh
ataniq schedule notes add "every day 7:00" "Run ./collect.sh and write today.md"
```

At 7:00 the agent begins, with no window open. When it needs your permission to run
the command, your phone shows the question. You hold Allow, and the agent goes on.
Later the phone shows what came of it. You need [the phone](#answer-on-your-phone)
for the answer, and [a key](#use-an-api-key) only if the agent shall not use your
subscription.

## Answer on your phone

Your phone needs an address that leads to this computer. There are two ways to one.

**With Tailscale**, which gives your computer an address that only the devices of
your Tailscale network reach:

1. Install [Tailscale](https://tailscale.com/download) on the computer and on the
   phone, and sign in to the same account on both.
2. Type the command below. It says what is missing, and what to type in another
   window.
3. Point the phone's camera at the code and make the passkey. If both screens show
   the same words, type yes on the computer.
4. Turn on notices on the phone. An iPhone needs Add to Home Screen first.

```sh
ataniq phone setup
```

The computer's name becomes public this way, in the log of all certificates, and
cannot be taken back.

**With an address of your own**, type `ataniq phone setup ADDRESS`. Your front
server needs a certificate for it, must keep the Host header as it is, and must
limit how many requests a stranger can send.

Now the questions of every agent come to the phone. Hold Allow for one second, or
tap No. Twelve hours without an answer count as no. The phone also shows the last
results and can stop an agent. A sign-in there lasts twelve hours.

`ataniq phone` shows how it stands, `ataniq phone pair` adds a phone, and
`ataniq phone off` stops the service. Without a phone, the client asks on its own
screen as before.

What to know:

- An answer never widens what the agent can reach.
- The phone shows at most 64 KiB of text for a question. To a longer one you can
  only say no, and the agent hears that it can do it in smaller parts. A question
  of more than 256 KiB does not come to the phone at all.
- Notices go through the phone's maker (Apple, Google or Mozilla). It learns the
  address, but never the question.
- No agent reaches the phone's address by its name, also with the web on. But with
  an address of your own, a stranger, or an agent that finds another way to your
  front server, reaches the sign-in page. There they can keep you from signing in,
  but not answer a question or pair a phone.
- Programs of your own account could answer in your place.

After an update of Ataniq, restart the service. Open questions then end without an
answer:

```sh
systemctl --user restart ataniq-phone
```

When something is missing:

> nothing was set up, because there is no address yet

Do what the lines above it say, and type the command again.

> the pairing ended without a phone: the five minutes are over, or a wrong code
> came five times.

> no phone has notices on: open the app on your phone and turn them on there

## Give it work on a schedule

```sh
ataniq schedule notes add "every weekday 7:00" "Read inbox/ and write today.md"
ataniq schedule notes
```

The second command lists the jobs, with the next and the last run of each. Other
times are `every day 7:00`, `every monday, friday 18:30`, `every hour`,
`every 25 minutes`, which begins again each hour, and `once 2027-03-01 9:00`.

`ataniq schedule notes show ID` has the results, `ataniq schedule notes run ID`
starts a job now, and `ataniq schedule notes remove ID` deletes it. What the agent
says in a result is its own word, so look at its files too.

A job has the same sandbox, folder and web access as the agent, and goes on with its
last conversation. While it works you can watch with `ataniq open notes`, but not
type. `ataniq stop notes` ends it.

What to know:

- An agent does one job at a time. While it runs because you opened it, its jobs
  wait until you stop it.
- A job may take two hours, without the time it waits for your answer, and never more
  than a day longer. `--limit` sets another time.
- What was missed while the computer was off is made up once.
- Jobs run only while you are signed in on this computer, or always after
  `loginctl enable-linger`.

After an update of Ataniq there is nothing to do: the next job brings the agent up
to date. A job that runs during the update goes on with the old version.

When a job does not run:

> the agent "notes" is at work on a job already, and it does one at a time

> the agent "notes" is running, or just starts or stops: stop it with: ataniq stop
> notes, and then run the job

> It will not start by itself, because …

Your systemd does not find this job, or cannot start the agent for it. Do what the
message says.

> No job starts by itself now, because ataniq-jobs.timer is off.

## Use an API key

```sh
ataniq key notes set
ataniq key notes
```

The first asks for the key, and does not show it as you type. Never put a key on
the command line itself. The second says whether the agent has one.

With a key the agent needs no sign-in, and its requests are paid by use, not by your
subscription. An agent that runs with your subscription changes only when you stop
it and open it again.

The key stays outside the sandbox and the agent never gets it. But the agent can use
all that the key allows. So make a key for this agent alone, with a spending limit
at the provider.

With a key, a job can have a limit too, such as `--spend 2.50` in US dollars. The
client only estimates what it spends, so the bill can be higher.

To go back to your subscription:

```sh
ataniq key notes remove
```

What to know:

- This deletes the key here. At the provider it stays valid until you delete it
  there.
- Programs of your own account can read the file with the key.

An update of Ataniq keeps the key.

When the key is missing:

> no key was given, and nothing was changed

> the agent "notes" signs in with an API key, and its key is gone

Set the key again, or remove it.

> --spend is for an agent with an API key

## Turn it off

Your agents, their jobs and their keys go with `ataniq remove notes`, as the guide
says under [remove an agent](one-machine.md#remove-an-agent). The package has a
service for the phone and a timer for the jobs. Both are off until you use them.
The timer goes off with the last job, and the service with `ataniq phone off`. Do
both before you uninstall Ataniq.
