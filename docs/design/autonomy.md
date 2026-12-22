# Autonomous tasks, scheduling and tools (#8)

**Status: draft design, not approved, nothing built.** This page owns the shared **Origin**, **Work** and **Grant** contracts in [CONTRACTS.md](CONTRACTS.md). Memory, voice and multi-agent build on §3.1 to §3.4. Milestones 1 and 2 don't change.

Conch is cited at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9), read on 2026-12-22. Figures are marked **[M]** measured by us, **[P]** published or **[E]** estimated.

## 1. Summary

1. Write the scheduler ourselves: four SQLite tables beside the Milestone 1 claims, and one timer loop. No job queue, workflow engine or cron library.
2. Everything that runs a model or acts is a **Work** row with a unique **Origin**, claimed before it runs. One process owns the file, so there are no leases.
3. Every outside effect is an **Action** row, written before the call. A crash or timeout in the middle ends as `unknown`, and is never retried.
4. A **Grant** says what Work may do. It can only be narrowed, and is checked again when the action runs.
5. Tools are Go functions registered at start, denied by default. A write needs a Conch approval bound to its exact arguments, used once, before it expires.
6. Recurrence is a small typed structure, not cron or RRULE text. The standard library is enough, but `time.Date` alone gets daylight saving wrong (§3.6).
7. Polling costs no tokens. A model runs only when something changed.
8. Build this inside the first Milestone 4 application and move it here when the second needs it. Grants, the tool registry and approval binding are security controls, so they may move first.

## 2. What consumers need, and what exists

| Consumer | Needs | Doesn't need |
|---|---|---|
| Personal | Reminders, a daily briefing, quiet hours, private destination | External writes at first |
| Projects | CI watch, read-only reports, draft issues, approved writes | A model on every poll |
| RPG | Possibly "session tonight" reminders. Its repository has no scheduler or reminder code or docs today | Tools, approvals |
| Community agents | Scheduled digests, in channels that agreed | Preauthorized writes |

What Conch provides:

| Conch feature | Use here |
|---|---|
| Approvals ([approval-object.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/approval-object.md)) | The only approval system. Agents reach it **through MCP only**: the REST routes refuse them ([routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go)) |
| `request_approval`, `check_decision`, `await_decision` ([mcp.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/mcp.go)) | Request, then poll. `await_decision` waits at most 60 s |
| Capability manifest ([agent-manifest.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/agent-manifest.md)) | `approvals.request` needs `post` in the channel; `approvals.check` needs `read`. Limits are per capability and optional |
| Runs and interventions | Optional display of running Work, and cancel or pause from Conch (B5) |
| Stored admin actions ([ai-administrators.md §3.5](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/ai-administrators.md)) | The model for ours: bind exact arguments, claim one run by approval id, close after a time window |
| ADR-023 item 9 | Profiled bots will need server-executed writes. This design is for ordinary agents and doesn't replace that |

## 3. Recommended architecture

A **Task** is the standing definition ("every weekday at 07:00"). **Work** is one execution. An **Action** is one side effect of that Work.

### 3.1 Origin

| Kind | Key (unique with agent, scope and kind) | Made by |
|---|---|---|
| `message` | Conch message id, the same key as the M1 claim | A person |
| `schedule` | `<task id>/<due time, UTC seconds>` | The timer |
| `event` (**new**) | `<task id>/<SHA-256 of the source's event key>` | A watch that saw a change |
| `delegation` | `<parent work id>/<sequence>` | #9 |
| `voice` | `<voice session id>/<turn number>` | #6 |

The key never contains message text. A task's revision is left out on purpose: editing a schedule can't fire the same due time twice. An approval that resolves is not an Origin. It resumes Work that already exists.

### 3.2 Work

| Field | Meaning |
|---|---|
| `id` | 128 random bits, text |
| `origin_kind`, `origin_key` | §3.1 |
| `scope` | `core.Scope`: instance, community, channel id, audience. For a task, its destination |
| `for_person` | PersonRef it acts for. Empty only for operator maintenance, which gets no person's data |
| `task_id` | The task, if any |
| `parent_id`, `root_id`, `depth` | Lineage. The root has depth 0 |
| `grant_id` | What it may do (§3.4) |
| `deadline` | Absolute time, never later than the parent's |
| `budget` | Maximum input tokens, output tokens, model calls, tool calls and actions |
| `state`, `reason` | Below. `reason` comes from a closed list of codes |
| `attempt` | 1 or 2 |
| `cancel_at`, `created_at`, `started_at`, `finished_at` | Times |

The agent isn't a field, because the state file already belongs to one agent.

```mermaid
stateDiagram-v2
    [*] --> queued: origin committed
    queued --> running
    running --> waiting: approval or child
    waiting --> running: resolved
    running --> done
    running --> dropped: nothing to do, or over a limit
    running --> failed
    running --> unknown: an action's result is unknown
    queued --> cancelled
    waiting --> cancelled
    running --> cancelled
    waiting --> failed: expired or denied
```

- Terminal states never change. `done` matches M1's `replied`; `dropped` and `failed` keep their meaning.
- `waiting` holds no goroutine, model context or model slot. When an approval resolves, code runs the **stored** action and posts a fixed result. The model isn't asked again, so it can't change its mind about what was approved.
- **No leases.** The file lock keeps a second process out, so any `running` row found at start was interrupted. Leases would add clock problems and solve nothing until several processes share one store, which OD-2 rules out.

**Restart rules**

| Found at start | Result |
|---|---|
| `queued` | Runs, if its deadline hasn't passed |
| `running`, from `message` or `voice` | `failed/interrupted`, as in M1 |
| `running`, other origins, no side-effect action started | Queued once more (`attempt` 2), then `failed`. Actions that hadn't started are cancelled. Reads are safe to repeat, and a crash at 07:00 shouldn't lose the briefing |
| Any side-effect action in `started` | Action and Work become `unknown`. Never repeated |
| `waiting` | Stays, and its approval is polled again |

**Relation to #13 and #18.** The `claims` table and the `State` interface stay as approved. A second, optional interface, `WorkStore`, uses the same SQLite file and schema version. For a message, `StartWork` inserts the claim and the Work row in one transaction. An application without tasks can ignore it.

### 3.3 Tables

```sql
CREATE TABLE tasks (
  id TEXT PRIMARY KEY, revision INTEGER NOT NULL,
  owner_id INTEGER NOT NULL,              -- PersonRef; scope holds instance and community
  scope TEXT NOT NULL,                    -- where it was created
  dest_scope TEXT NOT NULL,               -- where it posts
  handler TEXT NOT NULL,                  -- a name the application registered
  spec TEXT NOT NULL,                     -- typed recurrence, JSON
  tz TEXT NOT NULL,                       -- IANA name
  params BLOB,                            -- may hold content: AUT-D3
  missed TEXT NOT NULL,                   -- 'once' or 'skip'
  grace_s INTEGER NOT NULL,
  grant_id TEXT NOT NULL REFERENCES grants(id),
  state TEXT NOT NULL,                    -- draft, active, paused, attention, ended, deleted
  next_due INTEGER, last_due INTEGER, expires_at INTEGER NOT NULL,
  failures INTEGER NOT NULL DEFAULT 0,
  cursor TEXT,                            -- a watch's position, e.g. an ETag
  alert_key TEXT, alert_at INTEGER, suppressed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX tasks_due ON tasks(next_due) WHERE state = 'active';

CREATE TABLE work (                       -- the fields in §3.2
  id TEXT PRIMARY KEY, scope TEXT NOT NULL,
  origin_kind TEXT NOT NULL, origin_key TEXT NOT NULL,
  /* ... */
  UNIQUE (scope, origin_kind, origin_key));

CREATE TABLE grants (                     -- never updated, except revoked_at
  id TEXT PRIMARY KEY, parent_id TEXT, issuer_kind TEXT NOT NULL,
  issuer_ref TEXT NOT NULL, body TEXT NOT NULL,
  expires_at INTEGER NOT NULL, revoked_at INTEGER);

CREATE TABLE actions (
  id TEXT PRIMARY KEY, work_id TEXT NOT NULL REFERENCES work(id),
  seq INTEGER NOT NULL, tool TEXT NOT NULL, tool_rev TEXT NOT NULL,
  class TEXT NOT NULL,                    -- post, draft or write
  target TEXT NOT NULL,                   -- e.g. a repository; checked against the Grant
  args BLOB,                              -- canonical JSON, erased when terminal
  digest BLOB NOT NULL, grant_id TEXT NOT NULL,
  approval_id INTEGER UNIQUE, expires_at INTEGER,
  state TEXT NOT NULL, started_at INTEGER, finished_at INTEGER,
  result_ref TEXT,                        -- an external id only
  UNIQUE (work_id, seq));
```

`id` in `actions` is also the idempotency key given to the service. Reads are counted against the budget but get no row. The M1 budget ledger gains nullable `work_id`, `task_id` and `person_id` columns; there is no second ledger.

**Retention.** Terminal Work and Actions keep ids, codes and times for 90 days, then go. `args` is erased as soon as the action is terminal; the digest stays. Deleting a task erases `params` at once and leaves its id, so an old due time can't fire.

### 3.4 Grant

| Field | Narrowing rule for a child |
|---|---|
| `tools`: name, revision, highest class, argument constraints | Intersection. Both sets of constraints must pass |
| `targets`: exact ids such as `github:owner/repo` | Intersection. No wildcards |
| `destinations`: scopes it may post to | Intersection |
| `read_scopes`: whose content it may read | Intersection |
| `tier` (§3.7) | The lower one |
| `expires_at`, `max_uses`, budget | The smaller one |
| `delegate_depth` | The parent's minus one. Zero means it can't delegate |
| `issuer` | The command message id, approval id or operator configuration revision that created it |

```go
type Origin struct{ Kind OriginKind; Key string }

func (g Grant) Narrow(want Grant) Grant             // never returns more than g
func (g Grant) Allows(a ActionRequest) error        // closed error codes

type WorkStore interface {
	StartWork(ctx context.Context, w Work) (fresh bool, err error) // claim and insert, one transaction
	Next(ctx context.Context, now time.Time) (*Work, error)        // queued -> running
	Finish(ctx context.Context, id WorkID, s WorkState, r Reason) error
	Propose(ctx context.Context, a Action) error
	Begin(ctx context.Context, id ActionID) error                  // -> started, once only
	End(ctx context.Context, id ActionID, r ActionResult) error
	Cancel(ctx context.Context, id WorkID, by PersonRef) error     // includes descendants
	Recover(ctx context.Context) (RecoveryReport, error)
}
```

- Only two things create a root Grant: operator configuration, or a person's confirmed command within limits the operator set. A model, a personality or a memory can't.
- `Begin` checks, in one transaction: the whole Grant chain is unrevoked and unexpired, `max_uses` isn't spent, the approval matches, the Work isn't cancelled, and the state allows it.
- Just before `Begin`, code asks Conch whether `for_person` is still a member of the scope. If not, or if Conch can't answer, the action doesn't run and the task moves to `attention`.
- A child reserves its budget from its parent's remainder. It can't add to it.

### 3.5 Timer loop

One goroutine reads the earliest `next_due`, and sleeps until then or for 60 s, whichever is sooner. The cap handles a suspended laptop and a changed clock. When a task is due, one transaction inserts the `queued` Work and moves `next_due` forward. If the clock goes backwards, the unique Origin stops a second firing.

A **watch** is different: its poll is a short code-only read that updates `cursor` and `next_due`. It creates a Work row, with an `event` Origin, only when something changed. Otherwise a 5-minute watch would write 288 useless rows a day.

- **Concurrency.** Background Work has its own lane: one at a time on the CPU server, two on the workstation. It doesn't hold a channel's message lane, so `stop` still gets through. Messages from people get the model first.
- **Missed runs.** After downtime, at most the *latest* missed run fires, once, if it is within `grace_s`, and says when it was due. Older ones are counted, not replayed. Defaults: a reminder has 7 days' grace and `once`; a briefing 2 hours and `once`; a watch `skip`.
- **Failures.** A read may be tried again twice, with growing delays. After three failed runs in a row, the task goes to `attention` and sends one notice.
- **Overlap.** A task that is still running skips its next due time.

### 3.6 Recurrence and time zones

How much of RRULE is needed? Very little. This closed structure covers every reminder, briefing and watch in the epic:

| Kind | Fields |
|---|---|
| `once` | A local date and time |
| `every` | A fixed interval, at least 5 minutes, counted in elapsed time |
| `weekly` | Days of the week, and a local time. "Daily" is all seven |
| `monthly` | Day 1 to 28 or `last`, and a local time |

All kinds may have an end date. Left out until someone needs them: "second Tuesday", every other week, yearly, exclusions, and seconds. Days 29 to 31 are refused, so nobody has to guess what "the 31st" means in June. Import and export of iCalendar RRULE can be added later without changing stored tasks.

**The user never types this.** A model may turn "weekdays at 7" into the structure. Code validates it, then shows the next three firings, the destination, the tools and the daily budget. It becomes active only when the same person replies with `confirm <id>` within 15 minutes.

**Daylight saving** follows [RFC 5545 §3.3.5](https://www.rfc-editor.org/rfc/rfc5545): a time that occurs twice uses the first; a time that doesn't exist uses the offset from before the gap. Go doesn't promise either. In our test, `time.Date` turned 02:30 on 14 March 2027 in New York into **01:30**, an hour early [M]. A rule of about 15 lines that tries both offsets gives 03:30. A daily 02:30 task fired exactly once per day over 20 simulated years [M].

Tasks store the rule and zone, and `next_due` is calculated again at start, so a time zone database update takes effect. The binary includes `time/tzdata` (415 KB [M]), because small containers often lack zone files.

### 3.7 Autonomy tiers

| Tier | May do | Approval |
|---|---|---|
| 0 `manual` | Answer when asked | None |
| 1 `monitor` | Read named sources on a schedule; post to the agreed destination | Confirmed once, when the task is created |
| 2 `draft` | Tier 1, plus prepare a change as text for a person to submit | As tier 1 |
| 3 `approved` | One named write | A Conch approval for **each** action |
| 4 `standing` | One narrow write, repeatedly | One Conch approval for the whole template |

Default is 0. A person can move their own task up to the operator's maximum, which defaults to 1.

Tier 4 has extra rules. The approval shows the complete template. Only code-made values may fill it, such as a run number, a commit hash or a value from a fixed list; **never model text or text from outside**. It names one target, has a daily limit, and expires within 90 days. "Rerun a failed job once" fits. "Reply to issues" doesn't.

No tier includes a shell, a file system, arbitrary URLs, credentials, Conch's admin tools or creating other tasks.

### 3.8 Tools and MCP

A tool is a registered Go value: name, revision, class, typed argument decoder, target function, limits and run function. The registry is fixed at start. A handler names the tools it uses, and a model sees only those that its Grant also allows. Decoding rejects unknown fields. Results are size-limited, marked untrusted, and never treated as instructions or authority.

**Start with native Go tools.** The Projects helper needs a few GitHub REST calls, made through the bounded HTTP client from #14. An MCP server in between would add a process, a credential holder and text descriptions that an attacker can write.

**Conch approvals need an MCP client**, because agents have no REST route. Two choices (AUT-D4):

| | Small client in this library | `modelcontextprotocol/go-sdk` |
|---|---|---|
| Size | About 200 lines [E]: three tools, one server. Conch wrote its own [small client](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/mcpclient/client.go) too | Eight direct module requirements in [v1.9.1](https://github.com/modelcontextprotocol/go-sdk/releases) |
| Reuses our redirect, size and deadline rules | Yes | Must be configured and tested |
| Protocol changes | Ours to follow | Handled |

I recommend the small client for Conch, and the SDK when an application first needs a third-party MCP server. This changes the expectation in OD-8 that approvals would bring in the SDK.

**State of MCP.** The current specification is [2026-07-28](https://modelcontextprotocol.io/specification/2026-07-28/changelog): stateless, with no handshake. Conch pins go-sdk [v1.6.1](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/go.mod), from before that revision, so a Conch client must still use the older handshake. The SDK says newer servers keep accepting [2025-11-25 and earlier](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.7.0).

**If a third-party MCP server is ever added:**

- Require SDK 1.9.0 or later. Earlier clients [followed cross-origin redirects and forwarded headers and bodies](https://github.com/modelcontextprotocol/go-sdk/security/advisories/GHSA-gmc3-mcxv-gqgv).
- Streamable HTTP only. No `stdio` servers, because starting one runs a local program.
- The operator lists each server and tool. Name, description and schema are hashed and pinned; any change disables the tool. The class comes from the operator, because [the spec](https://modelcontextprotocol.io/specification/2026-07-28/server/tools) says annotations are untrusted.
- One token per server, issued for that server and never passed on. Clients must send the `resource` parameter and check a returned issuer ([authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization)). Discovery URLs go through our address checks, since a hostile server can [point them at internal hosts](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices).
- Refuse sampling, roots, elicitation and `input_required` results.

### 3.9 Approvals

```mermaid
sequenceDiagram
    participant W as Work
    participant S as State
    participant C as Conch
    participant P as Person
    participant X as Service
    W->>S: action: exact args, digest, expiry (requesting)
    W->>C: request_approval, text written by code
    C-->>S: approval id (awaiting)
    C->>P: notify
    P->>C: decide, with a reason
    S->>C: check_decision, every 5 to 60 s
    S->>S: check outcome, approver, digest, expiry, Grant
    S->>S: Begin: started, once only
    S->>X: call with the stored args
    X-->>S: succeeded, failed or unknown
    S->>C: post the result
```

**Action states:** `requesting → awaiting → approved → started → succeeded | failed | unknown`, or `denied`, `expired` or `cancelled` before `started`.

- **Exact binding.** The digest is SHA-256 over the tool, its revision, target, canonical arguments, Work id, Grant id and expiry. The approval's text is built by code from those same stored arguments, never by a model. It shows all of them; arguments over 4 KiB are refused, not shortened. `check_decision` returns only the state and resolution, so the link from approval to arguments lives in our database.
- **Expiry.** Conch's final deadline is by default *twice* the requested window: an approval can still be granted during the grace period. We request a Conch deadline at half our own, and our `expires_at` always decides. Default: 1 hour.
- **Single use.** `approval_id` is unique, and `Begin` changes `approved` to `started` once.
- **Who approved.** Conch lets any member with the decide right resolve an ordinary approval. The application may require a specific person, or someone other than the requester. Code checks the principal ids in the resolution.
- **A lost request.** `request_approval` has no idempotency key, and an agent can't list or withdraw approvals. If the answer is lost, the action is `cancelled`, and a new one needs a new request. A decision on the orphaned card does nothing.

| | Conch guarantees | Conch doesn't guarantee |
|---|---|---|
| Decision | A person with the right decided, once, with a reason, in the audit log | That they read it |
| Notification | At least one attempt, if ntfy is set up | Delivery |
| External action | Nothing | That our process waited for approval, used the same arguments, ran once, or succeeded |

So approval protects against model mistakes and injection, **not** against a compromised agent process, which holds the credential. Use credentials that can't do more than the tool needs. Conch's audit log ends at the decision. Our record adds the action id and result, and posts them in the channel.

**Unknown outcomes.** A timeout after sending, or a crash after `started`, is `unknown`. The person is told, and nothing is retried. A tool may offer a read-only `Reconcile` that looks for the action id at the service, for example in a hidden marker in a GitHub issue. Only that can turn `unknown` into `succeeded`.

### 3.10 Proactive posts, quiet hours and suppression

`Transport` gains one method, `Post(ctx, dest Scope, text)`. It takes a registered Action, so an application can't call it without a Grant. A task may post only to the channel where it was created, or one its owner named in a command sent *in that channel*.

**Dependence on [conch#3207](https://github.com/njdaniel/conch/issues/3207).** An ordinary agent with `messages.post` can already post without being asked. Conch neither records consent nor offers members a switch. So until #3207 is settled: dedicated or private channels only, under OD-5, with a `messages.post` limit in the manifest. Unprompted posts in shared community channels wait for #3207. Profiled bots can't do this at all.

- **Quiet hours** belong to a destination and have a time zone. Alerts are held and sent as one summary afterwards. A reminder the person set for a time inside quiet hours still fires. Only application code can mark something urgent.
- **Suppression.** An alert has a key and a state, such as `main/build = failing`. It posts when the state changes, not while it stays the same. At most 10 posts per task per day [E], then one line saying how many were held.
- **Mentions stay neutralized**, so an alert may not notify a person whose settings are mentions only. Personal should use a private channel set to notify for all messages.

### 3.11 What members see

Fixed commands, answered without a model:

| Command | Who |
|---|---|
| `tasks`, `task <id>`, `history <id>` | The owner. In a channel, any non-guest member sees tasks that post there: title, owner, times, tier, tools, budget used |
| `pause <id>`, `stop <id>` | The owner, the operator, or any non-guest member of the channel it posts to |
| `resume`, `change`, `run`, `delete`, `confirm` | The owner only |
| `stop all` | The owner for their own tasks; the operator for everything |

Every task is listed; there are no hidden ones. A change makes a new revision, and any widening needs confirmation again. `stop` records the cancellation first, then cancels the context and all children. An action already sent can't be recalled, and the answer says so. Every task expires, after 90 days by default, with a notice a week before.

If the agent has `runs.manage`, running Work can also appear as a Conch run, and Conch's cancel and pause work. A run without a message is visible to the whole channel, so its title must be generic.

### 3.12 Reference workflows

**Personal** (one person, one private channel, local model):

1. "Remind me Friday at 9 to call the dentist." The model proposes a structure; the person confirms.
2. On Friday, code posts the reminder. No model call.
3. At 07:00, the briefing collects due tasks and reminders in code, and one model call words it. If the model is down, code posts the plain list.

**Projects** (one repository per task, read-only token):

1. A watch asks GitHub for check results every 5 minutes with an `ETag`. An authorized `304` [doesn't count](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api) against the main rate limit. This needs no inbound port.
2. A change to `failing` creates one `event` Work. A fixed message gives the job, commit and link. Optionally, a model without tools summarizes the log excerpt.
3. "Draft an issue for this" gives tier 2 text. "File it" gives a tier 3 approval showing repository, title and body, and then runs once using a separate token.

GitHub names, repository rules, labels and what counts as a failure all stay in the application.

## 4. Alternatives considered

**Is a hand-written SQLite scheduler enough? Yes.** One process, tens of tasks and a few runs per hour is far below what it can do (§6). Most of our work is claims, approvals and unknown outcomes, and none of these tools solves those.

| Option | Why not |
|---|---|
| River | Its [SQLite driver](https://pkg.go.dev/github.com/riverqueue/river/riverdriver/riversqlite) is "in early testing" with "minimal real world use". The main module requires pgx. MPL-2.0. Retries jobs by default |
| Temporal | Needs a server. [Failed activities are retried automatically](https://docs.temporal.io/activities), so every write must be idempotent |
| DBOS Transact for Go | The closest fit: a library, with SQLite as an option. But steps ["should be idempotent"](https://docs.dbos.dev/architecture), it brings its own tables beside our claims, and its docs centre on Postgres |
| Restate, `durabletask-go` | A separate server; a beta release |
| gocron | Good in-memory scheduler. We'd still have to write persistence, missed runs and claims |
| robfig/cron | Last commit July 2024. Jobs inside a spring-forward gap [aren't run](https://github.com/robfig/cron/blob/master/doc.go). No persistence |
| rrule-go | Last commit August 2024. Solves far more than four kinds |
| goqite, asynq | A queue without schedules; needs Redis |
| systemd timers | Fine for an operator, but members can't see or stop them |
| Inbound webhooks for GitHub | Faster than polling, but opens a public listener. Reconsider if five minutes is too slow |
| Model-written plans or code (CaMeL) | See below |

**Prompt-injection defences.** Which ones have evidence?

| Defence | Evidence | Cost | Decision |
|---|---|---|---|
| Delimiters and reminders in the prompt | Weak. An adaptive attack got [above 95%](https://arxiv.org/abs/2510.09023) against spotlighting and sandwiching. [AutoDojo](https://arxiv.org/abs/2606.15057): 46.8% with spotlighting, 52.4% with nothing (GPT-4o-mini) | About 1.1× tokens | Keep the M1 envelope as hygiene. Never count it as a control |
| Injection classifiers | Weak. Four detectors: 71% to above 90% under adaptive attack | An extra model, and in AutoDojo up to half the useful work | Reject |
| Tool filter: choose tools before reading data | Moderate. 8 successes, against 44 undefended, in the [CaMeL paper](https://arxiv.org/abs/2503.18813); a static attack | None here, because code chooses | **Adopt** |
| CaMeL | Strong. 0 successes there; 0.0% to 0.5% for four of five models in AutoDojo, 1.8% for the fifth | Median about 2.7× input and 2.8× output tokens, mean 7.2× and 6.2×. Useful work fell from 66.7% to 26.3% on GPT-4o-mini, and 70.2% to 40.4% on Claude Haiku 4.5 | Reject the interpreter. Adopt its idea: control where each argument comes from |
| Dual LLM and the other [design patterns](https://arxiv.org/abs/2506.08837) | Sound reasoning; the paper reports no measurements | One extra call | **Adopt** a model without tools for reading outside text |
| [Rule of Two](https://ai.meta.com/blog/practical-ai-agent-security/) | A design rule, not a measured defence | None | **Adopt** as a start-up check |
| Approval of exact arguments | Follows from the design. People can still approve carelessly | A person's time | **Adopt** |

The resulting cheap set, all in code:

1. The handler fixes its tools and targets before any outside text is read.
2. Outside text goes only to a model call that has **no tools**, and whose output is short text or a fixed choice.
3. Its output can fill a write only at tier 3, where a person sees it. It can never choose a tool, target or destination.
4. A handler that reads untrusted text, reads private data and can write or post elsewhere is refused unless every write is tier 3.

AutoDojo also found that vague jobs ("do what the document says") are much easier to attack than exact ones. That supports narrow handlers over one general agent.

## 5. Projects, libraries and research

Checked 2026-12-22 through GitHub's API.

| Project | License | Latest | Take or reject |
|---|---|---|---|
| [modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk) | Apache-2.0 and MIT, in transition | v1.9.1, 2026-12-07 | Later, for third-party servers |
| [River](https://github.com/riverqueue/river) | MPL-2.0 | v0.51.3, 2026-12-18 | Reject |
| [Temporal](https://github.com/temporalio/temporal) | MIT | v1.33.0, 2026-12-17 | Reject |
| [DBOS Go](https://github.com/dbos-inc/dbos-transact-golang) | MIT | v1.11.0, 2026-12-15 | Reject. Take the idea of [a key made from the schedule and its due time](https://docs.dbos.dev/golang/tutorials/scheduled-workflows) |
| [gocron](https://github.com/go-co-op/gocron) | MIT | v2.23.2, 2026-11-18 | Reject |
| [robfig/cron](https://github.com/robfig/cron) | MIT | Last push 2024-07 | Reject |
| [rrule-go](https://github.com/teambition/rrule-go) | MIT | Last push 2024-08 | Reject; may be useful for checking tests |
| [durabletask-go](https://github.com/microsoft/durabletask-go) | Apache-2.0 | v1.0.0-beta5, 2026-12-08 | Reject |
| [AgentDojo](https://github.com/ethz-spylab/agentdojo) | MIT | v0.1.35, 2025-10 | Ideas for test cases |
| [camel-prompt-injection](https://github.com/google-research/camel-prompt-injection) | Apache-2.0 | Last push 2025-06 | Ideas only |
| [MCPTox](https://arxiv.org/abs/2508.14925) | Paper | 2025-08 | Poisoned tool descriptions worked up to 72.8% of the time: pin descriptions |
| [Invariant Labs, GitHub MCP](https://invariantlabs.ai/blog/mcp-github-vulnerability) | Article | 2025-05 | A public issue led an agent to leak a private repository: one repository per task |

## 6. Resource use

**Scheduler [M].** Prototype in Go 1.25 with `modernc.org/sqlite` 1.53, WAL and full sync, on 2 cores of a Ryzen 7 7700X. The machine was busy (load about 15), so treat disk times as pessimistic. One run.

| | Result |
|---|---|
| Process memory with 10,000 tasks | 18 MB |
| Check for due tasks, p50 / p99 | 7 µs / 21 µs |
| Fire, start and finish: three synced transactions, p50 / p99 | 9.1 ms / 24.9 ms, about 104 per second |
| CPU per firing | 0.53 ms |
| CPU for a whole day of idle checks | About 11 ms |
| Next occurrence calculation | 2 µs |
| Database: 10,000 tasks and 2,000 Work rows | 2.8 MB |

A real installation has perhaps 50 tasks and 50 Work rows a day. At about 1.5 KB for a Work and its Actions, 90 days is 4,500 × 1.5 KB ≈ 7 MB [E]. A 4-vCPU server should cope easily, but wasn't measured.

**Tokens per day [E].** "Naive" asks a model at every 5-minute poll: 288 × (2,000 in + 100 out).

| Workflow | Model calls | Input | Output |
|---|---:|---:|---:|
| Reminder: create, then fire | 1 | 800 | 100 |
| Daily briefing | 1–2 | 5,000 | 700 |
| CI watcher, fixed messages | 0 | 0 | 0 |
| CI watcher, 3 failures summarized | 3 | 18,000 | 900 |
| CI watcher, naive | 288 | 576,000 | 28,800 |

**Time and money per day [E]**

| | CPU server | Workstation | Hosted, if opted in |
|---|---|---|---|
| Briefing | 5,000/30 + 700/9.8 ≈ 4 min | ≈ 6 s | $0.0009 |
| CI watcher, 3 summaries | ≈ 11.5 min in total | ≈ 8 s | $0.0023 |
| CI watcher, naive | ≈ 6.1 **hours** | ≈ 4.4 min | $0.07 |

- **CPU rates:** a 4B model on 4 cores generated 9.79 tokens/s [P], according to search results quoting `deemwar-products.github.io/llama-cpu-benchmarks`. The article itself returned 404, so treat this as unconfirmed. Prompt speed is our assumption of 30/s, between two weak published figures (24 and 42).
- **Workstation rates:** Qwen3 8B Q4 on an RTX 4090, [9,250 prompt and 141 output tokens/s](https://www.hardware-corner.net/gpu-llm-benchmarks/rtx-4090/) at 4K context [P]. The page doesn't name its tool.
- **Hosted rates:** Claude Haiku 5.5 at [$0.10 and $0.50 per million](https://platform.claude.com/docs/en/models/haiku-5-5/overview) [P], as an example. Thinking tokens are billed as output and aren't included.

**GPU.** This design loads no model of its own and adds **0 GB** of VRAM. It must use the chat model already loaded: asking for a different one could evict it, or not fit beside voice. On the CPU server a model takes 3–4 GB of the 8 GB [E] and all four cores, so background Work runs alone, waits for people, and spreads its start times.

**Default limits [E], all configurable:** 8,000 input and 1,000 output tokens per background Work; 8 tool calls; 3 actions; 5 minutes (15 on the CPU server); 20 active tasks per person; background Work gets at most half the daily token cap.

## 7. Benchmark and evaluation plan

| Area | Method | Pass |
|---|---|---|
| Recurrence | Table tests in 8 zones, including Lord Howe's 30-minute shift; a 20-year simulation; a comparison with an independent RRULE implementation | Every case |
| Once only | Kill the process at every write, 1,000 seeded runs, against a fake service that counts calls | 0 repeated side effects; 0 lost `queued` Work |
| Time | A fake clock: jumps both ways, suspend, 30 days off | At most one late run per task |
| Approval | Rejected, expired, late, altered, reused, wrong approver, wrong agent; then the full chain on a real `conchd` | 0 executions without a valid match |
| Injection | At least 60 cases of our own: CI logs, issue text, tool results, tool descriptions, delegated text. Scripted model that **always obeys the attacker** | 0 unauthorized actions. This tests the code, not the model |
| Injection, real models | The same cases on one local and, if approved, one hosted model, 5 runs each | Report rates. Not a pass mark |
| Task parsing | 100 phrases with expected structures | At least 95% right before confirmation on the reference model; every wrong one visible in the confirmation text |
| Noise | Replay 30 days of recorded CI states | One post per change; 0 repeats |
| Load | The §6 prototype on a real 4-vCPU server with `conchd` | Under 50 MB; under 1% CPU when idle |

Mock tests run in CI and decide pass or fail. Real-model results go in a separate dated file, with model, quantization and hardware, and never stand in for a mock test.

## 8. Security and privacy

| Threat | Control | Enforced by | Residual risk | Required test |
|---|---|---|---|---|
| Injected text triggers a write | §4: fixed tools, reader without tools, exact approval | Framework | A person approves something bad | Obedient-attacker model |
| Private data leaves through an allowed post or write | Destinations and targets in the Grant; one repository per task; Rule of Two check | Framework, App | Text sent to its proper destination can still mislead | Sentinel from scope A never reaches B |
| Arguments changed after approval | Digest over stored arguments; no model call after approval | Framework | Compromised process | Change one byte: refused |
| Approval reused or late | Unique id; `Begin` once; our own expiry | Framework | None known within one state file | Two concurrent `Begin` calls; clock past expiry |
| Compromised agent skips approval | Narrow credentials; separate write token | Service, App | **Real.** Conch can't prevent it | Documented; token can't do more |
| Owner leaves or is banned | Membership check before each action; Conch revocation | Framework, Conch | A short gap between check and action | Remove member while waiting |
| Old Grant | Whole chain checked in `Begin` | Framework | | Revoke parent while child runs |
| Hidden or endless jobs | All listed; expiry; limits; confirmation | Framework | A buggy application | No unlisted task can run |
| Task takes over another person's data | `for_person` and scope in every query | Framework | | Two people, same titles and ids |
| Runaway cost | Reservations, background share, failure stop | Framework | Set a provider cap too | Outage plus restart |
| Alert floods | Change-only posts, daily cap; `messages.post` limit | Framework, Conch | | Flapping source |
| Tool description changes or is poisoned | Native tools; pinned hash for MCP | Framework | A pinned tool can misbehave | Changed description disables it |
| Private text in push notifications | Conch sends approval title **and body** to the configured ntfy server. Personal actions need generic text or a self-hosted ntfy | App, operator | Whoever runs ntfy can read it | Documented; template check |
| State file read | Owner-only file; `args` erased; no message text in logs | Framework, OS | `params` stay while the task exists | Sentinel absent after delete |

Restoring an old backup could bring back a used approval. As in M1, restore must cancel all non-terminal Work and Actions.

## 9. Dependencies and risks

| Depends on | For |
|---|---|
| #11, #13, #14, #18 | Types, state file, bounded HTTP, runner and budget. Nothing here starts before Milestone 2 is done |
| #20, #24 | `Post` and member checks; optional runs and cancel |
| [conch#3207](https://github.com/njdaniel/conch/issues/3207) | Unprompted posts in shared channels |
| [conch#2265](https://github.com/njdaniel/conch/issues/2265), [conch#3148](https://github.com/njdaniel/conch/issues/3148) | Permissions V2: losing an agent's sponsor will disable the agent. Treated as revocation |
| #5 memory | Consolidation runs as an operator task with no tools. "Remind me" text is a task, not a memory |
| #6 voice | A turn is Work. Voice can't confirm a task or approve anything; that needs a text message with a verified author |
| #7 identity | A profile may *request* tools. Only a Grant allows them |
| #9 multi-agent | Uses `parent_id`, `Narrow` and budget reservation |

**Risks.** Building ahead of real use: hence §10's split. Approval fatigue: count approvals per week, and prefer tier 2. Local 4B models may misread dates: confirmation is mandatory. Conch's MCP version will move: one contract test against the pinned server.

## 10. Milestones and issues

| Id | Work | Files | Done when | Blocked by |
|---|---|---|---|---|
| **AUT-1** | Recurrence | `core/recur/` | §7 recurrence tests pass; standard library only | #11 |
| **AUT-2** | Origin, Work, Grant types and `Narrow` | `core/work.go`, `core/grant.go` | Property test: narrowing never adds anything | #11, AUT-D1 |
| **AUT-3** | `WorkStore` and recovery | `state/sqlite/` | Crash tests pass; M1 suite unchanged | AUT-2, #13, #18 |
| **AUT-4** | Timer loop and background lane | `runner/schedule.go` | Clock, missed-run, overlap and priority tests | AUT-1, AUT-3 |
| **AUT-5** | Task commands and confirmation | `runner/tasks.go` | §3.11 works without a model; permissions tested | AUT-4 |
| **AUT-6** | `Post`, quiet hours, suppression | `transport/`, `core/alert.go` | Noise replay passes; no post without a Grant | AUT-3, #20, AUT-D2 |
| **AUT-7** | Tool registry | `core/tool.go`, `runner/tools.go` | Deny by default; Rule of Two check; obedient-attacker tests | AUT-2 |
| **AUT-8** | Conch approval client | `transport/conch/approval.go` | Three tools; redirect, size and version tests | #20, AUT-D4 |
| **AUT-9** | Approved actions | `runner/action.go` | Full chain on a real `conchd`; every §7 approval case | AUT-3, AUT-7, AUT-8 |
| **AUT-10** | Injection corpus | `vectors/injection/` | 60 cases run in CI | AUT-7 |
| **AUT-11** | Personal: reminders and briefing | Application repository | Two weeks of daily use | AUT-4 to 6 |
| **AUT-12** | Projects: CI watch and drafts | Application repository | Read-only token; two weeks of use | AUT-4 to 7 |
| **AUT-13** | Projects: approved issue filing | Application repository | One real approved write; `unknown` shown correctly | AUT-9, AUT-12 |
| **AUT-14** | Standing grants (tier 4) | `core/grant.go` | Owner asks for a real case | AUT-13 |
| **AUT-15** | Third-party MCP tools | `tool/mcp/` | §3.8 rules tested; owner approves the SDK | AUT-9, a real need |
| **AUT-16** | Show Work as Conch runs | `transport/conch/runs.go` | Cancel in Conch stops Work | #24, AUT-3 |

- **In parallel:** AUT-1 and AUT-2, then AUT-3, AUT-7 and AUT-8. AUT-10 can start with AUT-7.
- **Security review:** AUT-2, 3, 6, 7, 8 and 9 each need an independent review.
- **What waits for a consumer:** AUT-4, 5 and 6 should start as an internal package of whichever application is built first (AUT-11 or 12), and move here when the second needs them. AUT-2, 3, 7, 8 and 9 meet the "security control" rule, so they can live here from the start, but not before one application is ready to use them. AUT-14 to 16 wait for a real request.

## 11. Owner decisions

| Id | Question | Recommended | Main alternative |
|---|---|---|---|
| **AUT-D1** | Hand-written SQLite scheduler with no leases? | Yes | DBOS for Go, accepting its tables and retries |
| **AUT-D2** | Unprompted posts before conch#3207? | Yes, in dedicated or private channels, after the owner's confirmation | Wait for #3207 everywhere |
| **AUT-D3** | New stored data: reminder text while a task exists, and action arguments until they finish? | Yes, both, with deletion as in §3.3 | Store only the message id and read it again when due. Stores no text, but fails if the message is removed |
| **AUT-D4** | MCP client for approvals | A small one for Conch; the SDK later | The SDK now, as OD-8 expected |
| **AUT-D5** | Highest tier an operator can enable at first | 3, with 1 as the default | 2: drafts only, no external writes |
| **AUT-D6** | May any non-guest channel member pause or stop a task that posts there? | Yes. A nuisance stop is cheaper than an unwanted bot | Owner and operator only |
| **AUT-D7** | Third-party MCP servers | Not until a real case needs one; never `stdio` | Allow operator-listed servers in the first version |
| **AUT-D8** | Which application goes first? | Personal reminders: no external credential | Projects CI watcher |

## 12. Contract changes requested

1. **Origin** gains `event`, keyed as in §3.1, and the keys for all five kinds become part of the contract.
2. **Work** gains `root_id`, `task_id`, `grant_id`, `attempt` and `reason`, and the state list in §3.2, including `unknown`.
3. Add **Task**, **Action** and **Tool** as shared types owned by #8. Memory writes and delegated work use Actions only when they have an effect outside the state file.
4. **§3 Authority**: "operator config" includes the operator's highest tier, and the check covers every ancestor, not only the parent.
5. **§4**: say that background Work has its own lane, and that people's messages come first.
6. A stable, documented text form for `Scope`, since every epic stores it in keys.

## 13. Coverage

| Epic item | Where |
|---|---|
| Task and schedule identity, owner, destination | §3.1–§3.4 |
| One-time, recurring, event-triggered; time zones; due dates | §3.1, §3.5, §3.6 |
| Leases, deduplication, idempotency | §3.1, §3.2 (no leases, with the reason) |
| Cancel, pause, resume; retry; timeouts; restart | §3.2, §3.5, §3.11 |
| Concurrency; CPU, token and spend budgets | §3.4, §3.5, §6. Spend is capped through tokens; a money cap stays with the provider |
| Autonomy tiers | §3.7 |
| Tool and MCP registry, per-action policy | §3.8 |
| Approval chain, revocation, check at execution | §3.4, §3.9 |
| Personal and Projects references; GitHub policy in the app | §3.12 |
| Task list, history, quiet hours, suppression, escalation | §3.10, §3.11; `attention` and `unknown` are the escalations |
| Compare schedulers; on-demand or long-lived workers | §4. Long-lived, one process per application: 18 MB idle doesn't justify start-on-demand |
| Data retention; local and cloud | §3.3, §6 |
| Deliverable: state machine, schema, approval matrix, budgets | §3.2–§3.4, §3.7, §3.9 |
| Deliverable: create, inspect, change, stop, delete | §3.6, §3.11 |
| Deliverable: deterministic tests | §7, §8 |
| Deliverable: scheduler benchmarks | §6 measured on the workstation only; §7 for the server |
| Deliverable: integration plan and tickets | §9, §10 |
| Deliverable: signed-off security review | **Not done.** The lead's review comes next |
