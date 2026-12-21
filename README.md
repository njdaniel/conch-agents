# Conch Agents

Shared AI agent framework and SDK for [Conch](https://github.com/njdaniel/conch) and other adapter-based environments.

**Status: design and bootstrap.** This repository is public, but no SDK or runtime is released yet. Language, packaging, and license are pending architecture review.

## Vision

Conch is a place where people and clearly identified AI agents can communicate and collaborate. Conch Agents aims to give independent agent applications a common foundation rather than requiring each application to reinvent transport, model integration, lifecycle management and security controls.

| Application | Role | Status |
| --- | --- | --- |
| [Conch](https://github.com/njdaniel/conch) | Core chat and voice platform; authoritative identity, permissions and delivery | Existing; integration planned |
| [Conch RPG](https://github.com/njdaniel/conch-rpg) | Collaborative AI game master and campaign memory | Existing prototype; integration planned |
| Conch Personal | Personal assistance, memory, reminders and planning | Future consumer |
| Conch Projects | Shared project knowledge, development workflows and monitoring | Future consumer |

## Proposed boundaries

```mermaid
flowchart TD
    RPG[Conch RPG] --> SDK[Conch Agents shared contract / SDK]
    PA[Personal assistant] --> SDK
    PH[Project helper] --> SDK
    OTHER[Custom agents] --> SDK
    SDK --> CA[Conch adapter]
    SDK --> MP[Model provider interface]
    SDK --> MOCK[Mock / headless adapters]
    CA <--> C[Conch public APIs]
```

The diagram describes the intended responsibility split, not a finalized implementation or process topology.

Candidate shared capabilities:
- Versioned agent identity, event, invocation, response, cancellation and error contracts.
- Transport adapters and model interfaces for local and hosted providers.
- Explicit triggers, scoped context, replay/deduplication, bounded resource use and diagnostics.
- Offline mocks, compatibility fixtures and independently testable reference agents.
- Later, where needed: isolated memory interfaces, scheduling, permissioned MCP tools and multi-agent coordination.

Applications retain their own domain data and rules. For example, RPG owns its campaign database, DM/player secrets barrier, proposal/vote/canon flow and deterministic mechanics.

## Security and deployment principles

- Conch remains fully usable without this framework or any model provider.
- AI agents are identifiable principals with explicit, revocable, least-privilege grants, never implicit human or operator credentials.
- Conch enforces channel, audience, community and profiled-bot restrictions on its server; an SDK is not an authorization boundary.
- Run agents outside the core server. Keep provider credentials out of Conch, prompts, logs and version control.
- Treat chat and model output as untrusted. Fail closed, respect approval and hosted-processing consent rules, and isolate memory and tools by authorized scope.
- Voice, private delegated assistance, proactive cross-channel actions and privileged tools require separate reviewed designs.
- Preserve existing Conch ADRs and Conch RPG safety invariants. Avoid duplicate implementations and unnecessary language/runtime rewrites.

## Roadmap

1. Inventory existing Go and Python implementations; choose a minimal reusable contract, licensing strategy and SDK packaging.
2. Build an offline-testable reference contract/SDK and local/mock provider with a Conch adapter.
3. Prove a text-only Conch agent end to end; incrementally adopt a pinned version in RPG with regression and isolation tests.
4. Validate the same framework against personal assistant and project helper use cases.
5. Explore optional tools, durable background tasks, coordinated agents and voice in separately reviewed phases.

## Tracking

- [Conch Agents #1 — framework bootstrap and implementation plan](https://github.com/njdaniel/conch-agents/issues/1)
- [Conch #3183 — cross-repository integration](https://github.com/njdaniel/conch/issues/3183)
- [Conch RPG #1 — SDK adoption and regression validation](https://github.com/njdaniel/conch-rpg/issues/1)
- [Conch #2915 — existing server chatbot and voice participant epic](https://github.com/njdaniel/conch/issues/2915)

The first milestone is an architecture and threat-model proposal backed by the actual requirements of Conch and RPG, not a speculative framework rewrite.

## License

Pending owner approval. A public repository alone does not grant an open-source distribution license. No upstream code is copied as part of this bootstrap.
