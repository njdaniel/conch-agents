# Multi-agent coordination

**Status: accepted as the direction on 2026-12-22, nothing built.** Each step still needs the owner's go-ahead. Design for [#9](https://github.com/njdaniel/conch-agents/issues/9). [CONTRACTS.md](CONTRACTS.md) holds the shared rules and wins over this page. `Work`, `Action` and `Grant` are defined in [autonomy.md](autonomy.md).

Conch was read at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9) and Conch RPG at [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0), on 2026-12-22. Figures are marked **[M]** measured by us, **[P]** published elsewhere, or **[E]** estimated.

## 1. Summary

1. **One agent is the default.** At an equal token budget, most published comparisons find that extra agents don't help.
2. **Prove the value first.** Compare one agent with a throwaway fan-out script, at the same token budget. Library work starts only if the script wins **and** the Projects application exists.
3. **Then build case A:** several roles inside one application, with one process, credential and budget. A role is a bounded model call with its own brief and a structured result. It never speaks in Conch.
4. **Coordinator and workers only.** Code owns the plan. Workers never talk to each other, and only the coordinator posts.
5. **Case B waits.** Separate applications with their own Conch identities need two real applications that need each other. Nobody has them today.
6. **Don't adopt A2A or an agent framework.**

## 2. What consumers need, and what exists

| Consumer | Real need | Case | When |
|---|---|---|---|
| Projects | A briefing from issues, CI and pull requests; a review by a context that didn't write the draft | A | First, once the application works |
| Personal | Nothing yet. One person, one channel, one agent is enough | – | – |
| RPG | A scene whose characters know different things | A | After its Go rewrite (M3). Its roadmap plans this in [phase 5](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/ROADMAP.md) |
| Community agents | A project agent asking a separately owned reviewer | B | No user yet |

Case A needs nothing new from Conch. Two facts matter to it: [runs](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/run.go) can show progress to whoever can see the question, and only a person can [cancel one](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/intervention.go). §3.8 lists what case B would use.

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
| Conch identity | One. People see one agent | One each |
| Trust | One operator, one process | Different operators, possibly hostile |
| Carried by | `Work` rows and process memory | Conch messages |
| Reason to choose it | Separate prompts or contexts | Separate ownership or authority |

Roles are **not a security boundary** ([CONTRACTS §4](CONTRACTS.md#4-authority)). A role may hold fewer rights than its application, or use a cheaper model the application already allows. Anything more, or anything that must be walled off, is case B.

### 3.2 Components

No new process, queue or broker. The parts are:

- **Role registry:** fixed at start. Each role has an id, a profile (#7), the kinds of task it accepts, a maximum Grant, a result schema and a model.
- **Delegator:** checks limits, narrows the Grant, reserves budget and creates the child Work.
- **Join step:** registered code that validates results and starts the final answer (§3.4).

**The plan is code by default.** The application lists the steps. It may let the model choose registered roles and write short goals, but code checks that choice before anything runs. All children are created before any child's output is read, so a child's text can't cause more delegation. [ControlValve](https://arxiv.org/abs/2510.17276) also fixes the allowed steps before untrusted content arrives, and reports attacks falling from 56–100% to 0% on its tests **[P]**.

### 3.3 Delegation contract, version 1

A Delegation is a `Work` whose parent belongs to another role. It adds only this:

```go
type Brief struct {
	Kind    string      // a task kind the receiver registered, never free text
	Goal    string      // short; untrusted at the receiver
	Avoid   string      // what is out of bounds, or handled by a sibling
	Sources []SourceRef // ids to read, not copied text
	Output  string      // result schema id, such as "findings.v1"
	Tokens  int         // ceiling, all calls included
}

type SourceRef struct {
	Scope core.Scope
	Kind  string // "message", "memory" or "external"
	ID    string
}

type Result struct {
	Status   string // done, dropped, failed or cancelled
	Complete bool   // false: partial, and Missing says what
	Claims   []Claim
	Missing  []string // closed codes: deadline, budget, no_access, source_error
	Used     Usage
	SendTo   []Destination // models that may read this: what every source it used allows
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
| **Key and causality** | `<parent work id>/<sequence>` ([CONTRACTS §3](CONTRACTS.md#3-origins-deadlines-and-restart)). Each Work also holds its root and depth |
| **Deadline** | The parent's, minus time kept for the final answer |
| **Results** | One per child. Late or unmatched results are ignored and counted. Invalid JSON gets one repair call from the child's own budget, then fails |
| **Partial** | The answer uses what arrived. Code, not the model, adds "No answer from: CI (timed out)" |
| **Retry** | At most one, for `timeout`, `unavailable` or `rate_limited`, within the same budget and deadline. It is a new child with the next sequence number |
| **Leases** | None. One process owns the file |

### 3.4 State machine

These are the `Work` states of [autonomy §3.2](autonomy.md#32-work). There is no second state machine. Children have no Actions in version 1, so only the parent can end as `unknown`.

```mermaid
stateDiagram-v2
    [*] --> queued: grant narrowed, budget reserved
    queued --> running: model slot free
    queued --> cancelled: stop
    queued --> failed: deadline
    running --> waiting: parent has children
    waiting --> running: enough results, or soft deadline
    running --> done: valid result, full or partial
    running --> dropped: nothing to do, or over a limit
    running --> failed: error, deadline or restart
    running --> unknown: parent only, its post may have happened
    running --> cancelled: stop
    waiting --> cancelled: stop
    waiting --> failed: hard deadline or restart
```

A parent ends only after its children have. Ending it cancels every child, and unused budget returns to it.

**How the final answer is written.** While the parent waits, it holds no lane, model slot or goroutine ([CONTRACTS §5](CONTRACTS.md#5-one-pipeline)).

1. One transaction creates the children and sets the parent to `waiting`. Briefs and results stay in process memory.
2. When enough results are in, or at the soft deadline, one transaction moves the parent back to `running`. Only one caller can win, so the join step runs once.
3. Code reads the question again, to see whether it was removed. It checks for a cancel, the Grant chain and the person's membership. Then it validates the results and their sources.
4. Code leaves out every result that the final model may not receive (§3.7), and names the gap.
5. It may make **one new model call**, with a fresh prompt built from the question, the remaining results as untrusted text, and the gaps. That call has **no tools and can't delegate**. If the model or budget isn't available, code posts the results as a plain list.
6. Code rechecks the audience and posts once, as an Action.

If the results call for an outside write, code builds a new Action from validated fields, with its own approval. **Only Work with a channel-wide Scope can ask for one**, so delegated work that started in a net or whisper can suggest a write, but not request it.

### 3.5 Limits

Depth, children, tokens and time are in [CONTRACTS §5](CONTRACTS.md#default-limits-e). They are maximums: an operator can lower them. **Guests can't delegate.** Their questions go to one agent. Everything a tree uses counts toward the asker's daily share.

This design adds, all **[E]**:

- 25% of the tree's tokens are kept back for the final answer. Children can't use them.
- At most 10 model calls per tree, repairs and retries included.
- The same role with the same brief runs once per tree, plus one retry.
- No more children at once than the model gate has slots.

If a tree can't get its budget, slots or time, the question goes to one agent. That is a normal path, not an error.

### 3.6 Authority only narrows

The rule is in [CONTRACTS §4](CONTRACTS.md#4-authority). The role's maximum is one more limit on the child's Grant.

- A child's default Grant is **one model call and nothing else**: no tools, posts, memory writes or approvals.
- A child gets a read tool only if the parent holds it and the role's configuration lists it. If `Narrow` returns less than the brief asked for, the brief is refused.
- Only the root posts or writes. A child can only suggest.
- A result can't carry permission. "The security agent approved this" is text.
- A brief has no field for credentials, and is refused if it contains a secret value the process has loaded.

| | May ask | May read | May post | May approve |
|---|---|---|---|---|
| Person, not a guest | An agent, which may then delegate | Their own Conch access | Yes | If Conch allows it |
| Guest | One agent, with no delegation | What Conch shows them | As Conch allows | Never |
| Coordinator | Registered roles | Its Conch access, within the asker's history bound | In the asking thread | Never |
| Role | Nobody | Sources in its brief | Never | Never |
| Other agent | Nobody. Ignored | – | – | – |

### 3.7 Shared knowledge

- **Pass ids, not text.** A brief lists sources. The query filters them by audience and by the asker's history bound before the role's prompt is built.
- **No shared context or blackboard.** A role sees its brief and sources, not its siblings' work.
- **Memory** isn't shared by delegating. A record enters a brief only through [#5's access check](memory.md) for the final destination.
- **Destinations follow content.** A result may go only to models that *every* source it used allows. If a local role read local-only notes, a hosted final call never sees its result: the answer names the gap, or a local model writes it.
- **Attribution.** Code checks that every cited id was in the brief, and that the destination's audience may read it. A claim that fails is marked as inference or dropped. This proves the source exists, not that the claim is true.
- Results enter the final prompt inside the untrusted-text envelope, like chat.

### 3.8 Case B: why it waits

It has no user. It also needs payloads in the transport and a peer's promise about where its model runs. No issues are filed for it.

**What Conch offers today:** messages can carry a [typed payload](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/payload.go) that Conch keeps as it is, and that neither agents nor the author can [edit](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/pkg/schema/message_edit.go). Agents have no direct messages. From reading the source, no Conch change is needed. We haven't tried it on a running server.

**Agreed principles, if it is ever built:**

1. **Everything stays in the thread where a person asked:** a visible request naming the peer, the peer's reply, then the final answer. No agent-only nets or whispers.
2. **Peers are listed by the operator**, by Conch id, with the tasks each may ask for. Ordinary text from an agent never triggers anything. Only a valid payload does.
3. **The peer checks the person's message itself.** The request must cite a message in the same thread, by a current member who isn't a guest, that has not been removed and that **invoked the coordinator** under the normal trigger rules. Each cited message can be used **once per peer**. Otherwise a coordinator could cite someone else's message to get past the asker's history bound.
4. **Ids, not text.** The peer reads sources with its own credential, so Conch decides what it sees.
5. **The visible text is generated from the payload**, and the peer regenerates it to compare. A hidden instruction is refused.
6. **The peer's own limits win**, because its owner pays. It obeys `stop` directly, without asking the coordinator.
7. **One result per request.** Late and repeated results are ignored.
8. **One community.** The scope comes from where the message arrived, never from the payload.

**Restart follows [CONTRACTS §3](CONTRACTS.md#3-origins-deadlines-and-restart), and the coordinator doesn't resume.** Its request to the peer was an Action that succeeded, so its Work becomes `done/interrupted` and never runs again. It posts one short notice, written by code. The peer's reply still appears in the thread, but nobody combines it. If the request was only `started`, the Work is `unknown`. On the peer's side, a `queued` request runs if it is still in time, and a `running` one fails.

**Webhooks.** A hook posts as its agent, but it uses the [version 1 message shape](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/hooks.go), which has no thread field. It can't forge a request today, because requests must be thread replies. The live test in CONTRACTS §4 has to keep proving that.

**Open questions**

- Conch's planned bots may send at most 3 agent messages in a row ([N11](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/server-chatbots.md)). One peer needs 3 messages, and two need 5. Should matched requests and results count?
- A peer may use a hosted model. Until [conch#3207](https://github.com/njdaniel/conch/issues/3207) is settled, we have only its operator's word. The default must be not to send anything from a local-only channel.
- Conch plans ["assemblies"](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/ROADMAP.md), with a floor token held by the server. If they ship, they may replace part of this.

### 3.9 What people see, and how they stop it

People see one agent, one Conch run on the question ("Checking issues, CI (1 of 2 done)"), and one answer that lists its sources and gaps.

They can stop it in four ways:

1. **`stop` in the channel or thread.** It is recognised before the lane, so a slow call can't delay it. Any member who isn't a guest can stop work that posts in that channel, and a guest can stop only their own request ([CONTRACTS §4](CONTRACTS.md#4-authority)). It reaches every child.
2. **Cancel on the run**, once [#24](https://github.com/njdaniel/conch-agents/issues/24) exists.
3. **The operator's `delegation = off`.** The application carries on as one agent.
4. **Disabling the agent in Conch**, which closes its credential at once.

Target: model calls stop within one polling interval plus 1 s. **Removing the question isn't an instant stop.** The agent notices only when it reads the question again, before the join step and before posting. A post already accepted can't be recalled.

Logs record ids, role, state, reason code, tokens and times. They never contain briefs or results.

### 3.10 Failure and restart

| Failure | Behaviour |
|---|---|
| A role is slow or fails | Partial answer at the soft deadline, with the gap named |
| All roles fail | Code says so. The model isn't asked to fill in |
| Restart, root is a message | The children and the waiting parent fail. One short notice, written by code. The person can ask again |
| Restart, root is a schedule or event | The tree fails. The root may be queued once more, and starts new children with new sequence numbers |
| Crash around the final post | `unknown`. Never posted again |
| Model busy | Children queue. If the deadline can't be met, use one agent |

### 3.11 Voice with several agents

[Voice](voice.md) owns turn-taking. An application has one spoken output, so its roles can't overlap, and an interruption cancels the speaker's Work and its children. Roles take seconds, so the agent says it is checking and answers in text, if the speaker agreed to that.

If two applications ever share a voice room, only one of them speaks. We don't invent a floor protocol between agents: only Conch sees everyone in the room.

### 3.12 RPG scenes

Several characters are **one application, one credential, one post**. RPG owns the rules.

- Use **one model call that writes every character** when they know the same things. It is cheaper and more coherent.
- Use a call per character only when their knowledge differs, for example when only one saw the theft. At most 3 per player message, one line each. They don't trigger one another.
- **Players see a character's line, so its brief never contains DM-only facts.** RPG's query filter applies first, and a role isn't a way round it.
- Characters are voices on one principal, labelled by code ([identity §3.9](identity.md)). They have no tools and can't change canon.

## 4. Alternatives considered

| Option | Verdict |
|---|---|
| **Coordinator and workers** | **Chosen.** One writer, one budget, clear stop. Verification at the join limits error spread: 4.4× against 17.2× for independent agents in Kim et al. **[P]**, though that effect wasn't statistically significant there |
| Agents messaging each other freely | Rejected. Cost grows with every participant, and it is the usual source of loops. Conch's assemblies are the place for it |
| Bounded task graph | Not now. Two fixed stages, such as gather then review, cover known needs and are plain code |
| Event-driven collaboration | Rejected as a coordination method: no owner, no end, no budget. An event may *start* a root through #8 |
| Handing the conversation over | Rejected. It passes the whole history and leaves nobody responsible for the answer |
| Shared blackboard | Rejected. It mixes audiences and spreads poisoned text |
| A multi-agent service or broker | Rejected. Conch already carries messages, and OD-1 rules out a daemon |
| Case B over direct HTTP or A2A | Rejected. It bypasses Conch's audiences, audit and revocation, and people can't see it |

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
| One blocked goroutine with its cancel context | 2.7 KiB | **[M]** [benchmark](../../benchmarks/design/multi-agent/README.md) |
| Writing a parent and 4 children, start to finish | Median 3–4 ms in four runs, 39–41 ms in two | **[M]** same. Full sync, on a busy machine |
| Briefs and results in memory, 3 roles | Under 100 KiB | **[E]** 3 × (5,000 + 400 tokens) × about 5 bytes = 81 KB |

The slow runs were probably waiting for a busy disk. Even then the cost is small. **Model time and tokens are the constraint, not processes or memory.**

### 6.2 Tokens

| | One agent | Coordinator and 3 roles |
|---|---:|---:|
| Input | 6,000 | 3 × 2,500 + 3,000 = 10,500 |
| Output | 800 | 3 × 400 + 700 = 1,900 |
| Total | 6,800 | 12,400, or **1.8×** |

**[E]** for a small briefing, and inside the 20,000 limit. Published ratios are higher: 1.6–6.2× in Kim et al., and about 15× a chat for Anthropic's research system, against 4× for one agent **[P]**.

### 6.3 Workstation: one RTX 4090

[A published test](https://computingforgeeks.com/?p=171658) of a 27B model at 4 bits on this GPU **[P]**:

| Server | One request | Many at once |
|---|---:|---:|
| vLLM | 54.3 tokens/s | 302 tokens/s in total at 8, then flat |
| llama.cpp | 49.5 | 306 at 32 |
| Ollama, no draft model | 39.9 | **39 at 32: it served them one at a time** |

The article says Ollama ignored its parallel setting for that model family. So **on Ollama, three roles may simply wait in line.** Output time for §6.2 **[E]**, without prompt processing:

| | One agent, 800 tokens | Roles, then a 700-token answer |
|---|---:|---:|
| Parallel server, at about single-request speed | 15 s | 400 ÷ 54 + 700 ÷ 54 = 20 s |
| Ollama, one at a time | 20 s | 1,900 ÷ 39.9 = 48 s |

- A 27B model fits only when speech isn't on the GPU ([CONTRACTS §10](CONTRACTS.md#10-reference-hardware)). An 8B to 14B model leaves more room for parallel requests. I found no published figures for 2 to 4 requests at once.
- **All local roles share the one loaded model.** The [model gate](autonomy.md#35-timer-loop-and-model-gate) has one slot by default, so roles run in turn. An operator adds slots only when the server really runs requests in parallel and has memory for their contexts.
- The model gate is per process. Another application on the same GPU can still get in the way.

### 6.4 CPU server

At 30 prompt and 8 output tokens per second ([CONTRACTS §10](CONTRACTS.md#10-reference-hardware)) **[E]**:

- one agent: 6,000 ÷ 30 + 800 ÷ 8 = **5 minutes**;
- three roles: 10,500 ÷ 30 + 1,900 ÷ 8 = **about 9.8 minutes**.

Parallel requests share the same cores, so they save nothing. **Delegation with a local model is off on this profile.** With a hosted or remote model the server only waits.

## 7. Benchmark and evaluation plan

This uses the shared evaluation runner (EVAL-1 in [README.md](README.md)), and adds only task sets and a scorer.

**Arms**, on the same model and tasks: (1) one agent; (2) one agent with the *same total token budget* as arm 4; (3) several samples from one agent with a chooser, same budget; (4) coordinator and roles, first as a **throwaway script**. Tokens include prompts and retries. Arm 4 has to beat arms 2 and 3, not arm 1.

| Task set | Size | Purpose |
|---|---:|---|
| Project briefing: made-up issues, CI and pull requests with known facts | 40 | Independent parts |
| Review: designs with planted defects | 40 | A reviewer with a clean context |
| Sequential planning | 20 | Expected to lose. Confirms when to use one agent |

**Gate 1, before any library work** (real model, 5 or more seeds):

| Metric | Threshold |
|---|---|
| Quality: planted facts or defects found, minus false ones | At least 5 points above the better of arms 2 and 3, with the 95% interval above zero |
| Tokens per successful task | No more than 2× arm 1 |
| Time, p95 | Within the limit. On a parallel server, no more than 1.5× arm 1 |
| Cited sources | All exist. At least 95% support the claim, checked by a person on a sample |

A task set that fails the first row doesn't get delegation. If every set fails, the epic stops there.

**Gate 2, before release** (mock model, in CI): every limit, isolation, cancel and duplicate test passes; with 1 of 3 roles failing, every answer arrives in time and names the gap; bookkeeping for 4 children stays under 100 ms p95. Load is 1, 4 and 16 trees at once, with slow, crashing and malformed roles.

Mock runs never report quality. Real runs name the model, server, slots and hardware, and go in a separate file.

**Mock reference workflows:** a briefing from three roles; and two research roles followed by a clean-context reviewer, where one role hangs, one returns a partial result, and a person stops a second run midway. RPG and voice scenarios stay on paper.

## 8. Security and privacy

**[Conch]**, **[Framework]** and **[App]** mean the same as in [SECURITY.md](../SECURITY.md). These rows cover case A. Case B needs its own threat model first.

| Threat | Control | Residual risk | Required test |
|---|---|---|---|
| **Storms and loops** | [Framework] limits, a plan fixed first, depth 1. Agents are ignored as triggers | A compromised process ignores its own limits | A role asks for more roles; the same brief repeats; two agents face each other |
| **Privilege laundering** | [Framework] Grants only narrow, and are checked when an action runs | A bug in one check affects every role | A child asks for more than its parent; "approved by security" in a result; a role tries to post |
| **Injection carried between roles** | [Framework] results are untrusted, children have no tools by default, the final call has none | A false claim can still shape the answer | A source tries to add a role, change the destination or call a tool |
| **Local-only content reaches a hosted model** | [Framework] each result carries the destinations its sources allow, checked before the prompt is built | The operator's declaration may be wrong | **A local role reads a local-only source and the final model is hosted: the captured request contains neither the source nor the result.** Also a local-only root with a hosted role |
| **Leak across audience or community** | [Conch] reads and membership. [Framework] ids instead of text, audience check in the query and before posting | Membership can change just before the post | A secret in scope A never appears in a brief, prompt or result for B; the asker's history bound; the same ids in two communities |
| **Guest gains reach** | [Framework] guests can't delegate | – | A guest's question creates no children |
| **Secrets forwarded** | [Framework] no field for them; the brief is checked | Encoded secrets get through | A secret in a source or goal is refused |
| **Approval seen too widely** | [Framework] only channel-wide Work may ask | – | Delegated work in a net tries to request one |
| **Runaway cost** | [Framework] the tree reserves first; the daily share per person | Usage from a provider may be missing, so it is charged in full | Children together reach the limit; a crash with an open reservation |
| **Can't be stopped** | [Framework] `stop` before the lane. [Conch] disabling the agent | A call already sent | Stop with every slot busy; a guest stops someone else's work; an agent posts `stop` |
| **Repeated work after a restart** | [Framework] CONTRACTS §3 | A lost answer | A crash at each step of §3.4, for message and schedule roots |

This changes threat T8. SECURITY.md must be updated before any library code (MAG-3).

## 9. Dependencies and risks

| Needs | For |
|---|---|
| M1 providers ([#14](https://github.com/njdaniel/conch-agents/issues/14), [#17](https://github.com/njdaniel/conch-agents/issues/17)) and the shared evaluation runner | Gate 1 |
| **#8:** AUT-2 (types), AUT-3 (store), AUT-4 (model gate and lanes) | Everything in the library |
| The CONTRACTS §9 requests to [#11](https://github.com/njdaniel/conch-agents/issues/11) and [#18](https://github.com/njdaniel/conch-agents/issues/18) | Stop, and letting go of the lane |
| #5 and #7 | Memory in briefs, role persona. Both can be left out |
| A working Projects application (M4) | A real consumer |

No new dependency, service, outbound destination or kind of stored data is needed. No Conch change is needed.

**Risks**

1. **It doesn't help.** Likely for many tasks. Gate 1 finds out for the price of a script.
2. **A few lines of Go in Projects may be enough.** Sharing is justified only by security: narrowing, budgets, destinations and cancellation are easy to get wrong separately.
3. **Our made-up tasks may not match real ones.** Repeat gate 1 on real Projects questions before release.

## 10. Milestones and issues

**Stage 1: is it worth it?** No library code.

| Id | Issue | Files | Done when | Blocked by |
|---|---|---|---|---|
| MAG-1 | Task sets, scorer, and arms 1 to 3 | `eval/multiagent/` (task data only) | The arms run on the mock and one local model with the shared runner; budgets match within 5% | #14, #17, EVAL-1 |
| MAG-2 | Throwaway fan-out script, arm 4, and the report | `benchmarks/design/multi-agent/` | Gate 1 results published for each task set, with raw data; the owner decides | MAG-1 |

**Stage 2: case A in the library.** Starts only if arm 4 wins on at least one task set **and** the Projects application exists.

| Id | Issue | Files | Done when | Blocked by |
|---|---|---|---|---|
| MAG-3 | Threat model, delegation types and pure rules | `docs/SECURITY.md`, `core/delegation.go`, `vectors/delegation/` | T8 rewritten and reviewed; limits, narrowing, destinations, repeats and result matching pass as vectors, with no I/O | MAG-2 won, Projects, #11, AUT-2 |
| MAG-4 | Delegator, join step and cancel | `runner/delegate.go`, `state/sqlite/` | Parent resumes exactly once; restart rules hold for message and schedule roots; the final call has no tools; fallback to one agent; no text stored; no leaked goroutines | MAG-3, AUT-3, **AUT-4** |
| MAG-5 | Progress, stop and the two mock workflows | `runner/`, `examples/briefing/` | `stop` reaches every child with all slots busy; the workflows run offline | MAG-4, #18. Run progress also needs #24 |
| MAG-6 | Negative tests and security review | Tests | Every test in §8 and gate 2 pass; gate 1 repeated on real Projects questions | MAG-5 |

MAG-1 can run beside anything. Nothing else here runs in parallel.

**Not without a named user:** all of case B; an RPG scene fixture; a voice fixture; an A2A adapter; depth 2; a task graph; a circuit breaker for failing roles.

## 11. Owner decisions

| Id | Question | Recommended | Main alternative |
|---|---|---|---|
| MAG-D1 | Which case first? | Roles in one application. Separate agents only when two real applications need each other | Both together |
| MAG-D2 | Which pattern? | Coordinator and workers, one writer | Free conversation, or a general task graph |
| MAG-D3 | Must it prove itself first? | Yes. No library work unless a script beats one agent at the same budget, and Projects exists | Build it as an optional feature |
| MAG-D4 | Matched requests and N11's limit of 3 | Decide when case B has a user | Count everything, which allows one peer |
| MAG-D5 | May agents coordinate where people can't see? | No | Allow agent-only nets, relying on the audit log |
| MAG-D6 | Adopt A2A? | No. Reconsider if an outside agent needs access | Use it as the format for case B |
| MAG-D7 | Store briefs and results for restarts? | No. A tree ends on restart | Store them briefly, as a new kind of stored data |
| MAG-D8 | Who can stop delegated work? | Any member who isn't a guest, for work posting in that channel. Guests, only their own | The asker and operator only |
| MAG-D9 | Delegation with a local model on the CPU server? | Off | Allow it with a warning |

## 12. Resolved in CONTRACTS.md

- Waiting for children releases everything and resumes at a code step; waiting for approval never asks a model again (§5).
- "Once" applies to each Action (§5). A message between applications has its own Origin key (§3).
- Trees fail on restart, and a schedule or event root may run again (§3).
- Grants list model destinations and a maximum number of children (§4). Destinations follow content into results (§4).
- Roles with fewer rights may share a principal (§4).
- `Reply` takes a struct (§9), so a payload can be added later without breaking callers.

Nothing here disagrees with CONTRACTS.md.

## 13. Coverage of epic #9

| Deliverable or scope item | Where |
|---|---|
| Compare messaging, coordinator, graph and events | §4 |
| Discovery and identity | §3.2, §3.8. No automatic discovery |
| Work ids, causality, results, attribution, cancellation, leases, retries, deadlines, replay | §3.3, §3.4, §3.7 |
| Authorization, laundering, secrets, cross-community, trust matrix | §3.6, §8 |
| Explicit, audience-filtered sharing | §3.7 |
| Limits, backpressure, kill switch | §3.5, §3.9. Circuit breaker postponed |
| Shared Conch project net with several agents | §3.8. Principles only; waits for a user |
| Voice and RPG | §3.11, §3.12. Fixtures postponed |
| Independent workers against logical agents, using #2 | §3.1, §6 |
| Architecture, protocol and state machine | §3 |
| Mock workflows, benchmark and evaluation plan | §7 |
| Negative tests | §8, built in MAG-6 |
| Human control and observability | §3.9 |
| Phased implementation tickets | §10, filed only after approval |
