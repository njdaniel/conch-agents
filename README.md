# Conch Agents

A proposed library for building AI agents that take part in [Conch](https://github.com/njdaniel/conch), the self-hosted chat and voice platform.

**Status: design.** Nothing is built or released. It will be written in Go. The architecture is waiting for owner approval, and the code examples in the documents are sketches.

## What it is for

Every Conch agent has to solve the same problems: knowing when it was addressed, replying once, calling a model within limits, keeping secrets out of logs, and not leaking one channel into another. Conch Agents would solve these once, so an application can concentrate on what it does.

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

## Documents

- [Decisions](docs/DECISIONS.md): what the owner needs to decide, with recommendations. **Start here to review.**
- [Architecture](docs/ARCHITECTURE.md): what exists, what would be shared, and who is responsible for what
- [Security](docs/SECURITY.md): threat model and required controls
- [Roadmap](docs/ROADMAP.md): milestones and draft issues
- [Compatibility](docs/COMPATIBILITY.md): Conch versions, releases and rollback
- [Go vs Python benchmark](docs/benchmarks/go-vs-python.md): what was measured before Go was chosen
- [AGENTS.md](AGENTS.md): rules for contributors and coding agents

## Tracking

- [Conch Agents #1](https://github.com/njdaniel/conch-agents/issues/1): this project
- [Conch #3183](https://github.com/njdaniel/conch/issues/3183): cross-repository integration
- [Conch Agents #2](https://github.com/njdaniel/conch-agents/issues/2): language benchmark
- [Conch RPG #1](https://github.com/njdaniel/conch-rpg/issues/1): adoption by RPG
- [Conch #2915](https://github.com/njdaniel/conch/issues/2915): Conch's own chatbots

## License

Not decided yet; MIT is proposed ([OD-3](docs/DECISIONS.md#od-3-license-mit)). Until a license is added, no permission to reuse is granted.
