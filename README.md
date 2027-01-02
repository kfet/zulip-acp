# zulip-acp

[![ci](https://github.com/kfet/zulip-acp/actions/workflows/ci.yml/badge.svg)](https://github.com/kfet/zulip-acp/actions/workflows/ci.yml)
[![release](https://github.com/kfet/zulip-acp/actions/workflows/release.yml/badge.svg)](https://github.com/kfet/zulip-acp/actions/workflows/release.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/kfet/zulip-acp.svg)](https://pkg.go.dev/github.com/kfet/zulip-acp)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Talk to a coding agent from your phone, through your own Zulip server.

`zulip-acp` bridges a **self-hosted Zulip** instance to an ACP-speaking agent
(`fir --mode acp`, Claude Code, …) over stdio. Each Zulip **topic** is a
conversation: ask a question, get a streamed answer, follow up in the same topic
and the agent remembers. Rename the topic ten turns in and the session follows
it.

It is the third relay in a family with [`poe-acp`](https://github.com/kfet/poe-acp)
and [`slack-acp`](https://github.com/kfet/slack-acp); all ACP-side machinery is
shared in [`acp-kit`](https://github.com/kfet/acp-kit).

## Why Zulip

- **No inbound HTTP.** The relay dials out only, over `/events` long polling. No
  tunnel, no webhook, no public exposure — it runs happily on a tailnet.
- **Topics are sessions.** No thread-id mapping table to lose, and topics can be
  renamed in place.
- **Streaming actually streams.** Zulip sustains ~15 message edits/sec; Slack's
  `chat.update` is ~1/sec/channel.
- **It is yours.** Self-hosted, HTTP Basic auth, one bot, no app manifest.

## Install

```bash
brew install kfet/ai/zulip-acp
```

or, on a Linux host (Raspberry Pi included):

```bash
curl -fsSL https://raw.githubusercontent.com/kfet/zulip-acp/main/install.sh \
  | BIN_DIR=$HOME/.local/bin sh
```

`install.sh` verifies the asset's sha256 against `checksums.txt` and installs
atomically. `BIN_DIR=` picks the destination — pass it: the default is
`/usr/local/bin` when that is writable, while the systemd unit and
`scripts/converge.sh` both expect `~/.local/bin/zulip-acp`. `VERSION=vX.Y.Z`
pins a release. With no token the latest release is resolved from the
`releases/latest` redirect, which spends **no** GitHub API quota — that matters
because the unauthenticated REST limit is 60 requests/hour *per IP*, so a NAT'd
fleet used to exhaust it partway through and leave every later host failing.
`GITHUB_TOKEN=` is needed only for a private repo; this one is public. It is
generated from
[distkit](https://github.com/kfet/distkit)'s canonical template — do not edit
it by hand; run `make install.sh`.

Or grab a binary from [releases](https://github.com/kfet/zulip-acp/releases),
or:

```bash
go install github.com/kfet/zulip-acp/cmd/zulip-acp@latest
```

Upgrades are never a hand-placed binary: `zulip-acp update` (below).

## Quick start

1. **Create a bot.** In Zulip: *Settings → Personal → Bots* (or
   `<site>/#organization/bots`) → **Add a bot** → type **Generic**. Copy its
   email and API key. **Subscribe it to the channels it should serve** — with
   `"channels": ["*"]` that subscription is the entire configuration.

2. **Set message editing to unlimited.** *Organization settings → Message
   editing → Message edit limit → **Unlimited***.

   > ⚠️ This is not optional. A fresh realm defaults to **10 minutes**
   > (`message_content_edit_limit_seconds = 600`). The relay edits one message
   > for the duration of a turn, so any turn longer than that starts failing
   > with HTTP 400 mid-answer.

3. **Write `~/.config/zulip-acp/config.json`:**

   ```json
   {
     "site": "https://zulip.example.com",
     "bot_email": "fir-relay-bot@zulip.example.com",
     "channels": ["fleet"],
     "agent_cmd": ["fir", "--mode", "acp"]
   }
   ```

4. **Run it**, keeping the key out of the config file:

   ```bash
   ZULIP_API_KEY=… zulip-acp --config ~/.config/zulip-acp/config.json
   ```

5. **Say hello.** In the `fleet` channel, start a topic and `@`-mention the bot:

   > `@**fir-relay** what's in this repo?`

   Follow-ups in the same topic need no mention. With `"dms": true` you can
   also just DM the bot — no mention needed there at all.

## How it behaves

- **Immediate acknowledgement.** Zulip has no typing indicator, so the moment
  the relay accepts a message it reacts to it with `:eyes:`, and removes the
  reaction when the turn ends. It costs nothing in the topic and is retracted
  even when the turn ends in silence.
- **`@`-mention** in a topic the relay does not know → starts a conversation,
  and the answer **streams** into a single message that is edited as it arrives.
- **Any message** in a topic the relay has already engaged → answered too. If
  the agent decides the message was not for it, it emits the silent sentinel and
  the relay posts nothing at all. Otherwise a `Thinking…` placeholder goes up as
  soon as the streamed text can no longer *be* the sentinel — usually the first
  chunk — and the answer replaces it when the turn completes.
- **Answers over ~9500 characters roll over** into further messages, marked
  `*(continued below)*` / `*(continued from above)*`. Fenced code blocks are
  closed and reopened, with their language tag, across the seam. **No text is
  ever dropped** — Zulip's 10000-character limit truncates *silently*, so the
  relay counts for itself.
- **Files, both ways.** Anything the agent writes into `outbox/` in its working
  directory is uploaded and linked at the end of the turn. Anything a **human
  attaches** to a message is downloaded into `inbox/` and the agent is told the
  local path — with images also passed inline as ACP image blocks when the agent
  supports them — so "what's in this photo?" just works instead of the agent
  saying it cannot see the attachment. On by default
  (`"inbound_attachments": false` to disable); capped by
  `max_attachment_bytes` (20 MB) and `max_attachment_total_bytes` (60 MB), with
  anything over cap skipped and named rather than failing the turn. Inlined
  images are **downscaled** to `max_inline_image_pixels` (1568) on the long
  edge first — a provider rejects a whole many-image request over 2000px a
  side, which a phone photo exceeds while passing every byte budget — and only
  the inlined copy is resized, never the file on disk. Inbound
  files persist alongside the conversation's other state; `!new` starts a fresh
  conversation with an empty `inbox/` and leaves the old files on disk.
- **Every answer is signed** with a one-line italic footer naming the model and
  the agent's own mood/plan labels — `*🏛️ opus-4.5 • steady • 2/5*` — from the
  `dev.acp-kit.status-line/v1` extension. It is a footer, not a header: mood and
  plan arrive mid-turn, so only the end of the answer can carry the final
  snapshot. The same line animates the live `Thinking…` placeholder. Turns that
  produce no output, and turns that fail, are not signed.
- **A streaming answer says so.** While the turn is still running the message
  ends in a `*(…)*` marker, dropped at the end of the turn where the signature
  takes its place. The last line is therefore always a statement about the
  turn — still going, or signed off — so a half-written answer never reads as a
  finished one that stops mid-sentence. It costs no extra API calls: the marker
  rides out on the streaming edits that were happening anyway.
- **Restarts** are safe. An interrupted turn is marked
  `*(relay restarted — turn interrupted)*`, and the next message in the topic
  picks the session back up.
- **The relay never answers a bot**, including its own messages and Zulip's
  system notices.
- **Direct messages** (opt-in, `"dms": true`). Every message in a DM with the
  bot — 1:1 or group — is addressed to it by construction, so **mention-gating
  is off**: the relay answers every message, and there is no ambient/abstain
  path. A DM conversation is keyed on the participant *set*, so the same people
  always land in the same session however Zulip happens to order them, and a
  group DM is its own conversation distinct from any 1:1 within it. Answers
  stream, roll over and carry `outbox/` attachments exactly as in a topic.
  DMs are **not** gated by `channels` — a DM is in no channel — so
  `allowed_user_ids` is the only allowlist that applies to one; set it unless
  every realm member should be able to open a session. Note that it gates the
  *sender*, not the audience: a reply in a **group** DM is delivered to every
  participant, so an allowlisted user can pull agent output in front of people
  who are not on the list. `"dms": true` with no
  `channels` at all is a valid DM-only relay.
- **Routes, views and notify** <a id="routes-views-and-notify"></a> make a
  board: a channel where humans drop new tasks and see the state of all of
  them. Example:

  ```json
  {
    "routes": [{"from": "team-board", "to": "team-tasks", "link_back": true}],
    "views": [{"at": "team-board/board", "sources": ["team-tasks"], "stale_after": "72h",
               "groups": [{"title": "Needs you", "states": ["needs_you"]},
                          {"title": "Blocked", "states": ["blocked"]},
                          {"title": "Running", "states": ["running"]},
                          {"title": "Done", "states": ["done", "fyi"]}]}],
    "notify": [{"at": "team-board/board", "on_enter": ["needs_you"]}],
    "lifecycle": [{"when": {"states": ["done", "fyi"], "idle": "168h"}, "action": "archive",
                   "prefix_source": true, "sources": ["team-tasks"]}]
  }
  ```

  - **`routes`**: a human post in `from` that starts a new topic (or is in
    general chat) moves to `to` (`propagate_mode=change_one`) and the turn
    starts there. A named topic keeps its name; general chat gets a name made
    from the post, as with `autotopic_channels`. A name that is already used in
    `to` gets the message id. With `link_back` the relay posts
    `↪ moved to #**to>topic**` in the source topic. A route serves its `from`
    channel and needs no @-mention there. Its `to` channel must be served. A
    route from a channel to itself is autotopic (`link_back` is ignored). At
    startup the relay checks that realm policy
    (`can_move_messages_between_channels_group`) lets the bot move messages
    between channels; if not, it logs that the routes are OFF. If a move fails,
    the relay answers in place.
  - **`views`**: one message at `at` (`"channel/topic"`; the text up to the
    first `/` is the channel). It lists the topics of the `sources` channels,
    in `groups` (title and states, in order). A state is a topic state
    (`needs_you`, `fyi`, `waiting`, `blocked`, `done`), `running` (a turn runs
    now) or `open` (no state yet). A running topic goes to a group that lists
    `running`, else to the group of its state. A topic in no listed state is
    not shown. Unset `groups`: Needs you, Blocked, Running, Waiting, Open, Done.
    A `waiting` topic idle longer than `stale_after` (a Go duration, e.g.
    `72h`) shows as `stalled`, and a `needs_you` topic as `stale`; both go
    below the fresh topics of their group. `!inbox` has no `stale_after`. More than one source makes a roll-up. With
    `"collapse": {"states": ["done", "fyi"], "show": 5}`, each group that lists
    one of those states goes last, in a spoiler block with its count and its
    `show` newest topics (default 5). The view is one message that the relay
    edits. It posts a new one only when the edit fails, and then deletes the
    old one, or strikes it through when the delete time limit has passed. At
    start it strikes the old view messages it finds in the topic. It refreshes 5s after a change (state set,
    turn start or end, topic move, retire or archive, schedule), every hour,
    and at start.
  - **`notify`**: when a topic (of `sources`; unset = every channel) enters an
    `on_enter` state, the relay posts one short message at `at`, and deletes it
    when the topic leaves the state. A view edit does not notify; this does.
    When Zulip's delete time limit has passed, the relay edits the message to
    a short struck-through line instead.
  - The relay never resolves a topic for these. Put `at` in a channel humans
    read but the relay does not serve, or in the `from` channel of a route: a
    route does not move a post in a view or notify topic.
  - A notify entry keeps its notices under a key made of `at` and `on_enter`.
    If you change either, the relay strikes the notices of the old entry at
    the next start: it strikes each notice in a notify topic that it does not
    track.
  - **`lifecycle`**: rules that archive a topic by themselves, through the
    same path as `!archive` (so `archive_channel` must be on). A topic is
    archived when it is in one of `when.states` (`done`, `fyi`, `waiting`,
    `open`) and its newest message is older than `when.idle`. A new message
    resets the idle time. A topic that runs, has a schedule, or is `needs_you`
    or `blocked` is never archived. With `prefix_source` the topic is renamed
    `channel: topic` in the archive channel. Rules run at start and every
    hour. At start the relay logs whether it can act and the realm's move time
    limit; a topic older than that limit is skipped and logged once.
- **`autotopic_channels` names general chat.** Zulip 11's "general chat" is
  the channel's empty topic (which a server reports as the literal string
  `general chat` unless the client declares the `empty_topic_name` capability —
  the relay does not, so existing conversation keys stay put; both spellings
  are recognised). A relay answering there buries every
  conversation in one undifferentiated feed. In a channel listed here — names
  or ids, a subset of the served set — a general-chat message that the relay
  accepts is **moved** to a topic generated from its own text
  (`propagate_mode=change_one`, so nobody else's messages travel with it), and
  the conversation is opened there. The move happens *before* the conversation
  is allocated, so no journal migration is involved; if the server refuses it —
  realm `can_move_messages_between_topics_group` or the
  `move_messages_within_stream_limit_seconds` time limit, an older Zulip — the
  relay logs it and answers in
  general chat exactly as it would have. Everywhere else general chat is an
  ordinary topic.
  The generated name is a **placeholder**, not a title: it is the opening line
  stripped of markdown and truncated, because at that instant nothing has read
  the message. With `relay_mcp` on, the turn is told so and the agent replaces
  it through `rename_topic` (below) once it knows what the conversation is
  about.
- **`"channels": ["*"]` follows the bot's subscriptions.** Add the bot to a
  channel and it is served within seconds — no config edit, no restart; remove
  it and the relay stops answering there. Both moves are logged. The sentinel
  may stand alone or sit next to explicit entries
  (`["fleet", "*"]`), in which case the explicit channels stay in the allowlist
  even if the bot is later unsubscribed from them: the config wins. (The bot
  still has to be subscribed to *receive* events from a private channel.) An **empty**
  `channels` list stays a fatal error — "everything" must be asked for, never
  defaulted into.
- **A channel name that Zulip does not have turns off only the entry that
  names it.** After a channel is renamed or deleted, the relay starts anyway:
  that route, view, notify entry, lifecycle rule, list item or
  `archive_channel` is off, and the relay says so in its log
  (`config: DEGRADED …`), in a DM to the update owners, and under `!status`.
  `check-config` cannot catch this — only the server knows the channel names.
  The relay refuses to start only when nothing is left to serve.

## Commands

A message naming a relay command is handled by the **relay itself**. It never
reaches the agent and consumes no turn, so `!stop` and `!status` work even
while the agent is busy or wedged. The reply is posted as an ordinary message
in the same topic, or the same DM.

The broker is `acp-kit/command`, shared with `poe-acp`, so the two relays
offer the same surface.

| command | what it does |
| --- | --- |
| `!help` | list these commands |
| `!opts` | interactive options panel — buttons in the Zulip web app, tappable emoji chips everywhere else, and a plain command list in the text |
| `!status` | where you are, the conversation and its state directory, model, session, relay version and uptime |
| `!model` | list the models the agent reports |
| `!model <filter>` | narrow that list |
| `!model <id>` | switch **this conversation** to that model, from the next message on |
| `!think` | show this conversation's thinking level |
| `!think <off\|minimal\|low\|medium\|high>` | set it for **this conversation**, from the next message on (also on the `!opts` panel) |
| `!fir <args…>` | owner only: run the `fir` CLI on the relay host — no agent, no LLM, so it works while the agent is rate-limited or down (`!fir auth refresh`, `!fir sessions list`, `!fir update -check`). It runs in a scratch directory and **cannot change the live session** |
| `!skills [name]` | owner only: list the skills whose directory holds scripts, or one skill's scripts |
| `!run <skill> [script] [args…]` | owner only: run one of those scripts on the relay host — no agent, no LLM |
| `!branch [#**channel**] <text>` | spin `<text>` out into a new topic that can read this one (or react `:fork_and_knife:` on a message to spin that message out) |
| `!improve [text]` | open a new topic that proposes changes to the system itself, from what went wrong here (or react `:bulb:` on the message where it went wrong) |
| `!new` | retire this conversation and start a fresh one |
| `!stop` | interrupt the turn currently running here |
| `!schedules` | list the prompts the agent has armed here (needs `relay_mcp`) |
| `!unschedule <id>` | cancel one of them |
| `!sched` | the same list, with due times in your own time zone |
| `!state` | show what you must do with this topic: its state, reason, who set it and when |
| `!state <needs_you\|fyi\|waiting\|blocked\|done> [reason]` | set it yourself; it overrides the agent's |
| `!inbox` | list the open topics of this channel (an owner in `update_owner_ids`: of every channel), grouped needs_you, blocked, fyi, waiting, then no state; done topics are left out |
| `!login [provider]` | connect an LLM provider by OAuth; paste the code or redirect URL back as your next message |
| `!login cancel` | abort a login in progress |

Older spellings still work and are not going away: `!models`, `!relay`,
`!bot`, `!whoami`, `!reset`, `!cancel-login`.

`!opts`, `!archive`, `!branch` and `!improve` are the commands that are **not** in the
shared broker: each needs something only Zulip has — a button widget, a
cross-channel topic move, a topic to create. `!think`, `!fir`, `!skills` and
`!run` are also the relay's own today.

`!think` uses the agent's `thinking_level` session config option, the same
mechanism as `!model`: the choice is sticky per conversation, survives `!new`,
and is applied to the live session at the start of the next turn. The session
and its prompt cache are kept. The panel offers it only when the agent reports
a thinking level.

`!fir`, `!skills` and `!run` need a `fir` agent. They run outside the turn
loop, so they answer while a turn is in flight. Each run has a hard timeout
(2 minutes; the whole process group is killed) and an output cap, gets a fresh
scratch directory as its working directory, and posts its raw output in a code
block — with stderr when the exit code is not zero. Arguments are split on
spaces; there is no shell. `!skills` asks `fir skills list` / `fir skills show
--path` where each skill lives, so it finds them exactly as fir does. A skill
is listed when its directory (down to two levels, e.g. `scripts/`) holds an
executable file or a `.sh`, `.py`, `.js`, `.rb` or `.pl` file; there is no
allowlist. They are **owner-only**: like `!update`, only the user ids in
`update_owner_ids` can run them, and with no owner configured the relay does
not answer them at all. Anybody else gets a short ⛔ refusal, and nothing runs.
`!fir logout` or a skill script changes the relay host for every conversation,
not only the sender's. `!think` stays open to everyone: it changes only this
conversation's session. fir scopes `sessions list` to its cwd, so use
`!fir -C <dir> sessions list` to see a real directory's sessions. See [Options panel](#options-panel),
[Archiving a topic](#archiving-a-topic-archive_channel) and
[Branching a topic](#branching-a-topic-branch).

Commands the **agent** advertises are forwarded to it when they are on a small
curated allowlist — `!reload`, `!logout`, `!compact`, `!session`,
`!changelog`, `!mcp`, and `!skills` when the agent is not fir. These do reach the agent and stream a reply
like any other turn. `!help` lists whichever ones your agent currently offers.

`!mcp login <server>` is the exception: the relay handles it and does not
forward it. Use it to authorise an MCP server that needs OAuth:

1. Send `!mcp login <server>`. The relay replies with a URL.
2. Open the URL and authorise.
3. Paste the URL of the page you land on into the topic. On a phone or any
   device other than the agent host that page fails to load — that is
   expected; copy its address anyway. Pasting just the `code=` value works
   too. The relay sends it to the agent, which completes the login.

Logging in from a shell on the agent host instead (`fir mcp login <server>`)
also works: running fir sessions pick up the new credential on their own
within a few seconds.

`!mcp login cancel` stops a login that is in progress. The conversation must
have a live session, so send a message first if the topic is new. Other `!mcp`
subcommands go to the agent as before. An agent that does not support
MCP login from the relay gets `!mcp login` passed through, as before.

`!new` is why this surface matters most. A channel conversation can always be
replaced by opening a new topic, but a **direct message is keyed on the
participant set**, so without `!new` a DM is one conversation forever with no
way to clear its context. Retiring is not deleting: the old conversation keeps
its `state/convs/<id>/` directory, it just stops answering. Your `!model`
choice carries over; the history does not.

### Grammar

- **Sigils.** `!`, `/` and `.` are all accepted; `!` is what gets advertised.
- **Case-insensitive** on the command name — `!NEW` works. The *argument*
  keeps its case, since a model id is a literal.
- **Zulip's own `/me`, `/poll` and `/todo` always reach the agent untouched.**
  They are real messages and widgets, not client-side slash commands, so the
  relay never intercepts them — including mid-login, where a `/poll` must not
  be mistaken for a pasted redirect URL. (Zulip's actual slash commands, like
  `/ping`, are handled by your client and never reach a bot at all.)
- **Prose that merely starts with a bang still reaches the agent.**
  `!important: fix the parser`, `!5 minutes left` and a lone `!` are forwarded
  unchanged. A command-shaped `!` token that names nothing answers with the
  **options panel** and is **not** forwarded either — `!hepl` should not become
  an agent turn, and the moment you mistype a command is the moment you most
  need the menu.
- **To say something that really does start with a command name, double the
  bang.** `!!new` arrives at the agent as `!new`.

Gating is exactly a prompt's. In a **DM** commands always work, because every
message there is addressed to the bot. In a **channel** a command is honoured
when the message `@`-mentions the bot *or* the topic is already engaged — the
relay stays out of topics it was never summoned to, `!help` included.
`allowed_user_ids` gates commands exactly as it gates prompts, and the
never-answer-a-bot guard runs ahead of all command parsing. No command ever
allocates a conversation: `!help` in a fresh topic leaves nothing on disk.

### Options panel

`!opts` posts one **live** control message per conversation, kept current:

- Its header is the current state — the model this conversation will actually
  use — so the panel is the menu and the status line at once.
- In the Zulip **web app** it renders as buttons, using Zulip's `zform` widget.
  A button carries a `reply` string that the web client sends as an *ordinary
  message from you*, so every button is just a command you could have typed;
  nothing new hides behind one, and clicks pass through the same gates and the
  same allowlist as text.
- **Everywhere else — the phone app included — the buttons do not render**, so
  the panel's markdown body lists the same commands and is written to be usable
  with a thumb. If the server refuses the widget outright (widgets disabled, or
  an older Zulip), the panel still posts without it.
- **On a phone, tap the emoji chips.** The bot seeds its own reactions on the
  panel — 1️⃣…6️⃣ for the models in the order they are listed, then 🆕 for
  `!new`, 🛑 for `!stop` and 📊 for `!status` — because a reaction row is
  tappable on *every* Zulip client. A tap runs exactly the command the matching
  button would have sent, through exactly the same parser and the same
  allowlist. Only the conversation's newest panel is live; chips on an older
  one do nothing. **Un-tapping does nothing either** — a bot cannot remove
  somebody else's reaction, so the relay cannot undo it and does not pretend
  to. Chips are seeded only when `"reactions"` is on.
- Model buttons come from the agent's own probe, so one can never offer a model
  the agent does not have. The list is capped; `!model <filter>` reaches the
  rest.
- Changing a setting is acknowledged with an **emoji reaction** on your
  message — no reply, and nothing about your configuration enters the
  transcript the model reads. That includes a change the *agent* makes through
  its loopback tool: every model change goes through one place, so the panel
  never claims a model you are not on.
- **A widget message cannot be edited.** Zulip refuses a content edit on any
  message carrying a widget (`"Widgets cannot be edited."`), so the panel
  updates by being **re-posted and the old one deleted** — the one and only
  thing this relay ever deletes. The topic still holds exactly one live panel,
  and it lands where you are reading rather than somewhere above the fold. If
  the realm forbids the bot deleting its own message, the old panel is rewritten
  to a one-line pointer where that is possible, and otherwise simply left: stale,
  never wrong, since every button on it is still a valid command.
- Before a place has a conversation, the panel says so and how to start one:
  commands never allocate one, and in an unengaged channel topic a button's
  reply would not even be answered.

## Configuration

`zulip-acp config-schema [prefix]` prints every key, nested ones included,
with its type and doc, generated from the code. `zulip-acp check-config
-config F` checks a file; run it before every reload. The relay refuses a
SIGHUP reload of an invalid file and keeps running, and a start with an
invalid file runs on `F.last-good` and DMs the owners.

Every key is optional except the credentials and `channels` (which may be
omitted only when `"dms": true` makes it a DM-only relay).

| key | default | meaning |
|---|---|---|
| `site` | — | Zulip base URL. Env: `ZULIP_SITE` |
| `site_aliases` | `[]` | other host names the same realm answers to, so an upload link copied from a browser on one of them is still recognised as ours. Bare hosts or full URLs |
| `public_url` | `site` | realm root that humans open, e.g. `https://zulip.example.com/`. Set it when `site` is an internal name a phone cannot reach. The widget link in the system prompt uses it, and its host counts as a `site_aliases` entry |
| `bot_email` | — | bot's Zulip email. Env: `ZULIP_EMAIL` |
| `bot_api_key` | — | bot's API key. Env: `ZULIP_API_KEY` (preferred) |
| `channels` | — | channel names **or** ids to serve; also the allowlist. `"*"` = every channel the bot is subscribed to, tracked live |
| `ambient_channels` | `[]` | channels (names or ids) that engage with **no** @-mention, like a DM |
| `autotopic_channels` | `[]` | channels (names or ids) where a **general chat** message is moved to a topic named after it. The same as a route from a channel to itself |
| `routes` | `[]` | `{from, to, link_back}`: a new topic (or general chat) in `from` moves to `to` as a new task topic, with no @-mention. See [Routes, views and notify](#routes-views-and-notify) |
| `views` | `[]` | `{at, sources, groups, stale_after, collapse}`: one relay-edited message at `"channel/topic"` that lists the topics of `sources` by state |
| `notify` | `[]` | `{at, on_enter, sources}`: a short message at `"channel/topic"` while a topic is in an `on_enter` state |
| `lifecycle` | `[]` | `{when: {states, idle}, action: "archive", prefix_source, sources}`: archive an idle topic by itself. See [Routes, views and notify](#routes-views-and-notify) |
| `sealed_channels` | `[]` | channels the server stores only as ciphertext (zlite-relay format), with an optional owner-reaction `declassify`. See [Sealed channels](#sealed-channels-sealed_channels) |
| `seal` | off | `required: true` is strict mode: the relay starts only when every channel it serves is sealed, DMs are off and `channels` has no `*`; at run time it refuses every DM, upload and post to an unsealed target. `allow_declassify: true` permits `declassify`. `device` (`backend` `tpm`/`se`/`file`, `key_file`, `descriptors`, …) is the relay's zulip-seal device, required with `sealed_channels`; `required` refuses `file`. See [Sealed channels](#sealed-channels-sealed_channels) |
| `dms` | `false` | serve direct messages (1:1 and group). Not gated by `channels` |
| `allowed_user_ids` | everyone | restrict who the relay answers, in channels and DMs alike |
| `update_owner_ids` | none | user ids that may run `!update`, approve auto-updates and confirm a delete. With none, those controls are off |
| `auto_update` | `stage` | auto-update mode: `off`, `notify`, `stage` or `auto` (needs `update_owner_ids`; `auto` is refused on a fleet host) |
| `auto_update_quiet_hours` | none | `"HH:MM-HH:MM"` local window in which no update is applied |
| `fleet_managed` | `false` | versions are owned by converge/`dist.lock`: `!update` runs `update_converge_cmd` |
| `fleet_lock_file` | none | this host's `dist.lock`, shown by `!update --check`; implies `fleet_managed` |
| `update_converge_cmd` | none | shell command `!update` runs on a fleet host; implies `fleet_managed` |
| `agent_cmd` | `["fir","--mode","acp"]` | agent argv |
| `state_dir` | `$XDG_STATE_HOME/zulip-acp` | per-conversation cwds + journal |
| `session_scope` | `thread` | `thread` = one agent session per topic or DM. `thread_user` = one session per (topic, sender). See [Session scope and cwd mode](#session-scope-and-cwd-mode) |
| `cwd_mode` | `local` | `local` = each session's cwd is a directory under `state_dir`. `agent` = the relay sends an opaque placeholder cwd and the agent picks the real one. See [Session scope and cwd mode](#session-scope-and-cwd-mode) |
| `session_idle_timeout_seconds` | `1800` | idle session GC |
| `no_progress_timeout_seconds` | `120` | cut a turn with no agent output **and** no tool activity for this long. Tool calls reset it, so a long-running tool is never cut |
| `prompt_timeout_seconds` | 7200 | absolute ceiling on one turn, regardless of progress. `0`/unset = 2 hours; a negative value disables the ceiling |
| `reload_drain_seconds` | 300 | how long a graceful reload waits for turns before it cancels them and re-execs. With `relay_mcp` on, a cancelled turn continues after the reload, so a few seconds are enough (1 is the shortest). The `-reload-drain-deadline` flag wins |
| `system_prompt` | — | appended to the built-in Zulip formatting block |
| `system_prompt_file` | — | file that REPLACES the built-in Zulip block; a Go text/template with the fields of `internal/prompts/system/prompt.md` (write `:{{.DeleteEmoji}}:` for the delete emoji; it defaults to `fire`). A relative path is resolved against the config file's directory. Read at start and on SIGHUP reload. `check-config` and the reload gate refuse an unreadable or invalid file; at start it is logged and the built-in block is used |
| `disable_system_prompt` | `false` | skip injection entirely |
| `hide_thinking` | `false` | suppress the agent's thought lines |
| `silent_sentinel` | `<<SILENT>>` | agent output meaning "don't reply"; `""` disables abstain |
| `max_message_chars` | `9500` | per-message budget, in **code points** |
| `seal_marker` | `*(continued below)*` | closes a rolled-over message |
| `continuation_marker` | `*(continued from above)*` | opens a continuation |
| `edit_interval_ms` | `300` | streaming edit coalescing |
| `topic_status` | `"emoji"` | show in the topic list where agent work is live. `"emoji"`: put `status_busy` in front of the topic name while a turn runs and `status_question` while the topic's state is `needs_you` (see *Topic state and `!inbox`*); an idle topic has no prefix, and a pending schedule shows none. A plain topic move posts no notice and keeps every user's follow setting. `"resolve"`: the old behaviour — resolve an idle topic (✔) and unresolve it while a turn runs or a schedule is pending; Zulip posts a "marked as resolved" notice for each resolve, and no API flag suppresses it. `"off"` (or `false`): leave topic names alone. `true` means the default. Both modes need the realm's permission to move topics |
| `status_busy` | `"⧗"` | `"emoji"` mode glyph of a topic with a turn running (U+29D7 BLACK HOURGLASS). Literal Unicode, 1–4 characters, no spaces |
| `status_question` | `"⁇"` | `"emoji"` mode glyph of a topic that waits for the user (U+2047 DOUBLE QUESTION MARK). The defaults are monochrome: they have no emoji presentation, so web and mobile draw them in the text colour |
| `stream_edits` | `false` | `true` = publish the answer as it arrives. `false` (default) = **quiet mode**: no intra-turn edits, no `Thinking…` placeholder, one message and one push carrying the answer; liveness is the typing indicator. See below |
| `react_settle_ms` | `200` | pause after the echo of the relay's own message before it pre-adds reactions; `0` disables. The macOS client drops reactions that arrive a few ms after the message |
| `spinner_interval_ms` | `0` (`900` when `stream_edits` is `true`) | animation period of the `Thinking...` placeholder; `0` posts it once and never edits it. Streaming mode only |
| `ack_emoji` | `eyes` | bare emoji name (no colons) reacted onto a message while its turn runs; `""` disables |
| `widgets` | `false` | the realm runs the zulip-lite widgets patch: the system prompt tells the agent it can post live HTML widgets and MCP Apps, and the bundled `widgets` skill is listed. See below |
| `reactions` | `true` | deliver emoji reactions (added **and** removed) into the owning conversation as one coalesced ambient turn. See below |
| `catchup_max_age_seconds` | `86400` | after a cold start, answer messages posted while the relay was down, one collapsed turn per topic; older ones get a one-line notice. `0` = off |
| `archive_channel` | `archive` | channel a topic is **moved** to by the `:wastebasket:` reaction or `!archive`; must be a channel the relay does **not** list in `channels`; the relay subscribes the bot to it but never serves it. `""` disables. See below |
| `delete` | none | a second bot that performs the topic delete confirmed by `:fire:` (or `delete.emoji`), so the relay bot need not be admin. See [Deleting without an admin relay bot](#deleting-without-an-admin-relay-bot-delete) |
| `default_model` | none | the model of every topic with no choice of its own: an exact id or a selector such as `anthropic/claude-opus-*`, resolved at each turn |
| `quick_models` | none | the **emoji model switcher**: up to 5 `{"emoji","model","label"}` entries. See below |
| `quick_models_menu_emoji` | `gear` | reaction that opens the switcher menu |
| `quick_models_sweep_emoji` | `www` | reaction on a switch confirmation that applies it to all sessions |
| `repost_on_close` | `true` | at the end of a **streamed** turn, re-post the finished answer as new messages and delete the placeholder-seeded originals, so the mobile push carries the answer instead of `Thinking...`. A no-op in quiet mode. See below |
| `files` | off | **Large `send_file` uploads** — an optional one-shot relay upload endpoint, reachable by the agent only (not public). Off unless `files.public_url` is set; without it `send_file` is inline-only. See below |
| `mcp_apps` | off | **MCP Apps** — host the `ui://` app a tool opens and post a link to it. Off unless `mcp_apps.public_url` is set. See below |
| `relay_mcp` | `false` | **agent→relay loopback** — let the agent post out of band and schedule prompts back into its own conversation. See below |
| `interject` | off | **mid-turn quick replies** — `{"enabled": true, "min_conf": 7}`. A message that arrives during a running turn is answered by a fork of the session; the fork decides to just answer, inform the running main turn (fir `_fir/session/steer`; otherwise supersede it) or stop it. Without it, or when the fork fails, the message supersedes the turn |
| `inbound_attachments` | `true` | download the files a human attaches into the conversation's `inbox/` and put their local paths (and images, inline, where the agent takes them) in front of the agent. See below |
| `max_attachment_bytes` | `20971520` (20 MB) | cap on ONE automatic download; anything larger is skipped and named in the prompt, and the agent can get it with `fetch_attachment` |
| `max_attachment_total_bytes` | `62914560` (60 MB) | cap on one message's worth of inbound attachments; must be ≥ `max_attachment_bytes` |
| `max_inline_image_pixels` | `1568` | long-edge ceiling, in pixels, for an image inlined into the prompt; `0` disables downscaling. The file in `inbox/` is always the original |
| `max_schedule_depth` | — | obsolete, ignored (logged); budgets bound schedules now |
| `schedule_max_fires` | `20` | default fire budget of a schedule armed by a human turn |
| `schedule_silent_limit` | `0` (off) | stop a schedule after N silent fires in a row |
| `schedule_max_backoff` | `6h` | cap on silent-fire backoff; `off` disables |
| `schedule_max_rearms` | `0` (no cap) | re-arms per chain from the stop-inform turn; `-1` never informs |
| `schedule_default_until` | `24h` | default lifetime of that budget (Go duration, max `168h`) |
| `max_schedules_per_conv` | `10` | schedules armed at once in one conversation |
| `max_schedules_total` | `100` | schedules armed at once across the relay |
| `min_schedule_interval_seconds` | `60` | floor on a repeating schedule |

The API key is declared as a secret and is **scrubbed from the agent's
environment** before the child process starts.

### Skills

The relay injects a fir-style `<available_skills>` catalog into every session's
system prompt, alongside `system_prompt`. Two layers are merged:

- **builtin** — SKILL.md files embedded in the binary (`internal/skills/bundle/`)
  whose frontmatter sets `builtin: true`. They are extracted to a
  content-hashed dir under `<state-dir>/skills/` at startup — a stable path,
  because the system prompt promises the agent these paths stay valid for the
  session and a graceful reload replaces the process image mid-session.
  Extractions from older versions of the bundle are removed as they are
  superseded.
- **host** — `<config-dir>/skills/<name>/SKILL.md`, i.e. next to `config.json`.
  A host skill whose `name` matches a builtin **replaces** it; that is also how
  you disable a builtin (shadow it with a stub).

The builtins are `notes` (persistent scratch), `update` (update and reload
the relay) and `promise` (make a real wake mechanism before the agent says it
will do something later).

The host layer is rescanned on every session create/resume, so a skill dropped
into the host dir is picked up **without restarting the relay**. Builtins are
extracted once per process. A missing or malformed skill dir is logged and
skipped — it never blocks startup.

`disable_system_prompt` suppresses the catalog too.

### Quiet mode (`stream_edits`, `spinner_interval_ms`)

Every edit re-renders the whole message — on the server, in the web/desktop
client, and again on the phone. A long streamed turn therefore *flickers*, and
the placeholder that makes streaming work costs a push notification of its own.
Two knobs cut how often the relay edits its own message:

- `"stream_edits": false` (the default) — **quiet mode**. Set `true` to stream. No intra-turn edits at all, and **no
  `Thinking…` placeholder**: the answer accumulates in memory and the whole
  thing is published once, as a single new message, when the turn closes. You
  lose live streaming; you gain a still screen and **one** push notification,
  carrying the answer.
- `"spinner_interval_ms": 0` — post the `Thinking...` placeholder once and never
  animate it. No spinner goroutine is started at all. Any positive value sets
  the animation period instead (default `900`). It applies to streaming mode
  only — quiet mode has no placeholder to animate.

**Liveness in quiet mode is Zulip's typing indicator.** The relay raises "the
bot is typing…" for the topic (or DM) while the agent works and lowers it on
every exit path. A typing notification is not a message: it generates no
unread, no topic noise, and no push. It expires server-side after
`server_typing_started_expiry_period_milliseconds`, which the relay reads from
your realm at startup and refreshes well inside. The `ack_emoji` reaction stays
as the durable "seen it, working" marker for anyone who was not looking.

`repost_on_close` becomes a no-op in quiet mode — nothing was seeded with a
placeholder, so there is nothing to re-post, and the one message created is
already the answer. `edit_interval_ms` stops mattering too: there is no
coalescing tick left to pace.

The cost of quiet mode is that a relay restart mid-turn leaves **nothing**: text
that was never published cannot survive the process. An agent error or a
superseded turn still publishes whatever was produced, because both close the
message.

### Notifications and `repost_on_close`

Zulip generates a mobile push notification when a message is **created**, never
when it is edited. In streaming mode the relay posts an eager `Thinking...`
placeholder and edits the answer into it, so every push on your phone used to
read `Thinking...` and never showed the reply.

With `"repost_on_close": true` (the default) the streaming experience on
web/desktop is unchanged, but when the turn finishes the relay re-posts the
finished chain as **new** messages and deletes the originals, so a fresh push
carries the real answer. Notes:

- It applies to **streaming mode only**. Quiet mode posts no placeholder, so
  the first message already carries the answer and no repost happens.
- The **whole** chain is recreated, not just the first message — deleting only
  the first would move it below its own continuations. The cost is that a turn
  split across N messages fires N notifications; N is 1 for almost every turn.
- New messages are posted before any old one is deleted, so a failure can never
  lose output; the worst case is a duplicate.
- If the bot may not delete its own messages (`delete_own_message_policy`, or a
  closed delete window), the **first** refused delete disables reposting for the
  rest of the process and logs loudly, instead of doubling every topic forever.
  Set `"repost_on_close": false` to turn the feature off outright.

Separately, the relay suppresses Zulip's **move notices**. Both
`send_notification_to_old_thread` and `send_notification_to_new_thread` default
to true, so every autotopic lift used to make Notification Bot post a notice in
the origin *and* the destination topic — each one a push whose body starts with
a markdown link, which a phone renders as a **blank** notification. Both are
sent as `false`.

### Inline widgets (`widgets`)

Set `"widgets": true` only on a realm that runs the zulip-lite widgets patch
(`WIDGETS.md` in zulip-lite). The patched web app shows a `widget-html` block
in a bot message as a live, sandboxed frame, and is also an MCP Apps host.
With the key on, the system prompt gets a short "Inline widgets" note with the
realm root link from `site`, and the agent sees the bundled `widgets` skill,
which holds the full format, `widget-data`, `src=` uploads and the sandbox
limits. With the key off (the default) the agent hears of neither: on a stock
realm a widget is only a collapsed spoiler.

### Emoji reactions (`reactions`)

With `"reactions": true` (the default — opting out is the deliberate act) an
emoji reaction reaches the agent as one compact ambient turn:

```
[reaction] Ada Lovelace added :tada: to your own message 1234 ("the first few words…")
```

Taking a reaction back is delivered too — `removed :tada: from …` — because
un-reacting is real signal: an approval withdrawn, a trigger retracted.

**A burst is one turn.** Reactions are buffered per conversation for a few
seconds and delivered together:

```
[reactions] 3 in this conversation:
- Ada Lovelace added :tada: to your own message 1234 ("…")
- Bob Miller added :+1: to your own message 1234 ("…")
- Carol removed :eyes: from message 1200 by Dave ("…")
```

Ten people reacting to the same message costs one turn, not ten — which is what
makes the default affordable. A reaction that arrives while a turn is running is
folded into the same buffer rather than cancelling it or being dropped, and a
burst larger than 20 is still one turn (the rest are counted, not listed).
Buffering applies to reactions only: inbound human messages are never delayed.

The gating is deliberately narrow, because Zulip's `reaction` events are **not**
limited by the event queue's narrow — the relay sees reactions on everything the
bot can see. In order:

- only `add` and `remove` ops (anything else is a shape we do not understand);
- the relay's own reactions (the `ack_emoji`, the `!opts` tick) and any other
  bot's are dropped before anything else, so it can never loop on itself;
- `allowed_user_ids` applies exactly as it does to messages;
- the reacted-to message must resolve to a conversation the relay is **already
  engaged in**. A reaction never creates a conversation or a session: it cannot
  summon the bot;
- unresolved lookups are rate-limited and cached, so realm-wide reaction traffic
  cannot drive the relay's API usage.

It is delivered on the **ambient** path, so the agent can decline it with
`silent_sentinel`. Which reactions deserve a reply is the **agent's** judgement,
never a relay-side heuristic: the relay delivers every reaction that passes the
gates above and makes no attempt to guess which ones are interesting. The
built-in system prompt therefore sets the norm — a reaction is signal, not a
request; most deserve no reply at all; answering with the sentinel is the
expected outcome, not a failure; reply only when the reaction plainly changes
something or plainly asks for something; and never send a "thanks!"-style
acknowledgement. Set `"reactions": false` if you would rather a stray `:+1:`
never cost a turn.

The three **relay-side** gestures — `:wastebasket:` to archive, `:fork_and_knife:`
to branch, `:bulb:` to improve — ride the same path and are consumed *before* the agent is involved,
so they never cost a turn and never reach the model. They do, however, share its
off switch: `"reactions": false` disables them along with everything else, and
the typed `!archive`, `!branch` and `!improve` remain.

### Emoji model switcher (`quick_models`)

A shortlist of models, each bound to one emoji, switched with taps and no
tokens. The relay handles all of it; the agent never sees these reactions.

```json
"quick_models": [
  {"emoji": "brain", "model": "anthropic-sub/claude-opus-*", "label": "Anthropic sub · Opus"},
  {"emoji": "fish",  "model": "sakana/ultra",                "label": "Sakana · Ultra"}
]
```

`model` is an exact id or a **selector** for the newest model of a family. The
relay resolves it against the agent's live model list, and the menu shows the
result: `Anthropic sub · Opus → anthropic-sub/claude-opus-5-6`.

| Selector | Gives |
|---|---|
| `anthropic/claude-opus-*` | the highest version; `*` matches only a version such as `5`, `5-6` or `5.6` |
| `anthropic/claude-opus-5-*` | the highest 5.x |
| `anthropic/opus/latest` | short form: provider (a unique prefix is enough), family, `latest` |

Dated ids and variants (`-fast`, `:batch`) do not match, unless the selector
names the variant (`claude-opus-*:batch`). `!model` and the agent's `set_model`
tool accept selectors too.

**No tap is needed for a new model.** The relay resolves a selector at the
start of each turn. When a newer model is in the agent's list, the topic moves
to it on its next turn. Set `default_model` to a selector and every topic, old
or new, follows it:

```json
"default_model": "anthropic/claude-opus-*"
```

The order is: the topic's own choice (`!model`, an entry emoji, `set_model`),
then the model applied to all sessions with `:www:`, then `default_model`, then
the agent's default. An exact id is a pin and does not move. When a selector
matches nothing, the topic keeps its model and the relay logs it.

1. React `:gear:` on any relay message. The relay posts a menu with the
   current model and one line per entry, and pre-adds every entry's emoji.
2. Tap an entry's emoji (on the menu or on any relay message). This topic uses
   that model from its next turn — the same path as `!model`. The relay posts a
   confirmation and pre-adds `:www:` to it.
3. Tap `:www:` on that confirmation. Every conversation switches — an idle one
   on its next turn, a running one when its current turn ends; nothing is
   cancelled. It clears each topic's own choice and becomes the default of all
   topics, old and new. The default is kept in `quick_default_model` in the state directory.

Only allowlisted humans count, only on the relay's own messages, and removing a
reaction does nothing. The switcher works when `"reactions": false` too. At
load the relay rejects more than 5 entries, a duplicate emoji, an empty model,
and an emoji that is already a control (`wastebasket`, `fork_and_knife`,
`bulb`, `gear`, `www`, the `!opts` chips `new`, `octagonal_sign`, `bar_chart`, `check`,
`alarm_clock`, the menu and sweep emojis, `ack_emoji`). The sweep reaches
**every** conversation the relay holds, other people's DMs included: any
allowlisted user can switch all of them with one tap. `:www:` on a relay
message that is not a confirmation (or one from before a restart) only
replies; it never reaches the agent. A model the agent does
not offer is marked in the menu, logged as a warning, and refused on tap.

On a fleet host, `scripts/converge.sh` writes a default `quick_models` block
when the host has none. It builds the block from `quick_models_catalog` in
`distro.json`, filtered to the providers the host's fir has a login for. It
never overwrites a block that is already on the host or in the bot spec. See
the `update` skill.

### Branching a topic (`!branch`)

An idea surfaces in the middle of a conversation and deserves a topic of its
own. Type, in the topic it surfaced in:

```
!branch <text>
!branch #**other-channel** <text>
```

`<text>` is the **first message** of the new topic — both the opening prompt
and, through the same first-line heuristic `autotopic_channels` uses, the
topic's name. The origin agent never sees the command.

Or **react `:fork_and_knife:`** on any message in the topic. That branches
*that message*: its body becomes the text above — the seed, the topic's name
and the new session's first prompt — and the branch point is the message you
tapped, so the branched session reads the origin up to it and no further. The
gesture is the answer to "this deserves its own topic" when the thing that
deserves one has already been said.

What happens:

- a new topic is created in this channel, or in the one you named. On a
  case-insensitive collision with a topic that already exists there the name
  gets a ` (2)` suffix — a branch never appends into a live conversation;
- the relay posts one opening message in it, @-mentioning you, so your phone
  actually surfaces the topic you are not looking at;
- one pointer line — `branched → #**channel>New topic**` — goes into the origin
  topic;
- the new session's first turn is `[branched from #**channel>Origin topic@<id>**]`
  followed by your text;
- the journal records the origin as (channel, topic, **bare message id**), in
  the same atomic write that allocates the conversation. The id is what the
  origin is actually located by at read time: `!archive` — or any human — can
  rename or move a topic, so the stored name rots, and a later topic of the same
  name would otherwise be read instead.

The context is **not** summarised into the new topic. It is pulled, lazily, by
the agent that needs it: with `relay_mcp` on, the branched session's `history`
tool gains `origin: true`, which reads the origin conversation clamped to
messages **at or before** the branch point. A lazy fetch cannot be wrong about
what matters; a summary written before anyone knows what the branch is about
can. It also means you can branch out of a topic the relay was never engaged in
— a human-only thread in an ambient channel — where there is no session to ask
for a summary in the first place.

The permission model is one sentence: **a session may read its declared parent
conversation, and nothing else.** One hop only — the parent's own parent is not
reachable, or "read my ancestors" would quietly become "read everything".

From a **direct message** you must name a channel. The relay will not guess
where to publish the contents of a private conversation. The destination must
be a channel the relay serves, and a branch that would land in the topic it was
typed in is refused — that is not a branch.

The differences of the reaction form all follow from a reaction carrying no
text of its own:

- the destination is **this channel**; there is nowhere in a reaction to name
  another one. In a **direct message** the `:fork_and_knife:` is therefore not
  a branch trigger at all — it is passed to the agent as an ordinary reaction,
  and `!branch #**channel** <text>` is how you branch out of a DM;
- the person who **reacted** is the one who branched: the seed message
  @-mentions them and the log line names them, not whoever wrote the message
  being spun out;
- a second person tapping `:fork_and_knife:` on the same message does not get a
  second topic — the relay replies with a link to the one that already exists,
  under whatever name that topic has *now*. If it has since been retired
  (`!new`) the next tap branches afresh;
- the new session's first turn says who **wrote** the branched message when that
  is not the person who tapped, so the agent is never told the reactor said
  words they did not;
- un-reacting does nothing. A branch has created a topic, a conversation and a
  turn, and none of that can be taken back by removing an emoji;
- the origin conversation is never interrupted. No turn is cancelled and no
  claim is taken there — the pointer line is the only thing written to it — so
  tapping mid-answer costs that answer nothing.

The same `allowed_user_ids` gate that governs messages governs the gesture.

If the origin's branch-point message is later deleted, or its topic moves to a
channel the relay no longer serves, `origin: true` simply reports that the
origin is no longer reachable. It never falls back on the stored name.

#### Improve the system (`:bulb:`, `!improve`)

React `:bulb:` on the message where something went wrong. This is a branch at
that message, as above, with a different job: the new session finds out what
in the system (config, prompts, skills, notes, tools) caused the problem,
checks past sessions for the same problem, and proposes a change. It changes
nothing until you choose. The new topic is named `Improve: <origin topic>`.

`!improve [text]` does the same from the latest message; the text is optional.
A message can have one `:fork_and_knife:` topic and one `:bulb:` topic. In a
direct message there is no channel for the topic, so `!improve` says so and
`:bulb:` goes to the agent as an ordinary reaction.

### Linked messages are hydrated

When an incoming message contains a link to another Zulip message —
`#**channel>topic@949**`, or any URL with `/near/949` in it — the relay fetches
that message and puts it in front of the agent as a `[linked]` block, so "see
this" means something.

Bounded on purpose: at most three per message, each body truncated, deduped so
re-pasting the same link does not re-inject it, and — the check that matters —
**the same channel only**. `GET /messages/{id}` runs with the *bot's*
permissions, and the bot is subscribed to every channel it serves, so "served"
alone would let anyone in one served channel paste a `/near/` link into another
and have the relay read out a channel they cannot see. Restricting hydration to
the channel the link was posted in makes the check free and exact: whoever
posted there can read there. There is no hydration in a direct message, in
either direction.

### Attachments (`inbound_attachments`)

A Zulip message never carries a file. It carries markdown containing
`![photo.jpg](/user_uploads/2/20/HASH/photo.jpg)`, and the bytes sit behind an
authenticated endpoint — so an agent handed the raw text is handed a path it
cannot open, and answers "I can't see the attachments".

With `"inbound_attachments": true` (the default) the relay downloads them for it,
into `inbox/` in the conversation's working directory, and appends a block like:

```
[relay] This message has attachments. They have been downloaded into this
conversation's working directory — read them from the local paths below, do not
fetch the Zulip links.
- photo.jpg — local path: /…/convs/c1a2b3/inbox/photo.jpg (image/jpeg, 1.8 MB). Zulip link: /user_uploads/2/20/HASH/photo.jpg
```

The Zulip link is kept so no context is lost, and where the agent has advertised
ACP's `image` prompt capability the image *itself* also goes in as a content
block, so a vision model sees it without a tool call. Everything else is
path-only — as is any image over 5 MB, or past 10 MB of inlined images in one
message, which belong on disk rather than in a prompt.

Both `![alt](path)` and `[name](path)` are recognised, as is the absolute
`https://<your-realm>/user_uploads/…` form that "Copy link" produces. **A URL on
any other host is ignored**: the bot's credentials never leave its own realm.

If your realm answers to more than one name — say the relay dials a Tailscale
name while the humans browse a vanity domain — list the others in
`site_aliases`, or a link pasted from the other name is silently not an
attachment:

```json
"site": "https://zulip.internal.example",
"site_aliases": ["zulip.example.com"]
```

Composer-attached files are unaffected either way: those are relative paths.

Bounds, because anyone who can post in a served channel can attach a file: ten
references per message, `max_attachment_bytes` per file, and
`max_attachment_total_bytes` per message. Anything over cap — or any download
that simply fails — is **skipped and named**, so the agent is told what it did
not get and the turn still happens. Nothing here can fail a turn.

The files **persist**, next to the conversation's other state. `!new` does not
delete them: it starts a fresh conversation with a fresh working directory, so
the new session sees an empty `inbox/` while the old files stay on disk. Prune
`inbox/` yourself if a long-running conversation collects more than you want to
keep.

### Archiving a topic (`archive_channel`)

A finished conversation can be got out of the way with one gesture: react
`:wastebasket:` to the relay's **last** message in the topic — or type
`!archive` (`!arch`) — and the relay posts a warning. React `:wastebasket:` **to
that warning** and the topic is moved, whole, to `archive_channel`. The relay
adds `:wastebasket:` to the warning itself, so one tap confirms. It also adds
`:wastebasket:` to an answer whose footer says `✅ done`, so one tap there
starts the archive.
React `:fire:` (or the `delete.emoji` you configure) instead to **delete** the topic for good. The relay pre-adds
`:fire:`, and the warning and `!help` name it, only when a delete can succeed: a `delete` block is configured (below),
or the relay bot is an organisation administrator. Without either, a `:fire:`
still tries, and the relay names the `delete` block in the topic when Zulip
refuses.

#### Restoring a topic (`!restore`)

In the archived topic, type `!restore` (`!revive`, `!unarchive`) or react
`:recycle:` to any of its messages. The relay moves the whole topic back to the
channel it came from and posts "♻️ Restored by …" in it. The old session is not
resumed: the next message starts a fresh conversation. If the channel already
has a topic of the same name, the relay asks first: react `:recycle:` to its
warning to merge the two. The relay acts on these two triggers only; it ignores
every other message in the archive channel.

The relay records where each topic came from when it archives it. For a topic
archived by an older release it uses the retired conversations of the same
name, and refuses when they came from more than one channel.

Several relays can share one archive channel. Each sees every `!restore` and
`:recycle:`, but only the relay that archived the topic acts. A relay with no
record of the topic stays silent, unless the topic holds a message it sent: then
it says it cannot restore the topic. A relay uses the match by name only when it
sent a message in the topic.

To see `!restore` and `:recycle:`, the relay subscribes the bot to the archive
channel at startup and does not narrow the event queue while archiving is on.
Zulip sends reaction events only to the subscribers of a channel. The served set
never includes the archive channel, also with `"*"` in `channels`, so the
subscription does not make an archived topic engage the relay. If the subscribe
fails, the relay logs a WARN: `:recycle:` then does not work, and `!restore`
works only in a public archive channel (the queue then asks for
`all_public_streams`). Both controls work with `"reactions": false`.

#### Deleting without an admin relay bot (`delete`)

The relay bot does not need to be an administrator. Give the delete to a second
bot whose only extra power is to delete messages:

1. Create a second bot (for example `del-bot@example.com`) and download its API key.
2. Create a user group that holds only that bot.
3. Set the organisation setting **who can delete any message**
   (`can_delete_any_message_group`, Zulip 10+) to include that group.
   Zulip's bulk `delete_topic` endpoint is admin-only, so for a bot that is not
   an administrator the relay deletes the topic one message at a time with
   `DELETE /messages/{id}`, which honours this setting.
4. Put the key in a file with mode `0600`: `install -m 600 /dev/null ~/.config/zulip-acp/delete.key`, then write the key into it.
5. Add the block to the config:

```json
"delete": {
  "bot_email": "del-bot@example.com",
  "key_file": "/home/relay/.config/zulip-acp/delete.key",
  "scope": "topic",
  "owners_only": true
}
```

| Field | Default | Meaning |
|---|---|---|
| `bot_email` | required | the delete bot's e-mail |
| `key_file` | required | absolute path of the file that holds its API key; must not be readable by group or others |
| `scope` | `topic` | what a delete may remove; `topic` is the only value |
| `owners_only` | `true` | only `update_owner_ids` may confirm a delete (needs at least one owner) |
| `emoji` | `fire` | bare Zulip emoji name that confirms a delete. It must not be `wastebasket`, a `quick_models` emoji or another relay control emoji |

The relay reads the key once at startup and checks it with `GET /users/me`. The
key is never put in the agent's environment, the system prompt, the state
directory or a log. The relay uses it ONLY for `delete_topic` on the `:fire:`
confirmation (and the per-message fallback), with the same arm, expiry and identity rules as an archive. The
agent has no tool for it. Every delete is logged: who, user id, channel, topic
and the warning message id.

With an archive channel configured, a delete first moves the topic there and
deletes it in that channel, so the delete bot must be able to access the archive
channel too. If it cannot, the topic stays in the archive channel and the log
says so.

**Residual risk.** The agent runs as the same unix user as the relay, so it can
read the key file. The key can only delete messages, not administer the realm.
A self-hosted Zulip keeps deleted messages restorable for
`ARCHIVED_DATA_VACUUMING_DAYS` (default 30), so a delete that should not have
happened can be undone by a server administrator in that window.

An archive deletes nothing. The messages travel with the topic, and the conversation's
`state/convs/<id>/` working directory stays exactly where it is. What ends is the
conversation: the in-flight turn is cancelled, the ACP session stops, the journal
entry is retired, and only then is the move issued — in that order, because the
move arrives back as the same `update_message` event a rename does, and a session
that migrated with it would follow the topic into the archive instead of ending.

The destination must be a channel the relay does **not** serve. That is what
makes an archive final: an unserved channel is outside the allowlist by
construction, so an archived topic cannot re-engage the relay, and recovery is
one move back. What accumulates there is a retention-policy question, not the
relay's.

**Old topics have a limit, and it is checked up front.** Zulip caps how far back
a non-moderator may move messages (`move_messages_between_streams_limit_seconds`,
often 7 days), judged against the **oldest** message being moved — which, for a
whole-topic move, is the oldest message in the topic. The relay reads that limit
at startup and, before it arms anything, checks the topic's oldest message
against it. A topic that reaches too far back is refused **with nothing changed**;
without that check the move failed at the last step, after the conversation had
already been ended and retired, leaving the topic where it was with nothing
attached to it. To lift the limit, set it to "any time" in organisation settings
or give the bot the **moderator** role — moderators are exempt. A preflight that
cannot answer is also a refusal.

"The relay's last message" survives a restart: it is written through to the
journal and, failing that, resolved with one narrowed `GET /messages`, so the
gesture works on an old topic and not only on one the relay has answered in
since it last started. A conversation that has been retired (`!new`, or an
earlier archive) owns no message and arms nothing.

Only the confirmation counts, and only on the warning message: another emoji does
nothing, a `:wastebasket:` somewhere else does nothing, un-reacting does nothing.
An unconfirmed arming simply **expires** after two minutes and is logged; a later
tap is never a late confirmation — it starts a fresh cycle with a fresh warning.
The same `allowed_user_ids` gate that governs messages governs the gesture.

The relay settles at **startup** whether any of this can work — the channel
exists, it is not served, and realm policy
(`can_move_messages_between_channels_group`) lets the bot move messages between
channels — and silently disables the control with an explanatory log line if not.
Nobody should discover a missing permission by tapping the emoji. Zulip 12.0+ is
needed to answer that permission question about a *bot* user; on an older server
the control stays off.

A topic a human moves out of the served set by hand is treated the same way: the
conversation is retired rather than allowed to follow the topic somewhere the
relay does not answer.

### Topic state and `!inbox`

With many topics, you cannot tell which are finished and which need a look.
Zulip's ✔ does not mean "done", and the agent writes last in almost every
topic. So each topic can carry a STATE that lasts across turns:

- `needs_you` — the agent waits for your answer or decision. The topic name
  shows `status_question` (⁇) in emoji mode. Your next message in the topic
  (not a `!` command) sets it back to no state before the turn starts; the
  agent can set `needs_you` again.
- `fyi` — a result is there to read; nothing is needed from you.
- `waiting` — work goes on without you (a build, a branch, a schedule).
- `blocked` — the agent cannot continue, and an answer alone will not fix it.
- `done` — nothing is left to read or do. `!inbox` leaves it out.

The footer of each answer shows the state: `✅ done` (for `done` and `fyi`),
`👉 needs you`, `⏳ waiting` or `⛔ blocked`. With no state it shows nothing. It
never says done while a schedule is pending or when the turn was stopped early.

A new topic has no state. The agent records a state with the `topic_state`
loopback tool (needs `relay_mcp`) only when it changes; it is not asked to state
it every turn. You override it with `!state <state> [reason]`. `!new` keeps it.

`!inbox` posts one list: each topic as a link, the age of its last activity and
its reason. A topic with three or more turns since its state was recorded is
flagged "state may be stale". It lists the channel you send it in, because the
bot can read every channel it serves and a list of all of them would show one
channel's topics to the readers of another. An owner (`update_owner_ids`) gets
every served channel, from any channel or DM. Mentions in a reason are
silenced, because a reason is shown in places its author did not write in.

When a BRANCHED topic first moves to `done` or `fyi`, the relay posts one line in
the parent topic: `⤷ branch result: <link> — <reason>`. No message moves.

To seed states once from a triage file
(`{conv_id: {topic, stream_id, state, reason, dup_of, set_at, set_by}}`):

```
zulip-acp import-states [-config F] [-state-dir D] topic-states.json
```

The command checks the file and stages a copy in the state dir; it never writes
the journal, which the running relay owns. The relay applies it at its next
start or graceful reload (`systemctl --user reload …`), only to topics with no
state yet, with `set_by` `import`. An entry with `dup_of` becomes `done` with
the reason "dup of <dup_of>".

### The agent→relay loopback (`relay_mcp`)

With `"relay_mcp": true` the relay hosts a small MCP server on a private unix
socket and advertises it to its own child agent. The agent can then:

- read its `status`, `list_models` and `set_model` — the same controls as the
  `!commands`, through the same code;
- `post` a message into **this** conversation out of band, so a long task can
  report progress, or a result can arrive after the turn that started it has
  ended. The result gives the posted message id(s);
- `schedule` / `list_schedules` / `unschedule` a prompt to itself. On fire it
  re-enters the same conversation with its full history and the answer streams
  into the topic normally.
- `rename_topic` — rename the topic **this** conversation lives in. It exists
  for the `autotopic_channels` placeholder above: the relay names a new topic
  from the opening line before anything has understood it, and the agent is
  the only thing that can do better. The rename is **deferred to the end of
  the turn** — a turn posts into the topic it started in, so moving it early
  would split the answer in two — and it moves the whole topic, so the
  conversation and its session follow it.
- `branch` — spin work out into up to 10 new topics in the same channel at
  once, each with its own session that starts on its seed immediately. It is
  the agent twin of `!branch`: each task names a `from_msg` in **this** topic
  (the branch point, as `history` shows it) and an optional `seed` and
  `title`. The relay posts the links in this topic, and one line in the root
  topic when a branch branches again.
- `react` — add an emoji reaction, as the bot, to a message in **this**
  conversation. With the id `post` returns, the agent can ask a question and
  pre-add one emoji per choice, so the user taps an answer instead of typing
  one. A `msg_id` from any other topic or DM is refused.
- `topic_state` — record what the user must do with **this** topic
  (`needs_you`, `fyi`, `waiting`, `blocked`, `done`, plus a one-line reason),
  only when it changes. See *Topic state and `!inbox`*.
- `inbox` — read the same list `!inbox` shows. Read-only.
- read `history` — the conversation's **own earlier messages**, oldest first,
  as raw markdown, including the bot's own past replies. That is how an agent
  whose session was cleared (or that started after a restart) recovers what a
  topic was about, without shelling out to the Zulip API with the bot's
  credentials.

That is what makes *"go do X and tell me when it lands"* expressible.

It is **off by default** because it is a real widening of what a
prompt-injected agent could do. Three things bound it:

- **It can only speak where it already is.** The conversation is resolved from
  the MCP connection token, server-side. No tool takes a channel, topic or
  user as an argument, so there is no way to address anywhere else — and that
  applies to reading as much as to posting: `history` can only read the topic
  or DM the call came from, `rename_topic` can only rename that same
  topic, `react` can only react to a message in it, and `topic_state` can only
  set that topic's state. `inbox` lists the relay's topics but changes nothing. `branch` is the one tool that writes elsewhere: it opens NEW topics in
  the caller's own channel, posts a notification line in the root topic of its
  branch tree, and its branch point must be in the caller's topic.
- **Output is bounded.** `history` caps each message body and the reply as a
  whole, keeps the newest end, and states the `before_id` to page further
  back — one call cannot flood the agent's context window.
- **Scheduling is bounded in depth, breadth and rate** (the four keys above),
  so a schedule that schedules a schedule always terminates.
- **You can see and kill what is armed**: `!schedules` lists it, `!unschedule`
  cancels it, and `!status` reports the count.

`!new` does **not** cancel schedules — it clears context, not commitments — so
use `!unschedule` for that. A firing is at-most-once: a crash in the moment
between claiming a due schedule and running it loses that one firing, which is
the safe direction for work nobody is watching.

The socket lives in a 0700 directory, the socket file is 0600, and each
session gets its own random token. Nothing outside this host's user can reach
it, and nothing outside the relay's own child agent is told it exists.

### MCP Apps (`mcp_apps`)

An MCP App is a tool that comes with an HTML user interface (a `ui://`
resource). Zulip cannot show HTML in a message, so the relay hosts the app on a
page of its own and posts a link in the topic:

```json
"mcp_apps": { "public_url": "https://apps.example.com" }
```

When the agent calls such a tool, the topic gets `🧩 Open app: <tool>`. The
page runs the app in a sandboxed iframe. The app can call tools of its own MCP
server, and a message it sends becomes a new turn in the topic — echoed into
the topic first, so the history stays complete. The link holds a random token
and expires after `ttl_hours` (default 24). The token is the only check:
`allowed_user_ids` cannot apply to a browser, so anyone with the link can use
the app. Turn this on only where every reader of the served topics may drive
the agent.

The relay listens on a loopback address only (`listen`, default
`127.0.0.1:8737`). You must put a reverse proxy with TLS in front of it at
`public_url`, with WebSocket upgrades passed through. An optional
`content_url` serves the app HTML from a second origin. It needs fir 1.42.0 or
later, which passes MCP data through ACP (`dev.fir.mcp/v1`). See
[docs/mcp-apps-design.md](docs/mcp-apps-design.md).

### Files (`send_file`, `list_attachments`, `fetch_attachment`)

With `relay_mcp` on and fir 1.52.0 or later, the agent gets three file tools
(acp-kit `relaytool`, MCP files extension):

- `send_file` posts a file into the topic. A small file (up to 8 MiB) comes
  inline; the relay uploads it with the bot's credentials and posts a link.
- `list_attachments` lists the `/user_uploads/…` links that humans posted in
  the last 100 messages of the topic (never a bot's, so the agent cannot
  `post` a link to another file and then fetch it). `fetch_attachment` saves one
  of them into the conversation's `inbox/`, with the bot's credentials, and
  reports the path. No link leaves the relay, and the agent needs no MCP files
  support.
  It takes any file the Zulip server accepted: `max_attachment_bytes` limits only
  the automatic downloads.
  The relay cannot save a file with `cwd_mode` `agent`: the call then fails. To
  allow a download link in that case, set `"files": {"public_download_links": true}`. **Anyone who holds such a
  link can download the file without a login for about 60 s.** It needs an agent
  with MCP file downloads and a Zulip server on https.

This works with no extra config. A file over the inline limit needs an
https URL the agent's client can upload to without credentials. The relay
finds one in this order:

1. **zlite.** At startup the relay probes `POST /api/v1/zlite/upload_targets`.
   If the server has it, the server mints a single-use PUT URL per file
   (`GET /api/v1/zlite/upload_targets/<token>` then reports the stored
   `/user_uploads/…` path). No relay config is needed.
2. **Stock Zulip** (the probe gets 404). Zulip has no credential-free upload
   URL (its uploads, web and API, need a session or the API key), so the relay
   can serve a one-shot endpoint of its own. It is OPTIONAL and off unless you
   set:

```json
"files": { "public_url": "https://relay-host.tailnet.ts.net" }
```

The relay does NOT need to be public. Only the agent (the MCP client) must
reach this URL: a tailnet https name (`tailscale serve` to the listener) or an
agentbox share is enough. For each file the relay makes a random, single-use
URL `<public_url>/up/<token>` that expires after 10 minutes. The client PUTs
exactly the announced number of bytes to it; the relay forwards them to
`/user_uploads` and posts the link. No credential is in the URL. The relay
listens on a loopback address only (`listen`, default `127.0.0.1:8738`); the
https front must allow a body of at least `max_mb` (default 25, keep it at or
under the realm's upload limit). A restart forgets the pending tokens; the client then uploads again.

With neither, `send_file` is inline-only. `max_mb` applies to both upload
paths. The relay logs which one it uses at startup.

Useful flags: `--print-paths`, `--version`, `--channels`, `--agent-cmd`,
`--state-dir`. Set `ZULIP_ACP_DEBUG=1` for protocol-level logging.


### Sealed channels (`sealed_channels`)

A sealed channel keeps its text off the Zulip server: the relay seals
every post, edit and topic name in the
[zlite-relay](https://github.com/kfet/zlite-relay) wire format
(zulip-seal v0.3: post-quantum hybrid keys, held by a TPM or the Secure
Enclave), opens
everything it reads, and drops content that does not open. A `zlite-edge`
in front of the server shows the text to your clients. Use it for a work
relay that talks to a server you do not trust with work text. Files and
widgets are refused there, and an owner's `:outbox_tray:` reaction
copies one message out in plaintext to a channel you name
(`declassify`). See [docs/sealed-channels.md](docs/sealed-channels.md).

### Session scope and cwd mode

Every agent call the relay makes — `session/new`, `session/resume`,
`session/load`, `session/fork` and `session/prompt` — carries the message
that caused it as origin `_meta` under the key `dev.acp-kit.origin/v1`:
`platform` (`"zulip"`), `team_id` (the `site`), `user_id`, `channel_id`
(empty in a DM), `thread_id` (the topic, or the DM key), `message_id`,
`is_dm` and `is_mention`. The prompt text does not name the sender. A user's
own text that starts with `/` gets a one-line relay note in front, so that
the agent does not run it as a slash command.

`session_scope`:

- `thread` (default): one session per topic or DM, shared by everybody in
  it. A new message supersedes the turn in progress, whoever sent it.
- `thread_user`: one session per (topic, sender). Each message goes to its
  sender's session, and each reply starts with an @-mention of the user it
  answers (not in a one-to-one DM, where there is nobody else). A new message
  supersedes only its sender's own turn; turns of other users in the same
  topic continue. `!stop`, `!new`, archive and the reload drain still act on
  the whole topic. Reactions and scheduled prompts use the topic's shared
  session. The relay records one streaming message per topic for restart
  recovery, so after a crash only the newest reply is marked interrupted.

`cwd_mode`:

- `local` (default): each session's cwd is `<state_dir>/convs/<key>` on this
  host.
- `agent`: the relay sends the placeholder `/acp-agent-cwd/<key>`, where
  `<key>` is the session key (the conversation id, plus `-u<user id>` in
  `thread_user` scope). It is not a path on any host, and the relay never
  creates it. The agent side maps it to a real directory. Because each session
  key has its own placeholder, `session/list` and resume still find each
  conversation's sessions. Inbound attachments and the outbox stay on the
  relay host under `state_dir`, so an agent on another host gets inbound images
  only inline. `!login` and the pasted redirect that completes it belong to
  the sender: one user's pending login does not take another user's message.

## Running as a service

```bash
cp packaging/systemd/zulip-acp.service ~/.config/systemd/user/
chmod 600 ~/.config/zulip-acp/env      # holds ZULIP_API_KEY=…
systemctl --user daemon-reload
systemctl --user enable --now zulip-acp
loginctl enable-linger $USER           # survive logout
journalctl --user -u zulip-acp -f
```

### Graceful reload

```bash
systemctl --user reload zulip-acp      # binary or config change
```

SIGHUP makes the relay stop polling the Zulip event queue **without deleting
it**, wait for every in-flight agent turn to finish posting, and then re-exec
the on-disk binary **in place, same PID**. The queue buffers server-side across
the window and the new image resumes it at the same `last_event_id`, so nothing
posted during the reload is lost and nothing is delivered twice.

That matters because a hard restart is silently lossy: the event-queue cursor is
in-memory by design, so a cold start registers a fresh queue at the server's
*current* `last_event_id` and never sees anything posted before that instant —
including the message that triggered the turn the restart just killed.

It also means an agent hosted by this relay can run
`systemctl --user reload zulip-acp` **inline, mid-turn**:
`ExecReload` is a bare `kill -HUP` that returns immediately, and the relay
waits for that very turn to drain before it execs. A turn that outlasts the
drain is cut, and the new image continues it about 30 s later, up to 3 cuts in
a row. That needs `relay_mcp`; without it the topic waits for a message.

A hard `restart` is still required for three things: a change to the unit file,
a service that is stopped or dead, and the **first cutover** onto a build that
has reload support (the older binary has no SIGHUP handler and would just die).

Two knobs bound the drains: `-reload-drain-deadline` (5m, or `reload_drain_seconds`;
turns still running at the deadline are cancelled, and each blocking topic is
logged with its turn age) and `-drain-deadline` (30s, a service stop — keep it under
`TimeoutStopSec`). Details in
[docs/graceful-reload.md](docs/graceful-reload.md).

## Documentation

- [docs/graceful-reload.md](docs/graceful-reload.md) — how
  `systemctl --user reload` drains and re-execs in place, why the Zulip event
  queue makes a master/worker supervisor unnecessary here (unlike `poe-acp`),
  and the failure modes.
- [docs/zulip-acp-design.md](docs/zulip-acp-design.md) — architecture, the three
  decisions that matter, and what was deliberately *not* ported from `slack-acp`.
- [docs/zulip-protocol-reference.md](docs/zulip-protocol-reference.md) — the
  Zulip wire protocol as **measured**, including the three traps that cost real
  debugging time: silent truncation, the `/register` narrow operand, and system
  bots posting into your topics.
- [docs/mcp-apps-design.md](docs/mcp-apps-design.md) — how MCP Apps are
  hosted outside Zulip: the link, the host shell, the bridge, and the security
  model.
- [docs/sealed-channels.md](docs/sealed-channels.md) — sealed channels:
  what is sealed, what is refused, declassify, and the set-up with a
  `zlite-edge`.
- [BACKLOG.md](BACKLOG.md) — what is deliberately not done yet, and why.
- [internal/skills/bundle/update/SKILL.md](internal/skills/bundle/update/SKILL.md)
  — the update/reload procedure. It is **shipped in the binary**: every session
  the relay spawns gets it in its skills catalog, so a relay can be asked to
  update itself. Ordinary markdown, so read it like any other doc.
- [skills/deploy/SKILL.md](skills/deploy/SKILL.md) — first-install layout. Not
  embedded: you need it *before* there is a relay to ask. `fir` finds it with
  one line of **global** config — relative skill paths resolve against the
  working directory, so this discovers `./skills/` in every project that has
  one:

  ```json
  // ~/.config/fir/settings.json
  { "skills": ["skills"] }
  ```

  Add `internal/skills/bundle` to that list when working in this checkout, to
  pick up the embedded skills from source rather than from the installed binary.
  A per-checkout `.fir/skills -> ../skills` symlink works too (fir follows and
  de-duplicates symlinked roots). `.fir/` itself is deliberately untracked:
  agent configuration is per-deployment, the repository only ships the content.

## Development

```bash
make          # vet, race+shuffle tests with a 100% coverage gate, 5 cross-builds, licenses
make test     # quick
```

Live tests run against a real server and are excluded from the coverage gate:

```bash
ZULIP_LIVE=1 ZULIP_SITE=… ZULIP_EMAIL=… ZULIP_API_KEY=… ZULIP_CHANNEL=zulip-acp-tests \
  go test -v ./test/
```

A couple of them need a **second, non-bot account** subscribed to the same
channel — a reaction the bot added itself proves nothing about what somebody
else's reaction does. They skip unless it is supplied:

```bash
ZULIP_OTHER_EMAIL=you@zulip.example ZULIP_OTHER_API_KEY=… \
```

They exist to pin **server** behaviour — most importantly that oversized
messages are still silently truncated — so a future Zulip upgrade that changes
it is caught deliberately rather than discovered by losing someone's output.

## A note on push notifications

Self-hosted Zulip cannot send iOS push notifications without registering with
Zulip's Mobile Push Notification Service, which sees notification metadata
(sender, channel, topic, volume). `zulip-acp` takes no position on that and does
nothing about it — it is a privacy trade-off for you to make deliberately.
Without it, the mobile app only updates while it is open.

## Deployment

Canonical layout (mirrors `poe-acp`):

```
~/.local/bin/zulip-acp                    # binary (first install: install.sh /
                                          # brew; upgrades: zulip-acp update)
~/.config/zulip-acp/config.json           # see docs/config.example.json
~/.config/zulip-acp/env                   # ZULIP_API_KEY=...  (mode 0600)
~/.config/zulip-acp/state/                # per-conversation state + journal.json
~/.config/systemd/user/zulip-acp.service  # packaging/systemd/zulip-acp.service
```

Logs go to journald (`journalctl --user -u zulip-acp`). Never run the relay as a
bare `./zulip-acp` out of a checkout or a home-root folder.

The relay **dials out** (long-polls `GET /api/v1/events`) — no inbound listener,
no port to open, no Tailscale Funnel. It therefore works against a tailnet-only
Zulip.

### Upgrading

```bash
zulip-acp status                 # every relay + binary on THIS host vs the latest release
zulip-acp update                 # plan, confirm, swap each binary, reload each relay
zulip-acp update -y              # the same, without the question (and from a script)
```

`zulip-acp status` finds the installs on this host only: running relays
(PID, running version, binary, config, state dir), systemd `--user` and
system units on Linux, launchd agents and daemons on macOS
(`~/Library/LaunchAgents`, `/Library/LaunchAgents`, `/Library/LaunchDaemons`,
`brew services` included), and `zulip-acp` binaries on `PATH` and in
`~/.local/bin`. It exits **3** when something is behind the latest release.

`zulip-acp update` with no `-check` / `-restart-cmd` uses the same discovery.
It prints a plan, asks once (`-y` skips the question), swaps each distinct binary that is behind, and then reloads
each running relay gracefully: `systemctl [--user] reload <unit>` for a
systemd unit, `SIGHUP` to the PID for a launchd job or a bare process. Every
path ends in the SIGHUP drain-and-re-exec, so no message is lost; a hard
`launchctl kickstart -k` / `systemctl restart` is never used. A relay that
runs the update itself (from an agent turn) reloads last, after that turn
ends.

**On a Mac:**

```bash
brew install kfet/ai/zulip-acp    # first install
zulip-acp status                  # see what is running and what is behind
zulip-acp update                  # brew upgrade (keg) or swap, then SIGHUP each relay
```

`-check`, `-version vX.Y.Z`, `-repo` and `-restart-cmd` keep working.
`-check`, `-restart-cmd`, and any run with no terminal and no `-y` (a script,
`converge.sh` over ssh) act on this one binary only, as before. A dev build or
a binary that reports no version is skipped unless `-version` is pinned.

`zulip-acp update` resolves the release over the GitHub API — asset bytes
included, which is what let it work while this repo was private and still
works unauthenticated now (`GITHUB_TOKEN`/`GH_TOKEN`/a logged-in `gh` is used
when present, and is worth having behind a shared IP for the rate limit) —
verifies the asset against `checksums.txt`, and renames it over the running
binary — the `ETXTBSY`-safe swap. `--check` reports without installing and
exits **3** when an update exists, `--version vX.Y.Z` pins, `--restart-cmd`
recycles afterwards. A Homebrew install is handed to `brew upgrade` rather
than swapped underneath the package manager; a package-manager prefix
(`/usr/bin`, `/sbin`, the brew trees) is refused even when you are root, and
an install directory you do not own is refused with the command to use
instead. **Never hand-place a
binary** — there is deliberately no `make deploy`.

The whole mechanism is [distkit](https://github.com/kfet/distkit), shared with
`fir`, `harb`, `mintick` and the sibling relays; `internal/updater` is just
the four strings that name this binary.

Hosts with a spec in the fleet registry (`~/sync/shared/fleet/bots`, `FLEET_BOTS_DIR`) are converged instead, from `dist.lock`.
A bot spec holds only what differs from `distro.json` (the defaults shared by
every zulip-acp bot); converge.sh deep-merges `distro.json` <- bot file before
validating or rendering (bot wins, objects merge, arrays replace, `null`
unsets, bot key order first; `"managed": false` entries are not merged).
`distro.json` never names a bot, host, site, channel, e-mail or user;
`make all` runs `scripts/check-no-leak.sh` to keep registry identifiers out of
the tracked tree (skipped when the registry is absent).

```bash
scripts/converge.sh --tot            # write ">=newest" floors into dist.lock; commit it
scripts/converge.sh <bot>            # dry run
scripts/converge.sh <bot> --apply    # binary + fir + exts + config + unit + recycle
```

Full procedures: `skills/deploy/SKILL.md` and
`internal/skills/bundle/update/SKILL.md`.

## License

MIT — see [LICENSE](LICENSE).
