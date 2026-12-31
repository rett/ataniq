# Ataniq

A persistent agent for any kind of work, on your own machine, locked in by
default, that asks you on your own phone.

That is the aim. Ataniq is still being built, and **it is not ready for everyday
use: no release can start an agent yet.** Today you can try the console with
sample data, read the design, or help build it.

The agents are meant for many kinds of longer work: software, but also writing,
research and other projects. Software is the first kind being built and tried.

If you want something that works today, look at
[Qargi](https://github.com/rett/qargi). It hands coding tasks to agents and
checks their work before it reaches your branch. It works without Ataniq. Later,
Ataniq is meant to run the agent that leads a Qargi project. Work that isn't
software won't need Qargi.

## Try the console

You need Linux on a 64-bit Intel or AMD processor, Git, Make, Python 3, `flock`,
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
| Agents in a sandbox, with approval on the phone | Only in a development build, on a machine set aside for it |
| Starting an agent with a release | No |
| Work other than software | Planned. The guided project setup on the phone already asks about writing, podcasts and books, but only a software plan can be handed on |
| Web access and outside services, allowed for each agent separately | Planned. Off for every agent today |
| Several machines working together | Planned |
| Other AI providers | Planned. The development build has run one provider's agent |

[The maturity table](docs/maturity.md) lists every part, and
[status in detail](docs/status.md) has the limits and the design decisions.

What comes next, in the planned order:

1. One agent on one machine, without a second machine, a domain or Git.
2. Web access for each agent.
3. Approval on the phone without a domain of your own.
4. The console with your real projects: start, watch, write, stop, approve.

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

Three things help most now: try the console and report what confuses you, build it
on your distribution and report what fails, and read the
[sandbox design](docs/lead-sandbox.md) and say what it misses. Please use
[issues](https://github.com/rett/ataniq/issues).

To change code, start with [CONTRIBUTING.md](CONTRIBUTING.md). Agents that work
on this repository follow [AGENTS.md](AGENTS.md). Run the check that covers your
change while you work. Before a feature is merged, the whole offline suite runs
once with `make suite`. Both guides say which checks exist and when to run them.

## License

MIT. Copyright (c) 2026 Everett C. Haimes III.
See [LICENSE](LICENSE).
