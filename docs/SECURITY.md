# Security and threat model

**Status: accepted on 2026-12-22.** The framework controls for Milestone 1 are built, and [section 9](#9-tests-for-each-control) names their tests. The transport and the reference agent are also tested against a real, disposable Conch. Conch's controls exist today unless marked *planned*.

Conch's own model for profiled bots is in its [chatbot threat model](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/server-chatbots-threat-model.md). This page covers ordinary agents, which is what Conch Agents uses first.

## 1. Who enforces what

| Label | Meaning | Holds if the agent process is compromised? |
|---|---|---|
| **[Conch]** | Enforced by `conchd` | Yes |
| **[Framework]** | Enforced by this library inside the agent process | **No** |
| **[App]** | The application's responsibility | **No** |

The library runs inside the application, so it protects a well-meaning application from mistakes and hostile input. It can't contain a malicious application or a compromised host. Only Conch can do that, so the first control is always a narrow manifest.

## 2. What we protect

1. Private channel content, and history a reader isn't entitled to
2. Conch agent credentials, provider keys and third-party tokens
3. Application memory: campaign secrets, personal data, project data
4. The integrity of actions: approvals, canon, external writes
5. Money and compute
6. People's knowledge that they are talking to an AI, and where their words go

## 3. Trust boundaries

```mermaid
flowchart LR
    U["People and other agents: untrusted text"] --> C["conchd: authority"]
    C -->|"B1: only what the credential may read"| F["Agent process: library and application"]
    F -->|"B2: data leaves"| M["Model provider"]
    M -->|"B3: untrusted output"| F
    F -->|"B4: narrow writes"| C
    F -->|"B5: later, approved tools only"| X["External services"]
    X -->|"untrusted results"| F
```

## 4. Main limitation: ordinary agents read broadly

ADR-023 sends a *profiled* bot only the messages that invoke it. Conch merged the server side of that on 2026-12-22 ([conch#2926](https://github.com/njdaniel/conch/issues/2926)), but such a bot can't keep memory, read member lists or post unprompted, so it doesn't fit the applications here. An **ordinary agent can read every channel-wide message in each channel it is granted**, whether or not it was addressed. The library ignores what it doesn't need, but a compromised agent process sees all of it.

Until Conch offers a narrower path:

- grant an agent only channels dedicated to it, or whose members accept it;
- give `messages.post` a rate limit in the manifest, because [limits are optional](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/webhook-adapter.md) and a missing one means unlimited;
- use a local model by default;
- say in the channel topic that an AI agent reads the channel, and which model it uses.

[Setting up the reference agent](REFERENCE_AGENT.md) does all of this step by step.

## 5. Threats

### T1. Prompt injection from chat and external data

- **[Conch]** The manifest limits what any reply can do.
- **[Framework]** Untrusted text, the person's request and all names included, enters a prompt only inside tags carrying a random per-request nonce, and lookalike tags are removed. The nonce is the control: the filter for lookalikes catches known disguises, not every one. Each message's text is indented, so it can't pose as another message. Fixed safety rules come first and can't be configured away. Operator text that contains such a tag is refused at start. Models get no tools in M1–M3. Output is text: the prompt's nonce and its tags are taken out of the answer (an application that builds its own prompts calls `core.RemoveNonce`), `@` is neutralized, control, bidirectional and most invisible characters are removed, and length is capped. Joiners and emoji selectors stay where languages and emoji need them, so a long text can still hide a small message.
- **[App]** Bind any Conch webhook in the agent's channels to an *agent* principal. A webhook can post as a [human principal](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/webhook-adapter.md), with no rate limit and nothing in the message to show it. Outside text, such as an issue title containing the agent's name, would then look like a person invoking it.
- **[App]** Validate any structured output in code before using it. Never treat model text as a decision.
- **Residual:** injection is contained, not solved. A participant can still steer what the agent says where they can talk to it.
- **Tests:** injection corpus; tag-escape attempts; output that tries to mention people.

### T2. Leakage across users, channels or communities

- **[Conch]** Membership, whisper and guest visibility rules on every read.
- **[Framework]** Context, claims and cursors are keyed by (instance, community, channel, audience), so one invocation can't draw on two scopes. RPG's current tables are keyed by channel name only, so its Go rewrite must widen the key ([ARCHITECTURE §5](ARCHITECTURE.md#5-interfaces)). Context is limited to what the invoker could see (rules below). A trigger in a net gets no context at all. Whispers and nets are ignored unless the application opts in, and replies keep the trigger's audience. One process holds one Conch credential.
- **[Framework]** History bound, matching Conch's [own rule](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/store/audience.go):
  - a message counts by its **thread root's** id, so a new reply in an old thread stays hidden;
  - the bound applies to **any** member with `history_after`, not only current guests;
  - a guest with no bound sees nothing, so the context holds only the invoking message. Conch omits the field when it is zero, so a missing bound on a guest is never read as unlimited.
  - recalled memory doesn't say how old its sources are, so for now a prompt holds it only if the asker has no bound.
- **[App]** Filter memory by audience in the query, before the prompt, as RPG does. Never fetch broadly and ask the model to withhold.
- **[Framework]** Conch gives a reply the audience of its thread's first message, limited to who is in the channel at that moment. That can be wider than the audience of the message being answered. The client compares the two before it posts, and refuses if they differ.
- **Residual:** membership can change between the check and the post. RPG documents this window; only a server-side gate closes it.
- **Residual:** on a net, an answer can reach someone who saw the thread's start, left the net and came back, but never saw the question. Conch doesn't say who can read a net message, so the client can't prevent it. Nets are ignored unless the application opts in.
- **Tests:** a unique sentinel in scope A never appears in any request built for scope B; the bound with an old thread, a converted guest and a guest without a bound; a renamed, recreated and moved channel; two communities that reuse the same channel and message ids.

### T3. Identity spoofing and privilege escalation

- **[Conch]** Authenticates every author; principal names are unique; agents are refused human-only routes, including approval decisions.
- **[Framework]** Refuses to start unless `whoami` says `agent`. Author identity comes only from Conch's ids. The library contains no call to an admin, credential or approval-decision route.
- **[App]** Grant roles, such as a DM, by principal id in operator configuration, never by name or message text.
- **Residual:** lookalike display names; a stolen credential works until it is revoked.
- **Tests:** a human credential is refused; text claiming to be an operator has no effect; the set of routes called matches an allowlist.

### T4. Unauthorized tool execution

- **[Conch]** MCP tools are checked against the manifest. Only people decide approvals, and a requester can't approve its own.
- **[Framework]** No tool support in M1–M3. Later: deny by default, a fixed set registered at start, typed arguments validated in code, and approval required for any write or any call whose destination the model chooses. A model never receives a shell, the filesystem or arbitrary network access.
- **[App]** Chooses tools and holds their credentials, scoped as narrowly as the service allows. Checks that the approved arguments are exactly the ones executed.
- **Residual:** approval of *external* actions is checked in the agent process, so a compromised process can skip it. Prefer credentials that can't perform the action at all.
- **Tests (M5):** an unregistered tool is refused; rejected, expired and altered approvals don't execute; an approval is used once.

### T5. Memory poisoning

- **[Framework]** Stores no message content. State holds ids, outcomes and token counts.
- **[App]** Record the source and author of each memory. Require a person's confirmation before a memory affects others, as RPG does for canon. Provide list, correct and delete. Treat recalled memory as untrusted in prompts.
- **Residual:** people can approve false information.
- **Tests:** state files contain no message text after a full run; an app-level test shows that unapproved content doesn't become fact.

### T6. Compromised agent or model provider

- **[Conch]** Manifest, rate limits, revocation (which closes live sockets) and audit bound the damage.
- **[Framework]** Provider output is untrusted input. Responses are size-limited while streaming and time-limited overall. Redirects and proxy variables are ignored. Hosted endpoints require HTTPS.
- **[App]** One credential and one OS user per application; provider-side spending caps.
- **Residual:** a hosted provider keeps whatever its terms allow. A compromised process exposes everything it can read.
- **Tests:** oversized, slow, malformed and redirecting responses; a revoked credential stops the agent.

### T7. Credential theft and accidental disclosure

- **[Conch]** Tokens are hashed at rest, and can be revoked and rotated.
- **[Framework]** Secrets come from an environment variable or a file with no group or other access. They are held in a type that prints as redacted. Logs and errors carry ids and codes only, never message text, prompts, tokens or keys. A redirect never carries a credential to another host.
- **[App]** Keep secrets out of prompts, memory and configuration files in version control.
- **Residual:** root on the host can read them.
- **Tests:** sentinel secrets are absent from all logs, errors and state, including failure paths; a world-readable key file is refused.

### T8. Loops between agents

- **[Conch]** Per-agent rate limits, when the manifest declares them.
- **[Framework]** Ignores its own messages and other agents by default. Answers only explicit triggers, once each. A reply in a thread is a trigger only if the thread's root invoked the agent, unless the application turns on the wider rule (OD-12). Its output can't mention anyone, but it can start with another agent's command prefix, which matters only if that agent answers agents. If an application enables agent replies, a cap on consecutive agent turns applies: the agent answers another agent only if a person spoke recently enough in the same thread, or in the channel for a message outside a thread. History that is cut off at the start can only make it refuse. A gap after the person spoke can't be detected and would let a loop pass the cap, so the caller must supply unbroken history up to the message.
- **[App]** Leave agent replies off unless there is a specific need.
- **Residual:** with agent replies on, loops run up to the caps. The cap is per thread: each recent message from a person starts a new count, one anywhere in the channel does so for messages outside threads, and another agent can move to other threads with a fresh count. The cap counts the messages before the one being answered, so agents that write at the same moment can pass it by a few before they stop. Rate limits bound the total. A webhook bound to a human principal passes the agent filter (see T1).
- **Tests:** two agents facing each other stop; an agent quoting its own name doesn't trigger itself.

### T9. Duplicate actions after a restart or reconnect

- **[Conch]** One reply per trigger for profiled bots (*planned*). Nothing equivalent for ordinary agents.
- **[Framework]** Claims each trigger durably before any side effect, never retries a post and drops old triggers. The built-in SQLite state locks its file against a second process, and stops for good if its connection, which holds the lock, is closed. An application that shares the database must not change its locking or durability settings. It refuses a file with a second hard link (on Unix), and an application database whose settings could lose a claim in a power cut.
- **[App]** An application with its own state store must provide that lock itself, and so must one that supplies the database.
- **[App]** Keep the state file on a local disk. In a container, mount its directory and not the single file, so that SQLite's journal survives with it. Never open the file in the agent's own process, not even to copy it: on Unix that drops the lock.
- **[App]** Give each external action its own key, recorded before the call. Report an unknown outcome as unknown.
- **Residual:** a reply can be lost. If every answer from Conch is out of date for a while, as with a lagging replica or a wrong backup that is soon replaced, that looks exactly like a restore, and recent messages can be answered twice. If the agent dies before it notices a real restore, new messages that reuse claimed ids are skipped. Restoring an old state file can repeat recent replies, limited by the trigger age limit. Two installations with separate state would both answer.
- **Tests:** a crash at every step; overlapping pages; a timeout after the server accepted the post; a second process is refused; channel history that went backwards.

### T10. Background abuse and runaway cost

- **[Conch]** Rate limits on posts, when declared.
- **[Framework]** Limits on concurrency, queue length, replies per minute, triggers per person, and input and output size. A daily token cap survives restarts: each call reserves its maximum first, and is charged in full if usage is unknown, unless the request certainly never reached the provider. Backoff is bounded and honours `Retry-After`. After a failure that may pass, the model is left alone for growing pauses; after a timeout, which one person can cause, only for about a second. One person can fill only a quarter of a channel's queue. After Conch refuses a channel-wide post, the agent leaves the model alone for a minute for channel-wide questions there, or until a post succeeds. There are no background tasks in M1–M3.
- **[App]** Later, schedules are created by an authorized person and are visible, limited in number and easy to cancel.
- **Residual:** if the provider fails after it got the requests, a long outage can still use up the day's tokens. So can connections that hang, if the application's time limit isn't longer than the provider's. The agent is then silent until midnight UTC. Several people together can fill a queue. A buggy process can bypass its own caps. Set a spending limit with the provider too.
- **Tests:** concurrent calls at the cap; restart with an open reservation; missing usage data; a day boundary; provider outage.

## 6. Hosted models and consent

An ordinary agent bypasses the consent controls Conch plans for profiled bots, so the library must not make hosted use easy to enable by accident.

- Local means a literal loopback or private address, or `localhost`. Link-local, cloud metadata and unspecified addresses are refused. A DNS name counts as hosted, because its address can change.
- The name `localhost` can be redirected by the hosts file or DNS, so every connection to a local endpoint is checked again, by address, as it is made. Connections to hosted endpoints are checked for the refused addresses in the same way.
- **An address can't prove where text ends up.** A gateway on the same machine may forward to a hosted service. The operator therefore declares local or hosted, and the library refuses only declarations that are plainly wrong. Disclosure repeats the operator's declaration.
- **Ollama can be such a gateway:** a local server passes its cloud models on to ollama.com. On a local endpoint, the Ollama adapter refuses names tagged as cloud models, and sends a name with which the server refuses a renamed one too. Servers too old to know that form refuse every model ([COMPATIBILITY](COMPATIBILITY.md#model-servers-tested)). The OpenAI-compatible adapter can check only the name, so don't use it to reach Ollama.
- Hosted endpoints need HTTPS even on this machine, so a local gateway that forwards to a hosted model needs a certificate the system trusts.
- A hosted provider won't start unless configuration names that exact destination: scheme, host, port and path. Changing the endpoint voids the opt-in. RPG keeps its existing `allow_hosted = true` setting, which its adapter applies to the endpoint in the same file. That is weaker, but it keeps current configurations working and rollback simple.
- The operator must tell the channel. The library answers a fixed disclosure command with the model, the destination and whether it is hosted, without calling the model.
- This is weaker than ADR-023, where the server enforces consent. It doesn't replace the per-channel opt-in or the author veto.

## 7. Security gates

| Change | Gate |
|---|---|
| Triggers, claims, prompt envelope, transport, provider HTTP, secrets | A test that fails without the change, plus an independent security review |
| New runtime dependency, new outbound destination, new kind of stored data | Owner sign-off |
| Tools, approvals, scheduling, shared memory, multi-agent, voice | Owner-approved design and threat-model update first |
| Release | Security review of the diff since the last release |
| Anything in Conch or Conch RPG | That repository's own process |

## 8. Reporting

Report vulnerabilities through [GitHub private vulnerability reporting](https://github.com/njdaniel/conch-agents/security/advisories/new), not in a public issue.

## 9. Tests for each control

Framework controls that apply to Milestone 1. Rows with no Milestone 1 test say why.

`TestLive` in `examples/reference` also runs a whole agent, as its own process, against a real Conch. It covers T2, T3 and T6 to T9 where the server matters: at most one answer across restarts, and a kill while the model is busy; no answer in a channel that it wasn't given, to a whisper, on a net or to another agent; each permission of the manifest taken away; Conch's rate limit; a revoked credential, a person's and another agent's; no text or token in the log or the state; and the setup guide's Conch commands, word for word.

| Threat | Control | Tests |
|---|---|---|
| T1 | Nonce envelope, tag removal, fixed rules | `core`: `TestInjectionCorpus`, `TestPromptLayout`, `TestRemoveTags`, `TestLookalikesHaveOneMeaning`, `TestSafetyRulesCantBeRemoved`, `TestNewPromptRefuses`, `FuzzBuild`, `FuzzRemoveTags`, `TestRemoveNonce`, `TestRemoveNonceWithAnyCharacterInside`, `FuzzRemoveNonce`; `runner`: `TestPromptNonceIsNew`, `TestReplyHasNoPromptTag` |
| T1 | Output can't mention people, and is cleaned and capped | `core`: `TestCleanReply`, `TestCleanReplyAgainstConchMentions`, `TestCleanTextDropsInvisible`, `TestCutReplySaysSo`, `FuzzCleanReply`; `runner`: `TestAnswersOnceInTheThread`, `TestAnswerAtTheLengthLimitSaysSo` |
| T2 | One invocation stays in one scope | `core`: `TestScopesNeverMix`, `TestScopeKey`; `state/sqlite`: `TestScopesOfOthersAreRefused`; `runner`: `TestPromptHoldsOnlyWhatTheAskerCanSee`; `state/statetest`: `Run`; `transport/memory`: `TestTwoCommunitiesReuseIDs` |
| T2 | History bound, guests, people who left | `core`: `TestCanSee`, `TestHistoryBound`, `TestBoundContext`; `runner`: `TestPromptHoldsOnlyWhatTheAskerCanSee`, `TestPromptForSomebodyWhoLeft`, `TestAgentGetsBoundedContext` |
| T2 | Recreated and renamed channels | `runner`: `TestRefusalsEndTheAgent`, `TestMessageOfAnotherChannelEndsThisOne`, `TestNewestMessageOfAnotherChannelIsRefused`; `state/sqlite`: `TestRenamedChannelKeepsItsState`, `TestOpenRefusesAnotherOwner` |
| T3 | Only an agent's credential starts, and it stays the same one | `runner`: `TestOnlyAnAgentsCredentialStarts`, `TestIdentityIsCheckedAgain`, `TestAnotherIdentityEndsTheAgent` |
| T3 | No call to an admin or approval route | `core.Transport` has no such method. `transport/conch`: `TestSuite` compares the routes called with the allowlist. The test helper `internal/livetest` does use admin routes, only on servers that it started itself |
| T4 | Models get no tools | `core.ChatRequest` has no field for them |
| T5, T7 | No text, name, prompt or key in logs or state | `runner`: `TestNoTextOrSecretIsLoggedOrStored`; `core`: `TestTextIsNotPrinted`, `TestPromptTypesPrintNoText`, `TestErrorsCannotHoldText`; `state/sqlite`: `TestNoTextIsStored`; `secret`: `TestSecretIsRedacted`, `TestReflectionFindsNoText` |
| T6 | Hostile provider responses | `internal/boundedhttp`: `TestEndlessBodyStopsAtLimit`, `TestDeadlineCoversDripping`, `TestMalformedAnswers`, `TestCompressedBodyIsNotExpanded`, `TestRedirectsAreNotFollowed`; `provider`: `TestFailures` |
| T6 | A revoked credential stops the agent | `runner`: `TestRefusalsEndTheAgent`, `TestRefusedCredentialEndsEveryChannel` |
| T2 | A reply reaches only the audience of the question | `transport/transporttest`: `replyNeverWidens`, `whisperReaderLeft`, run by `TestSuite` in `transport/conch` and `transport/memory`, and against a real Conch by `TestLive` in `internal/livetest` |
| T2, T6 | Answers from Conch that are malformed, unknown or about another channel | `transport/conch`: `TestStrangeMessages`, `TestUnknownAudience`, `TestStrangePages`, `TestStrangeLists`, `TestEmptyPageOfAnotherChannel`, `TestRefusals` |
| T9 | An answer that a read limit stops after the claim is not posted later | `transport/conch`: `TestReadLimitAfterTheClaim` |
| T9 | A doubtful answer doesn't count as a missing message, and an answer goes only to the message it was written for | `transport/conch`: `TestDoubtfulAnswersAreNotNotFound`, `TestReplyToAnotherMessageWithTheSameID` |
| T10 | One message, or one hostile answer, can't block a channel or use up memory | `transport/conch`: `TestDeepPayload`, `FuzzFlatten`, `TestHugeMessages`, `TestSlowPagesShrink`, `TestRunnerGetsPastSlowPages`, `TestPollsKeepTheSizeOfRecent`, `TestSizesAreSeparate`, `TestManyTinyItems` |
| T7 | Secret files, and keys kept to one host | `secret`: `TestFilePermissions`, `TestPermissionsAreOfTheOpenedFile`; `provider/openai`: `TestRedirectKeepsTheKey`, `TestTraceCannotSeeTheKey`; `transport/conch`: `TestPlainHTTPStaysLocal`, `TestRedirectKeepsTheToken`, `TestTraceCannotSeeTheToken`, `TestNothingPrintsTheToken` |
| T8 | Agents ignored by default, and a cap on turns | `core`: `TestTriggerVectors`, `TestTwoAgentsStop`, `TestDoubtfulMessageIsNotAPerson`; `runner`: `TestAgentsAreIgnoredByDefault`, `TestTwoAgentsStop`, `TestUnbroken`, `TestGapHidesThePerson` |
| T9 | At most one reply, across crashes and lost answers | `runner`: `TestCrashAtEveryStep`, `TestLostReplyIsNotPostedAgain`, `TestFailureAfterTheClaimIsFinal`, `TestStrangePages`, `TestNoClaimDuringShutdown`; `state/sqlite`: `TestKilledAtEveryStep`, `TestKilledAtAnyMoment` |
| T9 | Edited and removed messages are read again before the claim | `runner`: `TestMessageThatChangedWhileItWaited`, `TestMessageIsReadAgain`, `TestFailedRootLookupIsRetried` |
| T9 | Channel history that went backwards, and answers that only look like it | `runner`: `TestHistoryWentBack`, `TestRestoredToAnEmptyChannel`, `TestRestoredToAfterTheCursor`, `TestStaleAnswerKeepsTheClaims`, `TestNothingIsTakenInWhileTheHistoryIsUnchecked`, `TestEmptyChannelKeepsTheClaims` |
| T9 | One process per state file | `state/sqlite`: `TestSecondProcessIsRefused`, `TestLostConnectionEndsTheStore`, `TestHardLinkIsRefused`, `TestReplacedFileStopsClaims`, `TestAbandonedTransactionIsRolledBack` |
| T9 | A claim survives a power cut and tampering | `state/sqlite`: `TestOwnFileIsDurable`, `TestUndurableDatabaseIsRefused`, `TestTriggers` (the settings; no test cuts the power) |
| T7 | The state file is private, and a file of something else is left alone | `state/sqlite`: `TestFileIsPrivate`, `TestRefusedFileIsUnchanged` |
| T10 | Limits on work, rate and size | `core`: `TestLimitsAreRequired`, `TestRateWindow`, `TestBackoff`; `runner`: `TestLimitsOnMessages`, `TestConcurrencyLimit`, `TestRetryAfterIsHonoured`, `TestProviderIsLeftAloneWhenItAsks`, `TestOutageIsNotTriedByEveryQuestion`, `TestStoppedCallIsNotAnOutage`, `TestTimeoutsPauseOnlyBriefly`, `TestContentCannotCauseAPause`, `TestWhispersAndThePostPause`, `TestNoModelCallsWithoutLeaveToPost` |
| T10 | Daily token cap | `core`: `TestChargeTokens`, `TestDay`; `state/statetest`: `RunBudget`; `state/sqlite`: `TestBudgetSurvivesARestart`; `runner`: `TestDailyTokensWithConcurrentCalls`, `TestDailyTokensSurviveARestart`, `TestCallOverMidnight`, `TestFailedCallStaysCharged`, `TestUnsentCallIsNotCharged`, `TestUnderreportedUsageIsCharged` |
| T10 | People can stop work, and shutdown ends it | `core`: `TestCommand`, `TestMayStop`; `runner`: `TestStopWhileTheModelIsRunning`, `TestStopOnTheSamePageComesFirst`, `TestWhoCanStop`, `TestStopJustBeforePosting`, `TestStopAfterTheClaim`, `TestStopIsNotHeldUp`, `TestStopFoundAheadCoversTheRestOfThePage`, `TestStopWithoutTheMemberList`, `TestStopBySomebodyWhoLeft`, `TestShutdownAndDeadlineCancelWork` |
| Section 6 | Hosted models need an opt-in, and local ones are local | `provider`: `TestHostedOptIn`, `TestLocalDeclaration`, `TestLocalEndpointIsCheckedWhenDialling`; `runner`: `TestHostedModelNeedsAnOptIn`; `provider/internal/wire`: `TestCheckModel` |
| Section 6 | Disclosure without a model call | `runner`: `TestModelCommandDoesNotCallTheModel` |
