# Conch Agents

A library for building AI agents that take part in [Conch](https://github.com/njdaniel/conch), the self-hosted chat and voice platform.

**Status: early development.** Before 1.0, any minor version may change the API; the [changelog](CHANGELOG.md) lists each one. A client for a real Conch server exists (`transport/conch`), and is tested against a disposable real one. So is the first complete agent, `examples/reference`. It is written in Go.

## What it is for

Every Conch agent has to solve the same problems: knowing when it was addressed, replying once, calling a model within limits, keeping secrets out of logs, and not leaking one channel into another. Conch Agents solves these once, so an application can concentrate on what it does.

| Application | Role | Status |
|---|---|---|
| [Conch RPG](https://github.com/njdaniel/conch-rpg) | AI game master with campaign memory | Working Python prototype; moves to Go and this library later |
| Conch Projects | Project knowledge, CI and repository help | Future; a candidate for first user |
| Conch Personal | Personal notes, reminders and planning | Future; a candidate for first user |
| Custom agents | Anything else | Future |

```mermaid
flowchart LR
    APP["Your agent"] --> LIB["Conch Agents library"]
    LIB -->|"its own agent credential"| CONCH["Conch server"]
    LIB --> MODEL["Local or hosted model"]
```

Conch stays in charge of identity, permissions and delivery, and works fully without this project.

**Only want a chatbot with a persona?** Conch plans its own worker for that, `conch-bots` ([ADR-023](https://github.com/njdaniel/conch/blob/main/docs/adr/ADR-023-server-chatbots.md)). This library is for agents with their own code.

## Getting started

With Go installed, run the example. It needs no network, Conch or model once Go has downloaded the modules:

```sh
go run ./examples/offline
```

It starts a pretend Conch in memory, asks an agent two questions and prints the answers. To hear a real model, use a local [Ollama](https://ollama.com):

```sh
go run ./examples/offline -ollama http://localhost:11434 -model llama3.1:8b -ask "What can you do?"
```

[examples/offline/main.go](examples/offline/main.go) shows each step of building an agent. Your own code goes in a `core.Agent`; the `runner` package decides when to call it, limits it and posts its answer. People can always send two fixed commands: `@agent model` says which model answers and where, and `@agent stop` ends earlier requests.

To run an agent on your own Conch server, follow [Setting up the reference agent](docs/REFERENCE_AGENT.md).

## Documents

- [Decisions](docs/DECISIONS.md): what the owner decided, and why
- [Setting up the reference agent](docs/REFERENCE_AGENT.md): run an agent on your own Conch, limit it and stop it
- [Architecture](docs/ARCHITECTURE.md): what exists, what would be shared, and who is responsible for what
- [Security](docs/SECURITY.md): threat model and required controls
- [Roadmap](docs/ROADMAP.md): milestones and issues
- [Changelog](CHANGELOG.md): what each version has, and its known limits
- [Compatibility](docs/COMPATIBILITY.md): Conch versions, releases and rollback
- [Go vs Python benchmark](docs/benchmarks/go-vs-python.md): what was measured before Go was chosen
- [Reference agent's cost](docs/benchmarks/reference-agent.md): time, processor and memory use
- [AGENTS.md](AGENTS.md): rules for contributors and coding agents

## Tracking

- [Conch Agents #1](https://github.com/njdaniel/conch-agents/issues/1): this project
- [Conch #3183](https://github.com/njdaniel/conch/issues/3183): cross-repository integration
- [Conch Agents #2](https://github.com/njdaniel/conch-agents/issues/2): language benchmark
- [Conch RPG #1](https://github.com/njdaniel/conch-rpg/issues/1): adoption by RPG
- [Conch #2915](https://github.com/njdaniel/conch/issues/2915): Conch's own chatbots

## License

MIT ([OD-3](docs/DECISIONS.md#od-3-license-mit)). See [LICENSE](LICENSE).
