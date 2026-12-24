# Compatibility and releases

**Status: policy accepted on 2026-12-22.**

## Versions examined

| Project | Commit | Date | License | Notes |
|---|---|---|---|---|
| Conch | [`90e9dde`](https://github.com/njdaniel/conch/tree/90e9dde220b517eb9ecb58e323320be0ae1c2399) | 2026-12-19 | AGPL-3.0 | alpha.33 |
| Conch RPG | [`91dc2a3`](https://github.com/njdaniel/conch-rpg/tree/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0) | 2026-12-16 | MIT | 0.1.0 |

## Supported combinations

Only combinations that were tested are listed.

| Conch Agents | Conch | Go | System |
|---|---|---|---|
| 0.1.0 (2026-12-23) | [`90e9dde`](https://github.com/njdaniel/conch/tree/90e9dde220b517eb9ecb58e323320be0ae1c2399) (alpha.33) | 1.26 and 1.27 | Linux on amd64 |

A daily job also tests `master` against Conch's `main`. That gives early warning of a change, and isn't a promise of support.

## Conch routes used in M1–M2

| Route | Manifest needs | Purpose |
|---|---|---|
| `GET /v1/whoami` | – | Confirm the credential is an agent |
| `GET /v1/channels` | – | Match channel names to ids |
| `GET /v2/channels/{channel}/messages` | `messages.read`, channel `read` | Events and recent context |
| `POST /v2/channels/{channel}/messages` | `messages.post`, channel `post` | Thread replies |
| `GET /v1/channels/{channel}/members` | `messages.read`, channel `read` | Author kind, history bound |
| `/v1/sessions`, `/v1/runs`, `/v1/interventions` (B5, optional) | `sessions.manage`, `runs.manage` | Presence and cancel |

RPG's [contract page](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/conch-integration.md) documents the message, member and `whoami` routes. The channel list is new for RPG. The server address may include a path, because ADR-024 plans `/c/<slug>/` routes. Existing root routes stay on the default community.

`transport/conch` calls exactly the first five, and a test compares the calls with this table. What to know when using it:

- **Channels are found by name.** Conch's routes take a name, which can come to mean another channel. The client compares the channel id in every message, and asks for the channel list with each call. If the name means another channel, the call fails as `scope_changed`. A renamed channel isn't followed.
- **Requests for each call.** A poll that finds nothing takes two, of which one counts towards a rate limit on `messages.read`. One with messages normally takes three, two of them counted, because the authors' kind and history bound come from the member list. Very large messages can add two more, both counted. A reply reads the message and its thread again first: up to five counted reads for a whisper.
- **Addresses.** Plain `http` is accepted only to loopback and private addresses, checked on every connection. Everything else needs `https`, including shared addresses such as Tailscale's `100.64.0.0/10`. A path in the address becomes the community in the scope, so changing it starts with fresh state.
- **Names ending in `.local`** may not be found (`unknown_host`), because Go's own resolver doesn't use mDNS.
- **Very large messages.** The client accepts 8 MiB per answer, which any one message fits in, and asks for fewer messages if a page is larger or takes longer than the timeout. The context for an answer can then hold fewer messages. It tries ten times as many again a minute after the smaller size has worked. For context that is one step for each answer, so the next few after a slow spell can have less of it. A single message that takes longer than the timeout does hold up its channel, so on a slow link choose a longer one. The runner ends each call after 30 seconds in any case.
- **An audience kind that Conch adds later** makes a message unreadable: it is skipped, never taken for channel-wide. Any other missing or malformed field that the client needs fails the call, normally as `bad_response`. Only an unknown principal kind is accepted, as neither a person nor an agent.
- **"Not found"** is reported only if Conch itself says so, with a code this client knows, and nothing else in the same call contradicts it. The runner forgets claims because of it. One gap is left: if a channel is renamed, or the agent removed from it, while a question is being prepared, both answers agree and that question may stay unanswered.

## Model servers tested

Only versions that were really run are listed. The offline tests cover both adapters against local fake servers.

| Adapter | Server | Model | Date | Covered |
|---|---|---|---|---|
| `provider/ollama` | Ollama 0.32.0 | `llama3.1:8b`, on the CPU | 2026-12-22 | An answer with token counts, one cut off by its limit, a prompt that doesn't fit, a missing model |
| `provider/ollama` | Ollama 0.32.0 | `llama3.1:8b`, on the GPU | 2026-12-23 | The reference agent on a real, disposable Conch: a question, a follow-up that needed the context, and an attempt to make it mention someone and show its instructions |
| `provider/openai` | None yet | – | – | Offline tests only |

To repeat the Ollama test, run `CONCH_AGENTS_OLLAMA_MODEL=llama3.1:8b go test -count=1 -run RealOllama ./provider/ollama`. It keeps the model off the GPU and unloads it afterwards.

- **Ollama can forward to its cloud.** On an endpoint declared local, a model whose tag is `cloud` or ends in `-cloud` is refused. A cloud model can also have another name, so the adapter sends a full tag followed by `:local`, such as `m:latest:local`. Ollama 0.32.0 then finds an ordinary local `m`, and by its source refuses a cloud model. Ollama 0.17.7 doesn't know the suffix and refuses every such name as invalid, so the adapter can't be used with it on a local endpoint. In the source, the suffix first appears between 0.17.7 and 0.18.0. The `openai` adapter can check only the name, so don't use it for Ollama.
- **Prompts that are too long.** The `ollama` adapter turns off Ollama's silent shortening, so such a prompt fails as `refused`. With other servers this depends on the server.
- **Reasoning.** Separate reasoning fields are ignored. A reply with a known reasoning or tool-call tag in its text, such as `<think>` or `<tool_call>`, fails as `bad_response`: set the server to separate them. A plain opening tag directly between backticks or quotes is allowed, so that a reply can write about one. A closing tag, or any tag elsewhere in prose or in a code block, is not. Reasoning without a known tag can't be recognised.

## How Conch changes are caught

1. **Offline tests** use the in-memory fake and run on every change.
2. **Fixture tests** check out Conch at the commit in [`CONCH_COMMIT`](../CONCH_COMMIT) and parse its golden files, including the mention table.
3. **Live tests** build `conchd` and `conch` at the pinned commit, start disposable servers and run the shared transport suite against them. The reference agent is tested the same way, as its own process.
4. **A scheduled job**, `conch-main.yml`, repeats 2 and 3 every day against Conch's `main`. It is separate from CI, so a failure is reported by GitHub but blocks nothing here.

To run the live tests, use `make test-live`. It needs a POSIX shell, and network access to download Conch and its modules the first time. Each server listens on a free port of `127.0.0.1` and keeps its data in a new temporary directory. It gets none of your environment, so it can't find an installed Conch. The server is stopped and its directory deleted when the test process ends, even if that was killed. Only killing the small shell that watches over it, or a power cut, can leave a `conch-agents-live-*` directory behind.

Two parts of the suite run only against the in-memory fake: guests, which Conch removed on 2026-10-30, and answers that get lost on the way.

A new Conch field is ignored. A missing or changed field that the library needs is an error, never a guess. An unexpected refusal is reported and not worked around.

## Relationship to profiled bots

The library doesn't send `in_reply_to` or `bot_revision`, and doesn't support a principal with a bot profile. Since [conch#2925](https://github.com/njdaniel/conch/issues/2925) and [conch#2926](https://github.com/njdaniel/conch/issues/2926) merged on 2026-12-22 (after the commit examined above), a profile attached to one of these agents makes Conch refuse its history and member reads. The agent then stops with `bot_profile` rather than retrying. Support would be a second transport, decided separately.

## Versioning

- The library supports the two newest Go releases, as Go itself does. Today those are 1.27 and 1.26. CI tests both, and `go.mod` names the older one as the minimum.
- Semantic versioning. Before 1.0, a minor version may break the API, and the changelog says how to migrate.
- 1.0 requires two applications in regular use and a completed security review.
- Conformance vectors carry their own version. A changed expectation is a breaking change.
- Applications pin a version in `go.mod`; `go.sum` checks its contents. A breaking release after 1.0 changes the module path, as Go requires. Security fixes go to the latest minor version.

## Upgrade and rollback

- The state database has a schema version for each component: one for the library, and one for each set of tables that an application adds. They change separately, in the `conch_agents_components` table.
- Upgrades are applied forward, all in one transaction. A copy named `<file>.backup-v<library's version>-<code>` is made first, readable only by its owner. The code stands for the versions of all components, so another attempt at the same upgrade replaces the copy instead of adding one. If an upgrade fails, the database is unchanged and the copy stays. The library never deletes it: do so once you no longer need to go back.
- Older code refuses a newer state file instead of guessing. It also refuses a file with a component that it doesn't know.
- To go back, stop the agent, delete any `-journal` or `-wal` file beside the database, put the copy in its place and start the older version. The copy doesn't have the claims made since the upgrade, so the next point applies.
- Claims are deleted only after Conch was restored from a backup, so the state file grows slowly: 2,000 of them took about 140 KB.
- Restoring an old state file can repeat replies to recent messages. Wait longer than the trigger age limit before restarting, or start from the newest message.
- RPG stays on its Python version until its Go rewrite (M3) is proven. The rewrite must open an existing campaign database, and going back to Python must be tested with a real configuration, including a hosted one.
