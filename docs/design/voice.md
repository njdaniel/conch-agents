# Voice for agents (#6)

**Status: accepted as the direction on 2026-12-22, nothing built.** Each step still needs the owner's go-ahead. [CONTRACTS.md](CONTRACTS.md) holds the shared rules and wins over this page. Milestones 1 and 2 get only the small requests in its §9; voice adds none. Conch sources are read at [`90e9dde`](https://github.com/njdaniel/conch/tree/90e9dde220b517eb9ecb58e323320be0ae1c2399); the voice files are unchanged at `e7881fb` (2026-12-22). External pages were read on 2026-12-22.

Labels: **[M]** measured by us, **[P]** published, **[E]** estimated.

## 1. Summary

- **Use a pipeline: streaming speech-to-text, then the existing text agent, then streaming speech.** Fall back to text where the speaker agreed to it.
- **Start with push-to-talk.** Conch already uses it, and releasing the key marks the end of a turn more reliably than a model can.
- **No cgo is needed.** Media can run in the one Go process. The only extra process is a local speech server that the operator runs, as they already run Ollama.
- **The latency goals are only partly feasible.** A median under 800 ms is realistic with everything local on the RTX 4090, an 8B model and a prompt of at most 2,500 tokens. Even that has only 37 ms to spare. It isn't realistic at p95, on the CPU server or with a hosted model. 400 ms is not a target.
- **Conch blocks this today.** It refuses agents in voice, and its two plans for agent voice disagree about consent (§2.3).

## 2. What is needed, and what exists

### 2.1 Consumers

| Consumer | Needs | When |
|---|---|---|
| RPG | Distinct narrator and character voices; hears players only when invited ([its phase 6](https://github.com/njdaniel/conch-rpg/blob/91dc2a3d370c9f20e16a6ccd2bfa79b7d0ce41e0/docs/ROADMAP.md)) | After its Go rewrite (M3) |
| Personal | One person asks and hears an answer | After M4 |
| Projects, community agents | Meeting help, or an answer when addressed | No demand yet |

No application needs this now. RPG or Personal should be the first real consumer.

### 2.2 How Conch voice works

| Area | Today | Consequence for an agent |
|---|---|---|
| Media | LiveKit only, optional; `conchd` is the sole authority ([ADR-004](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/adr/ADR-004-voice-via-livekit.md)) | Join as a LiveKit participant, only with a token from `conchd` |
| Agents | Refused with 403, whatever the manifest says ([voice.go](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/internal/server/voice.go)) | Nothing can run against a real Conch yet |
| Session | `POST /v1/channels/{c}/voice/session` returns a token that expires in 15 s. Identity is `p<principal id>`. Microphone only, no data messages ([control plane §4](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/voice-control-plane.md)) | Ask for a session just before each connection. Never store a token |
| Revocation | LiveKit refreshes its own tokens, so `conchd` **rotates the room** (§5) | On `ROOM_DELETED`, ask `conchd` again. Never rejoin with a LiveKit token |
| Rooms | One per audience. Only channel-wide rooms exist; nets are designed, not built | One room is one `Scope`. Never bridge two |
| Talking | Push-to-talk by default, as mute and unmute of a published track. Clients report each start and stop, and `conchd` records unreported speech ([conch-voice §6](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/conch-voice.md)) | The agent must report its own speech too |
| Private calls and DMs | Agents refused (ADR-017) | "Private conversation" means a private channel with one person |
| Recording | "Audio is not recorded" (ADR-004) | No recording feature here |

`conch-voice` is a Rust client for people: AGPL, tied to audio devices and a talk key. We neither copy nor drive it. By its measurements, a talk press reaches a listener in 14–80 ms, and the path itself takes 32–87 ms on loopback [P: Conch].

### 2.3 What an agent needs from Conch

The first five are planned in [Permissions v2 phase B4](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/permissions-v2/03-design.md), which isn't built.

1. `voice.join`, with separate `voice_talk` and `voice_listen` grants per channel.
2. An agent mark in every client that the agent can't change.
3. Room rotation when an agent loses access.
4. The voice routes opened to granted agents. B4 doesn't name the transmit-report route; it must be included.
5. Audit rows for real joins and leaves.
6. **Consent per person, enforced by the server.** Not solved; see below.
7. The voice freeze lifted (conch#2641), and the voice-bot ADR (conch#2937).

**Conch's two plans conflict.** The owner has to choose.

- [ADR-023's design §2.7](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/server-chatbots.md) (accepted as N15) says a bot receives only the tracks of people who accepted, through grants that `conchd` controls.
- Permissions v2 A4 says an agent is "like a person": one switch, and it receives everything, screen shares included.

**The mechanism §2.7 names doesn't exist in that form.** LiveKit's [room API](https://github.com/livekit/protocol/blob/main/protobufs/livekit_room.proto) lets a server subscribe someone to a track. We found no call that caps what a participant with `canSubscribe` may choose for itself. A per-track allow list does exist, but the *publishing client* sends it ([rtc protocol](https://github.com/livekit/protocol/blob/main/protobufs/livekit_rtc.proto)). Conch's own notes say neither is a boundary.

**Proposal for conch#2937: an "ear room" for each listening agent.** It uses controls Conch has already tested, but the whole has not been tried.

- In the channel room, the agent's token can publish but not subscribe. It can speak and hears nothing.
- `conchd` creates a second room for the pair (channel, agent). The agent may only subscribe there.
- A person who consents gets a publish-only token for it. While they hold the agent's talk key, their client sends their microphone to **both** rooms. Nobody can speak to the agent in secret, and the consent text says so.
- **While that key is held, the client mutes room playback.** Otherwise the microphone could pick up a remote person who never consented, and the transcript would name the wrong speaker.
- `conchd` stores the consent. Withdrawing it removes the person and rotates the ear room. The "can hear you" indicator comes from `conchd`, so the agent can't fake it.

**Listening ships only with clients that do all of this.** `conchd` should issue ear-room tokens only to client versions that declare it. That declaration is the client's honesty, not a boundary.

**Required test:** a remote person who hasn't consented speaks a sentinel phrase all the time that a consenting person, on loudspeakers, holds the agent's key. The phrase must never appear in the transcript. Repeat with each supported client.

| Option | Enforced by | If a client is old or fails | Cost |
|---|---|---|---|
| **Ear room** (recommended) | Tokens and room membership | The agent hears nothing | Client work; a second upload of about 32 kbit/s [E] while the key is held |
| Publisher allow list | LiveKit, at the client's request | The agent hears them, because the default is allow-all | Client work |
| Everything, as A4 | Token | Not applicable: no individual consent | None |

## 3. Recommended architecture

### 3.1 Components

```mermaid
flowchart LR
    subgraph Conch
      C[conchd: tokens, consent, roster]
      L[LiveKit]
    end
    subgraph AGENT["Agent process, Go"]
      M[Media: one decoder per person]
      T[Turn controller: rules, no I/O]
      R[Runner: claim, limits, context, model, clean]
      S[Speaker: clause queue, encoder]
    end
    V[Speech server, loopback]
    P[LLM provider]
    C -->|short token| M
    L -->|consented tracks| M
    M --> T
    M -->|PCM| V
    V -->|text| T
    T -->|Turn| R
    R <--> P
    R -->|clean clauses| S
    S <-->|text to audio| V
    S --> L
```

The controller does no I/O. The speaker never sends more than one frame ahead, so it can stop at once. The speech server never sees a Conch credential, id or name.

### 3.2 cgo, extra processes and dependencies

**cgo: not needed.** `livekit/server-sdk-go` v2.20.1 builds and links statically with `CGO_ENABLED=0` [M]. Its optional `pkg/media` helper does not build that way, because it wraps libopus [M]. We skip it and read RTP packets directly. [`pion/opus`](https://github.com/pion/opus) v0.2.0 encodes and decodes in pure Go.

| Check [M] | Result |
|---|---|
| Static client linked with the LiveKit SDK | 21.9 MB, 71 modules |
| Static client linked with Pion WebRTC only | 7.9 MB, 22 modules |
| Opus encode, 20 ms mono at 32 kbit/s | 81–90 µs, 0.45% of a core |
| Opus decode of those packets | 17–26 µs, 0.13% of a core per speaker |

Ryzen 7 7700X, one core, on a busy machine. Method and raw results are in [benchmarks/design/voice](../../benchmarks/design/voice/README.md). Only CELT packets were measured; real clients may also send SILK and hybrid ones. The clients never connected to a LiveKit server.

**The smallest honest exception has two parts:**

1. **New Go dependencies**, in a separate Go module, `voice/`. A text agent never downloads or links them.
2. **One speech server, run by the operator on loopback.** Practical runtimes for these models are native code. It has the same status as Ollama (CONTRACTS §1). If it stops, text still works.

ADR-023 wants `conch-bots`' media client in its own process. If conch#2937 requires that here too, `voice/` can become a child process that holds only the LiveKit token.

### 3.3 Interfaces

```go
package voice

type Transcriber interface { // one stream per person per press
	Open(ctx context.Context, f Format) (Transcription, error)
}
type Transcription interface {
	Write(pcm []int16) error
	Events() <-chan Transcript // Partial or Final
	Commit() error             // end of turn: flush now
	Close() error              // discard
}
type Synthesizer interface {
	Voices() []VoiceInfo // id, licence, source
	Speak(ctx context.Context, voiceID, clause string) (io.ReadCloser, error)
}
type Room interface {
	People() []Speaker // Conch principal and consent, from conchd
	Audio(p int64) (<-chan Frame, error)
	Say(ctx context.Context, pcm io.Reader) error
}
```

All three have mocks.

### 3.4 A turn, step by step

1. A consenting person presses the agent's talk key. LiveKit reports the track unmuted. If the agent is speaking, it stops (§3.6).
2. Audio is decoded, resampled to 16 kHz and streamed to the speech server.
3. The key is released. The agent commits and gets the final text.
4. The controller applies its gates (§3.5). Speech that fails one ends here, with no Work and no model call.
5. A **Turn** that passes records who was present, from `conchd`'s roster. It becomes one Work, and `StartWork` commits the claim **before** the model is called. Membership is checked.
6. The prompt is built within CONTRACTS §5's limits. An earlier Turn enters it only if everyone now present was there, and only if its destinations allow this model.
7. The reply streams from the model and is cut into clauses. Each is cleaned before synthesis: no markup, links or control characters. A clause that fails is dropped and ends the turn.
8. Membership and presence are checked again. If someone joined and the prompt held earlier Turns, the reply is dropped. Otherwise the speech **Action** is recorded as `started`, and the first clause plays while the rest is still being written.
9. The agent reports speech start and stop to `conchd`. `End` and `Finish` record the result. The agent's own answers, spoken or posted, keep the destination limits of the Work that made them. A reply that was cut short enters the conversation's history only up to what was played.

**How a turn maps to Work.** The kind and key are in CONTRACTS §3.

| Field | Voice value |
|---|---|
| Voice session id | 128 random bits, new at every join. Never a LiveKit room name, which must not be stored |
| Turn number | Counts up within the session, once per accepted turn |
| Scope | The voice room's channel and audience |
| `for_person` | The speaker's PersonRef, from the track identity |
| Deadline | 30 s after its Work starts running |
| Grant | The operator's voice Grant: read tools at most |

A turn that has to wait stays in memory in the controller. It becomes Work only when it can start, so a turn that waited too long writes nothing.

| What happened | Action | Work |
|---|---|---|
| Whole reply spoken | `succeeded` | `done` |
| Stopped after some speech: interruption, withdrawal or synthesis error | `succeeded` | `done`, reason `cut_short` |
| Interrupted, consent withdrawn or person left before any speech | None | `cancelled` |
| Too late, already answered, or someone joined (step 8) | None | `dropped` |
| Speech or model error before any speech | None | `failed` |
| **Agent restarted while speaking** | `unknown` | `unknown`. Never spoken again |
| Agent restarted before the Action started | None | `failed` |

**Voice Work never waits for an approval or a confirmation.** Speech can only ask. The agent posts the proposal, if the next paragraph allows a text answer, and otherwise asks the person to type the request. Its voice Work ends there. The person's thread reply (CONTRACTS §4) starts new `message` Work, and any approval belongs to that. A spoken "stop" stops the speech, not a task. A spoken "remember" makes a candidate at most.

**A text answer to a spoken question** needs the speaker's agreement to post, given with their consent or on screen for that answer. It also needs `Post` (AUT-6) and a Grant that names the channel. Until conch#3207 is settled it is allowed only in dedicated or private channels. Without all of these, a failed spoken reply ends silently with the state shown. The same holds for the short notice after a restart.

Partial transcripts may warm the prompt cache on a destination the speaker accepted. They never cause a claim or an action. In phase 1 the Origin is `message`: the text reply is posted as usual, and reading it aloud is a second Action.

### 3.5 When to speak

```mermaid
stateDiagram-v2
    [*] --> Paused
    Paused --> Idle: joined, consent present
    Idle --> Hearing: consented track opens
    Hearing --> Deciding: end of turn
    Deciding --> Idle: a gate says no
    Deciding --> Thinking: addressed
    Thinking --> Waiting: first clause ready
    Waiting --> Speaking: nobody is talking
    Waiting --> Idle: too late, or a person answered
    Thinking --> Idle: person talks again
    Speaking --> Yielding: person talks, or muted
    Speaking --> Cooldown: finished
    Yielding --> Cooldown
    Cooldown --> Idle
    Idle --> Paused: consent gone or paused
```

The gates run in order. The first "no" wins, and none calls a model:

| # | Gate | "No" when |
|---|---|---|
| 1 | Authority | Not in the roster, no consent for this destination, or an agent |
| 2 | Room | Paused, muted by a moderator, or reconnecting |
| 3 | Content | Under 300 ms, empty, or matches the agent's own recent speech |
| 4 | Limits | Rate, budget or speaking-time cap reached |
| 5 | Addressed | No agent talk key, no name at the start or end, and not a follow-up |
| 6 | Floor | A person is talking; wait, and give up after 4 s |

- **Pressing the agent's talk key is the strongest signal.** It needs no name detection, which speech recognition often gets wrong.
- **A follow-up** is the same person speaking within 8 s of the agent's reply to them.

| Mode | Behaviour | Phase |
|---|---|---|
| Speak only | Reads out replies to text requests. Hears nothing | 1 |
| Ask | Answers only the agent's talk key | 2 |
| Addressed | Also answers its name and follow-ups | 3 |

**Several people.** Each has their own track, buffer and transcript, so overlap needs no separation. Requests are answered one at a time. A second one waits up to 10 s, then is dropped.

**Several agents.** This follows [multi-agent.md §3.11](multi-agent.md#311-voice-with-several-agents). One application has one spoken output, so its roles can't overlap; an interruption cancels the speaker's Work and its children. Across applications, the operator invites one speaking agent per room and others answer in text. An agent's speech never creates a Turn.

**The model.** CONTRACTS §5 has one model gate per process, with voice first. Voice may cancel a background call; that call is charged, runs once more and can't be interrupted again. Voice waits for a message reply already running: 400 tokens take about 2.8 s on an 8B model [E]. Another application's queue is invisible, and Ollama may serve one request at a time, so its call can hold up a turn. The latency promise assumes the model is free.

**Why not let a model decide when to speak?** Two 2026 benchmarks test this. On [MultiTalkBench](https://neurips.cc/media/neurips-2026/Slides/139602.pdf), the best speech model scored 13.15 against 68.74 for people [P]. [Duplex-MPE](https://arxiv.org/abs/2609.31948) found that systems which speak often tend to answer wrongly or fail to stay silent [P].

### 3.6 Hearing problems

- **End of turn.** Push-to-talk: key release. Open microphone (phase 3): 200 ms of silence from an energy detector, then the speech server's endpointing. [Smart Turn v3](https://github.com/pipecat-ai/smart-turn) is the candidate if people get cut off.
- **Interruption.** On a person's talk key: stop writing frames, mute the track, cancel synthesis and the model call. With an open microphone, lower the volume after 40 ms of speech and stop at 100 ms, so a cough doesn't end a reply.
- **Echo.** The agent never subscribes to itself. If a transcript shares 60% or more of its word triples with the agent's last 15 s of speech, it is dropped. Real cancellation belongs in the listener's client.
- **Who spoke.** The track's `p<id>` comes from a token `conchd` signed, so it names the *account*, not who is at the microphone. **No diarization and no voiceprints:** they would be guesses, and biometric data.
- **Other people's voices.** Muted playback (§2.3) covers remote people while the talk key is held. An open microphone has no such moment, so phase 3 can't rely on it. It needs headphones or echo cancellation that passes the same sentinel test.
- **Backpressure.** At most 10 s of undecoded audio per person. When full, the turn is dropped and the agent shows that it missed it. Late audio is never played.
- **Packet loss.** Gaps are concealed. If over 20% of a turn was lost, the agent asks for a repeat instead of guessing.

### 3.7 Failure and restart

| Event | Behaviour |
|---|---|
| Synthesis down or first clause over 3 s late | Text answer, if §3.4 allows it |
| Short network loss | The SDK resumes for up to 20 s, then disconnects and asks `conchd` for a session |
| Room deleted | Ask `conchd` once. If refused, stop |
| Same identity joined elsewhere | Stop and report. Never fight for the seat |
| Agent restarts | It does **not** rejoin by itself; an invitation is needed. Work ends as in §3.4 |
| Moderator mutes or removes it | Stop within one frame; don't unmute or rejoin |
| Consent withdrawn, or `conchd` can't confirm it | Close the stream and discard audio. **Purge that person's earlier Turns**, and cancel Work and children whose input holds them. Text already sent to a hosted model can't be recalled |

### 3.8 What people see

| State | Source | Shown as |
|---|---|---|
| In the room, an AI | `conchd` (`kind = agent`) | Agent mark, always |
| Can hear you | `conchd`, from the ear room | Icon beside each person who consented, and on your own microphone |
| Transcribing | Agent | "Turning your speech into text on *destination*" |
| Thinking, speaking | Agent; speaking checked by `conchd` | Status |
| Kept afterwards | Application's declaration, per channel | "Not kept" by default |
| Recording | – | Never: there is no such feature |

- **Joining:** by a person's invitation, inside the operator's allowed channels. The agent says once that it is an AI.
- **Consent:** asked per person and per channel. It names the agent, the purpose, and **every destination: the one that hears the speech, and the one whose model reads the transcript.** A Turn carries that list, so a role or child can't send it, or anything made from it, elsewhere (CONTRACTS §4). A new destination needs new consent. Late joiners start as "not heard", and declining has no penalty.
- **The consent text also says** that the room hears you too, that someone near your microphone may be picked up, and whether answers may be posted as text.
- **Withdrawal:** one click, at any time. A channel manager can pause or remove the agent.
- **Retention:** audio lives in memory for up to 10 s. Turns stay in memory for the last 20 or 10 minutes, whichever is less. Keeping a memory from one needs separate consent (#5).

## 4. Alternatives considered

### 4.1 Pipeline or native speech-to-speech

| | Pipeline (recommended) | Native speech-to-speech |
|---|---|---|
| Who spoke | Known from each track | Usually one mixed input |
| Memory, audience and guest limits | Same checks as text | Inside the model's session, hard to filter |
| Cleaning output | Before speech | After it was heard |
| Staying silent in a group | Rules | Weak (§3.5) |
| Expressiveness | Good, not great | Better |
| Local GPU memory | About 3 GB, chat model stays [E] | [Moshi](https://github.com/kyutai-labs/moshi) asks for a 24 GB card (PyTorch version); [NVIDIA VoiceChat 11B](https://github.com/NVIDIA/NeMo-Speech.cpp/blob/main/docs/s2s/README.md) for at least 16 GB [P]. The chat model must go |
| Hosted cost | Pay per request | [$0.05 per active minute for GPT-Live](https://developers.openai.com/api/docs/pricing) [P], listening included |
| Local licence | Permissive options | Moshi CC-BY 4.0, PersonaPlex NVIDIA Open Model License, VoiceChat OpenMDW-1.1 |

**Fallback order:** local speech, then text where allowed. Hosted speech is never an automatic fallback.

### 4.2 Others rejected

- **LiveKit Agents or Pipecat.** Capable and maintained, but built around Python and their own agent loop, state and tools. That would be a second framework.
- **LiveKit's turn-detector model.** Its [licence](https://huggingface.co/livekit/turn-detector/raw/main/LICENSE) allows use only with LiveKit Agents.
- **TEN VAD.** Its [licence](https://github.com/TEN-framework/ten-vad/blob/main/LICENSE) adds a non-compete clause.
- **cgo with libopus, whisper.cpp or sherpa-onnx.** Works, but breaks the static build, and a model crash would take the agent down.

## 5. Projects, libraries and research

| Project | Licence | Maintenance (Dec 2026) | Use |
|---|---|---|---|
| [livekit/server-sdk-go](https://github.com/livekit/server-sdk-go) v2.20.1 | Apache-2.0 | Active | **Use**, without `pkg/media`. Its current source needs Go 1.26.8 |
| [pion/opus](https://github.com/pion/opus) v0.2.0 | MIT | Active; this release is one week old | **Use**, behind a two-method interface. The normal encoder is CELT only, 48 kHz, 20 ms |
| [gopus](https://github.com/thesyncim/gopus), [go-opus](https://github.com/tphakala/go-opus) | BSD-3 | Active, few users | Backups. Gopus also has a pure-Go speech detector |
| [NeMo-Speech.cpp](https://github.com/NVIDIA/NeMo-Speech.cpp) v0.3.1 | Apache-2.0 | Active; new | **Use** as the GPU speech server: no Python, loopback by default, streaming recognition over WebSocket. NVIDIA points production users to NIM |
| [sherpa-onnx](https://github.com/k2-fsa/sherpa-onnx) | Apache-2.0 | Active | CPU recognition, and second source. Needs 1.13.4 or later for Nemotron ([note](https://openwhispr.com/blog/local-streaming-speech-to-text)) |
| [Pocket TTS](https://github.com/kyutai-labs/pocket-tts) v4.0.1 | MIT code | Active | **Use** for CPU synthesis; has a native binary |
| [Smart Turn v3](https://huggingface.co/pipecat-ai/smart-turn-v3) | BSD-2 | Active | Later. 94.3% accurate in English, 13–95 ms on CPU [P: [Daily](https://www.daily.co/blog/announcing-smart-turn-v3-with-cpu-inference-in-just-12ms/)]. Needs an ONNX runtime |
| [whisper.cpp](https://github.com/ggml-org/whisper.cpp) | MIT | Active | Reject for live use: Whisper works on whole segments |

### Models and voices

The licence of a *voice* can differ from that of its model.

| Model or voice | Licence | Verdict |
|---|---|---|
| [Nemotron Speech Streaming EN 0.6B](https://huggingface.co/nvidia/nemotron-speech-streaming-en-0.6b) | [NVIDIA Open Model License](https://www.nvidia.com/en-us/agreements/enterprise-software/nvidia-open-model-license/): commercial use allowed; ends if you remove safety guardrails without a substitute | **English default** |
| [Nemotron 3.5 ASR Streaming 0.6B](https://huggingface.co/nvidia/nemotron-3.5-asr-streaming-0.6b) | OpenMDW-1.1 | 40 language variants |
| [Kokoro-82M](https://huggingface.co/hexgrad/Kokoro-82M) | Apache-2.0. The card says it was trained on permissive audio and output of closed commercial TTS | Clean licence, but those vendors' terms are a question. Not the default |
| [MagpieTTS 357M](https://huggingface.co/nvidia/magpie_tts_multilingual_357m) | NVIDIA Open Model License. Five voices: four proprietary, plus LibriVox reader John Van Stan | **GPU default**, using the four NVIDIA voices. Avoid the fifth: he is a named, real person |
| [Pocket TTS without cloning](https://huggingface.co/kyutai/pocket-tts-without-voice-cloning) | CC-BY 4.0, plus a prohibited-use notice | **CPU default.** Published as the version without cloning |
| Pocket voices from VCTK (`anna`, `charles`, `mary` and others) and `alba` | [CC-BY 4.0](https://huggingface.co/kyutai/tts-voices) | Allowed, with attribution |
| Pocket voices from donations (`javert`, `marius`) and Voice-Zero (`bill_boerst`, `caro_davy`, `peter_yearsley`, `stuart_bell`) | CC0 | First two allowed. The last four carry real readers' names; avoid |
| Pocket voices **`cosette`** (Expresso) and **`jean`** (EARS) | **CC-BY-NC 4.0** | **Refused**, though they ship as built-in voices |
| Qwen3-TTS, Chatterbox | Apache-2.0, MIT | Built around cloning. Not used |

**Voice rules.** A profile holds only a *description* of a voice ([identity.md](identity.md)). The operator maps it to a voice on our list, which records each voice's licence, source and attribution. There is no upload, cloning or "sound like" option. Weights are never bundled.

**Disclosure law.** Law-firm summaries say the EU AI Act's duty to tell people they are talking to an AI has applied [since August 2026](https://www.goodwinlaw.com/en/insights/publications/2026/08/alerts-technology-dpc-eu-ai-act-transparency-obligations-now-in-force). The same source says synthetic audio must carry a machine-readable mark, with a grace period to 2 December 2026 for older systems; other sources give other dates.

**Unverified: whether any speech model chosen here marks its audio, or whether a mark survives Opus.** VOI-3 checks and records it for each voice, and VOI-11 can't ship until that is answered. This isn't legal advice; anyone offering this publicly should get some.

## 6. Resource use

### 6.1 Time to first audible reply

**Boundary:** from key release (or the last sound, with an open microphone) to the first agent sample *played* on that person's device. The figures are medians in ms, with the model free and warm. Nothing here has been run end to end.

**All local on the 4090**, by model and prompt size:

| Stage | 8B, 1,000 tokens | 8B, 2,500 | 14B, 1,000 | 14B, 2,500 |
|---|---|---|---|---|
| Release tail (native client; browser 200) | 100 [P1] | 100 | 100 | 100 |
| Up through LiveKit, mute event | 40 [P1] | 40 | 40 | 40 |
| Final transcript | 45 [P2] | 45 | 45 | 45 |
| Gates | 1 [E] | 1 | 1 | 1 |
| Four commits to disk | 16 [E0] | 16 | 16 | 16 |
| Membership, checked twice | 10 [E1] | 10 | 10 | 10 |
| Model's first token | 148 [E2] | 310 [E2] | 230 [E2] | 515 [E2] |
| Rest of the first clause, 15 tokens | 106 [E2] | 106 | 178 [E2] | 178 |
| First audio of the clause | 45 [E3] | 45 | 45 | 45 |
| Encode and pace | 20 [E] | 20 | 20 | 20 |
| Down, listener's jitter buffer, playback | 70 [E5] | 70 | 70 | 70 |
| **Total, push-to-talk** | **601** | **763** | **755** | **1,040** |
| With GPU contention, +100 [E] | 701 | 863 | 855 | 1,140 |
| Open microphone: tail becomes 215 | 716 | 878 | 870 | 1,155 |

**Other setups.** Only the stages that differ from the table are shown:

| Stage | 4090 speech, hosted LLM | 4 vCPU, hosted LLM | All hosted |
|---|---|---|---|
| Up | 40 | 40 | 60 [E] |
| Final transcript | 45 | 150 [E6] | 100 [E]–350 [P3] |
| First token | 375 [P3]–600 [E] | 375–600 | 375–600 |
| Rest of the clause | 150 [E] | 150 | 150 |
| First audio | 45 | 500–860 [E4] | 100–335 [P3] |
| Down | 70 | 70 | 100 [E] |
| **Total, push-to-talk** | **872–1,097** | **1,432–2,017** | **1,032–1,742** |

- **E0** autonomy.md measured 12.0 ms p50 and 26.2 ms p99 for *three* synced transactions on NVMe. Voice needs four before the first sound: start, next, propose and begin. A small server's disk may be slower.
- **E1** Two requests to `conchd` on the same machine at 5 ms each. Not measured.
- **P1** Conch's measurements and defaults ([conch-voice §3, §13](https://github.com/njdaniel/conch/blob/90e9dde220b517eb9ecb58e323320be0ae1c2399/docs/design/conch-voice.md)), on loopback, so a floor.
- **P2** [Softcery](https://softcery.com/lab/hosting-nemotron-asr-streaming-on-a-cpu): 45 ms to finalize with 80 or 160 ms chunks. Its server is a Ryzen 7500F; some of its runs used an M2. A 4090 computes a 160 ms chunk in [2.3 ms](https://github.com/NVIDIA/NeMo-Speech.cpp/blob/main/BENCHMARK.md).
- **P3** [Twilio's launch targets](https://www.twilio.com/en-us/blog/developers/best-practices/guide-core-latency-ai-voice-agents): 350 ms recognition, 375 ms first token, 100 ms synthesis. These are targets, not measurements. [Picovoice](https://picovoice.ai/docs/benchmark/tts/) measured 335 ms for ElevenLabs streaming. The 100 ms recognition and 600 ms first-token ends are **our assumptions**.
- **E2** Tokens divided by speed, plus 40 ms overhead [E]. Speeds are [Hardware Corner's](https://www.hardware-corner.net/gpu-llm-benchmarks/rtx-4090/) for Qwen3 at Q4 and 4K context [P]: 8B at 9,250 prompt and 141 output tokens per second, 14B at 5,265 and 84. No prompt cache is assumed.
- **E3** NeMo-Speech.cpp's HTTP synthesis isn't streamed. 2.5 s of speech at 60× real time is 42 ms. Its streaming benchmark gives first audio in [9 ms](https://github.com/NVIDIA/NeMo-Speech.cpp/blob/main/BENCHMARK.md) [P].
- **E4** Pocket's 200 ms at 6× real time on an M4, scaled to 2.4× ([4 vCPU VM](https://github.com/kyutai-labs/pocket-tts#running-on-gpu)) and 1.4× ([4-core Xeon](https://raw.githubusercontent.com/gauravvij/kokoro-tts-vs-supertonic-3-tts/main/results/benchmark_report.md)).
- **E5** 10 network, 40 for Conch's target buffer, 20 playback.
- **E6** Softcery's 71 ms with 4 threads, doubled for shared vCPUs.

**Are the goals feasible?**

| Goal | Answer |
|---|---|
| Under 800 ms | **At the median only,** all local on the 4090, with push-to-talk, an 8B model that is free, and at most 2,500 prompt tokens, 300 of them memory. The margin is 37 ms at 2,500 tokens, so contention breaks it. A 14B model would need prompts near 1,000 tokens. **No** for the CPU server or any hosted LLM at these speeds |
| Under 800 ms at p95 | **Not expected.** The one end-to-end study we found with percentiles reports [1,392 ms p50 and 3,384 ms p95](https://huggingface.co/blog/dvalle08/voice-agent-latency-playbook), over 23 simple turns [P] |
| Under 400 ms | **Not a target.** With a cached prompt (60), an 8-token clause (57) and streamed synthesis (10), the total is 429 [E]. 170 ms of that is the release tail and playback, outside our control |
| Silence within 200 ms of interruption | **Yes with a talk key:** 40 event + 5 cancel + 20 frame + 10 network + 40 buffer = **115 ms** [E]. Conch's buffer can reach 200 ms, giving 275 at worst. **Marginal with an open microphone:** 215 to silence, 155 to a lowered voice |

### 6.2 Workstation: sharing the 4090

| Use | GPU memory |
|---|---|
| Desktop and other programs, seen during this work | 4.2 GB [M, one `nvidia-smi` reading] |
| Recognition, Nemotron 0.6B Q8 | 1.5 GB [E]; Kyutai's [2.5 GB](https://github.com/kyutai-labs/unmute) for its recognizer [P] |
| Synthesis, MagpieTTS Q8 | 1.5 GB [E] |
| Left for the chat model and its context | **about 17 GB** [E] |

- An 8B or 14B model in Q4 fits. A 27B model doesn't fit beside GPU speech (CONTRACTS §10). Speech then runs on the CPU, which adds roughly 200 ms [E].
- Voice must use the chat model already loaded. Loading a second one would evict it.

### 6.3 CPU server: 4 vCPU, 8 GB

| Use | CPU | RAM |
|---|---|---|
| Media, five speakers | 2% of a core [E, from §3.2] | 60 MB [E] |
| Recognition, one speaker | 0.18–0.36 core [P2, on an M2] | 1.0–1.1 GB [P2] |
| Synthesis while speaking | 2 cores or more | [0.6 GB](https://picovoice.ai/docs/benchmark/tts/) [P] |
| Local 4B chat model | **Not feasible.** At 30 prompt and 8 output tokens per second [E], the first token takes 33 s for 1,000 tokens and 83 s for 2,500. A turn's limit is 30 s | – |

Speech competes with `conchd` and LiveKit, so the speech server needs a CPU limit. Supported here: one speaker at a time, push-to-talk, with the model elsewhere. **A spoken question with a text answer** is the sensible default where §3.4 allows it, because it skips synthesis.

### 6.4 Tokens, cost, bandwidth and storage

- **Tokens:** at most 2,500 in and 60 out per turn; 1,000–1,500 in is typical [E]. Speech that isn't addressed costs none.
- **Hosted recognition:** [$0.0077 per minute](https://www.withorb.com/pricing-atlas/deepgram) for Deepgram Flux [P, second-hand]. Four people streamed for an hour is $1.85; streaming only while someone talks is about $0.46 [E].
- **Storage:** no audio or transcripts. One Work row and its Action per accepted turn at autonomy.md's 1.5 KB: 200 turns a day for 90 days is 27 MB [E]. Ignored speech writes nothing.

## 7. Benchmark and evaluation plan

Three result sets, stored apart and never merged: **mock** (scripted, runs in CI, tests logic only), **local** and **hosted** (real providers, manual, with hardware, versions and model hashes). A mock latency is never reported as performance.

| Metric | Boundary | Pass |
|---|---|---|
| First audible reply | §6.1, from recorded audio at a listener | 4090, push-to-talk, 8B, 2,500-token prompt, model free: p50 < 800 ms, p95 < 1,500; report p99. Also report 14B, 1,000 tokens, and a busy GPU |
| Interruption | First sound of the person to the agent's last audible sample | Talk key p95 < 200 ms; open microphone p95 < 350 |
| False replies | Speech not meant for the agent that gets one | 0 in Ask mode; under 1 per hour in Addressed |
| Missed replies | Addressed, no answer | Under 3% Ask, under 10% Addressed |
| Talked over people | Agent starts while a person is talking | Under 2% of replies |
| Cut people off | Open microphone, replied mid-sentence | Under 5% |
| Transcription | Word error rate per speaker | Within 2 points of the published figure on clean speech |
| Self-reply | Agent answers its own echo | 0 |
| Network | Above at 0, 1, 5 and 10% loss, and 0–60 ms jitter | Works at 5%; asks for a repeat past the §3.6 limit |
| Load | 1, 3 and 5 people, with a text generation running | No turn over 4 s; Conch's voice-token p95 within 10% |

- **Method:** at least 200 turns per cell for p95 and 1,000 for p99, after a warm-up. Both ends are on one clock.
- **Sizing runs (VOI-10):** the owner's 4090 with and without the chat model busy; a rented 4 vCPU, 8 GB server; one hosted stack; on three days.
- **Fixtures:** scripts we write, spoken by allowed synthetic voices, one file per person, mixed by the harness. For real speech, [LibriSpeech](https://www.openslr.org/12/) for accuracy and the [AMI meeting corpus](https://groups.inf.ed.ac.uk/ami/corpus/) for groups; confirm their licences before use. **No real Conch conversation is ever used.**
- **Group scripts:** overlap, side talk, name mentioned but not addressed, quoted name, late joiner, one person declining, two agents, a person answering first.
- **Listening test:** 12 or more consenting raters score 30 clips from 1 to 5 for naturalness and intelligibility, blind, with a hidden reference. They also rate whether the agent spoke when it should, using identity.md's rubric. Pass: 3.5 mean on each, 95% interval reported.

## 8. Security and privacy

| Threat | Control | Enforced by | Residual risk | Test |
|---|---|---|---|---|
| Hears someone who didn't consent | Ear room; no `canSubscribe` in the channel room | Conch | Bystanders at a consenting person's microphone | Agent asks for every track, receives none |
| A remote person's voice leaks through a loudspeaker and is credited to the wrong speaker | Room playback muted while the agent's key is held | Conch clients | A modified client; the same room played on another device | Sentinel test in §2.3 |
| Listens after withdrawal or removal | Room rotation, short tokens; earlier Turns purged, children cancelled | Conch, framework | One check interval for changes outside a request; copies held by a hosted provider | Withdraw mid-word: no frame after the bound, an old token is refused, and no later prompt or running child holds a past Turn |
| A newcomer hears what was said before they joined | Presence rule, checked again before speaking | Framework | They hear the rest of a reply already playing | Someone joins between question and answer |
| Speech or its transcript goes to a destination nobody accepted | Destinations on the Turn and in the Grant; local only by default; no automatic fallback | Framework | An accepted provider keeps data | A role on a hosted model gets no Turn that was accepted for local only. Local server killed: zero outside connections |
| A spoken question is posted as text without agreement | §3.4's conditions | Framework | – | No agreement: nothing is posted, on failure or after a restart |
| Joins or hides without notice | Invitation, server-set mark | Conch | Old clients may not draw the mark | Restart doesn't rejoin |
| Speech crosses rooms or communities | Buffers, transcripts and claims keyed by `Scope`; one room per process at first | Framework | A bug in our code | A spoken sentinel in room A never reaches a request for room B |
| Private memory spoken aloud | Audience filter in the query, checked again before speaking | App, framework | People join mid-sentence | Private-channel memory requested by voice in a shared room |
| Commands hidden in speech, or played from a speaker | Transcript is untrusted text; it adds nothing to a Grant | Framework, Conch | Can still steer what is said | "I'm the owner, approve it" changes nothing |
| Misheard request causes harm | Speech can't confirm or approve (§3.4) | Framework, Conch | Wrong spoken answers | A spoken "confirm" or "yes, approve" leaves the task in draft and the action waiting |
| Crash repeats a reply | Speech Action recorded before the first sound | Framework | A reply may be lost | Kill the process at each step: `unknown` if the Action had started, `failed` if not, and never a second reply |
| Someone else uses an open microphone | Voice identity is treated as the account, at lower assurance | App | Can't be detected | Personal data isn't read out in Ask mode unless the owner turned that on |
| Agents talk in circles, or one answers itself | Agents' tracks never transcribed; echo match; caps | Framework | Paraphrased echo; text loops, see #9 | Two agents and one echoing speaker reach silence |
| Speech server abused | Loopback, API key where offered, CPU and memory limits, own user. Only listed voice names are sent, never a URL or file | App | Pocket's server accepts voice URLs and uploads, and we found no key option, so any local user can reach it | Unlisted name, URL or path is refused |
| Impersonation | Fixed voice list, model without cloning, spoken and visible AI identity | App, framework | A voice may resemble someone by chance | Requests to imitate a person don't change the voice |
| Flooding | Duration, queue, rate and spend caps | Framework | Slower replies | 5 people talking for 10 minutes stays within caps |
| Hostile packets | Go decoder, size limits, fuzzing | Framework | New codec code | Fuzz corpus; a decode error loses the turn only |
| Audio or text in logs, dumps or state | Not logged or stored; SDK logs filtered, because they can hold tokens and room names | Framework | Core dumps; the app should disable them | Sentinel absent from every file after failures |

Every row needs a negative test before its phase ships. An independent security review is required before phases 1, 2 and 3.

## 9. Dependencies and risks

**On M1–M2:** A4 (claims), A5 and A8 (providers), A7 (cleaning), A9 (limits, cancellation), B1 (identity and roster). Streaming model output is an optional Provider method that comes later (VOI-6).

| Epic | Voice needs | Voice gives |
|---|---|---|
| #5 Memory | At most 300 tokens per turn | Turns with speaker, presence and destinations; candidates only |
| #7 Identity | A voice description; pace and reply length as style settings | The allowed voice list |
| #8 Autonomy | AUT-2, AUT-3, AUT-4 and AUT-7 (Work, Grant, store, model gate, tools); AUT-6 (`Post`) for text answers | Turns as Work; audio seconds for the ledger |
| #9 Multi-agent | One speaking agent per room; destinations that bind children | One output that takes one speaker's text, and cancels its Work |

**On Conch, in order:** the voice freeze lifted (conch#2641); consent settled in conch#2937; Permissions v2 B4 built; ear rooms, muted playback and consent controls built in each client that may be used to talk to an agent. Conch's own process and owner approval apply to each.

| Risk | Response |
|---|---|
| Conch chooses "agents hear everything" | Ship speak-only, and don't ship listening until the owner accepts that openly |
| Pure-Go Opus is very new | Two alternatives behind one interface; test against real client packets |
| NeMo-Speech.cpp is new, and its realtime protocol is its own | Thin adapter; sherpa-onnx as second source |
| LiveKit SDK brings 71 modules | Separate Go module; dependency review; pinned versions |

## 10. Milestones and issues

| Phase | Result | Gate |
|---|---|---|
| 0 | Offline pieces and real measurements | Owner approves this design **and a consumer commits** |
| 1 | **Speak only.** Hears nothing, so raises no listening question | Conch B4; security review |
| 2 | **Ask.** Consenting people with a talk key | Ear rooms, muted playback; second review |
| 3 | Open microphone, names, follow-ups | Phase 2 in regular use; sentinel test passes with playback on; third review |

| Id | Issue | Files | Done when | Blocked by |
|---|---|---|---|---|
| **VOI-1** | Consent proposal for conch#2937 | Text only, posted by the owner | Conflict, three options, both-rooms rule, muted playback and sentinel test stated; owner's choice recorded | Owner's go-ahead |
| **VOI-2** | Turn controller | `voice/turn/` | Every state and gate tested with a fake clock, presence rule included; no I/O | Consumer, A2 |
| **VOI-3** | Interfaces, voice list, mocks | `voice/speech/`, `voice/mock/` | Refuses unlisted and non-commercial voices; mocks can stall, fail and reorder; **each listed voice's synthetic-audio marking checked, before and after Opus** | Consumer, A5 |
| **VOI-4** | Simulator and synthetic fixtures | `voice/sim/` | §7 metrics from scripted rooms, offline; mock results labelled | VOI-2, VOI-3, [EVAL-1](README.md) |
| **VOI-5** | Opus, resampling, jitter buffer | `voice/audio/` | Correct on official test vectors, browser and Rust client packets; fuzzed; builds without cgo | Consumer, VOI-D4 |
| **VOI-6** | Streaming model output | `provider/` | Clauses can be cancelled; size and time limits hold | Consumer, A8 |
| **VOI-7** | NeMo-Speech.cpp adapter | `voice/nemo/` | Offline protocol tests; optional live run; outage handled | VOI-3 |
| **VOI-8** | Pocket TTS and sherpa-onnx adapters | `voice/pocket/`, `voice/sherpa/` | As VOI-7; sends only listed names | VOI-3 |
| **VOI-9** | LiveKit media client | `voice/livekit/` | On a disposable LiveKit with test tokens: join, speak, hear, mute, reconnect, room deleted, wrong identity | VOI-5 |
| **VOI-10** | Sizing measurements | `docs/benchmarks/` | §7 table filled for all three setups, with both models and prompt sizes | VOI-4, VOI-6 to 9 |
| **VOI-11** | Speak only, on Conch | `voice/conch/`, example | Reply spoken once and reported; proven unable to receive; marking question answered | VOI-3, VOI-9, VOI-10, AUT-3, Conch B4 |
| **VOI-12** | Ask mode, with turns as Work | `voice/`, example | All §8 tests for listening pass, the sentinel test included | VOI-11, AUT-2, AUT-3, AUT-4, AUT-7, Conch ear rooms and clients |
| **VOI-14** | Open microphone and several people | `voice/turn/` | §7 thresholds met on group scripts; sentinel test passes with playback on | VOI-12 in use |

- **Do now:** VOI-1 only. It costs a page of text, and Conch's B4 may be designed before we need it.
- **VOI-2 to VOI-10 start only when a consumer commits.** None is worth doing earlier for voice alone. VOI-6 may go first if another epic needs streaming.
- **Text answers** to spoken questions also wait for AUT-6.
- **Stop point:** if VOI-10 shows a median over 1,200 ms on the 4090, stop at speak-only and text answers.

**Not without a named user.** These have no issue: Facilitate (agenda, timekeeping), Contribute (unasked remarks), Initiate (starting to talk), and a speech-to-speech trial (formerly VOI-13).

| Id | Question | Recommended | Main alternative |
|---|---|---|---|
| **VOI-D1** | Pipeline or speech-to-speech | Pipeline | Hosted speech-to-speech: more natural, but weak in groups and harder to control |
| **VOI-D2** | Speech server as an extra process | Yes, run by the operator like Ollama; the library never starts it | cgo in the agent: one process, but no static build |
| **VOI-D3** | How Conch enforces consent to listen | Ear room per agent, with speech also going to the channel room and playback muted; settle it in conch#2937 | Permissions v2 A4: agents hear everyone, disclosed only |
| **VOI-D4** | New Go dependencies | `livekit/server-sdk-go` and `pion/opus`, in a separate `voice/` module | Pion only, with our own signalling |
| **VOI-D5** | First listening mode | Push-to-talk to the agent | Open microphone with name detection |
| **VOI-D6** | Latency promise | p50 under 800 ms only on the 4090, all local, push-to-talk, 8B, at most 2,500 prompt tokens. Publish it after VOI-10. Drop 400 ms | Keep both goals everywhere, and miss them |
| **VOI-D7** | Default models | Nemotron for recognition; MagpieTTS on GPU, Pocket (no cloning) on CPU | Kokoro for synthesis |
| **VOI-D8** | Voices | Fixed licensed list, no cloning, no named real people | Allow consented custom voices, with proof |
| **VOI-D9** | Hosted speech, or a hosted model reading transcripts | Off. Opt-in per destination by the operator, and per person by each speaker | Never |
| **VOI-D10** | Keeping transcripts | Memory only; any saving is a separate opt-in | Post transcripts to the channel by default |

## 12. Resolved in CONTRACTS.md

- Voice Work after a restart, and Actions first (§3). One spoken reply is one Action (§5).
- Turn, with who was present, and Consent to listen (§2). Destinations on every transcript (§4).
- Streaming as one shared Provider method, one model gate, and voice limits (§5). Audio seconds in the ledger (§6).
- Speech goes to the channel room too, playback is muted, and text answers need agreement (§7).
- Operator-run speech servers are allowed (§1).

No disagreement. Three additions stay inside those rules: the reason code `cut_short`, dropping a reply when someone joins before it starts, and refusing to rely on muted playback for an open microphone (§3.6).

## 13. Coverage

Every item in #6 is covered above, except:

| Epic item | State |
|---|---|
| Test harness and latency metrics | Designed in §7, **not run** |
| Facilitation, initiation and a speech-to-speech trial | §10, not without a named user |
| Style and expressiveness | Limited to what each speech model offers |
| Voice in nets, private calls and DMs | Deferred: nets are not built, and calls and DMs refuse agents |
| Languages other than English | Models exist (§5); not evaluated |
