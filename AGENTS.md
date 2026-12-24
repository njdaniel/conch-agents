# Rules for working in conch-agents

Conch Agents is a library for building AI agents that take part in Conch. Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/SECURITY.md](docs/SECURITY.md) before changing anything.

**Current phase: Milestone 2**, started by the owner on 2026-12-23. Milestone 1 is finished, except for the optional #19. The decisions in [docs/DECISIONS.md](docs/DECISIONS.md) are accepted, and the library is written in **Go**. Work on issues #20 to #24 in the order their "blocked by" links allow. Later milestones need the owner to start them; a filed issue isn't permission.

## Golden rules

1. **Conch is the authority** for identity, permissions, audiences, delivery and approvals. Never work around a refusal, call an admin route or use a human's credential.
2. **Conch must work without this project.** Never propose a change that makes it a dependency.
3. **Don't define a second wire format.** Conch's `pkg/schema` is the contract. Mirror only what is used.
4. **Don't copy code or fixtures from Conch.** It is AGPL-3.0. Implement from its documented behaviour, and read its fixtures from a checkout at test time. Never import a Conch Go package, `pkg/schema` included, even though it would compile.
5. **All message, model and tool text is untrusted.** Authority comes from Conch ids and operator configuration.
6. **Claim before acting, and never retry a post.**
7. **Never log or store** message text, prompts, tokens or keys.
8. **Keep application logic out.** No campaigns, canon, GitHub rules or personal data models. A feature needs two real users, or a security reason, before it moves in here.
9. **Policy code does no I/O.** Files under `core/` import only the standard library.
10. **Don't compete with `conch-bots`.** Configured chatbots belong to Conch's ADR-023.

## Needs the owner's sign-off

- Starting a milestone, or changing anything marked OD in docs/DECISIONS.md
- A new runtime dependency, or a license change
- A new outbound destination, or any new kind of stored data
- Tools, approvals, scheduling, proactive posts, shared memory, multi-agent or voice
- Releases, and merging to the default branch

## Commands

| Command | What it does |
|---|---|
| `make check` | Everything CI requires: formatting, vet, import rules, staticcheck, govulncheck, tests with the race detector. Needs network for govulncheck |
| `make test` | Tests only, with no network |
| `make test-conch` | Downloads Conch at the commit in `CONCH_COMMIT` to `.conch/` and runs its fixture tests too |
| `make test-live` | Builds that Conch and tests the client and the reference agent against disposable servers. See `internal/livetest` |

To read a fixture in a test, use `internal/conchsrc`. Development tools live in `tools/go.mod`, never in the main `go.mod`. If govulncheck reports the Go standard library, raise the `toolchain` line in both files.

## Workflow

- One issue, one branch, one pull request. Name branches `issue-<n>/<topic>`.
- An issue must make sense to someone with no other context: context, files, acceptance criteria, required tests, blocked by.
- A security-relevant change needs a test that fails without it, and an independent security review.
- Default tests need no network, model or Conch.
- Update the affected documents in the same pull request. Don't describe planned work as finished.
- Cite other repositories by commit, not by branch.

## Other repositories

Changes to [Conch](https://github.com/njdaniel/conch) and [Conch RPG](https://github.com/njdaniel/conch-rpg) follow their own `CLAUDE.md` and `AGENTS.md`: their issue, claim, review and approval steps. Never change them as a side effect of work here.
