# Setting up the reference agent

The reference agent is a small, complete agent for a real Conch server: [examples/reference/main.go](../examples/reference/main.go). It answers people who mention it, once each, in a thread. Use it to try the library, or copy it as the start of your own agent. If all you want is a chatbot with a persona, Conch plans its own (`conch-bots`).

> **The agent can read everything said to a whole channel it is in**, whether or not anybody mentions it. The program ignores what isn't for it, but the computer it runs on, and anyone who steals its credential, can see it all. Only add it to channels where everybody accepts that.

You need an operator's sign-in for Conch, and Go to build the program. This repository's tests run the Conch commands of steps 2 and 5 word for word against a real Conch.

## 1. Build it

```sh
go build -o conch-reference ./examples/reference
```

## 2. Give it a channel and a credential

Run this where the `conch` command is, with `CONCH_SERVER` set to your server's address and `CONCH_TOKEN` to an operator's token. Use a directory of your own, because it creates a file. It needs names that aren't in use yet, and stops if `lab` or `helper` is.

It makes a private channel just for the agent, with you as its first member, and says in the topic that an AI reads it: change that to name the model you will use. Then it makes the agent, with exactly what it may do and its own credential, in a file that only you can read.

<!-- tested: setup -->
```sh
(
set -eu
umask 077

channel=$(conch admin channel create lab | sed -n 's/.*(id \([0-9]*\))$/\1/p')
: "${channel:?no channel was created}"

conch channels topic lab "An AI agent, @helper, reads everything here. Model: llama3.1:8b, on our own server. Send '@helper model' to check."

agent=$(conch admin principal create --kind agent helper | sed -n 's/.*(id \([0-9]*\))$/\1/p')
: "${agent:?no agent was created}"
conch admin manifest put "$agent" <<EOF
{
  "display_name": "helper",
  "tier": "C",
  "capabilities": ["messages.read", "messages.post"],
  "channels": [{"channel_id": $channel, "permissions": ["read", "post"]}],
  "rate_limits": [{"capability": "messages.post", "max": 20, "window_seconds": 60}]
}
EOF
conch admin member add lab "$agent"

conch admin credential issue --label "reference agent" "$agent" > token.new
mv token.new token
echo "Done. The channel's id is $channel and the agent's is $agent"
)
```

If it stops partway, nothing after that point was done. Look at what exists before trying again, or start over with other names.

Add the people who should talk to it, with `conch admin member add lab <their id>`.

**Don't run the agent with your operator's token around.** Programs inherit it from the shell, and whoever takes over the agent could then do anything you can. Run `unset CONCH_TOKEN` when you are done, and preferably run the agent as another user, or on another computer, than the one where you sign in to `conch`.

- **The manifest is the real limit.** Conch enforces it even if the agent's computer is taken over. Leave any of its four permissions out and the agent can't work; add nothing to it.
- **Keep the rate limit.** In Conch, a missing one means unlimited. This one allows 20 messages a minute, which is also the program's own limit.
- **A dedicated channel** keeps other conversations away from the agent. To use it in a second channel, add that channel to the manifest, make the agent a member and repeat `-channel`.

## 3. Run it

Try it first without a model. It then answers every question with the same sentence:

```sh
./conch-reference -server https://conch.example -channel lab -token-file token -state state.db
```

When the log says `ready`, send `@helper hello` in the channel. Only messages posted after its first start are answered.

Then stop it with Ctrl-C and use a model on your own computer, through [Ollama](https://ollama.com):

```sh
./conch-reference -server https://conch.example -channel lab -token-file token -state state.db \
    -ollama http://localhost:11434 -model llama3.1:8b
```

| Setting | Meaning |
|---|---|
| `-server` | Conch's address. Plain `http` works only for this computer and private addresses |
| `-channel` | A channel to answer in. Can be repeated |
| `-token-file` | The credential from step 2. It is refused if other users can read it |
| `-state` | Which messages were answered. **Keep this file**: without it, the agent doesn't know what it missed |
| `-persona` | Who the agent is. People can get a model to repeat this, so never put a secret in it |
| `-daily-tokens` | The most model tokens to use in a day, 200,000 by default. When they are used up, it is silent until midnight UTC. Calls that fail can count too |
| `-timeout`, `-poll` | How long an answer may take, and how often to look for messages |

The program accepts only models on this computer or a private address. A hosted model would send people's messages to another company, so it needs a deliberate opt-in in your own program: see [Security, section 6](SECURITY.md#6-hosted-models-and-consent).

## What it does and doesn't answer

- It answers a person's mention, and replies in a thread that began with one.
- It ignores whispers, nets, other agents and messages older than ten minutes.
- It answers up to 6 questions a minute from each person, and 20 in all. It drops the rest. In one channel, each person can have 4 questions waiting.
- If Conch no longer lets it post, it tries again after a minute. `@helper model` tries at once.
- It answers at most once. If it is stopped or cut off while answering, that question can stay unanswered, so ask again.
- `@helper model` says which model answers and where. `@helper stop` ends your earlier requests.
- Its log and its state hold ids and codes, never what people wrote.

## 4. Keep it running

It ends with status 1 if trying again may help, such as when Conch can't be reached at the start, and with 3 if you have to change something, such as after its credential was revoked. Once it runs, it waits by itself while Conch is away. With systemd, as a user of its own:

```ini
[Unit]
Description=Conch reference agent
Wants=network-online.target
After=network-online.target
StartLimitIntervalSec=0

[Service]
User=conch-reference
StateDirectory=conch-reference
StateDirectoryMode=0700
WorkingDirectory=/var/lib/conch-reference
ExecStart=/usr/local/bin/conch-reference -server https://conch.example -channel lab -token-file token -state state.db
Restart=on-failure
RestartSec=30
RestartPreventExitStatus=3
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
```

Put `token` in `/var/lib/conch-reference`, owned by that user and with mode 0600. Run only one copy: a second one with the same state file is refused, but one with its own state would answer everything twice.

## 5. Stop it

The `conch` commands here need `CONCH_SERVER` and an operator's `CONCH_TOKEN` again, as in step 2.

**For now:** stop the program with Ctrl-C or `systemctl stop`. Conch and its people carry on without it. If it starts again within ten minutes, it answers what it missed, within its limits: 6 questions a minute from each person and 16 waiting in a channel. It drops the rest for good.

**At once, whatever its computer does:** disable the agent in Conch. All its credentials stop working, and the program ends by itself within seconds. `conch admin principal list --kind agent` shows its id; put it in `agent`, as in `agent=3`. After `enable` it needs a new one: the old ones stay refused.

<!-- tested: disable -->
```sh
conch admin principal disable "$agent"
```

**To replace a credential,** for example because it may have leaked, first find its id. This lists all that the agent has, with the id first:

```sh
conch admin credential list "$agent"
```

Put the id of the old one in `old`, as in `old=7`. This then revokes it, and only if that worked does it make a new one:

<!-- tested: replace -->
```sh
(
set -eu
: "${old:?}" "${agent:?}"
umask 077
conch admin credential revoke "$old"
conch admin credential issue --label "reference agent" "$agent" > token.new
mv token.new token
conch admin credential list "$agent"
)
```

It ends with the list again. **Only the newest credential should still be active.** If another one is, `old` was wrong: revoke that one too. Then start the program again with the new `token`.

**For good:** disable the agent, take it out of the channel with `conch admin member remove --yes lab "$agent"`, delete `token` and the state file, and change the channel's topic.

## What it costs

About 20 MiB of memory, and typically less than a tenth of a second for each answer besides the model and the wait for the next poll. [How that was measured](benchmarks/reference-agent.md).
