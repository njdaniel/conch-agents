# Rules for working in conch-agents

Conch Agents is a proposed library for building AI agents that take part in Conch. Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/SECURITY.md](docs/SECURITY.md) before changing anything.

**Current phase: Milestone 0.** Only documentation and the disposable benchmark prototypes described in [#2](https://github.com/njdaniel/conch-agents/issues/2) are allowed. The library will be written in **Go** (OD-1, accepted). Don't add library code, package metadata, CI or a license until the owner decisions in [docs/DECISIONS.md](docs/DECISIONS.md) are accepted.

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

- Anything marked OD in docs/DECISIONS.md
- A new runtime dependency, or a license change
- A new outbound destination, or any new kind of stored data
- Tools, approvals, scheduling, proactive posts, shared memory, multi-agent or voice
- Releases, and merging to the default branch

## Workflow

- One issue, one branch, one pull request. Name branches `issue-<n>/<topic>`.
- An issue must make sense to someone with no other context: context, files, acceptance criteria, required tests, blocked by.
- A security-relevant change needs a test that fails without it, and an independent security review.
- Default tests need no network, model or Conch.
- Update the affected documents in the same pull request. Don't describe planned work as finished.
- Cite other repositories by commit, not by branch.

## Other repositories

Changes to [Conch](https://github.com/njdaniel/conch) and [Conch RPG](https://github.com/njdaniel/conch-rpg) follow their own `CLAUDE.md` and `AGENTS.md`: their issue, claim, review and approval steps. Never change them as a side effect of work here.
