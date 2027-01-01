# Ataniq

A persistent agent for any kind of work, on your own machine, locked in by
default, that asks you on your own phone.

That is the aim. Today Ataniq runs an agent on one Linux computer, locked into
one folder, and you talk to it in your terminal. **It is new, and nobody outside
the project has audited it.** Three more parts are in the branch `develop` and come
with the next release: you answer the agent's questions on your phone, it works on
a schedule, and it can use an API key.

The agents are meant for many kinds of longer work: software, but also writing,
research and other projects. Software is the first kind being built and tried.

If you want something that works today, look at
[Qargi](https://github.com/rett/qargi). It hands coding tasks to agents and
checks their work before it reaches your branch. It works without Ataniq. Later,
Ataniq is meant to run the agent that leads a Qargi project. Work that isn't
software won't need Qargi.

## Run an agent

You need Linux on a 64-bit Intel or AMD processor, and an account with the
agent's provider. On Debian 13 or Ubuntu 26.04, download the file
`ataniq_VERSION_amd64.deb` of the
[latest release](https://github.com/rett/ataniq/releases/latest), and in the
folder where it is:

```sh
sudo apt install ./ataniq_VERSION_amd64.deb
ataniq new notes
ataniq open notes
```

A last line of `apt` about a download "performed unsandboxed" is harmless. The
agent `notes` works in the new folder `~/ataniq/notes`. It sees none of your
other files, and reaches only its provider on the network until you allow it more.
You install its client, Claude Code, yourself. The [guide](docs/one-machine.md)
says what else you need, how to let an agent use the web, what the sandbox does not
promise, and how to stop and remove an agent. A [second page](docs/working-alone.md)
says how to answer an agent on your phone, give it work on a schedule and give it an
API key.

On another distribution with systemd 254 and bubblewrap, build it as described
below, but with `make local-package` as the last step. The command is then
`build/local/ataniq`.

## Try the console

This shows Ataniq's larger design with sample data. You need Linux on a 64-bit Intel or AMD processor, Git, Make, Python 3, `flock`,
Go 1.21 or newer, and about 1 GB of free space. With a fast connection it takes
about a minute.

`make bootstrap` downloads the Go version this project uses and its libraries.
It needs no root. To check first, run `make -n bootstrap` and read
`scripts/go-tool.sh`.

```sh
git clone https://github.com/rett/ataniq.git && cd ataniq
make bootstrap
mkdir -p build
sh scripts/go-tool.sh build -o build/ataniq-console ./cmd/ataniq-console
./build/ataniq-console --demo
```

If a step fails, `make doctor` names what is missing.

The demo opens in your terminal, best at 100 by 30 characters or more. It shows
sample projects, a recorded session and twelve approval requests. All of it is
made up: nothing you press starts an agent or changes a file. Press `g` for the
approvals, `?` for help and `q` to quit. The
[console guide](docs/terminal-console.md) explains the rest.

## What works, and what doesn't yet

| | Today |
| --- | --- |
| Console with sample data | Yes, with the steps above |
| An agent in a sandbox on your own computer, under your own account | Yes, with the steps above. New, and not audited |
| Answers on your phone, work on a schedule and API keys, for an agent on your own computer | In `develop`, and with the next release. Not audited. The phone's pages were tried with Chromium, not yet with every phone |
| Agents under accounts of their own, with approval on the phone | Only in a development build, on a machine set aside for it |
| Work other than software | Yes, with files in the agent's folder. The guided project setup on the phone can hand on only software plans |
| Web access, allowed for each agent separately | Yes, for an agent on your own computer. Off until you allow it |
| Outside services, such as mail or a calendar, allowed for each agent separately | Planned. Off for every agent today |
| Several machines working together | Planned |
| Other AI providers | Planned. The development build has run one provider's agent |

[The maturity table](docs/maturity.md) lists every part, and
[status in detail](docs/status.md) has the limits and the design decisions.

What comes next is the console with your real projects: start, watch, write, stop,
approve. Outside services for each agent are planned too, but have no place in the
order yet.

## How it is meant to work

1. You add a project. Ataniq gives its agent a separate user account, a folder to
   work in (for software, a copy of the repository) and a sandbox with a limited
   network.
2. The agent asks to start. Your phone shows what would run and where, and you
   approve or deny it.
3. The agent works. You watch it in the console and can stop it.
4. Its results leave the sandbox through one checked path. For software these are
   commits, and nothing reaches your repository only because the agent says it is
   done.

The [architecture brief](docs/architecture.md) and the
[design documents](docs/design/README.md) go deeper.

## Help build it

Three things help most now: run an agent and report what confuses you, build
Ataniq on your distribution and report what fails, and read the
[sandbox design](docs/lead-sandbox.md) and say what it misses. Please use
[issues](https://github.com/rett/ataniq/issues).

To change code, start with [CONTRIBUTING.md](CONTRIBUTING.md). Agents that work
on this repository follow [AGENTS.md](AGENTS.md). Run the check that covers your
change while you work, and `make quick` before a feature is merged. The whole
offline suite, `make suite`, runs before a release. Both guides say which checks
exist and when to run them.

## License

MIT. Copyright (c) 2026 Everett C. Haimes III.
See [LICENSE](LICENSE).
