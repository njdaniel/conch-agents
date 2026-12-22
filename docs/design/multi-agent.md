# Multi-agent coordination

**Status: draft for owner review, not approved.** Design for [#9](https://github.com/njdaniel/conch-agents/issues/9). Nothing here is built, and nothing here changes Milestones 1 and 2. Shared types come from [CONTRACTS.md](CONTRACTS.md), and `Work` and `Grant` from the draft [autonomy design](autonomy.md).

Conch was read at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9) and Conch RPG at [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0), on 2026-12-22. Figures are marked **[M]** measured by us, **[P]** published elsewhere, or **[E]** estimated.

## 1. Summary

1. **One agent is the default.** At an equal token budget, most published comparisons find that extra agents don't help. Use them only for independent parts, separate evidence, a fresh review, or separate authority.
2. **Build case A first: several roles inside one application**, sharing its process, credential and budget. A role is a bounded model call with its own brief and a structured result. It is not a chat participant.
3. **Case B, separate applications with their own Conch identities, comes later**, when two real applications need each other. Delegations and results are then ordinary, visible Conch messages in the thread where a person asked.
4. **Coordinator and workers only.** Code owns the fan-out. Workers never talk to each other, and only the coordinator writes.
5. **Hard limits:** depth 1, 3 workers at a time, 6 per request, one shared budget, one deadline. A person can stop everything from the thread.
6. **Don't adopt A2A or an agent framework.** Keep names that map to A2A later.
7. **Ship only if it wins.** If case A doesn't beat one agent given the same tokens on our own tasks, we don't release it.

## 2. What consumers need, and what exists

| Consumer | Real need | Case | Wait for it? |
|---|---|---|---|
| Projects | A briefing from issues, CI and pull requests; a review by a context that didn't write the draft | A | First consumer. Wait for a working M4 app |
| Personal | Nothing yet. One person, one channel, one agent is enough | – | Yes |
| RPG | A scene with several characters who know different things | A | Yes, after its Go rewrite (M3) |
| Community agents | A project agent asking a separately owned security reviewer | B | Yes. Nobody has two such agents today |
| Voice | Several agents invited to one room, without talking over people | A, then B | Yes, on #6 and [conch#2937](https://github.com/njdaniel/conch/issues/2937) |

**What Conch already provides:**

| Fact | Source | Effect on this design |
|---|---|---|
| A message can carry a typed `payload` beside its text. Schemas Conch doesn't know are kept as they are; only approval and admin payloads are reserved | [payload.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/payload.go), [approval.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/approval.go) | A delegation needs no new Conch route or schema |
| Agents can't edit messages, and a message with a payload like ours isn't editable | [message_edit.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/message_edit.go) | A delegation can't change after it is accepted. It can be removed |
| Runs have a fixed set of states and take the visibility of the message they answer | [run.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/run.go) | Status people can see |
| Only a person may intervene in a run. An agent gets `human_required` | [routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go), [intervention.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/intervention.go) | A coordinator can't cancel a worker through runs. It needs a message |
| A webhook bound to an agent posts **as that agent**, and may carry a payload | [hooks.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/hooks.go) | Whoever holds the hook token could forge a delegation |
| Rate limits are optional. No entry means unlimited | [agent-manifest.md §5](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/agent-manifest.md) | Setup must require them |
| Nets may consist only of agents. Agent-to-agent whispers need a separate `whisper_agent` grant | [nets-and-whispers.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/nets-and-whispers.md) | Conch allows hidden agent traffic. We choose not to use it |
| Direct messages and voice refuse every agent | [routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go) | Channels only |
| Profiled bots: no reply to agents by default. If enabled, at most 3 agent messages in a row before a person speaks (N11). One reply per trigger | [server-chatbots.md §5](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/server-chatbots.md) | A profiled bot can't coordinate in case B, because it gets only one post |
| "Assemblies", with a floor token held by `conchd`, are planned but deferred | [ROADMAP P4](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/ROADMAP.md) | The right home for free discussion between agents. We don't build a rival |

RPG has no multi-character engine. Its roadmap plans "per-NPC voice/knowledge boundaries" in [phase 5](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/ROADMAP.md).

### 2.1 When do several agents beat one?

**Against, at equal budget:**

- [Tran and Kiela, 2026](https://arxiv.org/abs/2604.02460): one agent matched or beat five multi-agent designs on multi-hop questions with equal thinking tokens. At 1,000 tokens it averaged 0.418, against 0.333–0.388 **[P]**.
- [PACE, November 2026](https://arxiv.org/abs/2611.17610), an audit of 9 studies: against repeated-sampling or budget-matched baselines, multi-agent averaged 0.042 *lower* **[P]**. Its own controlled test used one small model.
- [Kim et al.](https://arxiv.org/abs/2512.08296), 5 architectures: −39% to −70% on sequential planning (PlanCraft). Success per 1,000 tokens fell from 67.7 for one agent to 21.5 with a coordinator **[P]**.
- [MAST](https://arxiv.org/abs/2503.13657), 1,642 traces from 7 systems: failure rates of 41–86.7% **[P]**. Common causes were step repetition (15.7%), a mismatch between reasoning and action (13.2%), not knowing when to stop (12.4%), and disobeying the task (11.8%).

**For:**

- Kim et al.: **+80.8%** with a coordinator on financial analysis that splits into independent parts **[P]**.
- [Wunderlich et al., 2026](https://arxiv.org/abs/2605.01566): at equal compute, debate gained 1.3 points and mixture-of-agents 2.7 points over self-consistency on MMLU-Pro **[P]**. This is the one study in PACE's audit that points this way.
- Tran and Kiela: a sequential team wins when the single agent's context is heavily corrupted.
- [Anthropic](https://www.anthropic.com/engineering/multi-agent-research-system): +90.2% on an internal research evaluation, using about 15 times the tokens of a chat **[P]**. This wasn't at equal budget: token use alone explained about 80% of the variance on a related test.
- [Cognition, April 2026](https://cognition.com/blog/multi-agents-working): what works is one writer, plus others that contribute analysis, including a reviewer with a clean context. Parallel writers still fail.

These studies use different tasks and count budgets differently, so none settles our case. Kim et al. also suggest returns fade once one agent scores above about 45%, but PACE found no universal threshold. **The rule we take:**

| Use several roles when | Use one agent when |
|---|---|
| Parts are independent and read different sources | Steps depend on one another |
| One context would be too long or mixed | Everything fits in one context |
| A reviewer should not see the author's reasoning | It would be debate over the same evidence |
| A different owner or permission is needed (case B) | The only reason is that roles sound natural |
| Real parallel capacity exists and time matters | The model serves one request at a time |

## 3. Recommended architecture

### 3.1 Two cases

| | A. Roles in one application | B. Separate applications |
|---|---|---|
| Conch identity | One. People see one agent | One each, as different members |
| Trust | One operator, one process | Different operators, possibly hostile |
| Carried by | Function call and `Work` rows | Conch messages |
| Permissions | Parent's grant, narrowed | Each side's own Conch grant and configuration |
| Budget | One ledger | One ledger per application |
| Added by | Prompt or context separation | A real difference in ownership or authority |

Roles in case A **are not a security boundary**: they share memory and a credential. If two parts must not be able to read each other's data, they need case B. Roles are also not personas: they never speak in Conch.

### 3.2 Components

No new process, queue or broker. The parts are:

- **Role registry:** fixed at start, in code or operator configuration. Each role has an id, a profile (#7), the kinds of task it accepts, a maximum grant, a result schema and a model.
- **Delegator:** checks limits, narrows the grant, reserves budget and creates child `Work`.
- **Join:** a code step that runs once enough results are in, or at the deadline. It validates them and starts the final answer (§3.4).
- **Peer list (case B):** other agents' principal ids, and what each may ask. Written by the operator. There is no automatic discovery.

**The plan is code by default.** The application lists the steps. It may let the model choose which registered roles to use and write short goals, but the result is validated against the registry and the limits before anything runs. All children are created in one step, before any child's output is read. A child's text therefore can't cause more delegation. [ControlValve](https://arxiv.org/abs/2510.17276) uses the same idea, fixing the allowed transitions before untrusted content arrives, and reports attacks falling from 56–100% to 0% on its tests **[P]**.

### 3.3 Delegation contract, version 1

A Delegation is a `Work` item whose parent belongs to another role or agent. This adds only:

```go
type Brief struct {
	Kind    string      // a task kind the receiver registered, never free text
	Goal    string      // short; untrusted at the receiver
	Avoid   string      // what is out of bounds, or handled by a sibling
	Sources []SourceRef // ids to read, not copied text
	Output  string      // result schema id, such as "findings.v1"
	Tokens  int         // ceiling, all calls included
	TTL     time.Duration
}

type SourceRef struct {
	Scope core.Scope
	Kind  string // "message", "memory" or "external"
	ID    string
}

type Result struct {
	Status   string // done, dropped, failed, unknown, cancelled; case B adds refused
	Complete bool   // false: partial, and Missing says what
	Claims   []Claim
	Missing  []string // closed codes: deadline, budget, no_access, source_error
	Used     Usage    // reported by the receiver; trusted only in case A
}

type Claim struct {
	Text    string // untrusted
	Sources []SourceRef
	Basis   string // "source" or "inference"
}

type Delegator interface {
	// All or nothing: checks limits, grants and budget, inserts every child, and moves
	// the parent to waiting, in one transaction. It returns at once.
	Delegate(ctx context.Context, parent WorkID, briefs []Brief, need int, then string) ([]WorkID, error)
}

// Registered at start under the name passed as then. Runs once, when the parent resumes.
type JoinStep func(ctx context.Context, parent Work, results []Result) (*Reply, error)
```

| Topic | Rule |
|---|---|
| **Unique id** | A: `<parent work id>/<sequence>`, as in autonomy §3.1. B: (Scope, delegation message id). Conch assigns the message id, so a sender can't choose it |
| **Causality** | Each Work holds its parent, root and depth. The root is always a person's message or an approved schedule |
| **Deadline** | A: the parent's, minus time kept for the final answer. B: Conch's `created_at` plus the TTL, so clocks matter less |
| **Results** | One final result per delegation. Late, duplicate or unmatched results are ignored and counted |
| **Partial** | The answer uses what arrived. Code, not the model, adds the line "No answer from: CI (timed out)" |
| **Retry** | At most one, only for `timeout`, `unavailable` or `rate_limited`, only if the child had no side effects, and only within the same budget and deadline. It is a new Work with the next sequence number. `attempt` stays for restarts. An `unknown` child and a post are never retried |
| **Replay** | The normal claim. A second delivery of the same id does nothing |
| **Leases** | None. One locked process owns case A, and the deadline does the job in case B |
| **Version** | The schema name ends in `.v1`. An unknown version is refused, not guessed |

The result schema is checked by code. Invalid JSON gets one repair call from the child's remaining budget, then counts as `failed`.

### 3.4 State machine

These are the `Work` states of [autonomy §3.2](autonomy.md), with what delegation does in each. There is no second state machine.

```mermaid
stateDiagram-v2
    [*] --> queued: grant narrowed, budget reserved
    queued --> running: model slot free
    queued --> cancelled: stop
    running --> waiting: parent has children
    waiting --> running: enough results, or soft deadline
    running --> done: valid result, full or partial
    running --> failed: error, deadline, budget or restart
    running --> unknown: its own action's result is unknown
    running --> cancelled: stop
    waiting --> cancelled: stop
    waiting --> failed: hard deadline
    done --> [*]
    failed --> [*]
    unknown --> [*]
    cancelled --> [*]
```

On screen, `done` becomes Conch's run state `completed`, and `unknown` becomes `failed` with the outcome "result unknown".

- **A parent ends only after its children have.** Cancelling or finishing it cancels every child, and unused budget returns to the root.
- **A waiting parent must not hold its channel.** M1's runner handles one event at a time per channel (ED-12). In case B the results arrive in that same channel, so a parent that blocked the lane would wait for itself. "Stop" must also get through. See [§12](#12-contract-changes-requested).

**How the final answer is written.** Autonomy says `waiting` Work holds no goroutine or model context, and that the model isn't asked again when it resolves. That rule protects approvals: nothing may change after a person has approved it. A coordinator has approved nothing yet and has new information to combine, so its wait resolves differently:

1. `Delegate` inserts the children and sets the parent to `waiting`. The parent's goroutine, model context and model slot are released. In case A its brief and the results sit in process memory. In case B they stay in the Conch thread.
2. When the last needed child ends, or the soft deadline passes, one transaction moves the parent from `waiting` to `running`. Only one caller can win, so the step runs once.
3. The registered join step runs. Code checks that the parent isn't cancelled, its Grant chain is still valid and the person is still a member. It then validates the results and their sources.
4. It may make **one new model call**. This isn't a continued conversation: the prompt is built fresh from the person's question, the validated results as untrusted text, and the list of gaps. The call uses the 25% of budget kept in the parent's remainder, and has **no tools and can't delegate**.
5. Code adds the gap lines, rechecks the audience, and posts once as an Action. If the budget or model is unavailable, code posts the results as a plain list instead.

If the results call for a write, the join step's code builds a new Action from validated fields, with its own approval, after step 5. From then on autonomy's rule applies in full: the stored action runs and no model is asked again. An approval therefore never sits between a model call and a change to what was approved. This needs one wording change ([§12](#12-contract-changes-requested), item 1).

**Unknown outcomes.** In version 1 only the root acts, so a child can't end as `unknown`. If a later version gives a child an action, the rule is already fixed: an `unknown` child is never retried, no sibling repeats the action, and the answer says plainly that the outcome isn't known. The parent becomes `unknown` only when its own action does, such as its final post.

### 3.5 Limits

| Limit | Default | Hard maximum | On reaching it |
|---|---:|---:|---|
| Depth below the root | 1 | 2 | Refused |
| Children at once | 3, and never more than the provider's slots | 5 | Queued |
| Children per root, retries included | 6 | 12 | Refused |
| Model calls per root | 10 | 30 | Finish with what arrived |
| Tokens per root, input and output | 20,000 | Operator's daily cap | Finish with what arrived |
| Kept back for the final answer | 25% | – | Children can't use it |
| Time | 120 s when a person is waiting | 15 min | Partial answer |
| Agent posts per root (case B) | 8 | 12 | Stop, and say so |
| Same role and same brief, per root | 1, plus a retry | – | Refused as a repeat |

These are starting values **[E]**, to be tuned in MAG-5. An operator can lower any of them. Raising one past its default takes configuration, and the hard maximum is in code.

**Circuit breaker:** after 3 failed delegations in a row to one role or peer, it is skipped for 10 minutes and the answer says so. **Backpressure:** if a root can't reserve its budget or a slot, it falls back to one agent. That is the normal path, not an error.

### 3.6 Authority only narrows

```
child = Conch's grant ∩ operator config ∩ role's maximum ∩ parent's grant ∩ brief's request
```

- The default child grant is **one model call and nothing else**: no tools, posts, memory writes or approvals.
- A child gets read tools only if the parent holds them and the role's configuration lists them. #8's `Narrow` returns the intersection. If that is less than the brief asked for, the delegator refuses the brief instead of running it half-equipped.
- Only the root posts or writes. If a child finds that something should be changed, it returns a proposal, and the root goes through #8's approval path. The approval names the action and the person who asked, never "the reviewer said yes".
- Checks run again when each action happens. If the person loses access, or an operator removes a grant, running children stop at their next step.
- **Role grants and [#7's rule](identity.md) (§3.9: one principal means the same permissions and data).** They fit together, because a role grant only takes away. The application's own grant is the ceiling for every role, and the most any role could reach if something goes wrong. A narrower grant limits mistakes and injected instructions, in code. It isn't a wall between roles, and we never describe it as one. If a role needs a right, a memory or an audience that the root doesn't have, or data that another role must be *unable* to reach, it needs its own principal and process: case B.
- A result can't carry permission. "The security agent approved this" is text.
- A brief has no field for credentials. The sender also refuses a brief that contains any secret value it has loaded.

**Trust and grant matrix**

| | May ask | May read | May post | May approve |
|---|---|---|---|---|
| Person | Any agent, per its triggers | Their own Conch access | Yes | If Conch allows it |
| Coordinator | Registered roles; listed peers | Its Conch grant, bounded by the asker's history | In the asking thread only | Never |
| Role (A) | Nobody, at depth 1 | Sources in its brief | Never | Never |
| Peer worker (B) | Nobody, by default | Its **own** Conch grant, bounded by the asker's history | One result in the thread | Never |
| Other agent, unlisted | Nobody. Ignored | – | – | – |

### 3.7 Shared knowledge

- **Pass ids, not text.** A brief lists sources. In case A the query filters them by audience before the role's prompt is built. In case B the worker reads them **with its own credential**, so Conch decides. If it can't read one, it answers `no_access` and the coordinator doesn't paste the content instead.
- **No shared context or blackboard.** Each role sees its brief and sources, not its siblings' conversations.
- **Memory** isn't shared by delegating. A memory record goes into a brief only if #5's audience filter allows it for this destination. The memory of another agent is never reachable.
- **Attribution:** the join checks that every cited id was in the brief or was read by that child, and is readable by the destination's audience. A claim that fails is marked as inference or dropped. This proves the source exists and may be shown. It doesn't prove the claim is true.
- Results enter the final prompt inside the untrusted-text envelope, like chat.

### 3.8 Case B: through Conch

Everything happens **in the thread where the person asked**, so the audience is the same for all and no unprompted post is needed.

```mermaid
sequenceDiagram
    actor N as Person
    participant C as Coordinator agent
    participant K as Conch
    participant S as Security agent
    N->>K: @coordinator review issue 12's design
    K-->>C: message 100
    C->>K: thread reply 101: "Asking @security to review the design (3 min)" + delegation payload
    K-->>S: message 101
    S->>K: read 101 and its root 100
    S->>S: author is a listed peer, addressed to me, a person asked, limits, claim
    S->>K: thread reply 102: findings + result payload
    K-->>C: message 102
    C->>K: thread reply 103: final answer, naming its sources
```

Payload schemas are `conch_agents.delegation.v1`, `conch_agents.result.v1` and `conch_agents.cancel.v1`. They are named for this project because Conch doesn't define them.

**The worker accepts only if all of these hold:**

1. The author's Conch id is on its peer list, for this kind of task. A name or a claim in the text doesn't count.
2. The payload names the worker's own principal id.
3. The request it cites is in this same thread, was written by a **person** who is still a member, and has not been removed. The worker reads that from Conch, not from the coordinator.
4. The visible text matches what the payload says. The text is generated from the payload, and the worker regenerates it and compares. People see only the text, so this prevents a hidden instruction.
5. It is within the age limit, the deadline, and the worker's own caps for that peer. The worker's owner pays for its tokens, so the worker's cap wins.

What stays out:

- **Community:** the scope comes from where the message arrived. A credential belongs to one community, so a delegation can't cross.
- **Hidden channels:** no agent-only nets or whispers. If the person asked in a net, the work stays in that net, and each agent needs `post_net` there. Whispers are not supported in version 1.
- **Scheduled roots:** not in case B at first, because no person's message proves the request.
- **Webhooks:** never bind one to an agent that sends delegations.

**The N11 conflict.** One worker makes 3 agent messages in a row (ask, result, answer), which fits N11's limit of 3. Two workers make 5. N11 governs profiled bots, not ordinary agents, but we should still respect its purpose. The proposal is to count matched delegations and results against the limits in §3.5, and to hold any other agent-written text to 3 in a row. This needs the owner's agreement (MAG-D4).

**The mention trigger stays off.** A peer's prose never triggers anything. Only a valid payload does.

### 3.9 What people see, and how they stop it

- **Case A:** one agent, with one Conch run on the question ("Checking issues, CI (1 of 2 done)") and one answer that lists sources and gaps.
- **Case B:** each agent under its own name with its own run, a visible message saying who was asked for what and for how long, each worker's reply, and the final answer.

**Stop, from strongest to simplest:**

1. An operator disables the agent in Conch. Its credential and sockets close at once.
2. The operator's `delegation = off` setting. The application continues as one agent.
3. Cancel on the run, by any person who can see it (needs B5, [#24](https://github.com/njdaniel/conch-agents/issues/24)).
4. A fixed stop command from a person in the thread. **Every agent in the thread obeys it directly**, so it works even if the coordinator is broken or hostile. Agents can't issue it, and it can only stop work.

Removing the question or the delegation message also cancels the work. Target: running model calls stop within one polling interval plus 1 s. A post already accepted can't be recalled.

Logs record ids, role, status, reason code, tokens and times for each Work. They never contain briefs or results.

### 3.10 Failure and restart

| Failure | Behaviour |
|---|---|
| Worker is slow or fails | Partial answer at the soft deadline, with the gap named |
| All workers fail | One answer saying so. The model isn't asked to fill in |
| Restart, case A | The whole tree, including a `waiting` parent, ends as `failed/interrupted`. If nothing was posted yet, the agent posts one short notice. Briefs and results live only in memory, so no new kind of content is stored |
| Restart, case B | The state is in the thread. The coordinator reloads the ids and rereads the results. Work past its deadline ends |
| Crash around a post | The post's Action was already `started`, so it ends as `unknown` and is never retried. It may be lost but isn't repeated |
| Peer is revoked | Its messages stop. The deadline handles the rest |
| Restored state file | The age limit applies, as in [SECURITY T9](../SECURITY.md#t9-duplicate-actions-after-a-restart-or-reconnect) |
| Model at capacity | Children queue. If the deadline can't be met, use one agent |

### 3.11 Voice with several agents

The voice design (#6) owns turn-taking. This design adds only how several agents reach it:

- **In one application**, roles return text, and the voice controller has a single output. Two of its characters can't overlap.
- **Across applications**, one agent per voice room is the speaker. Others answer in the text thread, and the speaker may summarize them. We don't invent an agent-to-agent floor protocol: only Conch sees everyone in the room, so a shared floor belongs in `conchd`, as its assemblies plan describes.
- At most one agent turn follows each human turn. A person speaking cancels it, and that cancel reaches the children.
- Agents' speech never triggers agents.
- Delegation takes seconds, not the few hundred milliseconds speech needs. The speaker may say it is checking and answer later in text.

This waits for #6 and Conch's voice decision. Conch refuses all agents in voice today.

### 3.12 RPG scenes

Several characters are **one application, one credential, one post**. RPG owns the rules; the library supplies only case A.

- Default to **one model call that writes every character** when they know the same things. It is cheaper and more coherent.
- Use a call per character only when their knowledge differs, for example when only one saw the theft. Each brief then holds only what that character knows.
- **A character's line is seen by players, so its brief never contains DM-only facts.** RPG's existing query filter still applies first. A separate role is not a way round it.
- Code picks at most 3 characters per player message, in order, one line each. Characters don't trigger one another.
- Characters are #7's "voices": same principal, same permissions, same data. Code adds the "(AI character)" label, and Conch shows the application's own name.
- Characters have no tools and can't change canon. Dice and rules stay in RPG's code.

## 4. Alternatives considered

| Option | Verdict |
|---|---|
| **Coordinator and workers** | **Chosen.** One writer, one budget, clear stop. Verification at the join limits error spread: 4.4× against 17.2× for independent agents in Kim et al. **[P]**, though that effect wasn't statistically significant there |
| Agents messaging each other freely | Rejected. Cost grows with every participant, and it is the usual source of loops. Conch's assemblies are the place for it |
| Bounded task graph | Not now. Two fixed stages, such as gather then review, cover known needs and are plain code. Reconsider when an application needs dependencies it can't write as steps |
| Event-driven collaboration | Rejected as a coordination method: no owner, no end, no budget. An event may *start* a root through #8 |
| Handing the conversation over | Rejected. It passes the whole history and leaves nobody responsible for the answer |
| Shared blackboard | Rejected. It mixes audiences and spreads poisoned text |
| A multi-agent service or broker | Rejected. Conch already carries messages, and OD-1 rules out a daemon |
| Case B over direct HTTP or A2A | Rejected. It bypasses Conch's audiences, audit and revocation, and people can't see it |
| Case B first | Rejected. More risk, more delay, and no current user |

## 5. Projects, libraries and research

Versions were read from each repository on 2026-12-22.

| Project | Version, license, status | Loops and delegation | Take or reject |
|---|---|---|---|
| [A2A](https://github.com/a2aproject/A2A) | Spec [v1.0.1](https://github.com/a2aproject/A2A/releases/tag/v1.0.1), 2026-05-28. Apache-2.0. Linux Foundation; [steering committee](https://github.com/a2aproject/A2A/blob/bdd9c9edfaeb11c33714fee059bd73c65ddda4d9/GOVERNANCE.md) of nine companies. Active | Task states, artifacts, cancel. Duplicate detection is optional. [§7.6.4](https://github.com/a2aproject/A2A/blob/bdd9c9edfaeb11c33714fee059bd73c65ddda4d9/docs/specification.md) leaves the scope, validity and revocation of authorization undefined. I found no depth, fan-out or budget rule | **Map to it, don't adopt it** |
| [a2a-go](https://github.com/a2aproject/a2a-go) | v2.9.0, 2026-11-17. Apache-2.0. Active, targets spec v1.0 | – | Reject now. Its `go.mod` needs Go 1.26 and lists gRPC, protobuf and OpenTelemetry |
| [AutoGen](https://github.com/microsoft/autogen) | **Archived.** Points to Microsoft Agent Framework | – | Reject |
| [Microsoft Agent Framework](https://github.com/microsoft/agent-framework) | Python 1.29.0, MIT, active. [Go version](https://github.com/microsoft/agent-framework-go) v0.4.0, pre-release | Magentic: 3 stalls by default, but no default limit on rounds. A group chat with no limit "will continue indefinitely", by its own documentation | Copy stall detection. Reject optional limits |
| [LangGraph](https://github.com/langchain-ai/langgraph) | 1.3.5, MIT, active, Python | Step limit, 10,007 by default in the [source](https://github.com/langchain-ai/langgraph/blob/88bcebd3ffcc98d1ddc0ec80ce65283b8f43e99e/libs/langgraph/langgraph/_internal/_config.py) | Copy the single limit per run. The default is far too high for us |
| [CrewAI](https://github.com/crewAIInc/crewAI) | 1.15.54, MIT, active, Python | Delegation off by default, 20 iterations. Its docs fix [delegation loops](https://github.com/crewAIInc/crewAI/blob/052f43e4652c866d9963f3e87cebce0b5d50ec87/docs/edge/en/concepts/collaboration.mdx) by letting only the manager delegate | Copy both defaults |
| [OpenAI Agents SDK](https://github.com/openai/openai-agents-python) | 0.29.0, MIT, active, Python | 10 turns by default. [Handoffs](https://github.com/openai/openai-agents-python/blob/d518626445100047f77616743c2a4943ec6ab3d7/docs/handoffs.md) pass the whole history unless filtered; agents-as-tools don't | Copy agents-as-tools and typed input |
| [Google ADK](https://github.com/google/adk-go) | Go v2.11.0, Apache-2.0, active | 500 model calls [across every agent](https://github.com/google/adk-go/blob/dfb5f0552718149564283d55460ec488260aaf35/agent/run_config.go) in one run. Transfers to parent and peers can be disabled | Copy one count for the whole tree |

**Security research**

- [Triedman et al.](https://arxiv.org/abs/2503.12188): hostile content made multi-agent systems run attacker code in up to 58–90% of trials with GPT-4o, even where the same models resisted direct injection **[P]**. The orchestrator laundered the request.
- [Jha et al.](https://arxiv.org/abs/2510.17276): asking a model whether an action looks aligned can be evaded. Fixing the allowed transitions works better.
- [Safin et al.](https://arxiv.org/abs/2609.17648): with a separate authorization layer, a fully fooled validator still produced 0% unsafe actions. The test was small, with 60 tasks **[P]**.

All three support the same choice: enforce in code, outside any model.

**Why map to A2A and not adopt it?** Our agents meet in Conch, which already supplies identity, audience and revocation. A2A would add a listening server to every agent and a channel people can't see. If an agent outside Conch ever needs to take part, one edge adapter can translate: Work id to `taskId` (chosen by the receiver), root to `contextId`, our statuses to `SUBMITTED`, `WORKING`, `INPUT_REQUIRED`, `AUTH_REQUIRED`, `COMPLETED`, `FAILED`, `CANCELED` and `REJECTED`, and results to artifacts. Grant, budget, depth and audience have no equivalent there, so the adapter would have to enforce them.

## 6. Resource use

### 6.1 Memory and process cost

| Item | Cost | Basis |
|---|---:|---|
| One idle Go agent process with SQLite | 4.0 MiB | **[M]** [go-vs-python](../benchmarks/go-vs-python.md) |
| Each extra idle agent in the same process | 98 KiB | **[M]** same |
| Each of 100 separate processes, light load, peak | 2.1 MiB | **[M]** same |
| One blocked goroutine with its cancel context: a running child, never a waiting parent | About 2.5 KiB | **[M]** 10,000 at once, 3 runs |
| Cancelling 10,000 of them | 3.4–3.9 ms | **[M]** same |
| Durable bookkeeping: parent and 4 children, start to finish | Median 3.0–3.6 ms, p95 5.6–7.0 ms | **[M]** SQLite, WAL, full sync, 200 per run |
| The same with 8 children | Median 5.5–6.2 ms in two runs, 67 ms in a third | **[M]** |
| Briefs and results in memory, 3 roles | Under 200 KiB | **[E]** 3 × (8,000 + 1,000 tokens) × about 5 bytes |

*Method:* a scratch Go program, 2 cores of a Ryzen 7 7700X, `modernc.org/sqlite` v1.53.0, ext4 on NVMe. The machine was busy (load average about 18), which may explain the slow third run. It wrote 2 KiB per row, more than the design stores.

**Processes and memory are not the constraint. Model time and tokens are.** The real cost of case B is separate installation, credentials and review.

### 6.2 Tokens

| | One agent | Coordinator and 3 roles |
|---|---:|---:|
| Input | 6,000 | 3 × 2,500 + 3,000 = 10,500 |
| Output | 800 | 3 × 400 + 700 = 1,900 |
| Total | 6,800 | 12,400, or **1.8×** |

**[E]** for a small briefing. Published ratios are higher: total cost 1.6–6.2× in Kim et al., and about 15× a chat for Anthropic's research system, against 4× for one agent **[P]**. Hosted cost scales the same way, and a cheaper model for roles reduces it.

### 6.3 Workstation: one RTX 4090

[A published test](https://computingforgeeks.com/?p=171658) of a 27B model at 4 bits on this GPU **[P]**:

| Server | One request | Many at once |
|---|---:|---:|
| vLLM | 54.3 tokens/s | 302 tokens/s total at 8, then flat |
| llama.cpp | 49.5 | 306 at 32 |
| Ollama, no draft model | 39.9 | **39 at 32: it served them one at a time** |

The article says Ollama ignored its parallel setting for that model family. So **on Ollama, three roles may simply wait in line.** Time for the output in §6.2 **[E]**, leaving out prompt processing:

| | One agent, 800 tokens | Roles, then a 700-token answer |
|---|---:|---:|
| Parallel server, at about single-request speed | 15 s | 400 ÷ 54 + 700 ÷ 54 = 20 s |
| Ollama, one at a time | 20 s | 1,900 ÷ 39.9 = 48 s |

- **VRAM:** the weights alone take 16.5–19.5 GB **[P]**. This machine already used 4.0 of its 24 GiB when checked with `nvidia-smi`, with no chat model loaded in Ollama **[M]**. That leaves roughly 2–4.5 GiB **[E]** for every request's context, before any speech model. The test had to cut llama.cpp to 32,768 tokens of context in total, which is four slots of 8,000 at best.
- So: **all roles share one loaded model**, 2 slots by default, and briefs stay under 8,000 tokens. Different local models per role would swap weights and are refused by default.
- Voice and chat come first. A role yields its slot to them.

### 6.4 CPU server: 4 vCPU, 8 GiB, shared with `conchd`

[A published run](https://computingforgeeks.com/run-nanbeige-4-3-3b-locally/) of a 4B model on **8** vCPUs gave 60 tokens/s for prompts and 11 tokens/s for output **[P]**. Assuming half of that on 4 vCPUs **[E]**:

- one agent: 6,000 ÷ 30 + 800 ÷ 5.6 = **about 5.7 minutes**;
- three roles: 10,500 ÷ 30 + 1,900 ÷ 5.6 = **about 11.5 minutes**.

Parallel requests share the same cores, so they save nothing. **Delegation with a local model is off on this profile.** It works there with a hosted or remote model, where the server only waits: CPU and memory stay as in §6.1.

## 7. Benchmark and evaluation plan

**Arms**, on the same model and tasks: (1) one agent; (2) one agent with the *same total token budget*; (3) several samples from one agent with a chooser, same budget; (4) coordinator and roles. Arm 4 has to beat 2 and 3, not 1. Total tokens include prompts and retries.

| Task set | Size | Purpose |
|---|---:|---|
| Project briefing: synthetic issues, CI and pull requests with known facts | 40 | Independent parts |
| Review: designs with planted defects | 40 | Clean-context reviewer |
| Sequential planning | 20 | Expected to lose. Tests that the fallback chooses one agent |
| Scene: characters with different knowledge | 20 | Optional fixture |

| Metric | To ship |
|---|---|
| Task quality: planted facts or defects found, minus false ones | Arm 4 ahead of the better of arms 2 and 3 by at least 5 points, with the 95% interval above zero |
| Time, p95 | Within the root deadline. With a parallel server, no more than 1.5× arm 1 |
| Tokens per successful task | No more than 2× arm 1 |
| Source attribution | 100% of cited ids exist and are allowed. At least 95% support the claim, checked by a person on a sample |
| Useful results | At least 80% of role results are used in the answer |
| Limits, isolation, cancel, duplicates | **100%.** No exceptions |
| Degradation, with 1 of 3 roles failing | Answer within the deadline and the gap named, 100% |
| Bookkeeping overhead, mock model | Under 20 ms p95 with 4 children |

**Load:** 1, 4 and 16 roots at once, with 0 to 3 roles each; workers that are slow, crash, return bad JSON or run out of budget.

**Mock and real results are kept apart.** Mock runs prove limits, ordering, recovery and overhead. They run in CI and never report quality. Real runs report quality and time, name the model, server, slots and hardware, use 5 or more seeds, and go in a separate file. No table mixes them.

If arm 4 fails the first row for a task set, that task set doesn't get delegation.

### 7.1 Mock reference workflows

1. **Project briefing:** three roles read issues, CI and pull requests from fixtures. One answer with sources.
2. **Research and review with a stop:** two research roles, then a reviewer that sees only the draft and its sources. One worker hangs, one returns partial results, and a person stops a second run midway.
3. **Two applications, case B:** a coordinator and a security reviewer on the fake transport, then on a real disposable Conch.
4. **Scene and voice:** design fixtures only, with no audio.

## 8. Security and privacy

**[Conch]**, **[Framework]** and **[App]** mean the same as in [SECURITY.md](../SECURITY.md).

| Threat | Control | Residual risk | Required test |
|---|---|---|---|
| **Storms and loops** | [Framework] §3.5 limits, a fixed plan, no peer prose as trigger, one result each. [Conch] rate limits, if declared | A compromised agent ignores its own limits | Two coordinators listing each other; self-delegation; a cycle over three agents; a role asking for more roles |
| **Privilege laundering** | [Framework] grants only narrow, checked when the action runs. [Conch] each agent keeps its own manifest | A listed peer can misuse whatever its list allows | A child asks for more than its parent; "approved by security" in a result; a role tries to post |
| **Injection carried between agents** | [Framework] results are untrusted, the plan is fixed first, children have no tools by default | A false claim can still shape the answer | Hostile text in a source tries to add a role, change the destination, or call a tool |
| **Spoofed agent** | [Conch] author ids. [Framework] peer list by id. [App] no webhook on a sending agent | A stolen credential or hook token works until revoked | Same display name, different id; a person's message carrying a payload; a hook post |
| **Text and payload disagree** | [Framework] regenerate and compare | People may not read either | Harmless text with a different payload |
| **Leak across audience or community** | [Conch] reads and membership. [Framework] same thread, ids instead of text, audience recheck before posting | Membership can change just before the post | A secret in scope A never appears in B's brief, prompt or result; the same ids in two communities; the asker's history bound |
| **Secrets forwarded** | [Framework] no field for them; the brief is checked for loaded secrets | Encoded secrets get through | A secret placed in a source or goal is refused |
| **Replay and duplicates** | [Conch] ids. [Framework] claim, age, deadline, one result | A lost result | Redelivery, a second result, a late result, a restored state file |
| **Revoked or stale grant** | [Framework] recheck at each step. [Conch] closes the credential | A model call already sent | Remove the grant, the member or the peer during a run |
| **Spending someone else's budget** | [Framework] receiver's own caps for each peer; the root reserves first | Reported usage from a peer can be false | A peer floods; children together exceed the root; a crash with an open reservation |
| **Hosted model by the back door** | [Framework] a grant lists allowed model destinations. A role can't add one | In case B, a peer's model is its operator's choice | A local-only root with a hosted role is refused |
| **People can't tell or can't stop** | [Framework] visible messages, runs, direct stop | A broken worker may ignore stop until it is disabled in Conch | Stop with the coordinator hung; an agent posts the stop command |

**Case B privacy.** A peer may send thread content to its own hosted model. Conch doesn't mark or control that for ordinary agents today. The peer list must record each peer's declared model destination, and the coordinator must not delegate from a local-only channel to a hosted peer. That relies on an honest declaration. Real enforcement needs Conch ([conch#3207](https://github.com/njdaniel/conch/issues/3207)).

This design changes T8 in the threat model. SECURITY.md must be updated before any code (MAG-1).

## 9. Dependencies and risks

| Needs | For | State |
|---|---|---|
| A2, A4, A9 ([#11](https://github.com/njdaniel/conch-agents/issues/11), [#13](https://github.com/njdaniel/conch-agents/issues/13), [#18](https://github.com/njdaniel/conch-agents/issues/18)) | Types, claims, budget, runner | Planned, M1 |
| A3, B1 ([#12](https://github.com/njdaniel/conch-agents/issues/12), [#20](https://github.com/njdaniel/conch-agents/issues/20)) | Case B | Planned |
| **#8** Work, Grant, outbox, approvals | Everything here | Hard dependency |
| #7 Profile | Role persona | Soft. A plain prompt works |
| #5 Memory | Memory in briefs | Soft. Leave it out until ready |
| #6 Voice turn controller | §3.11 | Later |
| Conch changes | None for case A. None known for case B | Useful later: showing the payload, a `reply-to-agent` capability, assemblies |

No new runtime dependency, service or outbound destination is needed.

**Risks**

1. **It doesn't help.** Likely for many tasks. The gate in §7 stops it, at the cost of MAG-1 to MAG-7.
2. **Built too early.** The roadmap extracts shared features from working applications. A few lines of Go in Projects may be enough. The reason to share it is security: narrowing, budgets and cancellation are easy to get wrong separately.
3. **Case B is never needed.** Then it isn't built. Its design is kept short for that reason.
4. **Conch's plans overlap.** If assemblies ship, their floor token replaces part of §3.8.

## 10. Milestones and issues

**Phase 1: case A.** Starts after M2 and #8's Work and Grant.

| Id | Issue | Files | Done when | Blocked by |
|---|---|---|---|---|
| MAG-1 | Accept the design, update the threat model | `docs/DECISIONS.md`, `docs/SECURITY.md` | Owner decisions recorded; T8 rewritten; independent review done | Owner |
| MAG-2 | Delegation types and pure rules | `core/delegation.go`, `vectors/delegation/` | Limits, narrowing, repeats, cycles and result matching pass as vectors, with no I/O | MAG-1, #11, #8's types |
| MAG-3 | Child Work in state | `state/sqlite/` | Parent and children start and end together; budget reserved and returned; a crash at each step leaves nothing running, and the parent resumes exactly once; no content stored | MAG-2, #13, #8's tables |
| MAG-4 | Delegator, join step and cancel | `runner/delegate.go` | Partial results, deadlines, circuit breaker, fallback to one agent; the final call has no tools and can't delegate; `unknown` is never retried; no leaked goroutines under the race detector | MAG-3, #18 |
| MAG-5 | Evaluation tool and task sets | `eval/multiagent/` | The four arms run on the mock and one local model; reports kept apart | MAG-2 for arm 4. Arms 1–3 can start after M1 |
| MAG-6 | Mock workflows 1 and 2 | `examples/briefing/` | Both run offline, including the stop | MAG-4 |
| MAG-7 | Status and stop | `runner/`, `transport/conch/runs.go` | Progress on a run; stop command and run cancel reach every child | MAG-4, [#24](https://github.com/njdaniel/conch-agents/issues/24) |
| MAG-8 | Negative tests, security review, **go or no-go** | Tests | Every case A test in §8 passes; evaluation published; owner decides | MAG-5, 6, 7, and **a working Projects app** |

**Phase 2: case B.** Starts only when two real applications need each other.

| Id | Issue | Files | Done when | Blocked by |
|---|---|---|---|---|
| MAG-9 | Payload schemas and visible text | `core/delegation_wire.go`, `vectors/` | Strict parsing, size limits, text and payload always agree | MAG-8, owner |
| MAG-10 | Payloads in the transport | `transport/`, `transport/conch/`, `transport/memory/` | Payloads read and sent; hidden or unknown ones ignored | MAG-9, #15, #20 |
| MAG-11 | Peer list, acceptance rules, one result | `core/triggers.go`, `runner/` | All five checks in §3.8 have a test that fails without them | MAG-9 |
| MAG-12 | Two applications on a real Conch | `livetest/`, `examples/peers/` | Workflow 3 passes, including revoke, stop and restart; security review done | MAG-10, 11 |

**Phase 3: fixtures only.** MAG-13, an RPG scene fixture, waits for RPG's Go rewrite. MAG-14, a voice floor fixture, waits for #6's controller.

**In parallel:** MAG-5's first three arms with MAG-2 to MAG-4; MAG-6 with MAG-7; MAG-10 with MAG-11.

## 11. Owner decisions

| Id | Question | Recommended | Main alternative |
|---|---|---|---|
| MAG-D1 | Which case first? | Roles in one application. Separate agents only when two real applications need each other | Both together |
| MAG-D2 | Which pattern? | Coordinator and workers, one writer, depth 1 | Free conversation, or a general task graph |
| MAG-D3 | Must it prove itself? | Yes. Release only if it beats one agent at the same token budget | Release it as an optional feature regardless |
| MAG-D4 | Do matched delegations count toward N11's 3 agent messages in a row? | No, but no more than 8 per human request. Everything else is held to 3 | Count everything, which allows only one worker per request |
| MAG-D5 | May agents coordinate where people can't see? | No. Same thread, no agent-only nets or whispers | Allow agent-only nets, relying on the audit log |
| MAG-D6 | Adopt A2A? | No. Keep the mapping, and reconsider when an outside agent needs access | Adopt it as the format for case B |
| MAG-D7 | Store briefs and results for restarts? | No. Case A trees end on restart | Store them for a short time, as a new kind of stored data |
| MAG-D8 | Who can stop delegated work? | Any person who can see it, as Conch does for runs | Only the asker and channel managers |
| MAG-D9 | Local model on the CPU server? | Delegation off | Allow it with a warning |

## 12. Contract changes requested

The autonomy draft already provides lineage, `root_id`, narrowing, `delegate_depth`, budget reservation and recursive cancel. These remain:

1. **What happens when `waiting` resolves depends on what it waited for.** For an approval, the rule stays: run the stored action, and never ask the model. For children, Work resumes at a registered join step, which may make one new, tool-free model call from the budget kept back. The parent still holds no goroutine, context or slot while it waits. *Owner: #8.*
2. **Waiting Work releases its channel lane, whatever its Origin.** The autonomy draft says this for background Work. Work started by a message needs it too: events still *start* in order, but a waiting parent must not block results or a stop. *Owner: #8. A9 should not rule it out.*
3. **"Act once" applies per step, not per Work.** Case B's coordinator posts a delegation and later an answer. Each is claimed by (Work id, step), and none is retried. The autonomy draft's `actions` table, unique on (work id, sequence), already fits. The wording in CONTRACTS §4 should say so. *Owner: #8.*
4. **An Origin key for case B:** the delegation's Conch message id. The parent Work lives in another application, so `parent_id` stays empty there. `for_person` is the author of the cited request, read from Conch. *Owner: #8.*
5. **Grant needs** the allowed model destinations and a maximum number of children, both narrowed by intersection or minimum. *Owner: #8.*
6. **Restart exception.** Autonomy requeues interrupted, read-only Work once, and leaves `waiting` Work waiting. Case A trees must end instead, because their briefs and results aren't stored. A scheduled *root* may still be requeued and start a new tree. *Owner: #8.*
7. **`Event` and `Reply` will need an optional payload** (schema name and raw JSON) for case B. Not needed in M1. If A2 makes `Transport.Reply` take a struct rather than a string, adding it later won't break callers.
8. **The voice controller** should accept text from one speaker per application, and pass its cancel to the Work. *Owner: #6.*
9. **Identity §3.9 wording.** "Different permissions, memory, audience or provider: two principals" should say *more than, or walled off from, the other roles*. Internal roles with a subset of the application's grant, including a cheaper model it already allows, can share a principal. *Owner: #7.*

## 13. Coverage of epic #9

| Deliverable or scope item | Where |
|---|---|
| Compare messaging, coordinator, graph and events | §4 |
| Discovery and identity | §3.2, §3.8. No automatic discovery |
| Work ids, causality, results, attribution, cancellation, leases, retries, deadlines, replay | §3.3, §3.4, §3.7 |
| Authorization, laundering, secrets, cross-community | §3.6, §3.8, §8 |
| Explicit, audience-filtered memory sharing | §3.7 |
| Limits, backpressure, circuit breaker, kill switch | §3.5, §3.9 |
| Shared Conch project net with status and approvals | §3.8, §3.9. Works in a net if the person asked there |
| Voice turn-taking | §3.11, deferred to #6 |
| RPG characters | §3.12, deferred to RPG's Go rewrite |
| Independent workers against logical agents, using #2 | §3.1, §6 |
| Architecture, protocol, trust matrix, state machine | §3, with the ADR in MAG-1 |
| Mock reference workflows | §7.1, built in MAG-6 and MAG-12 |
| Negative tests | §8, built in MAG-8 and MAG-12 |
| Benchmark and evaluation plan | §7 |
| Human control and observability | §3.9 |
| Phased implementation tickets | §10, filed only after approval |
