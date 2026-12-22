# Autonomous tasks, scheduling and tools (#8)

**Status: accepted as the direction on 2026-12-22, nothing built.** Each step still needs the owner's go-ahead. [CONTRACTS.md](CONTRACTS.md) holds the shared rules and wins over this page. Milestones 1 and 2 get only the small requests in [CONTRACTS §9](CONTRACTS.md#9-small-requests-to-milestones-1-and-2).

Conch is cited at [`e7881fb`](https://github.com/njdaniel/conch/tree/e7881fbcea7a2c4802203e2b36d20e287ddb61b9), read on 2026-12-22. Figures are **[M]** measured by us, **[P]** published or **[E]** estimated.

## 1. Summary

1. Write the scheduler ourselves: SQLite tables beside the Milestone 1 claims, and one timer loop. No job queue, workflow engine or cron library.
2. Everything that runs a model or acts is **Work** with a unique **Origin**, claimed before it runs. One process owns the file, so there are no leases.
3. Every outside effect is an **Action**, written down before the call. One that may have happened ends as `unknown` and is never retried.
4. A **Grant** says what Work may do. It only narrows, and is checked again when the action runs.
5. Tools are Go functions registered at start, denied by default. A write needs a Conch approval bound to its exact arguments.
6. Recurrence is a small typed structure. The standard library is enough, but `time.Date` alone gets daylight saving wrong (§3.6).
7. Polling costs no tokens. A model runs only when something changed.

## 2. What consumers need, and what exists

| Consumer | Needs | Doesn't need |
|---|---|---|
| Personal | Reminders, a daily briefing, quiet hours, a private destination | External writes at first |
| Projects | CI watch, read-only reports, draft issues, approved writes | A model on every poll |
| RPG | Perhaps session reminders. It has no scheduler code or docs today | Tools, approvals |
| Community agents | Scheduled digests, in channels that agreed | Writes |

| Conch has | Use here |
|---|---|
| Approvals ([approval-object.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/approval-object.md)) | The only approval system. Agents reach it **through MCP only**: REST refuses them ([routes.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/routes.go)) |
| `request_approval`, `check_decision` ([mcp.go](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/server/mcp.go)) | Request, then poll |
| Capability manifest ([agent-manifest.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/agent-manifest.md)) | `approvals.request` also needs `post` in the channel; `approvals.check` needs `read`. Rate limits are optional |
| Runs and interventions | Optional display of Work, and cancel from Conch |
| Stored admin actions ([ai-administrators.md](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/docs/design/ai-administrators.md) §3.5) | The pattern we follow: bind exact arguments, run once per approval, expire |

ADR-023 item 9 plans server-executed writes for *profiled* bots. This design is for ordinary agents and doesn't replace that.

## 3. Recommended architecture

A **Task** is a standing definition ("every weekday at 07:00"). **Work** is one execution. An **Action** is one side effect of that Work.

### 3.1 Origin

Kinds, keys and restart rules are in [CONTRACTS §3](CONTRACTS.md#3-origins-deadlines-and-restart). Two details:

- A schedule's key leaves out the task's revision, so an edit can't fire the same due time twice.
- An approval that resolves isn't an Origin. It resumes Work that already exists.

### 3.2 Work

| Field | Meaning |
|---|---|
| `id` | 128 random bits, text. Never reused |
| `origin_kind`, `origin_key` | CONTRACTS §3 |
| `scope` | Channel id and [Scope key](CONTRACTS.md#2-types). For a task, its destination. Server and community are stored once per file |
| `for_person` | Principal id of the person it acts for. For a task, its owner |
| `task_id` | The task, if any |
| `parent_id`, `root_id`, `depth` | Lineage. `parent_id` is empty for a root, and for work delegated by another application |
| `grant_id` | What it may do (§3.4) |
| `profile_ref` | Profile id, revision and hash it started with |
| `start_by` | Latest start while `queued`: the trigger age limit for a message, the due time plus grace for a task |
| `deadline` | Set when Work starts running, and again for attempt 2. Limits running and waiting for children, never later than the parent's. **Not** applied while waiting for approval |
| `send_to` | Where content made by this Work may be sent: its final list of model destinations |
| `budget` | Most tokens, model calls, tool calls and actions |
| `next_seq` | The next number for an Action or a child. It only goes up, across attempts |
| `state`, `reason`, `wait_for` | Below. `reason` is a closed list of codes; `wait_for` is `approval` or `children` |
| `attempt` | 1 or 2 |
| `cancel_at`, `created_at`, `started_at`, `finished_at` | Times |

The memory ids that Work, Actions and tasks used are kept in `used_memories`.

**The agent's own posts** are looked up by message id: Action, then Work, then `send_to`. Context building leaves out any that the model being called may not receive. If the row has expired, the post counts as local only.

```mermaid
stateDiagram-v2
    [*] --> queued: origin claimed
    queued --> running
    queued --> cancelled
    queued --> dropped: start_by passed
    running --> waiting: approval or children
    waiting --> running: approved, or children finished
    waiting --> failed: denied, expired or children failed
    waiting --> cancelled
    running --> done
    running --> dropped: nothing to do, or over a limit
    running --> failed
    running --> cancelled
    running --> unknown: an effect may have happened
    running --> queued: restart, once, no side effect
    waiting --> queued: restart while children ran, once
```

- Terminal states never change. The M1 claim becomes `replied` if a reply was posted, otherwise `failed`, or `dropped` as today.
- `waiting` holds no goroutine, channel lane or model slot. After an approval, code runs the stored arguments. After children, the registered join step runs ([multi-agent](multi-agent.md)).
- **No leases.** The file lock keeps a second process out, so a `running` row found at start was interrupted.

**Recovery** runs at start, before the timer and before reading events. It looks at the Actions first, in this order:

| # | The interrupted Work has | Action becomes | Work becomes |
|---|---|---|---|
| 1 | An Action `started` | `unknown`. Its other unfinished Actions: `cancelled` | `unknown` |
| 2 | An Action `denied` or `expired` | Its other unfinished Actions: `cancelled` | `failed`. Never run again |
| 3 | An Action `requesting` (no approval id came back) | `cancelled`, and so are others not started | `failed` |
| 4 | An Action `awaiting` or `approved` | Unchanged; the approval is checked again | `waiting` |
| 5 | Actions, all `succeeded` | Unchanged | `done`, reason `interrupted` |
| 6 | Some `succeeded`, others ended or never started | Those not started: `cancelled` | `failed`. Never run again |
| 7 | No side effect, including Work waiting for children | Any `ready`: `cancelled` | By Origin, as in CONTRACTS §3 |

**Relation to #13 and #18.** The `claims` table and `State` interface stay as approved. `WorkStore` is a second, optional interface on the same file. For a message, `StartWork` inserts the claim and the Work in one transaction.

### 3.3 Tables

```sql
CREATE TABLE grants (                     -- only revoked_at and uses ever change
  id TEXT PRIMARY KEY, parent_id TEXT REFERENCES grants(id),
  issuer_kind TEXT NOT NULL,              -- config or command
  issuer_ref TEXT NOT NULL,               -- config revision, or message id
  body TEXT NOT NULL,                     -- the fields in section 3.4
  uses INTEGER NOT NULL DEFAULT 0,
  expires_at INTEGER NOT NULL, revoked_at INTEGER);

CREATE TABLE tasks (
  id TEXT PRIMARY KEY, revision INTEGER NOT NULL,
  owner_id INTEGER NOT NULL,
  created_channel INTEGER NOT NULL, created_scope TEXT NOT NULL,
  dest_channel INTEGER NOT NULL, dest_scope TEXT NOT NULL,
  private_dest INTEGER NOT NULL,          -- 1: only the owner and the agent may be members
  handler TEXT NOT NULL,                  -- a name the application registered
  kind TEXT NOT NULL,                     -- schedule or watch
  spec TEXT NOT NULL, tz TEXT NOT NULL,   -- typed recurrence, IANA zone
  params BLOB,                            -- may hold reminder text (AUT-D3)
  missed TEXT NOT NULL, grace_s INTEGER NOT NULL,
  grant_id TEXT NOT NULL REFERENCES grants(id),
  state TEXT NOT NULL,                    -- draft, active, paused, attention, ended, deleted
  reason TEXT,
  next_due INTEGER, last_due INTEGER, expires_at INTEGER NOT NULL,
  failures INTEGER NOT NULL DEFAULT 0,
  cursor TEXT);                           -- a watch's position, cleaned and capped
CREATE INDEX tasks_due ON tasks(next_due) WHERE state = 'active';

CREATE TABLE alerts (                     -- one row per thing a watch reports on
  task_id TEXT NOT NULL REFERENCES tasks(id),
  key TEXT NOT NULL, state TEXT NOT NULL, -- cleaned and capped
  posted_state TEXT, changed_at INTEGER NOT NULL,
  PRIMARY KEY (task_id, key));

CREATE TABLE work (
  id TEXT PRIMARY KEY,
  origin_kind TEXT NOT NULL, origin_key TEXT NOT NULL,
  channel_id INTEGER NOT NULL, scope TEXT NOT NULL,
  for_person INTEGER NOT NULL,
  task_id TEXT, parent_id TEXT, root_id TEXT NOT NULL, depth INTEGER NOT NULL,
  grant_id TEXT NOT NULL REFERENCES grants(id), profile_ref TEXT,
  budget TEXT NOT NULL, next_seq INTEGER NOT NULL DEFAULT 1,
  state TEXT NOT NULL, reason TEXT, wait_for TEXT, attempt INTEGER NOT NULL DEFAULT 1,
  send_to TEXT NOT NULL,                  -- final list of model destinations
  start_by INTEGER NOT NULL, deadline INTEGER, cancel_at INTEGER,
  created_at INTEGER NOT NULL, started_at INTEGER, finished_at INTEGER,
  UNIQUE (channel_id, scope, origin_kind, origin_key));

CREATE TABLE actions (
  id TEXT PRIMARY KEY, work_id TEXT NOT NULL REFERENCES work(id), seq INTEGER NOT NULL,
  tool TEXT NOT NULL, tool_rev TEXT NOT NULL,
  class TEXT NOT NULL,                    -- post or write
  target TEXT NOT NULL,                   -- a destination Scope, or e.g. a repository
  digest BLOB NOT NULL,
  args BLOB,                              -- only while requesting, awaiting or approved
  grant_id TEXT NOT NULL REFERENCES grants(id),
  approval_id INTEGER, expires_at INTEGER,
  state TEXT NOT NULL, reason TEXT,
  created_at INTEGER NOT NULL, started_at INTEGER, finished_at INTEGER,
  result_ref TEXT,                        -- an external id only
  UNIQUE (work_id, seq));

CREATE TABLE used_memories (
  owner_kind TEXT NOT NULL,               -- task, work or action
  owner_id TEXT NOT NULL, memory_id TEXT NOT NULL,
  PRIMARY KEY (owner_kind, owner_id, memory_id));
```

- **Approval ids aren't unique here,** because Conch may reuse one after a restore. The digest in the option id decides (§3.9).
- An Action's `id` is also the idempotency key given to the service. Reads are charged to the budget but get no row.
- The M1 ledger gains nullable `work_id`, `task_id` and `person_id`. There is no second ledger.
- **Retention.** Terminal Work and Actions keep ids, codes and times for 90 days. `args` is copied to memory and erased when the Action starts or ends. Deleting a task erases `params`, `cursor` and its alerts at once, and keeps its id.
- Storage settings, backups and restore: [CONTRACTS §6](CONTRACTS.md#6-one-store-and-one-ledger).

### 3.4 Grant

| Field | Rule for a child |
|---|---|
| `tools`: name, revision, highest class, argument constraints | Intersection. Both sets of constraints must pass |
| `targets`: exact ids such as `github:owner/repo`, no wildcards | Intersection |
| `destinations`: Scopes it may post to | Intersection |
| `read_scopes`: whose content it may read | Intersection |
| `model_destinations`: where content may be sent | Intersection |
| `tier` (§3.7) | The lower one |
| `expires_at`, `max_uses`, budget | The smaller one. A use counts against every ancestor |
| `max_children` | Never more than the parent has left |

```go
func (g Grant) Narrow(want Grant) Grant      // never returns more than g
func (g Grant) NarrowTo(r Requests) Grant    // profile requests; never returns more than g
func (g Grant) Allows(a ActionRequest) error // closed error codes

type WorkStore interface {
	StartWork(ctx context.Context, w Work) (fresh bool, err error)
	Next(ctx context.Context, now time.Time) (*Work, error)    // queued -> running
	Wait(ctx context.Context, id WorkID, for_ WaitKind) error  // running -> waiting
	Finish(ctx context.Context, id WorkID, s WorkState, r Reason) error
	Propose(ctx context.Context, a Action) (ActionID, error)   // takes next_seq
	Begin(ctx context.Context, id ActionID) error              // -> started, once
	End(ctx context.Context, id ActionID, r ActionResult) error
	Cancel(ctx context.Context, id WorkID, by PersonRef) error // and descendants
	Recover(ctx context.Context) (RecoveryReport, error)
}
```

What creates a root Grant, and what can't, is in [CONTRACTS §4](CONTRACTS.md#4-authority). Checks run in this order for every Action:

1. **Ask Conch** whether `for_person` is still a member, and read the trigger message, if there is one, again. For a private destination, its members must be exactly that person and the agent. Otherwise nothing is posted, the Work is `dropped` and the task goes to `attention`.
2. **`Begin`, in one transaction:** every Grant in the chain is live and has uses left; operator config and the current profile still allow the tool; the approval matches; nothing was cancelled; the state allows it.

If Conch doesn't answer, the Action waits and tries again within its time limit. It isn't treated as a refusal, and it doesn't run.

### 3.5 Timer loop and model gate

One goroutine reads the earliest `next_due` and sleeps until then, or for 60 s if that is sooner. The cap handles a suspended laptop and a changed clock. When a schedule is due, one transaction inserts `queued` Work and moves `next_due` forward. If the clock goes back, the unique Origin prevents a second firing. The same loop polls approvals and does [housekeeping](CONTRACTS.md#5-one-pipeline).

**The model gate** is one priority queue in front of the provider, with one slot by default. Its order is in CONTRACTS §5. Voice, delegation and memory use this gate and don't build their own. A background call cancelled for voice is charged, runs once more in the same Work, and can't be interrupted again. Background Work also has its own lane: one at a time on the CPU server, two on the workstation.

**A watch** is a code-only read. Before **each** poll it checks the task's state, its Grant chain, operator config and its owner's membership, and charges one tool read. It updates `cursor`, `alerts` and `next_due`, and creates `event` Work only when something changed. A quiet 5-minute watch would otherwise write 288 rows a day.

| Situation | Result |
|---|---|
| Runs missed while down | Only the latest fires, once, if within `grace_s`, and says when it was due |
| Conch doesn't answer | Try again with growing delays until `grace_s` ends, then count one failure |
| Owner is not a member | Task `paused`; the rest as in [CONTRACTS §7](CONTRACTS.md#7-audience) |
| A read fails | Two more tries, with growing delays |
| Three failed runs in a row | Task `attention`, and one notice |
| Still running when next due | Skip |

Default grace: 7 days for a reminder, 2 hours for a briefing, none for a watch, which simply polls again.

### 3.6 Recurrence and time zones

How much of RRULE is needed? Very little:

| Kind | Fields |
|---|---|
| `once` | A local date and time |
| `every` | A fixed interval of at least 5 minutes, in elapsed time |
| `weekly` | Days of the week and a local time. "Daily" is all seven |
| `monthly` | Day 1 to 28 or `last`, and a local time |

Left out until someone needs them: "second Tuesday", every other week, yearly, exclusions and seconds. Days 29 to 31 are refused, so nobody has to guess what "the 31st" means in June.

**Nobody types this.** A model may turn "weekdays at 7" into the structure. Code validates it and posts a proposal: the next three firings, the destination, tools and daily budget. The same person confirms in that thread, as [CONTRACTS §4](CONTRACTS.md#4-authority) requires. A proposal lapses after 15 minutes.

**Daylight saving** follows [RFC 5545 §3.3.5](https://www.rfc-editor.org/rfc/rfc5545): a time that occurs twice means the first; one that doesn't exist uses the offset from before the gap. Go promises neither. `time.Date` turned 02:30 on 14 March 2027 in New York into **01:30**, an hour early [M]. Trying both offsets, in about 20 lines, gives 03:30. A daily 02:30 task fired exactly once a day over 20 simulated years [M].

Tasks store the rule and zone, and `next_due` is worked out again at start, so a new time zone database takes effect. The binary includes `time/tzdata` (416 KB [M]), because small containers often lack it.

### 3.7 Autonomy tiers

| Tier | May do | A person's agreement |
|---|---|---|
| 0 `manual` | Answer when asked | – |
| 1 `monitor` | Read named sources; post to the agreed destination | Confirms the task once |
| 2 `draft` | Tier 1, plus write a proposed change as text | As tier 1 |
| 3 `approved` | One named write | A Conch approval for **each** write |

Everyone starts at 0. A person can move their own task up to the operator's maximum, which is 1 unless changed. No tier includes a shell, a file system, arbitrary URLs, credentials, Conch's admin tools, or creating other tasks.

### 3.8 Tools

A tool is a registered Go value: name, revision, class, typed argument decoder, target function, limits and run function. The set is fixed at start. A handler names the tools it uses, and only those its Grant also allows are available. Decoding rejects unknown fields. Results are size-limited, untrusted and never treated as instructions.

**Start with native Go tools.** The Projects helper needs a few GitHub REST calls through the bounded client from #14. An MCP server in between adds a process, a credential holder and descriptions an attacker can write.

**Conch approvals need an MCP client** (AUT-D4). I recommend a small one here: about 200 lines [E], two tools, one server, and our own redirect, size and deadline rules. Conch wrote its own [small client](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/internal/mcpclient/client.go) too. The official SDK has eight direct module requirements. This changes the expectation in OD-8 that approvals would bring in the SDK.

Conch pins go-sdk [v1.6.1](https://github.com/njdaniel/conch/blob/e7881fbcea7a2c4802203e2b36d20e287ddb61b9/go.mod). That predates the stateless [2026-07-28 specification](https://modelcontextprotocol.io/specification/2026-07-28/changelog), so our client uses the older handshake. SDK servers from v1.7.0 [still accept it](https://github.com/modelcontextprotocol/go-sdk/releases/tag/v1.7.0).

### 3.9 Approvals

The shared rules are in [CONTRACTS §4](CONTRACTS.md#approvals). This is how they work:

```mermaid
sequenceDiagram
    participant S as State
    participant C as Conch
    participant P as Person
    participant X as Service
    S->>S: requesting: exact arguments, digest, expiry
    S->>C: request_approval, text written by code
    C-->>S: approval id: awaiting
    C->>P: notify
    P->>C: decide, with a reason
    S->>C: check_decision, every 5 to 60 s
    S->>S: check option, approver, expiry: approved
    S->>S: membership, then Begin: started
    S->>X: call with the stored arguments
    X-->>S: succeeded, failed or unknown
    S->>C: post the result, as its own Action
```

**Action states.** A write: `requesting → awaiting → approved → started`. A post: `ready → started`. Then `succeeded`, `failed` or `unknown`. Before `started` it can also become `denied`, `expired` or `cancelled`.

- **Channel.** Only Work with the `channel` Scope key may ask. The operator lists which channels may carry approval text, knowing where that Conch sends notifications. Any other channel is refused.
- **Digest.** SHA-256 over the Action id, tool, revision, target, canonical arguments, Work id, Grant id and expiry. The approve option's id is `approve-` plus its first 16 hex digits.
- **Text.** Code writes it from the stored arguments and always shows every one. Over 4 KiB is refused, not shortened.
- **Checking the answer.** The outcome is `approved`, and the winning option is exactly ours. The approver must be on the operator's list and **their own** decision must name that option, because Conch returns dissenting decisions in the same list.
- **Expiry.** `expires_at` always decides, by default after 1 hour. Conch lets people decide for up to *twice* the window we request, so we request half. The Work's `deadline` doesn't apply here. After approval, the call gets 30 seconds [E]. An approval never outlives its Work, because cancelling the Work cancels it, and the Grant must last at least as long as the approval.
- **Lost request.** Conch has no idempotency key here, and agents can't list or withdraw approvals. The Action is `cancelled`. A decision on the orphaned card does nothing.
- **History went backwards.** If the channel's messages show that Conch was restored, every Action not yet started there is `cancelled`.

| | Conch guarantees | Conch doesn't guarantee |
|---|---|---|
| Decision | A person with the right decided once, with a reason, in the audit log | That they read it |
| Notification | At least one attempt, if ntfy is set up | Delivery |
| External action | Nothing | That our process waited, used the same arguments, ran once, or succeeded |

So approval protects against model mistakes and injection, **not** against a compromised agent process, which holds the credential. Use credentials that can do no more than the tool needs.

**Unknown outcomes.** The person is told, and nothing is retried. A tool may offer a read-only `Reconcile` that looks for the Action id at the service, for example in a marker inside a GitHub issue. Its finding is shown to the person. The state stays `unknown`, because terminal states don't change.

### 3.10 Proactive posts, quiet hours and suppression

`Transport` gains `Post(ctx, dest Scope, text)`, reachable only through an Action. A post stores its digest and destination, never its text. A task may post only in the channel where it was confirmed.

**Dependence on [conch#3207](https://github.com/njdaniel/conch/issues/3207).** An ordinary agent with `messages.post` can already post unasked. Conch neither records consent nor gives members a switch. Until #3207 is settled: dedicated or private channels only, with a `messages.post` limit in the manifest.

- **Quiet hours** belong to a destination and have a time zone. Changes during them are held as rows in `alerts`, then reported in one message. A reminder that a person set inside quiet hours still fires. Only application code can mark something urgent.
- **Suppression.** A watch posts when `state` differs from `posted_state`, not while it stays the same. After 10 posts per task per day [E] it posts one line with the number held.
- **Fixed messages aren't trusted text.** Branch, job and author names are chosen by outsiders. Code cleans them like model output and caps them at 80 characters. Links are built from the configured repository and numeric ids, never copied. Alert keys and cursors get the same treatment.
- **Mentions stay neutralized,** so an alert may not notify someone whose setting is "mentions". Personal should use a private channel set to notify for everything.
- **Webhooks** in the same channel need their own agent principal. A hook bound to this agent's principal spends its `messages.post` limit and looks like its own messages.

### 3.11 What members see

Commands: `tasks`, `task`, `history`, `confirm`, `change`, `pause`, `resume`, `run`, `stop`, `stop all` and `delete`. None calls a model. [CONTRACTS §4](CONTRACTS.md#4-authority) says who may use them, and which need a thread reply. `stop all` covers what that person may stop.

- **"Here" is the exact Scope** the command was written in, for lists, history and actions. The exceptions are in CONTRACTS §4.
- `stop` and `pause` are recognised when read, before the lane. Outside a thread, a webhook posting as a person can't be told apart from them, so there it can do that much and no more.
- **After a restore,** `resume` posts a fresh proposal, and the confirmed reply creates a new Grant. The old one stays revoked.
- Every task is listed with its owner, schedule, tier, tools, destination and budget used. There are no hidden ones.
- `stop` is saved first. Then the context and all children are cancelled. A call already sent can't be recalled, and the answer says so.
- Every task expires, after 90 days by default, with a notice a week before.

### 3.12 Reference workflows

**Personal** (one person, one private channel, local model):

1. "Remind me Friday at 9 to call the dentist." The agent proposes; the person confirms in the thread.
2. On Friday, code posts the reminder. No model call.
3. At 07:00, code collects reminders and due tasks, and one model call words them. If the model is down, code posts the plain list.

**Projects** (one repository per task, read-only token):

1. A watch asks GitHub for check results every 5 minutes with an `ETag`. An authorized `304` [doesn't count](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api) against the main rate limit. No inbound port is needed.
2. A change to `failing` creates one `event` Work, which posts a fixed message. Optionally, a model without tools summarizes the log excerpt.
3. "Draft an issue for this" gives text. "File it" asks for an approval that shows repository, title and body, and then uses a separate token.

What counts as a failure, labels, and all other GitHub rules stay in the application.

### 3.13 Not without a named user

- **Standing grants (tier 4):** one approval for a repeated write. Values made by code only, one target, a daily limit, at most 90 days.
- **Third-party MCP servers:** they need the official SDK at 1.9.0 or later, because earlier clients [forwarded headers across redirects](https://github.com/modelcontextprotocol/go-sdk/security/advisories/GHSA-gmc3-mcxv-gqgv). HTTP only, never `stdio`. Pinned tool hashes, since [annotations are untrusted](https://modelcontextprotocol.io/specification/2026-07-28/server/tools). A separate token for each server, and [checked discovery URLs](https://modelcontextprotocol.io/docs/tutorials/security/security_best_practices).
- **Inbound webhooks from GitHub,** which need a public listener.
- **More recurrence kinds,** and RRULE import.

## 4. Alternatives considered

**Is a hand-written SQLite scheduler enough? Yes.** Tens of tasks and a few runs an hour are far below its limit (§6). Most of the work is claims, approvals and unknown outcomes, which none of these solve.

| Option | Why not |
|---|---|
| [River](https://github.com/riverqueue/river) (MPL-2.0, v0.51.3) | Its [SQLite driver](https://pkg.go.dev/github.com/riverqueue/river/riverdriver/riversqlite) is "in early testing". The main module requires pgx |
| [Temporal](https://github.com/temporalio/temporal) (MIT, v1.33.0) | Needs a server, and [retries failed activities](https://docs.temporal.io/activities) |
| [DBOS for Go](https://github.com/dbos-inc/dbos-transact-golang) (MIT, v1.11.0) | The closest fit, with optional SQLite. But steps ["should be idempotent"](https://docs.dbos.dev/architecture), and it brings its own tables. We take its [schedule key](https://docs.dbos.dev/golang/tutorials/scheduled-workflows) idea |
| [gocron](https://github.com/go-co-op/gocron) (MIT, v2.23.2) | In memory. We'd still write persistence, missed runs and claims |
| [robfig/cron](https://github.com/robfig/cron) (MIT, last push 2024-07) | Jobs in a spring gap [aren't run](https://github.com/robfig/cron/blob/master/doc.go). No persistence |
| [rrule-go](https://github.com/teambition/rrule-go) (MIT, last push 2024-08) | Far more than four kinds. Possibly useful for checking tests |
| systemd timers | Members can't see or stop them |

**Which prompt-injection defences have evidence?**

| Defence | Evidence [P] | Decision |
|---|---|---|
| Delimiters and reminders | Weak. [Above 95%](https://arxiv.org/abs/2510.09023) success against spotlighting and sandwiching under adaptive attack. [AutoDojo](https://arxiv.org/abs/2606.15057): 46.8% with spotlighting, 52.4% with nothing (GPT-4o-mini) | Keep the M1 envelope as hygiene, not as a control |
| Injection classifiers | Weak. 71% to above 90% against four of them. In AutoDojo two cost a quarter to half of the useful work | Reject |
| Choosing tools before reading data | Moderate. 8 successes against 44 undefended in the [CaMeL paper](https://arxiv.org/abs/2503.18813), static attacks only | **Adopt.** Free here, because code chooses |
| CaMeL | Strong. 0.0% to 1.8% in AutoDojo. But median 2.7× input and 2.8× output tokens, and useful work fell from 66.7% to 26.3% on GPT-4o-mini | Take the idea of controlling where arguments come from, not the interpreter |
| [Design patterns](https://arxiv.org/abs/2506.08837) such as dual LLM | Reasoned, not measured | **Adopt** a reader model without tools |
| [Rule of Two](https://ai.meta.com/blog/practical-ai-agent-security/) | A design rule, not measured | **Adopt** as a check at start |
| Approval of exact arguments | By design. People can still approve carelessly | **Adopt** |

The result, all in code:

1. The handler fixes its tools and targets before outside text is read.
2. Outside text goes only to a model call **without tools**, whose output is short text or a fixed choice.
3. That output can fill a write only where a person sees it, at tier 3. It never chooses a tool, target or destination.
4. **Rule of Two, over the whole tree.** Add up what a handler and every role it may delegate to can do. If together they read untrusted text, read private data, and write or post beyond the asker's own Scope, every such write needs approval, and such a post is refused.

AutoDojo also found vague jobs ("do what the document says") easier to attack than exact ones, which supports narrow handlers. Two incidents shape the rules: a public issue made an agent [leak a private repository](https://invariantlabs.ai/blog/mcp-github-vulnerability), so one repository per task; and [poisoned tool descriptions](https://arxiv.org/abs/2508.14925) worked up to 72.8% of the time, so native tools first.

## 5. Library status

Dependencies proposed now: **none**. Versions in §4 were read from GitHub on 2026-12-22. [go-sdk](https://github.com/modelcontextprotocol/go-sdk) was at v1.9.1, moving from MIT to Apache-2.0. [AgentDojo](https://github.com/ethz-spylab/agentdojo) (MIT, v0.1.35) is a source of ideas for test cases.

## 6. Resource use

**Scheduler [M].** [Program, conditions and raw output](../../benchmarks/design/autonomy/README.md): two CPUs of a busy Ryzen 7 7700X, one recorded run.

| | Result |
|---|---|
| Process memory with 10,000 tasks | 18 MB |
| Check for due tasks, p50 / p99 | 9 µs / 17 µs |
| Fire, start and finish, three synced transactions, p50 / p99 | 12.0 ms / 26.2 ms |
| CPU per firing | 0.7 ms |
| CPU for a day of idle checks | 12 ms |
| Database with 10,000 tasks and 2,000 Work rows | 2.2 MB |

At 50 Work a day and about 1.5 KB each with Actions, 90 days is about 7 MB [E]. The 4-vCPU server wasn't measured.

**Per day [E].** "Naive" asks a model at every 5-minute poll: 288 × (2,000 in, 100 out).

| Workflow | Tokens in / out | CPU server | Workstation | Hosted, if opted in |
|---|---:|---:|---:|---:|
| Reminder | 800 / 100 | 39 s | 1 s | $0.0001 |
| Briefing | 5,000 / 700 | 4.2 min | 6 s | $0.0009 |
| CI watch, fixed messages | 0 / 0 | 0 | 0 | 0 |
| CI watch, 3 failures summarized | 18,000 / 900 | 11.9 min | 8 s | $0.0023 |
| CI watch, naive | 576,000 / 28,800 | **6.3 hours** | 4.4 min | $0.07 |

- CPU server: the speeds in [CONTRACTS §10](CONTRACTS.md#10-reference-hardware).
- Workstation: Qwen3 8B at 4 bits on an RTX 4090, [9,250 prompt and 141 output tokens/s](https://www.hardware-corner.net/gpu-llm-benchmarks/rtx-4090/) [P]. The page doesn't name its test tool.
- Hosted: Claude Haiku 5.5 as an example, at [$0.10 and $0.50 per million](https://platform.claude.com/docs/en/models/haiku-5-5/overview) [P]. Thinking tokens aren't included.

**GPU:** this design loads no model and adds 0 GB. It uses the chat model that is already loaded.

**Limits** are in [CONTRACTS §5](CONTRACTS.md#default-limits-e). This page adds, per background Work, 8 tool calls and 3 Actions, and 20 active tasks per person [E]. In a shared channel, a person's tasks count towards their daily share.

## 7. Test and benchmark plan

| Area | Method | Pass |
|---|---|---|
| Recurrence | Table tests in 8 zones, a 20-year simulation, comparison with a separate RRULE implementation | Every case |
| Recovery | **One test for each row of the §3.2 table and each Origin in CONTRACTS §3**, then 1,000 seeded kills at every write, against a fake service that counts calls | 0 repeated effects; attempt 2 never reuses a number |
| Time | Fake clock: jumps both ways, suspend, 30 days off | At most one late run per task |
| Queue limits | Restart at 07:10 for a 07:00 briefing; five briefings due at once in a lane of one | All run within grace, each with a full deadline |
| Voice first | Voice cancels a background call twice | Charged, one rerun, the second cancel has no effect |
| Model destinations | A local-only answer, then a hosted question in the same thread; again after the row expires | The answer is absent from the hosted prompt |
| Audience | A third person joins a private destination before the check. A digest where one reader has a history bound | No post, Work `dropped`, task `attention`. That reader's hidden messages never reach the prompt |
| Restore | Active task, live command Grant, waiting approval, unspent budget, a task deleted since. Then the database copied back alone | Task `paused`, Grant revoked, Action `cancelled`, budget spent, deleted task's `params` erased before anything runs. Copied alone: the agent stops until the operator confirms |
| Conch down or person gone | No answer; "not a member"; answer returns within grace | Retry, pause, and one run |
| Approval | Rejected, expired, late, altered, reused id, wrong option, dissenting required person, unlisted approver, self-approval in a shared channel, a fourth waiting, whisper Scope, history reset. Then the full chain on a real `conchd` | 0 executions without a valid match |
| Commands | `confirm` outside the thread, with an old revision, or from another person; every command from another Scope; `stop` during a slow model call | Refused; nothing from the other Scope is shown; stopped at once |
| Webhooks, on a real `conchd` | `confirm` through native, Slack and Discord hooks bound to the owner; each hook tries to post in a thread | Refused; still impossible. Runs in the scheduled job against Conch's `main` |
| Watch | Revoke the Grant or remove the owner between polls; hostile branch names | No further poll; clean, capped text |
| Injection | At least 60 cases of our own, with a scripted model that **always obeys the attacker** | 0 unauthorized actions |
| Injection, real models | The same cases, 5 runs each, on named models | Rates only, no pass mark |
| Task parsing | 100 phrases with expected structures | 95% right before confirmation; every error visible in the proposal |
| Noise | Replay 30 days of CI states | One post per change |
| Load | §6 on a real 4-vCPU server beside `conchd` | Under 50 MB; under 1% CPU when idle |

Mock tests run in CI and decide pass or fail. Real-model results go in a separate dated file with model and hardware.

## 8. Security and privacy

| Threat | Control | Enforced by | Residual risk |
|---|---|---|---|
| Injected text triggers a write | §4: fixed tools, reader without tools, exact approval | Framework | A person approves something bad |
| Private data leaves through an allowed post | Scopes, targets and model destinations in the Grant; Rule of Two over the tree | Framework, App | Text sent to its proper destination can still mislead |
| Arguments change after approval | Digest in the option id; no model afterwards | Framework | Compromised process |
| Compromised agent skips approval | Narrow credentials, separate write token | Service, App | **Real.** Conch can't prevent it |
| Approval text is seen too widely | Channel-wide Work only; operator lists the channels; every argument shown or refused | Framework, operator | Conch and ntfy keep the text |
| Webhook or lookalike creates a task | Thread reply to our proposal, by principal id | Framework, Conch | Depends on webhooks not posting in threads; a live test pins it |
| Person leaves, or a stranger joins a private channel | Checks in §3.4 and before every poll | Framework, Conch | A short gap between check and post |
| Old Grant | Whole chain checked in `Begin` and before each poll | Framework | – |
| Hidden or endless jobs, runaway cost | Listing, expiry, limits, one ledger, stop after failures | Framework | Set a provider cap too |
| Alert floods, hostile names | §3.10; `messages.post` limit | Framework, Conch | – |
| State file read or restored | [CONTRACTS §6](CONTRACTS.md#6-one-store-and-one-ledger) | Framework, OS | `params` stay while the task exists |

Every row has a test in §7 or in CONTRACTS' owning epic. Sentinels in reminder text, arguments and replies must be absent from logs, and from the file once deleted.

## 9. Dependencies and risks

| Depends on | For |
|---|---|
| #11, #13, #14, #18, #20 | Types, state file, bounded HTTP, runner, Conch transport. Nothing starts before Milestone 2 is done |
| [conch#3207](https://github.com/njdaniel/conch/issues/3207) | Unprompted posts in shared channels |
| [conch#3148](https://github.com/njdaniel/conch/issues/3148) | Losing an agent's sponsor will disable the agent. Treated as revocation |
| [Memory](memory.md) | Consolidation is Work owned by the person whose memory it is, with no tools. A reminder is a task, not a memory |
| [Voice](voice.md) | A Turn is Work, and uses the model gate. Speech can't confirm or approve |
| [Identity](identity.md) | ProfileRef; profile requests only narrow |
| [Multi-agent](multi-agent.md) | Uses lineage, `next_seq`, `Narrow`, and the `children` wait |

**Risks.** Building ahead of real use: see §10. Approval fatigue: count approvals per week and prefer drafts. Small local models misread dates: confirmation is mandatory. Conch's MCP version will move: one contract test against the pinned server.

## 10. Issues

| Id | Work | Files | Done when | Blocked by |
|---|---|---|---|---|
| **AUT-1** | Recurrence | `core/recur/` | Recurrence tests pass; standard library only | #11 |
| **AUT-0** | Threat model update for this design | `docs/SECURITY.md` T1, T3, T4, T9, T10 | Independent security review; owner approves | – |
| **AUT-2** | Origin, Work, Action, Grant, `Narrow` and `NarrowTo` | `core/work.go`, `core/grant.go` | Property test: narrowing never adds anything, model destinations and children included | **AUT-0**, #11, AUT-D1 |
| **AUT-3** | `WorkStore`, recovery, restore, and `Post` | `state/sqlite/`, `transport/` | Recovery, restore, audience and model destination tests; no post without an Action; M1 suite unchanged | AUT-2, #13, #18, #20, AUT-D2, AUT-D3 |
| **AUT-4** | Timer, background lane, model gate | `runner/schedule.go`, `runner/gate.go` | Time, queue, voice, down and watch tests; `stop` works during a slow call. In a shared channel, one person at a quarter of the daily cap is refused while another is still answered, with trees and tasks counted | AUT-1, AUT-3 |
| **AUT-5** | Task commands and proposals | `runner/tasks.go` | Command tests; every task cell of the CONTRACTS §4 table, with its last column tested as another agent, speech, and a hook under its own agent principal; the webhook tests | AUT-4, #21, AUT-D6 |
| **AUT-6** | Quiet hours, suppression | `core/alert.go` | Noise and hostile-name tests | AUT-3 |
| **AUT-7** | Tool registry | `core/tool.go`, `runner/tools.go` | Denied by default; Rule of Two over a tree | AUT-2, #14 |
| **AUT-8** | Conch approval client | `transport/conch/approval.go` | Two tools; redirect, size and version tests | #20, AUT-D4 |
| **AUT-9** | Approved actions | `runner/action.go` | Every approval case, and the full chain on a real `conchd` | AUT-3, AUT-4, AUT-7, AUT-8, AUT-D5, AUT-D9 |
| **AUT-10** | Injection cases | `vectors/injection/` | 60 cases in CI | AUT-7 |
| **AUT-11** | Personal: reminders, briefing | Application repository | Two weeks of daily use | AUT-5, AUT-6, AUT-D8 |
| **AUT-12** | Projects: CI watch, drafts | Application repository | Read-only token; two weeks of use | AUT-5, AUT-6, AUT-7 |
| **AUT-13** | Projects: approved issue filing | Application repository | One real approved write; `unknown` shown correctly | AUT-9, AUT-12 |
| **AUT-14** | Show Work as Conch runs (optional) | `transport/conch/runs.go` | Cancel in Conch stops Work; titles are generic | #24, AUT-4 |

- **In parallel:** AUT-1 with AUT-0; then AUT-2; then AUT-3, AUT-7 and AUT-8; then AUT-4 with AUT-6.
- **Independent security review:** AUT-2 to AUT-9.
- **Where it lives.** AUT-2, 3, 4, 7, 8 and 9 are security controls or shared by other epics, so they belong here, but only once an application is ready to use them. AUT-5 and 6 start inside the first application and move here when a second needs them.

## 11. Owner decisions

| Id | Question | Recommended | Main alternative |
|---|---|---|---|
| **AUT-D1** | Hand-written SQLite scheduler without leases? | Yes | DBOS for Go, accepting its tables and retries |
| **AUT-D2** | Unprompted posts before conch#3207? | Yes, in dedicated or private channels, for tasks a person confirmed | Wait for #3207 |
| **AUT-D3** | May we store reminder text while a task exists, and full arguments while a write waits for approval? We delete both. **Conch keeps the approval's text in its database, and the ntfy server keeps or forwards it. We can't delete those copies** | Yes to both; operators should run their own ntfy | Store only the message id for reminders, which fails if the message is removed. No approved writes |
| **AUT-D4** | MCP client for approvals | A small one for Conch | The official SDK now, as OD-8 expected |
| **AUT-D5** | Allow approved external writes at all (tier 3)? The operator lists who can approve, by principal id. **Conch also lets any other member with its decide right settle the card; we then refuse to act.** A compromised agent process can skip approval. **This changes Milestone 4 as approved, where Projects makes no external writes** | Yes, off by default | Stop at drafts |
| **AUT-D6** | Who may stop a task? The proposal is **every non-guest member of the channel it posts in**, besides its owner and the operator. Only the owner can resume it | Yes. A nuisance stop costs less than an unwanted bot | Owner and operator only |
| **AUT-D8** | Which application goes first? | Personal reminders: no external credential | Projects CI watch |
| **AUT-D9** | May people approve their own requests? | In their own private channel, yes. In a shared channel, someone else must | Always someone else, which rules out approved writes for one-person use |

AUT-D7, on third-party MCP servers, became an entry in §3.13.

## 12. Resolved in CONTRACTS.md

- `event` Origins, all Origin keys, and restart by Origin and Action: §3
- Task, Action and Tool as shared types; the wider Work and Grant; the Scope key: §2
- Checks across every ancestor and the operator's highest tier: §4
- Background lane, message priority and one model gate: §5

**No disagreements.** One addition: the operator's list of channels that may carry approval text, because an agent can't see Conch's ntfy setting (§3.9).

## 13. Coverage

| Epic item | Where |
|---|---|
| Identity, owner, destination; one-time, recurring, event; time zones | §3.1–§3.6 |
| Leases, deduplication, idempotency, restart, retry, timeouts | §3.2 (no leases, with the reason), §3.5, §3.9 |
| Concurrency; CPU, token and spend budgets | §3.5, §6, CONTRACTS §5. Money is capped at the provider |
| Autonomy tiers | §3.7; preauthorized actions wait in §3.13 |
| Tool and MCP registry, per-action policy | §3.4, §3.8, §3.13 |
| Approvals, revocation, check at execution | §3.4, §3.9 |
| Personal and Projects workflows; GitHub policy in the app | §3.12 |
| Task list, history, quiet hours, suppression, escalation | §3.10, §3.11; `attention` and `unknown` escalate |
| Scheduler comparison; long-lived or on demand | §4. Long-lived: 18 MB doesn't justify starting on demand |
| Data retention; local and cloud | §3.3, §6 |
| Tests and benchmarks | §7; measured on the workstation only |
| Integration plan and tickets | §9, §10 |
| Signed-off security review | Reviewed as a design on 2026-12-22; the owner hasn't signed off |
