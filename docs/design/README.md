# Future epics: one plan

**Status: the owner accepted these designs as the direction on 2026-12-22. No feature here is built, and each step below still needs the owner's go-ahead.** Steps 1 to 3 have it. Milestones 1 and 2 continue as approved.

| Epic | Design | In one sentence |
|---|---|---|
| [#5](https://github.com/njdaniel/conch-agents/issues/5) Memory | [memory.md](memory.md) | Short notes with their sources, in the application's own SQLite file, found by text search and kept in the audience they came from |
| [#6](https://github.com/njdaniel/conch-agents/issues/6) Voice | [voice.md](voice.md) | Speech to text, the normal agent, then speech. Push-to-talk first |
| [#7](https://github.com/njdaniel/conch-agents/issues/7) Personality | [identity.md](identity.md) | One small file that shapes how an agent talks and grants nothing |
| [#8](https://github.com/njdaniel/conch-agents/issues/8) Autonomy | [autonomy.md](autonomy.md) | A small built-in scheduler. Each outside write needs its own approval |
| [#9](https://github.com/njdaniel/conch-agents/issues/9) Multi-agent | [multi-agent.md](multi-agent.md) | One agent by default. Teams only if they win at the same budget |
| All | [CONTRACTS.md](CONTRACTS.md) | The shared rules. They win over any single design |

## How the epics depend on each other

```mermaid
flowchart TD
    M1["M1 and M2: library, real Conch"] --> A["#8 Work, Grant, scheduler"]
    M1 --> ME["#5 Explicit memory"]
    M1 --> I["#7 Prompt order, then profiles"]
    A --> P1["Personal: reminders, briefing"]
    ME --> P1
    A --> P2["Projects: CI watch, approved writes"]
    P1 --> X["Extract what both really share"]
    P2 --> X
    T["#9 Cheap test: does a team win?"] -->|yes| MA["#9 Delegation in Projects"]
    A --> MA
    P2 --> MA
    CV["Conch allows agents in voice"] --> V["#6 Voice"]
    A --> V
    C32["conch#3207"] -.->|unprompted posts in shared channels| P2
```

\#8 comes first: memory extraction, voice and delegation are all kinds of its Work. Nothing depends on #6 or #9.

## Order of work

| Step | What | Issues | Starts when |
|---|---|---|---|
| **1. Now, small changes to approved issues** | Four requests to #11, #13, #16 and #18, before each is built | [CONTRACTS §9](CONTRACTS.md#9-small-requests-to-milestones-1-and-2), IDN-1 | The owner agrees |
| **2. Beside M1 and M2, no production code** | Test material and threat models; proposals for Conch, posted by the owner | IDN-2, MEM-1, MEM-3, EVAL-1; VOI-1 and IDN-13 | The owner agrees. EVAL-1 and MEM-3 also need #14 |
| **3. Cheap test of teams** | One agent against a throwaway team script, at the same token budget | MAG-1, MAG-2 | #14, #17, EVAL-1 |
| **4. First application: Personal** | Reminders and a briefing, then explicit memory | AUT-0 to 6, AUT-11, then MEM-2, 4, 5, 6, 7 | M2 done; the owner starts M4 |
| **5. Second application: Projects** | CI watch and drafts, then one kind of approved write | AUT-7, 10, 12, then AUT-8, 9, 13 | Step 4 in use |
| **6. Extract** | Move into the library only what both applications use | AUT-5, AUT-6, IDN-3 to 5, 9; MEM-8 only if Projects also keeps memory | Both applications in use |
| **7. Teams, if step 3 won** | Delegation inside Projects | MAG-3 to 6 | Steps 3 and 5 |
| **8. After regular use** | Automatic memory extraction; personal style settings | MEM-9, IDN-8 | Step 6 |
| **Waits for Conch and a user** | Voice | VOI-2 to 12, 14 | Conch opens voice to agents, and an application commits to it |
| **Waits for RPG's Go rewrite** | Character voices, memory boundary tests | IDN-10, IDN-12, MEM-12 | M3 |

**EVAL-1, a shared evaluation runner** (`eval/runner/`, its own Go module): runs a task set against named arms, enforces an equal token budget, and writes mock and real results to separate reports. MEM-3, MAG-1, IDN-9 and VOI-4 use it. Blocked by #14.

**Not without a named user:** standing permission for repeated writes, third-party MCP servers, imported character cards, agents that speak uninvited, native speech-to-speech, vector search, A2A, and delegation between separate applications.

## What could stop each part

| Part | Stop or shrink it if |
|---|---|
| Teams | They don't beat one agent, and repeated samples from one agent, at the same budget (step 3) |
| Voice | The median reply on the 4090 is over 1,200 ms, or Conch decides that agents hear everyone |
| Automatic memory | More than 2% of saved notes aren't supported by what the person said |
| Vector search | Text search misses 10% or fewer of answerable questions |
| Shared library code | Only one application uses it |

## What it costs to run

| | CPU server, 4 vCPU and 8 GB | Workstation, RTX 4090 |
|---|---|---|
| Scheduler, 10,000 tasks | Not measured | 18 MB of RAM [M] |
| Memory search, 10,000 notes | Under 20 ms p95 [E] | 2 to 4 ms p95 [M] |
| Daily briefing | About 4 min of model time [E] | About 6 s [E] |
| Automatic memory, busy person | About 13 min a day [E]; best left off | About 15 s a day [E] |
| Voice reply, median | Needs a model elsewhere: 1.4 s or more [E] | About 0.6 to 0.8 s with an 8B model [E] |
| A team of three | Off: about 10 min against 5 [E] | Often no faster, because roles may queue [E] |

All of it shares one loaded chat model. Our measurements come from a busy workstation. **Nothing has been measured on a 4 vCPU server, with a real model, or end to end.**

## Reviews

Two reviewers who wrote none of the designs checked the first drafts: one for architecture, one for security and privacy. They reported 6 blockers and 25 major problems, with some overlap. All were settled in CONTRACTS.md and each design was revised. A second pass found no blockers and seven new major problems, which were then settled too. A design review doesn't replace the security review that each issue needs with its code.

The most important changes:

- A webhook can post as a person, so commands that create or widen permission count only as a reply in the agent's own thread.
- An approval shows every argument, needs a listed approver, and can't expire with the work that asked for it.
- Content carries the model destinations its author accepted, through memory, roles and voice.
- Restoring a backup never restores permissions.
- `stop` works while a model call is running.

## Decisions for the owner

**Decided on 2026-12-22.** The owner accepted the recommendation on all six. The two proposals for Conch are drafted first, and the owner reads them before anything is posted.

| # | Question | Recommended | Main alternative |
|---|---|---|---|
| 1 | Accept these designs and CONTRACTS.md as the direction for #5 to #9? Each step still needs its own go-ahead | Yes | Name what to change |
| 2 | Make the four small requests to #11, #13, #16 and #18 before they are built? (includes IDN-D7) | Yes | Leave them, and rework later |
| 3 | Start the side work in steps 2 and 3: test material, threat models, and the cheap test of teams? | Yes | Wait until M2 is done |
| 4 | Post two proposals to Conch: consent for agents that listen (conch#2937) and an agent information card (conch#3207)? | Yes, after the owner reads the text | Keep them here for now |
| 5 | Write personality files in JSON, and keep them separate from Conch's bot profile? (IDN-D1, D5) | Yes to both. No new dependency | TOML, which needs one |
| 6 | Which application comes first in M4? (AUT-D8) | Personal: reminders, then memory. It needs no outside credential | Projects, with a CI watch |

**Needed before Personal starts (step 4)**

| Id | Question | Recommended |
|---|---|---|
| AUT-D1 | Our own SQLite scheduler? | Yes |
| AUT-D2 | Unprompted posts before conch#3207? | Only in dedicated or private channels, for tasks a person confirmed |
| AUT-D3 | Store reminder text, and arguments waiting for approval? | Yes, deleted when finished. Conch and ntfy keep their own copies of approval text |
| AUT-D6 | Who may stop a task? | Any non-guest member of the channel it posts in |
| MEM-D1, D2 | Store personal notes, found by text search? | Yes, off until the person turns it on. No vectors |
| MEM-D4, D5, D6 | Sharing, keeping and deleting | Private notes never appear in shared channels. Kinds expire. The author, the person concerned and the operator can delete |
| MEM-D7 | Which models may read notes? | Local only, unless the person allows a hosted one by name |
| MEM-D8, D9 | Where memory lives | First in Personal. RPG keeps its own |

**Needed before approved writes (step 5)**

| Id | Question | Recommended |
|---|---|---|
| AUT-D5 | Allow approved writes to outside services? | Yes, off by default. **This changes Milestone 4 as approved,** which says Projects makes no external writes |
| AUT-D4 | Which MCP client asks Conch for approval? | A small one of our own. This changes what OD-8 expected |
| AUT-D9 | May people approve their own requests? | Only in their own private channel |

**Can wait.** Each is asked again when its step comes up, with the recommendation in its document: IDN-D2, D3, D4, D6 and D8, MEM-D3, MAG-D1 to D9 and VOI-D1 to D10.
