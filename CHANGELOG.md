# Changelog

Versions follow [semantic versioning](https://semver.org). Before 1.0, a minor version may break the API, and this file then says how to migrate. [Compatibility](docs/COMPATIBILITY.md) lists what each version was tested with.

## Unreleased

- A reply no longer contains the random tag of its prompt. If you build prompts yourself, use the new `core.RemoveNonce` (#36).
- After an outage, an answer in a channel with very large messages is no longer held up by the polls for new ones (#39).

## 0.1.0 (2026-12-23)

The first version: a Go library for AI agents that take part in Conch, and a complete example of one.

### What it has

- **`runner`** joins the parts into an agent. It answers mentions at most once each, in a thread, also across restarts and crashes. People can send `@agent model` and `@agent stop`.
- **`core`** holds the rules: which messages to answer, what an agent may be shown, how prompts are built and replies cleaned, and the limits.
- **`transport/conch`** connects to a real Conch server as an ordinary agent. `transport/memory` is a pretend one for tests, and `transport/transporttest` a test suite for both.
- **`state/sqlite`** remembers what was answered, in a file or in the application's own database.
- **`provider/ollama`** and **`provider/openai`** use a model, on your own computers by default. A hosted one needs an explicit opt-in. `provider/mock` is a script for tests.
- **`secret`** loads credentials and keeps them out of output.
- **`examples/offline`** needs nothing else, and **`examples/reference`** is an agent for your own server, with a [setup guide](docs/REFERENCE_AGENT.md).

### Known limits

- An ordinary agent can read everything in its channels, whether or not it is mentioned.
- If an agent is killed while it is answering, that question stays unanswered.
- A model can be talked into repeating its instructions, so never put a secret in them. A reply can also contain the random tag that its prompt used ([#36](https://github.com/njdaniel/conch-agents/issues/36)).
- After an outage, an answer in a channel with very large messages can take minutes, or be dropped ([#39](https://github.com/njdaniel/conch-agents/issues/39)).
- If a model server accepts requests but keeps failing, a long outage can use up the day's tokens. The agent is then silent until midnight UTC.
- There are no tools, memory, scheduled posts or streaming, and no adapter for Anthropic's API.
- It is tested on Linux only.
