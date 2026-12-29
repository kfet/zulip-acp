# zulip-acp — design

`zulip-acp` bridges a **self-hosted Zulip server** to an ACP-speaking coding
agent (`fir --mode acp`, Claude Code, …) over stdio. One binary, no MCP surface,
no inbound HTTP.

It is the third relay in a family:

| relay | surface | inbound transport |
|---|---|---|
| `poe-acp` | Poe server bot | HTTP + SSE (inbound) |
| `slack-acp` | Slack | Socket Mode (websocket) |
| **`zulip-acp`** | self-hosted Zulip | **`/events` long poll (outbound only)** |

All ACP-side machinery is shared in [`acp-kit`](https://github.com/kfet/acp-kit):
the agent process wrapper (`client`), session lifecycle and stable per-conversation
cwds (`state`), system-prompt composition (`sysprompt`), and the status-line wire
contract (`statusline`). **A new surface relay is a protocol adapter only.**

## Goals

- A Zulip **topic** is a conversation. Ask a question in a topic, get an answer;
  follow up in the same topic and the agent remembers.
- **Never drop output.** Zulip's message ceiling is low and its truncation is
  silent; losing the tail of an answer is the failure mode this design is
  organised around.
- **Dial out only.** The relay runs on a tailnet with no public exposure and no
  tunnel.
- Restart-safe. The topic is the state; local files are a cache.

## Non-goals

Inbound attachment handling, a self-drive escape hatch, and setup wizards. See
[`BACKLOG.md`](../BACKLOG.md) for each, with reasons.

## Shape

```
        Zulip                        zulip-acp                       agent
  ┌──────────────┐          ┌─────────────────────────┐        ┌────────────┐
  │  /register   │◀────────▶│ zulipproto.Runner       │        │            │
  │  /events     │  long    │  · last_event_id cursor │        │  fir       │
  │              │  poll    │  · queue re-register    │        │  --mode    │
  └──────────────┘          └───────────┬─────────────┘        │  acp       │
                                        │ Event                │            │
                            ┌───────────▼─────────────┐        │            │
                            │ handler                 │        │            │
                            │  · gating               │        │            │
                            │  · journal: conv-id     │        │            │
                            │  · state.Manager ───────┼───────▶│  session   │
                            │  · streamingSink        │◀───────┤  updates   │
                            └───────────┬─────────────┘        └────────────┘
                                        │ Append (pure)
                            ┌───────────▼─────────────┐
                            │ rollover.Splitter       │
                            │  · budget in code points│
                            │  · fence-aware seals    │
                            └───────────┬─────────────┘
  ┌──────────────┐                      │ Post / Edit (300ms tick)
  │  /messages   │◀─────────────────────┘
  └──────────────┘
```

## The three decisions that matter

### 1. Rollover, because Zulip truncates silently

`MAX_MESSAGE_LENGTH` is **10000 Unicode code points**, and Zulip does not reject
an oversized message. It returns `{"result":"success"}`, stores 10000
characters, and appends `\n[message truncated]`. No error, at any layer. A relay
that streams a long turn into one edited message loses the tail and never finds
out.

So `internal/rollover` owns the whole problem, and **HTTP code never makes a
split decision**. It is a pure component consuming a dumb poster interface
(`Post` / `Edit`), with zero Zulip imports — which is both a design discipline
and what keeps it promotable to `acp-kit/chunker` later.

Its invariant, asserted by its tests:

> `concat(RawSlices()) == Transcript()`, and no message payload — decorations
> included — exceeds the budget **in code points**.

Two layers keep that true. **Layer 1 is raw**: the transcript, the byte offsets
where messages are cut, and the fenced-code-block parity, all computed over raw
text. **Layer 2 is decoration**: the continuation marker, the reopened fence,
the closing fence and the seal marker, frozen per sealed message. Synthetic
fences never feed back into the parity — that is the specific bug that makes
message 3 and beyond invert if you track state over the decorated payloads.

Consequences worth stating:

- **Headroom is reserved before the cut is chosen**, not after. Reserving it
  after is the classic off-by-one where a slice fits pre-marker but not
  post-marker.
- **Sealed messages are immutable.** The edit that seals a message is the last
  write it ever receives. Only the tail is edited.
- **Splits prefer line boundaries.** A mid-line split happens only when a single
  line exceeds the whole budget, and then only on a rune boundary.
- **Sealing is greedy and monotone**, so split points are a function of the
  transcript prefix alone. `TestChunkingDoesNotChangeSplits` pins that the same
  text chunked six different ways produces byte-identical messages.
- The live tail's open fence is **left open**. Zulip renders an unterminated
  fence as code-to-end-of-message, which is the right look mid-stream, and
  auto-closing it would break the prefix invariant.

Default budget is **9500**, not 10000, so a server-side change in how the limit
is counted cannot cost output.

### 2. Conv-id indirection, because topics get renamed

The topic is the session identity — but a topic string is arbitrary user text
(spaces, slashes, emoji), so it cannot be a state-directory path component, and
Zulip lets you rename a topic with `propagate_mode=change_all`.

`internal/journal` gives every `(stream_id, topic)` pair an opaque conv-id at
first contact, and `state.Manager` is keyed on that conv-id **forever**. A
rename rewrites the alias; the ACP session and its working directory never move.

The obvious alternative — key on the topic, migrate the map entry on rename — is
a trap. `state.Manager` has **no rekey operation**, so the stale entry keeps the
*same* agent session id, and idle GC eventually reaps it and calls
`DropSession`, killing a live session out from under the new key.

Note also that the key is `(stream_id, topic)`, never topic alone: the same
topic string in two channels is two conversations.

**The topic is truth; the journal is a cache.** On conflict the topic wins, and
an unknown topic is simply a new conversation. Losing the file costs continuity
of naming, never correctness.

#### One key type, two conversation shapes

Zulip has exactly two conversation shapes, and `journal.Key` expresses both
rather than the journal carrying a second, parallel map:

| shape | key | index |
|---|---|---|
| channel topic | `(StreamID, Topic)` | `c\0<stream_id>\0<topic>` |
| direct message | `UserIDs` — the participant set, sorted, deduped, **including the bot** | `d\0<id>,<id>,…` |

`len(UserIDs) > 0` is the discriminant, and the leading tag byte keeps the two
namespaces disjoint for good, so no channel key can ever collide with a DM key
however the numbers line up. Sorting is what makes the DM key stable: Zulip's
`display_recipient` order is not contractual, and an order-sensitive key would
fork a fresh session on every message.

The key is flattened into the persisted `Conv` object, so the pre-DM on-disk
shape (`{"id","stream_id","topic"}`) still loads, still writes back byte-alike,
and needs **no version bump** — a DM is simply the entry that carries
`user_ids`. A journal from an older release loads as channel conversations
unchanged.

`Rename` is a channel-only operation and structurally cannot touch a DM: a DM
has no topic, and its key is in the other namespace. The handler additionally
drops any `update_message` event with no channel id before it gets that far.

### 3. Two turn shapes, because ambient turns may be declined

Both shapes open the same way: the triggering message gets an emoji reaction
(`ack_emoji`, a bare emoji name, default `eyes`) the moment it is accepted, removed on every
exit path — success, error, abstain, cancellation. A reaction is the only
acknowledgement that is instant, adds nothing to the topic, is **durable** for
the whole turn, and can be **retracted**, which is what makes it safe on
a turn that may end in silence. Removal runs on a `context.WithoutCancel`
context so a superseded turn still cleans up after itself, and every reaction
call is non-fatal: a turn is never failed over decoration.

- **Addressed** (an `@-mention`): stream. An eager placeholder goes up
  immediately — a cold agent takes seconds — a spinner animates it, and a 300ms
  watchdog publishes the splitter's pending state. In **quiet mode** there is
  no placeholder at all; see *Quiet mode* below.
- **Ambient** (any message in a topic the relay has already engaged, with a
  sentinel configured): buffer. The turn runs through acp-kit's
  `PromptAbstainable`, and the *answer* is not posted until the agent's verdict
  is in. Post-then-delete would ping the phone and then gaslight the reader.

  The **placeholder**, however, does not wait for the end of the turn. The
  negative verdict is knowable far earlier: once the accumulated message text
  is non-empty and is no longer a prefix of the sentinel, no continuation of
  the stream can ever equal it, so a reply is certain. `handler.sentinelWatch`
  sits above the `ValidatingSink`, observes `AgentMessageChunk` text, and fires
  exactly once on divergence to post the placeholder and start the spinner. It
  deliberately does **not** call `ValidatingSink.Commit`: `Commit` resets the
  accumulated text, which would make `PromptAbstainable` see `""` and declare a
  false abstain. The prefix test is on trimmed text, so the leading newlines
  some agents emit before the sentinel do not read as a reply.

  Streaming the answer itself live on the ambient path needs an acp-kit change
  (a `ValidatingSink.Release` that flushes and switches to pass-through); see
  BACKLOG.md.

Thought chunks are **force-hidden** on the ambient path regardless of
`hide_thinking`: a thought that reached the surface before the verdict could not
be retracted.

### A message during a running turn (`interject`)

By default, a message that arrives while its conversation's turn runs
supersedes that turn: the relay cancels it and prompts again.

With `interject.enabled`, the relay first asks a fork of the session
(acp-kit `interject`, ACP `session/fork`). The fork answers briefly. It
may do quick, safe actions itself (open a branch topic, post, react); it
leaves edits and long work to the main task, which sees a steer only at
its next tool boundary. The fork has the session's full tool set: fir
does not limit it. The fork answers, and
the relay posts that answer with a `*(quick reply · …)*` tag. The fork
also gives a verdict on the main turn: answer only, inform it, or stop
it. A verdict below `min_conf` means answer only. With fir's
`_fir/session/steer`, answer-only is logged as a transcript entry the
model never sees, and inform injects the Q&A (plus an optional note
from the fork) into the running turn. Agents without it get the old
path: the Q&A goes in front of the next main prompt and inform
supersedes the turn. The same old path applies when fir refuses the
steer (no running turn); the relay logs each refusal. fir before 1.54.1
reaped a session whose turn ran longer than its idle TTL, which made
every steer to it fail. When the fork fails, the
relay supersedes as before. The fork runs off the event loop, bounded to
60 s.

Files in such a message go into `inbox/` before the fork is asked. The
main session always learns their local paths: a verdict of answer-only
becomes inform.

### Reactions as a third turn source (`reactions`)

An emoji reaction is a real conversational signal — often the only response a
message gets — and until now it was invisible to the agent. With
`"reactions": true` (the default) it arrives as one compact ambient turn:

```
[reaction] Ada Lovelace added :tada: to your own message 1234 ("the first few words…")
```

The delivery is trivial. The **gating** is the design, because a `reaction`
event is nothing like a `message` event (all measured on Zulip 12.2, see
[the protocol reference](zulip-protocol-reference.md#reactions)):

- the `/register` narrow does not apply to it, so the relay receives reactions
  for every message the bot can see, realm-wide;
- it carries no channel, no topic, no body and no user name — only
  `message_id` and `user_id`.

So the naive version answers realm-wide traffic with an unbounded stream of
`GET /messages/{id}`. `internal/handler/reaction.go` orders the gates cheapest
first, and the order is load-bearing:

1. `op` must be `add` or `remove`. Un-reacting is delivered too: withdrawing an
   approval or retracting a trigger is signal, and it is no more expensive than
   an add because bursts are coalesced (below). The relay's own ack retraction
   is kept out by the user-id guard, not by the op.
2. Drop the relay's own `user_id` **before any allowlist**, exactly as the
   message path does. The relay reacts on every message it accepts
   (`ack_emoji`) and on every `!opts` change; re-ingesting either is a
   self-sustaining loop by construction. Other bots are dropped next.
3. `allowed_user_ids`, unchanged.
4. Resolve the message to a conversation, in three tiers: an in-memory index of
   the messages the relay itself streamed into (no API call — this is the
   common case, a reaction on the relay's last message); the ids the *journal*
   holds (an interrupted tail, an `!opts` panel), which survive a restart the
   index does not; and finally one `GET /messages/{id}`, rate-limited to 20 per
   minute and negatively cached, so an unrelated message costs at most one
   lookup ever.
5. If it does not resolve to a conversation the relay is **already engaged in**,
   drop it silently. A reaction must never create a conversation or a session —
   it cannot summon the bot — and a channel that has since left the served set,
   or a conversation retired by `!new`, does not count as engagement.

It is delivered on the **ambient** path, never the addressed one, so the agent
may answer with the silent sentinel.

#### Coalescing, and why the default can be "on"

A reaction is the cheapest thing a human can do in a chat client, and they come
in piles: ten people tap the same message and that is **one** conversational
fact — "ten people reacted" — not ten requests. Delivered one turn each it would
be a token pump that any popular message could start, and the honest default
would then have to be off.

So reactions are buffered per conversation for `reactionDebounce` (4s) and
delivered as one synthetic turn:

```
[reactions] 3 in this conversation:
- Ada Lovelace added :tada: to your own message 1234 ("…")
- Bob Miller added :+1: to your own message 1234 ("…")
- Carol removed :eyes: from message 1200 by Dave ("…")
```

Four seconds comes from both sides of the wire: a pile-on lands over a couple of
seconds as people read the message, and Zulip delivers one long poll's events
together, so a burst is usually inside a single window — while a longer window
would start answering something the conversation has already moved past.
`reactionBatchMax` (20) bounds the prompt itself; beyond it the burst is still
one turn and the agent is told how many it did not see, so a pile-on cannot grow
the context window either.

The flush waits for the conversation and then takes the buffer — in that order,
which is the entire subtlety. A reaction that arrives while a turn is running,
or while the flush is waiting for it, is folded into the same delivery instead
of racing it. `claimConvIdle` (shared with scheduled prompts) makes the wait and
the claim one critical section, so nothing can slip between them. A reaction
therefore never supersedes a running turn — a message cancels the turn in flight
because the human changed their mind, but cancelling someone's answer because a
third party tapped an emoji would be pure loss — and it is never silently
dropped either.

**This applies to reactions only.** Inbound human messages are not debounced and
must not be: that would add latency to every reply, and a burst of messages is
already handled by the in-flight/follow-up path, where each new message
deliberately supersedes the turn before it. The two shapes want opposite
behaviour — a message burst means "no, this instead", a reaction burst means
"all of these at once".

#### Who decides a reaction deserves a reply

The agent, and only the agent. The relay delivers **every** reaction that
passes the gates above, faithfully and without interpretation — there is no
"interesting emoji" list, no heuristic about which reactions matter, and there
will not be one. A relay-side guess would be wrong in both directions at once:
it would swallow the reaction that actually meant something and let through the
ones that did not, and neither failure would be visible to anyone.

So the posture is set where the judgement lives, in the injected system prompt
(`internal/prompts/system/prompt.md`), and it is written as a norm rather
than a suggestion:

- a reaction is ambient **signal, not a request**, and most deserve no reply at
  all — the default posture is silence;
- emitting the silent sentinel is the **normal, expected** outcome of a reaction
  turn, not a failure and not a cop-out;
- reply only when the reaction plainly changes something or plainly asks for
  something — a rejection on a proposal just made, a correction, an emoji the
  user has agreed is a trigger;
- **never** acknowledge a reaction with "thanks!", an emoji, or anything else
  whose only content is that it was noticed;
- when in doubt, it does not need a reply.

The instruction names the configured sentinel, because "stay silent" is not
actionable without the mechanism — and when no sentinel is configured the agent
*cannot* decline, so the text changes shape and asks for the shortest possible
reply instead of demanding something impossible.

The worst failure this feature has is not a missed reply; it is a tap on an
emoji turning into a message in somebody's topic. Everything above is aimed at
that.

`handler.reactionTrigger` is the seam for relay-side actions on a reaction. It
sees the resolved conversation and message before the agent is involved and
reports whether it consumed the reaction. In production it is wired to
`Handler.ArchiveReaction` (below). That is a *relay* action, not an agent turn,
which is why it belongs there and not in a prompt: a destructive control must
never depend on the model choosing to call a tool.

### Emoji model switcher (`quick_models`)

A relay control, like `:wastebasket:` and `:fork_and_knife:`, and handled in
`internal/handler/quickmodel.go`. The menu emoji (`:gear:`) on a relay message
posts a menu with every entry's emoji pre-added. An entry emoji switches the
topic through `SetModelOverride` — the `!model` path. The sweep emoji (`:www:`)
on the switch confirmation writes `quick_default_model` in the state directory
and clears the override of every conversation. A conversation with no override
follows that default, else the `default_model` config key; the default is read
at each turn and never copied into the conversation. Models apply lazily, so a
running turn is never cancelled. Only THIS conversation gets its options panel
re-posted; a sweep must not re-post a panel into every topic. The switcher is not gated by `reactions`, so
its own pre-gate admits only its emojis.

A model in the block may be a selector for the newest model of a family
(`command.LatestModel` in acp-kit). It is resolved at each use, because the
agent's list is not known when the config loads. Overrides and the default keep
the selector, and `convo.Manager.ApplyModel` resolves it at the start of each
turn, after it refreshes the list from the session (session/options). Thus a
topic moves to a newer model by itself. An exact id is a pin.

### Branching a topic (`!branch`, `:fork_and_knife:`)

`!branch <text>` (optionally `!branch #**channel** <text>`) spins an idea out
of the conversation it surfaced in, into a topic of its own. It is intercepted
exactly as `!new` is: the origin agent never sees the message.

`<text>` is the first message of the new topic and states what the user is
after: it is both the opening prompt and, through the existing
`internal/autotopic` heuristic, the topic's name.

#### The second entry point

A reaction cannot carry intent, which is why the typed form exists and why it
takes an argument. But there is one case where the intent is **already written
down**: the message being reacted to. `:fork_and_knife:` on a message branches
*that message* — its body is the `<text>` above, and the branch point is that
message rather than "now".

It is a second consumer of the `Config.ReactionTrigger` seam, wired in `main`
as `h.ArchiveReaction(...) || h.BranchReaction(...)` — archive first, because
archive owns a confirmation cycle whose arming message must not be shadowed.
Both entry points then run the same `Handler.performBranch` over a
`branchPlan`, so a typed branch and a tapped one cannot drift; the two differ
only in how the plan is filled, and every difference is forced:

- **The reactor is the branching user**, not the reacted-to message's sender. A
  third party may well be spinning somebody else's message out, and the seed's
  @-mention has to reach whoever is waiting for the answer.
- **The destination is the origin's own channel.** A reaction has nowhere to
  name one — which is why a `:fork_and_knife:` in a **DM** is not a branch
  trigger at all: it falls through as ordinary reaction signal, and the typed
  form (which demands a channel) is how you branch out of a DM. Guessing a
  channel would be the relay choosing where to publish a private conversation.
- **Anchored AND clamped at the reacted-to message.** The pointer is
  `journal.Parent{Key: origin, MessageID: ev.MessageID}`, so `origin: true`
  reads the origin up to the message that was spun out and no further. Clamping
  at "now" would hand the branched session whatever the origin has said since,
  which is not what was branched.
- **`ReactionAdd` only.** Un-reacting is not consumed and does not un-branch:
  a branch has created a topic, a conversation and a turn, and none of that is
  undone by removing an emoji.
- **The prompt says when the text is not the reactor's.** The origin `_meta`
  of a turn names "whose turn this is", which for a branch is whoever
  branched — so the reaction form would otherwise tell the agent that the
  reactor said words they never typed. The clause names nobody: identity
  reaches the agent only as origin `_meta`. It is a provenance
  question, not a courtesy: `allowed_user_ids` decides whose words may reach
  the model, and one allowlisted tap can spin in a message from somebody the
  allowlist would never have delivered. The clause is omitted when there is
  nothing to correct, so it does not become noise the model learns to skip.
- **A message branches once.** `(conv id, message id)` pairs are remembered in
  a bounded `msgIndex`, like every other cache in `reaction.go`, so a second
  person tapping the same message is replied to with a link to the topic that
  exists rather than being given a `… (2)` beside it. Eviction costs at most
  one extra topic, never correctness. The pair — not the id alone, though
  Zulip's ids are realm-unique — because `!new` re-mints a conversation under
  the same key, and the old one's branch is no reason to refuse the new one's.
  What is stored is the branched **conv-id**, and the topic is resolved from it
  at read time for the same reason the parent pointer is a bare message id: the
  branched agent is told to `rename_topic` as soon as it knows what the
  conversation is about, so a link captured at branch time is stale almost
  immediately. A branch the relay can no longer answer in — gone, retired, or
  in a channel that has left the served set — forgets itself, and the next tap
  is a fresh branch rather than a refusal linking a dead topic.
- **It never touches the origin's turn.** No `cancelInflight`, no claim, no
  prompt delivered there; the pointer message is the only write to the origin.
  Tapping mid-answer costs that answer nothing. Everything else happens in the
  NEW conversation.
- **No confirmation cycle**, unlike `:wastebasket:`. Branching destroys
  nothing; the worst case is one extra topic holding one message.

`:bulb:` and `!improve [text]` are the same branch with another job: the new
session proposes changes to the system itself. `improved` sets the title
(`Improve: <origin topic>`) and one note (`prompts/notes/improve.md`) on the
plan; all else is shared. Taps are remembered per emoji, so one message can
have both topics.

#### The branch forks the origin session

When the origin has an agent session, the branch forks it (ACP
`session/fork`, acp-kit `AgentProc.ForkSession`) before the first turn, so the
new topic starts with the origin's context. The fork is filed in the CHILD's
conversation directory: the session manager resumes the newest session in a
conversation's directory, so a fork in the parent's directory would come back
as the parent after a restart. For the same reason the agent must advertise
session list and resume. An origin that idle GC has reaped is found the way the
manager would resume it — the newest session in its directory — without
reopening it. acp-kit resumes the fork after an agent respawn. The first prompt
tells the agent whether it carries the origin's context.
`_meta.at` is the leaf of the origin turn that contains the branch message.
The agent reports each turn's leaf in the prompt response (`_meta.leafId`, fir
1.28.0+), and the journal keeps the last 64 per conversation, keyed by the
turn's prompt message and first reply. A message posted after a turn and before
the next one maps to that turn. When no kept turn matches, `_meta.at` is empty,
which forks at the parent's leaf. If the agent cannot
fork, or the fork fails, the relay logs it and the first turn opens a fresh
session. The parent pointer and `history(origin: true)` do not change.

The branch also receives an independent copy of the parent's provider/model
choice. A pending `!model` choice takes priority over the parent's live session
model. The relay copies this choice before it tries to fork, so a fresh-session
fallback uses the same choice. Later changes in either topic do not change the
other topic. The shared `convo.FileStore` saves the choices as
`model_overrides.json` in the relay state directory. Relay restarts reload the
choices and apply them to each session again. A store read error stops startup
instead of silently selecting the service default. A write error is logged;
the choice still applies in memory for the running relay.

#### Context is pulled, never pushed

The relay writes **no summary of the origin**. It records a parent pointer,
states it in the new session's first turn, and stops. If the branched agent
needs the context it fetches it itself, with `history(origin: true)`.

This was a decision, and it replaced a heavier design that an advisor review
killed: a "handoff briefing" turn run in the ORIGIN session, whose summary was
seeded into the new topic. The objection is decisive — **a lazy fetch cannot be
wrong about what matters, and a summary composed before anyone knows what the
branch is about can.** It also costs a turn, and it cannot work at all when
branching out of a topic the relay was never engaged in (a human-only thread in
an ambient channel), where there is no origin session to ask.

#### The permission model, in one sentence

**A session may read its declared parent conversation, and nothing else.**

- **ONE HOP.** `origin: true` resolves the CALLER's parent and never that
  parent's own. `zulipmcp.Config.Origin` is asked once, for the calling session
  key; there is no chaining and no argument that could request one. Otherwise
  "read my ancestors" quietly becomes "read everything".
- **Clamped at the branch point.** Only messages at or before the triggering
  message id — the `!branch` message, or the one the `:fork_and_knife:` landed
  on — are returned — what led to the branch, never what the origin went
  on to say afterwards. Zulip's anchor is any integer and need not be a real
  message id, so "at or before N" is exactly "before N+1, exclusive". An agent
  supplied `before_id` is clamped to that same bound, or the clamp would be a
  suggestion.
- **The pointer is the BARE MESSAGE ID**, and the location is resolved *from
  it* at read time. `!archive` moves a topic to another channel, and any human
  can rename one, so the stored key rots — and the failure is not a mere miss:
  a LATER topic of the same name in the same channel would be read instead,
  which is the permission model silently pointing somewhere nobody granted. So
  `Handler.ConvOrigin` reads the branch-point message back, narrows to wherever
  it is NOW, and re-checks that channel is still served. Anything that does not
  resolve — a deleted branch point, a topic archived out of the served set — is
  refused, never fallen back on. The stored key is the clamp's companion, not
  an authority. A DM parent is exempt and costs no round-trip: its key is the
  participant set, which is fixed forever.
- **The origin is resolved lazily.** `zulipmcp.caller` carries a thunk, not a
  value, so an ordinary `history` call does not spend a Zulip round-trip on a
  parent it is not asking about. It is still resolved from the session key and
  nothing else; there is simply nothing for a tool body to pass it.
- **It belongs to the PLACE, not the session.** `Journal.Retire` carries the
  parent to the fresh conversation exactly as it carries the `!opts` panel id:
  `!new` clears the context, it does not un-branch the topic.

#### Reading down: the direct children

The reverse direction is also one hop. **A session may read, in full, the
topics branched DIRECTLY out of it.** `list_children` lists them with topic,
conv_id, `#channel>topic` link and last activity; `history(child: <conv_id or
topic>)` reads one. A child read is not clamped: the child was opened from
here, so all of it is this conversation's own work.

- **The journal pointer is only the candidate list.** `Journal.Children`
  returns the live conversations whose parent pointer names the caller.
  `Handler.ConvChildren` then confirms each one from its branch-point message,
  exactly as `ConvOrigin` does. It then reads the child's CURRENT location
  from the relay's own last message in it (`LastOwnID`), because the child's
  journal key rots the same way a parent's does. A child that does not resolve
  back to the caller, a DM, and a child that cannot be placed or whose channel
  is no longer served are dropped. At most `zulipmcp.MaxChildren`, the most
  recently active, are resolved per call: each costs Zulip reads.
- **`Journal.Move` carries the pointers.** A rename or move of a parent
  rewrites its children's parent keys in the same commit, so a renamed topic
  keeps its children and a LATER topic of the old name gets none.
- **No grandchildren.** `child` matches only the caller's own children, and
  `Children` is asked for the caller alone. `child` and `origin` cannot be
  combined.

#### Ordering, and what degrades

Nothing is created until every refusal has been checked: the destination
channel is resolved and confirmed served, the branch is confirmed not to land
where it started, and the title is chosen against `GET /users/me/{id}/topics`
unioned with the journal. Only then is the seed message posted, which is what
CREATES the topic on Zulip.

After that point exactly one thing can still stop the branch: the journal
refusing to allocate the conversation. That aborts the turn and leaves a real
topic behind holding one seed message — the honest trade, since the
alternative is deleting a message to tidy up after an error — and the user is
told to send a message in the topic to pick it up. The pointer message, which
comes last, is the only step that truly degrades: it is logged and nothing
else changes.

- **Collisions.** Zulip compares topic names case-insensitively, so a clash
  gets a ` (2)` suffix (trimmed to fit `MAX_TOPIC_LENGTH`, which the server
  enforces by silent truncation). The check is against Zulip's topic listing
  **unioned with the journal**: the listing is the authority on what a human
  would see, but a live conversation whose messages have all been deleted has
  left it while still holding an agent session. A branch must **never** append
  into a live session's topic — that would drop two conversations into one
  agent session — nor into a human's thread.
- **A branch that would land where it started is refused.** `!branch planning`
  typed in the topic "planning" generates exactly that title, and so does a
  `:fork_and_knife:` on the message that named the topic. Caught before the
  seed message, or the relay would post an opening message into the very
  conversation it was spinning out of. `Journal.Branch` refuses the same thing
  structurally, as a conversation declaring itself its own origin.
- **The conversation and its origin are ONE atomic write** (`Journal.Branch`,
  not `Ensure` plus a setter). Two writes leave a window in which a branched
  conversation exists with no origin, and the second can fail on its own —
  which would mean shipping a degraded path that nothing can reach
  deterministically.
- **Channel-only, and never guessed.** From a DM the destination must be named
  explicitly. Inventing one would be the relay choosing where to publish the
  contents of a private conversation.
- **The rename anchor is the SEED message, not the triggering message.** A
  rename is an edit of a message *in* the topic being renamed, and the
  triggering message is in the ORIGIN topic — anchoring on it would make every
  rename the branched agent asks for fail as "no longer in it", and the topic
  would keep its generated placeholder name for good. `performBranch` is the
  only caller of `startTurnAnchored`; the ack reaction goes on the triggering
  message, which is where the user is looking.
- **The seed message @-mentions the branching user.** Having typed `!branch` or
  tapped an emoji, they are still reading the origin topic; on a phone the
  mention is the only thing that surfaces the topic they are not looking at.
- **An empty message cannot be branched by reaction.** An attachment-only
  message, or one whose body has been edited away, has nothing to name a topic
  after and nothing to prompt with; the tap is refused with a pointer at the
  typed form.

### Linked-message hydration

The same idea at a smaller scale. When an incoming message links to another
Zulip message — `#**channel>topic@949**`, or any URL containing `/near/949` —
the relay fetches it and injects a `[linked]` block into the prompt.

The links are read out of the **raw markdown**. The event queue is registered
with `apply_markdown=false`, so the content the relay holds is what the human
typed, mention syntax intact. (`topic_links` is not the field for this: it
carries linkifier matches from the *topic* string.)

Every bound is mandatory: at most three per message, each body truncated to
less than the `history` tool's per-message bound (hydration is unasked-for, so
it must cost less than something the agent chose to fetch), deduped per
conversation so a re-paste does not re-inject, and — the one that is a security
boundary rather than a budget — **the same channel only**.

That last one is stricter than the channel allowlist and has to be.
`GET /messages/{id}` runs with the **bot's** permissions, and the bot is
subscribed to every channel it serves, so "served" alone would let anyone in
one served channel paste a `/near/` link into another and have the relay read
out a channel they cannot see. That is privilege escalation, not sharing.
Restricting hydration to the channel the linking message is itself in makes the
check free and exact: whoever posted there can read there. A DM is never
hydrated in either direction — it has no channel to measure, and inventing a
weaker rule for it would be inventing the hole back.

Every failure is silent to the user and logged: a link to a deleted message
must not fail a turn, and a failed fetch is not remembered as hydrated, so it
stays retryable.

### Archiving a topic (`archive_channel`)

The gesture: react `:wastebasket:` to the relay's **last** message in a topic,
or type `!archive` (`!arch`). Either arms a confirmation and posts a warning;
the **only** confirmations are reactions on that warning message. The relay
pre-adds its answers to the warning, so the user confirms with one tap:
`:wastebasket:` archives, `:fire:` (`delete.emoji`, configurable) **deletes** the topic instead
(`POST /streams/{id}/delete_topic`, repeated while the server answers
`complete=false`). `:fire:` never arms; on any other message it is an ordinary
reaction. The relay's own pre-reactions come from the bot user and are dropped
before any trigger runs. A delete uses the same arm, expiry and identity rules,
and the same order — end the session, retire the conversation, then delete —
so a streaming turn cannot re-create the topic. The relay first MOVES the topic
to the archive channel under a name of its own (`deleting <conv-id>`, so it never
merges into an archived topic) and deletes it there: clients apply a move's
`update_message` events to the topic list at once, but some kept a deleted topic
listed in its source channel. When the move cannot happen (a served archive
channel, a topic past the move limit, a failed post or move) the topic is
deleted in place. When the delete fails after the move, the topic stays in the
archive channel and only the log says so: the old topic is gone. Zulip lets only users in
`can_delete_any_message_group` call `delete_topic`. The optional `delete` config
block names a second bot in that group; the relay builds a second client from
its key file and uses it for this one call only, so the relay bot need not be
an administrator. Without the block the relay bot tries itself. `:fire:` is
pre-added, and named in the warning, the already-armed reply and `!help`, only
when a delete can succeed (block set, or relay bot is admin). A
refusal is reported in the topic and names the fix (the conversation is
already ended; nothing is deleted). With `owners_only` (the default) a `:fire:`
from anyone but `update_owner_ids` deletes nothing and leaves the arm. Both entry
points arm the same state and run the same code — there is one destructive
path, not two.

#### Restoring (`!restore`)

`!restore` (`!revive`, `!unarchive`) or `:recycle:` on any message of an
archived topic moves it back, whole, to the channel it came from, and posts
"♻️ Restored by …" in it first so the notice travels with the topic. Both work
only in the archive channel; every other message there is ignored. To see them,
the event queue is not narrowed while archiving is on, and the relay subscribes
the bot to the archive channel at startup: Zulip sends a reaction event only to
the subscribers of the channel, and `all_public_streams` carries message events
alone. `channels.Set.Exclude` keeps the channel out of the served set in every
mode, the `"*"` subscription-following mode included. When the subscribe
fails, the relay logs a WARN and asks for `all_public_streams` for a public
archive channel, so `!restore` still works and `:recycle:` does not. The archive records the destination on the retired
conversation (`Conv.Archived`); its key is the origin. A topic archived before
that record existed falls back to the retired conversations of the same name,
and only when they all came from one channel — the old archive notice never
named the origin. Several relays can share one archive channel, and each
sees every trigger. So the by-name fallback applies only when the topic holds
a message this bot sent (one `GET /messages` narrowed to the topic and the bot
as sender), and with no record at all the relay stays silent unless that same
read finds its own message; then it refuses. This keeps the non-owning relays
quiet. Only relays that posted in a legacy topic can both match it; then
the second move fails and says so. The old session is not resumed: a fresh conversation is
minted at the restored key. When the destination already has a topic of that
name, the move would merge them for good, so the relay asks first: `:recycle:`
on its warning confirms, within the archive's TTL. See
`internal/handler/restore.go`.

#### Why a move, and why to a channel we do not serve

Archiving is `PATCH /messages/{id}` with `stream_id` and
`propagate_mode=change_all`: one request, the whole topic, every message intact.
The alternatives were both worse. `delete_topic` destroys content, and a relay
bot must not hold realm admin for a convenience feature. Per-message deletion is
O(n) API calls with a partial-failure state in the middle, and it destroys
content the user only asked to *file away*.

The destination is a channel the relay does **not** serve. That is the whole
mechanism: an unserved channel is outside the allowlist *by construction*, so an
archived topic cannot re-engage the relay, no matter what is posted in it, and
recovery is one move back. Junk accumulating there is then a retention-policy
problem for the realm, not a correctness problem for the relay.

Nothing is deleted, including on disk: `Journal.Retire` keeps the old conv-id
and its `state/convs/<id>/` directory and mints a **new** id for the key, so a
later topic of the same name cannot reach the old session's memory. The state
survives without being reachable.

#### The ordering is the feature

`handleUpdate` migrates a conversation when its topic moves — and a
cross-channel move arrives as *that same* `update_message` event. So the steps
are, strictly:

1. post the closing message (before anything else, so the audit trail travels
   with the topic and is the first thing anyone reads in the archive — it is
   also the anchor the move is addressed to);
2. cancel the in-flight turn;
3. stop the ACP session;
4. `Journal.Retire` the conversation;
5. **only then** issue the move.

Move first and the session *follows* the topic into the archive instead of
ending. Retiring first means the echoed event finds nothing of ours to migrate.
Every failure short-circuits the rest and says so in the topic: a half-done
archive that stayed quiet would be the worst outcome available.

#### The move time limit is a preflight, not a failure

Realm policy has two halves: `can_move_messages_between_channels_group` says
*who* may move, and `move_messages_between_streams_limit_seconds` says *how far
back*. Startup used to read only the first one, and the second was discovered by
running into it — at step 5, with steps 1-4 already done. The conversation was
ended and retired, the closing message was posted, and the topic stayed put: the
half-done archive the ordering above is careful to avoid, reached through the
one door that was not checked.

So `ChannelMovePolicy` now reports both, in one `/register`, and the limit rides
into the handler as `Config.ArchiveMoveLimit`. Zero means unlimited — the realm
sets no limit, *or* the bot is a moderator or above, who are exempt. Before
arming, and again at confirmation, `Handler.movable` reads the topic's oldest
message (`anchor=oldest`, one round trip) and refuses if it is beyond the limit.
Both checks matter: arming late is a trap that costs the user two taps to be
told no, and the two-minute confirmation window is long enough for a topic to
age across the boundary.

The comparison holds back a minute of slack, because the clock that actually
decides is the server's. Erring towards "too old" costs a refusal the user can
act on; erring the other way costs the bug this replaced.

#### Which message is "the relay's last message"

The gesture is defined on the relay's own newest message in the conversation,
so the relay must be able to answer that question about a topic it last posted
in *before the current process existed*. It could not until this was fixed: the
answer lived only in an in-memory map, so a restart — or a `systemctl --user reload`,
which this relay does often — silently took the gesture away from every
existing topic while `!archive` went on working.

It is resolved in three steps, stopping at the first answer:

1. the in-memory map, free and correct for anything this process posted;
2. `Conv.LastOwnID` in the journal, written through wherever the map is. It is
   deliberately **not** `TailID`: a tail means "a turn was in flight here" and
   is *cleared* when the turn ends, so it cannot speak for a finished
   conversation;
3. one `GET /messages` narrowed to the topic **and** the bot, `num_before=1`,
   cached back into both. It runs only for a `:wastebasket:` that matched
   nothing else, so its cost is bounded by how often somebody taps a trash can,
   and the sender of what comes back is re-checked before it is trusted.

A **retired** conversation resolves to nothing, and that check runs *before*
even the in-memory step: `!new` retires without going through `endSession`, so
a warm cache entry can outlive the conversation it names. `Retire` clears the
persisted record rather than handing it to the replacement, and neither the
journal nor the server may resurrect one. A conversation that is over must not
be archivable through a stale id.

The step-3 read is deliberately *not* behind the token bucket that gates
`GET /messages/{id}` in the reaction path. That bucket exists because any
reaction on any message in the realm can reach that lookup; this one is reached
only by a `:wastebasket:` on a message that already resolved to a served,
engaged conversation, and a destructive control that silently stops working
under load would be worse than the read.

One consequence worth stating: after `!new` **and** a restart, the fresh
conversation has no record, so a tap on the *previous* conversation's last bot
message — still sitting in the same topic — resolves through step 3 and arms an
archive of the conversation currently answering there. That is the same thing
`!archive` does: the gesture archives the topic, not the session that happened
to post the message.

#### The confirmation, and what expiry means

The arm records the message id of the warning, not merely a deadline: a
`:wastebasket:` anywhere else — including on a *newer* message of ours — is not
a confirmation. An unconfirmed arm expires after two minutes, is forgotten, and
is **logged**, because "somebody started this and walked away" is exactly the
thing an operator cannot otherwise see. A later tap is never a late
confirmation; it starts a fresh cycle and posts a fresh warning. An expired
decision must never authorise a destructive act.

`!purge` is deliberately not a synonym. The action is an archive — nothing is
destroyed — and a destructive-sounding name for a reversible move is a lie in
the direction that matters.

#### Checked at startup, not on the tap

Three things must hold, and all three are settled before the relay starts
listening: the channel exists and is visible to the bot; it is **not** in the
served set; and realm policy
(`can_move_messages_between_channels_group`) permits this bot to move messages
between channels. Any "no" — including "cannot tell", which is what an older
server answers, since querying a *bot's* group membership needs Zulip 12.0 —
disables the control with an explanatory log line. Discovering a missing
permission at the moment somebody taps the emoji would mean a warning posted
for an action that cannot happen. What startup cannot settle is
`move_messages_between_streams_limit_seconds`, a per-message age limit; that
one fails loudly at the time, and the relay reports it in the topic.

#### The latent bug this exposed

A topic moved out of the served set *by a human* had the same problem and was
already broken: the conversation either orphaned its session or produced a
ghost, depending on which stream id the guard saw. `handleUpdate` now **retires**
rather than follows whenever the destination channel is unserved, and
`Journal.Move` (of which `Rename` is the same-channel case) migrates a
conversation across channels when the destination *is* served.

### The end-of-turn repost (`repost_on_close`)
Zulip generates a mobile push notification when a message is **created**, and
never when one is edited. Streaming is edits, so every push carried the eager
`Thinking...` placeholder and no phone ever saw an answer.

So when the turn finishes — after `split.Close`, which is what folds in the
outbox attachment links and any `(stopped: …)` note — `rollover.Splitter.Repost`
re-posts the chain as **new** messages and deletes the originals. The web
experience is untouched: the placeholder and its in-place edits are exactly as
before, right up to the swap.

Three decisions worth keeping:

- **The whole chain is recreated, not just the first message.** Deleting only
  the first would move it below its own continuations. The cost, stated
  plainly: an N-message turn fires N notifications instead of one. N is 1 for
  almost every turn.
- **Post before delete, always.** A failure anywhere leaves the fully-edited
  original chain in place, so output can never be lost; the worst case is a
  visible duplicate. `Repost` is a no-op unless `Start` actually seeded a
  placeholder — a chain whose first message was created carrying real text
  already notified correctly. **That gate is what makes quiet mode free**: with
  no placeholder there is nothing to repost, and no second push.
- **A refused delete trips a process-wide circuit breaker.** Delete and post
  ride the same permission surface: if the realm forbids the bot deleting its
  own messages (`delete_own_message_policy`) or the delete window has closed,
  every turn would post a copy and fail to retract the original — permanently
  doubled output in every topic, which is worse than the bug being fixed. The
  first `rollover.ErrRetract` sets `Handler.repostBroken`, logs once, and the
  relay degrades to the pre-repost behaviour for the life of the process. The
  breaker lives on the Handler, not the Splitter, because a Splitter is
  per-turn and would relearn the lesson forever.

`"repost_on_close": false` turns the whole thing off without a rollback.

Gating, in order:

1. Never act on our own message. First, before any allowlist, so a widened
   allowlist can never reorder it.
2. Never act on any other bot's message either. Zulip posts topic moves and
   welcome notices as cross-realm system bots (`sender_realm_str:
   "zulipinternal"`), which land in engaged topics.
3. Route by conversation shape.
   - **Channel message**: channel allowlist (`internal/channels.Set`, behind
     the handler's `ChannelSet` interface).
   - **Direct message**: served only with `"dms": true`, and gated by the user
     allowlist alone. The channel allowlist has nothing to say about a DM —
     a DM is in no channel — so `allowed_user_ids` is the *only* thing between
     the realm and a session, which is why `dms` defaults to **off**.
   - Anything else is dropped and logged.
4. Optional user allowlist, identically for both shapes.
5. Then gating, which is where the two shapes genuinely differ:
   - In a channel an `@-mention` starts a conversation; anything else is
     answered only in an already-engaged topic. **The topic is the membership
     record**, which is why engagement survives a restart with no extra state.
   - In a DM every message is addressed to the bot by construction — there is
     nobody else in the conversation to be talking to — so mention-gating is
     **off** and every message is treated as addressed. Group DMs included.
     A DM therefore never takes the ambient/abstain path.

Posting back is the mirror image: `convPoster` binds the splitter's dumb
`Poster` interface to one conversation and makes exactly one decision — a DM key
posts via `POST /messages` with `type=private` and `to` as a JSON array of user
ids, a channel key with `type=stream`. Everything downstream is untouched: an
edit is a `PATCH` on a message id and cannot tell the shapes apart, so streaming
and 10k rollover work on a DM unchanged.

## Streaming and back-pressure

The sink performs **no I/O**. It renders an `acp.SessionNotification` into text
and appends it to the pure splitter; publishing happens on the coalescing tick.
That separation is what stops a slow Zulip edit from back-pressuring the ACP
stream.

Zulip sustains ~15 edits/sec unthrottled (measured, and pinned by
`test/live_test.go`), so the 300ms interval is a kindness to the reader — every
edit re-renders the whole message server-side and again on the phone — not a
rate limit. **Slack's `minInterval = time.Second` and its front-trimming are
deliberately not ported**: they serve limits Zulip does not have, and trimming
discards output when rollover is cheap.

`rollover.Flush` releases its plan mutex around each network call, so a separate
`ioMu` serialises every method that talks to the poster. Without it the
coalescing watchdog and `Close` can both observe the same unposted message and
both `Post` it. Regression test: `TestConcurrentFlushDoesNotDoublePost`.

### Quiet mode

There are exactly three sources of edits in a turn: the spinner animating the
placeholder, the coalescing watchdog publishing streamed text, and the
end-of-turn repost (which is a create + delete, not an edit).

With `"stream_edits": false` the watchdog goroutine is **not started** —
`handler.Config.BatchEdits` — so the splitter accumulates and `Close` publishes
the answer in one write.

**And no placeholder is posted at all.** This is the part that matters on a
phone. A placeholder is a *created* message, and Zulip pushes on creation only,
so a quiet-mode turn used to cost the user two pushes — one reading `Thinking`,
one carrying the reposted answer — on top of the two blank ones an autotopic
move generated (see *Suppressing move notices* below). With no placeholder the
single message created at `Close` **is** the answer: one create, one push, and
it carries the real text. `rollover.Splitter.Repost` is then a no-op by its own
`seeded` gate, with no extra condition needed — nothing seeded the chain.

That removes the spinner problem rather than managing it. The spinner
self-disarms only when `UpdatePlaceholder` reports `alive=false`, i.e. when the
first real chunk has replaced the placeholder; with content flushes suppressed
it would be the ONLY writer, for the whole turn. There is now nothing for it to
animate, and the unset spinner period stays `0` in quiet mode
(`config.Config.SpinnerInterval`) accordingly.

**Liveness comes from the typing indicator instead** (`internal/handler/typing.go`).
`POST /api/v1/typing` with `op=start` renders as "the bot is typing…" and
generates no message, no unread and **no push**. It is sent for the topic
(`type=channel`, `stream_id` + `topic`) or the DM (`type=direct`, `to`), raised
when the turn's work begins and lowered — `op=stop`, on a `context.WithoutCancel`
context, from a `defer` in `typingLoop` — on every exit path, cancellation and
failure included.

A `start` **expires** server-side after
`server_typing_started_expiry_period_milliseconds` (15s on a stock realm), so it
is refreshed on a ticker at two thirds of that. The period is read from the
realm at startup (`Client.TypingStartedExpiry`, over the same
`fetch_event_types` snapshot the move-policy probe uses) rather than hardcoded;
a probe that fails logs and falls back to the stock 15s, because a blinking
indicator beats a missing one. The probe runs in every mode: a reaction turn
raises the typing indicator for the whole turn in streaming mode too, the
abstain path included, and puts the ack emoji on each message reacted to. The
signal means "the agent is reading", not "a reply is coming". A text turn in
streaming mode still sends no typing notification.

> The source comment that used to justify the eager placeholder said *"Zulip has
> no typing indicator"*. That was true when it was written. Channel typing
> notifications have since landed — verified live on Zulip 12.2, feature level
> 500 — which is what made this change possible.

The ack emoji is untouched: typing is ephemeral and a phone that was not looking
sees nothing, so the reaction remains the durable "seen it, working" marker.

### Suppressing move notices

`send_notification_to_old_thread` and `send_notification_to_new_thread` both
default to **true** on Zulip, so every message move makes Notification Bot post
a move notice in *both* topics. Each notice opens with a markdown link, which a
mobile push renders as an **empty** notification — measured live: message 1276
in `#chan-a > check your ssh conf`.

Both `Client.MoveMessage` (the autotopic lift) and `Client.MoveMessageToChannel`
(the archive control) therefore send both flags as `false`. Both, not just the
old thread: an autotopic move happens within a second of the message being sent,
out of a catch-all topic nobody follows, before anyone could have read it there,
and the destination notice would only tell you your own message was moved into
the topic you are already looking at.

These flags do NOT suppress the "marked this topic as resolved" notice. Zulip
sends that notice for every resolve, whatever the flags say (measured, Zulip
12.2). An unresolve soon after a resolve deletes the resolve notice and sends
none of its own. See *The topic status mark*.

### Topic state

`journal.TopicState` is what the user must do with a topic: `needs_you`,
`fyi`, `waiting`, `blocked` or `done`, with a one-line reason, `set_at` and
`set_by` (`agent`, `user` or `import`). Next to it the journal keeps
`last_activity_at` (every human message, every turn start and end, and every out-of-band post) and `activity_since_state`
(turns started since the state was recorded). All three belong to the PLACE:
`!new` carries them to the fresh conversation.

Decisions, and why:

- **A reply clears `needs_you`, `done` and `fyi`.** A human message in a
  topic in one of these states (not a bot, a reaction or a relay command)
  removes the state when it is routed, before the turn starts, so the agent
  can set a state again. `done` and `fyi` are included because a human who
  writes again makes the conversation live: before 0.84.2 a `done` topic
  stayed `done` through hours of new work and a lifecycle rule archived it.
  `waiting` and `blocked` stay: a reply alone does not change them. An agent
  turn without a human message does not open the topic; the agent records a
  new state itself.
  The topic name is left to the turn's own status moves.

- **Change-only.** The agent records a state with the `topic_state` loopback
  tool only when it changes. The per-turn `topic_status` tool it replaces made
  every turn a status report, and asking the agent to restate the state every
  turn was rejected as too invasive. A repeat with the same state and reason
  writes nothing. Staleness is visible instead: `!inbox` flags a state with
  three or more turns since it was recorded.
- **One tool.** `topic_status` is gone. Two tools for one fact would confuse
  the model. The `topic_state` description was tested on a cheap model; do
  not reword it. The reason is inbox-only: an agent once put its whole question
  in it and posted one empty line. The description, the `reason` parameter
  and the system-prompt line now all say so (gemini-2.5-flash-lite, n=12:
  question reached the topic 4/12 before, 12/12 after; any one of the three
  lines alone scored 10-11/12).
- **The user wins.** `!state <state> [reason]` sets `set_by=user`. Nothing
  resets a state but another recorded state.
- **Merge-back posts, never moves.** When a branched conversation (journal
  `parent`) first moves into `done` or `fyi` from any other state, the relay
  posts `⤷ branch result: #**channel>topic** — reason` in the parent topic. An
  import posts nothing: it is a backfill, not news.
- **Import is staged, not written.** `zulip-acp import-states <file>` is a
  second process; the running relay holds the journal in memory and rewrites
  it whole, so a direct write would be lost. The command stages the file as
  `<state_dir>/state-import.json`; `journal.ApplyStagedImport` applies it when
  the relay opens the journal (a start or a graceful reload), only to
  conversations with no state, and renames it to `.applied`.
- **A listing stays in its channel.** It is a read, and the rule of link
  hydration applies: the bot is subscribed to every served channel, so a
  full list would show one channel's topics and reasons to the readers of
  another. `!inbox` lists the channel it is sent in; an owner
  (`OpsOwners`) gets every channel; a non-owner in a DM is told to ask in a
  channel. The `inbox` tool lists the caller's channel and refuses a DM.
- **Reasons cannot notify.** A reason is shown in `!inbox` and posted in a
  parent topic, where its author did not write, so the journal silences
  every mention in it (`@*` → `@_*`).
- **The footer shows it.** A user had to ask "done?" although the state was
  recorded, because only `!inbox` showed it. `stateMarker` puts the state in the
  turn footer (`statusline.StateSegment` in acp-kit): `fyi` and `done` both read
  `✅ done`. No state shows nothing: the relay does not infer it, because a
  false `✅` is worse than none. A pending schedule or a stopped turn hides it.
  An answer that reads `✅ done` also gets the relay's own `:wastebasket:`
  (`offerArchive`), because the only thing left to do with it is to archive it.
  The relay adds it, not the agent: the final message has no id until the turn
  ends.
- **`!inbox` is bounded.** One message, under Zulip's 10000 code-point limit,
  with a "…and N more" line. DMs, retired conversations, done topics and
  topics outside the served channels are left out. The `inbox` loopback tool
  returns the same text and is read-only.

### The topic status mark (`topic_status`)

Two modes. The default, `"emoji"`, changes only a prefix on the topic name:
`status_busy` (⧗ U+29D7) while a turn runs, `status_question` (⁇ U+2047)
while the topic's persistent state is `needs_you`, and no prefix otherwise. A
pending schedule alone shows no prefix. The state is NOT per turn: see *Topic
state*. A state the agent records during a turn is applied to the name by
`endTurn`, never mid-turn. Both default glyphs have no emoji presentation in
Unicode, so every client draws them in the text colour.

Measured on Zulip 12.2 before this mode became the default: a plain topic
move with both notification flags `false` posts NO Notification Bot notice,
and a user who follows the topic still follows it under the new name.
`journal.SetStatusPrefixes` makes `BaseTopic` strip the glyphs, so a status
change never changes a conversation's identity.

The `"resolve"` mode is the earlier behaviour, below, kept for users who
filter on `is:resolved`. A channel topic WITHOUT Zulip's `✔ ` prefix has live agent
work; a topic WITH it is idle. The relay resolves a topic when no turn runs in
it and no schedule is pending there, and unresolves it when a turn starts
(before anything is posted) or when a schedule is armed outside a turn. A
human's manual resolve is followed by the journal and overridden at the next
state change. The code is `internal/handler/topicstatus.go`.

Rules that keep it safe:

- **Identity ignores the prefix.** `journal.Key.index()` — and so the
  conversation token — uses `journal.BaseTopic`. "foo" and "✔ foo" are one
  conversation, one session and one schedule set. `Key.Topic` still holds the
  topic as it is now, because that is where a message must be posted. A key
  parsed back from a token goes through `Journal.Current` before it posts.
- **Never under a running turn.** The settle step does nothing while a turn
  runs, for the reason `rename_topic` is deferred (see rename.go). The turn's
  end settles the topic.
- **A lock per topic.** Resolve and unresolve both hold the topic's lock across
  the decision and the move, so a turn that starts during a resolve undoes it
  after it. Per topic, because it is held across Zulip requests.
- **The server is truth.** At turn start the triggering message is read back,
  and its topic is the topic's current name. That covers a missed resolve event
  and a message sent just before the relay's own move.
- **Old journals.** A journal from before this change can hold "foo" and
  "✔ foo" as two live conversations. On load the one answered in last keeps the
  key and the other is retired.
- **The anchor must be in the topic.** A move needs a message in the topic. The
  triggering message is checked first (a `!branch` trigger is in the ORIGIN
  topic), then the relay's own last message.
- **The cost.** Each resolve makes Notification Bot post a notice, and no API
  flag stops it. Users can set such notices to be marked read automatically.
  The bot needs the realm's "who can resolve topics" permission; a refused move
  is logged and the turn goes on.

## Restart semantics

A relay restart kills the child agent, so any in-flight turn is dead regardless.
The correct behaviour is therefore *not* to resume it:

- On startup, every tail message recorded in the journal is edited to append
  `*(relay restarted — turn interrupted)*`. Sealed messages are never touched.
- The next inbound message in the topic goes through `state.Manager`, which
  resumes or recreates the ACP session against the conversation's stable cwd.

A queue narrow cannot express a union of channels (narrow terms are a
conjunction), so a relay serving more than one channel registers an
**unnarrowed** queue and filters with the channel allowlist it must enforce
anyway. Over-delivery is cheap; under-delivery is silent.

### Offline catch-up (`catchup_max_age_seconds`)

A fresh `/register` starts at the server's CURRENT event id, so a message
posted while the relay was down is never delivered as an event. A graceful
reload avoids the gap by inheriting the queue; a cold start cannot.

- The relay persists the id of the last message it processed in
  `<state_dir>/catchup.mark`. Message ids are realm-global and increase, so
  one number covers every conversation. It moves only after the message was
  dispatched, and a live message at or below it is dropped as a duplicate:
  the catch-up reads up to the newest message, which can overlap the first
  events of the new queue.
- After every registration that starts with a gap — the cold start, and a
  re-registration after a dead queue, but not a resumed or swapped queue — it
  reads forward from the mark with `GET /messages`, unnarrowed for the same
  reason as the queue, until `found_newest`. The read is capped at 5000
  messages and a failed read is retried with backoff.
- The first run with no mark stores the registration's `max_message_id` and
  replays nothing. That id is taken at `/register`, so nothing posted after it
  is dropped by the mark.
- Each message goes through the live gates (own and bot messages, allowlists,
  engagement). Relay `!` commands and `/` messages (widgets, agent slash
  commands) are skipped; `!!` is still prose. The content
  is the current content, so an edit made during the outage is read.
- The missed messages of one conversation become ONE turn, headed
  `[catch-up] N messages arrived while the relay was offline (first at T)`,
  holding at most the newest 50. Turns start through the normal path, at most
  four at a time, off the event loop. `WaitIdle` counts a turn still waiting
  for a slot, so a graceful reload does not lose it.
- A message older than the limit (default 24h; 0 turns the catch-up off) is
  not answered and creates nothing; its topic gets one notice line.

## The served channel set

`internal/channels.Set` holds two halves behind one `ChannelSet`:

- **Explicit** — the ids resolved from the `channels` config. Static, and
  authoritative: an explicitly listed channel is served whatever the bot's
  subscriptions do.
- **Followed** — requested with the `"*"` sentinel: the channels the bot is
  *subscribed* to. Seeded from `GET /users/me/subscriptions` at boot and then
  maintained from `subscription` (op `add`/`remove`) and `stream` (op
  `update`/`delete`) events, so the set moves while the relay runs.

Three properties this shape buys:

- An **empty** `channels` list stays fatal. "Serve the whole realm" is now
  expressible, but only as a deliberate `"*"`, never as a missing key.
- A config entry that names a channel Zulip does not have (a renamed or deleted
  channel) **degrades, it does not kill the relay**. Only that entry is off:
  one `channels` / `ambient_channels` / `autotopic_channels` item, one route,
  a second route from one channel, one view, one notify entry, one lifecycle
  rule (a rule or view with a missing
  source is off as a whole — dropping just the source would widen it), or a
  named `archive_channel`. Each is logged as `config: DEGRADED …`, sent once
  per start as a DM to the update owners, and listed under `!status`. Static
  checks (and the last-good fallback) cannot catch this, because only the
  server knows the channel names. The relay stays fatal only when nothing is
  left to serve: no visible channel, no `"*"`, and `"dms"` off. A SIGHUP
  reload re-execs through the same start path, so the same rules apply.
- A followed queue is **never narrowed**: the set can grow at any moment, and a
  narrow decided at boot would silently under-deliver forever after.
- Events are lost while a queue is dead, so the set is **resynced on every
  registration** (`RunnerConfig.OnRegister`) rather than left to drift until the
  next restart.

The set is written by the event loop and read by the handler on its turn
goroutines, so it is `sync.RWMutex`-guarded, and `Sync` computes its join/leave
diff *under* the lock — the map it publishes becomes shared the instant it is
stored.

### Naming general chat (`autotopic_channels`)

Zulip 11 added "general chat": the empty topic. It is a real topic as
far as the API is concerned, so the relay would happily hold a conversation
there — and that is the problem. General chat is one shared feed per channel,
so every conversation the relay ever has in it lands in the same place,
interleaved, with no subject anyone can search for or mute.

**It is only literally `""` on the wire for a client that asks for it.** Zulip
sends the empty string for the empty topic only to clients that declare the
`empty_topic_name` client capability in `POST /register`; everyone else gets
the translated display name, e.g. `"subject": "general chat"` (measured, Zulip
12.2, feature level 500). The relay does **not** declare the capability: doing
so would change the topic string it sees for every empty-topic conversation at
once, remapping their journal keys from `general chat` to `""` and orphaning
live agent sessions — a migration not worth a cosmetic gain. Instead the
knowledge is confined to one predicate, `autotopic.IsGeneralChat`, which
accepts both spellings (whitespace-trimmed, case-insensitive, exact — `general`
and `general chat notes` are ordinary topics). It is called from exactly one
place, `Handler.isLobby`. Everywhere else the topic string stays exactly what
the server sent, and that string remains the journal key.

A channel listed in `autotopic_channels` (a third static id set on
`channels.Set`, alongside `ambient`, keyed by id so a rename cannot drop it)
therefore **moves** an accepted general-chat message to a topic of its own —
`PATCH /messages/{id}` with `topic` and `propagate_mode=change_one` — and
answers there.

Four constraints shape it:

- **General chat is a LOBBY, not a conversation.** In an autotopic channel the
  relay never holds a conversation in general chat, so whatever the journal
  happens to hold under the lobby key — a conv from before the feature shipped,
  or one a failed move left behind — is **not** engagement. `Handler.isLobby`
  decides this, and `handleMessage` zeroes the lookup for a lobby message so the
  move runs on *every* general-chat message. Treating that entry as engagement
  is what made the feature inert in `#chan-a` on v0.16.2, and it made a single
  transient API error latch the feature off for the channel permanently. The
  pre-existing conv is left strictly alone: not deleted, not retired, not
  migrated — it simply stops receiving new messages.
- **The move happens before the lookup, and after every gate.**
  `Handler.autotopic` runs after the channel allowlist, `AllowedUsers` and
  command dispatch — a rejected sender or a `!help` must never retopic
  anything — but *before* `journal.Lookup`/`Ensure`, so the conversation is
  found and created under its final key. Doing it later would need a key
  migration, and the rename path (`handleUpdate` → `journal.Rename`) exists for
  humans retitling a topic, not for the relay tidying up after itself. Because
  the move precedes the addressed/engaged decision, `addressed` is re-derived
  on its own merits: ambient channel, or an @-mention. An unaddressed
  general-chat message in a non-ambient channel is **not** moved.
- **`change_one`, never `change_all`.** The other messages in general chat
  belong to other people's conversations; moving them would be vandalism.
- **A failed move must never cost the turn — or the feature.** Whether a bot
  may retopic a message is realm policy
  (`can_move_messages_between_topics_group`, plus the
  `move_messages_within_stream_limit_seconds` time limit), and older servers
  have no
  general chat at all. Any error is logged and the original key is used — the
  relay answers in general chat, exactly as it did before the feature existed.
  That fallback is per-message: the next general-chat message is named and
  moved as usual.

The name itself comes from `internal/autotopic`, a pure `func(text, now)
string` over the raw markdown: first usable line, mentions and markdown
decoration stripped, whitespace collapsed, truncated on a word boundary to 60
code points, with a `chat <timestamp>` fallback so the result is never general
chat itself — that would silently mean "did not move". Keeping it pure and
Zulip-free is what makes it exhaustively
table-testable, and what makes swapping in an agent-generated title later a
one-call change.

Event queues get the same treatment. `queue_id` and `last_event_id` are held in
memory only — queues die on server restart, so persisting them is false comfort.
`BAD_EVENT_QUEUE_ID` is **routine**: re-register, reset the cursor, log at info.

### Routes, views and notify (`routes`, `views`, `notify`)

Three small config primitives. Together they make a board: a channel where
humans drop tasks and see the state of all of them. Each is useful alone.

- **Route** (`internal/handler/routes.go`). `Config.Routes` holds only routes
  between two channels; `main` merges a route from a channel to itself into
  the autotopic set, so `autotopic_channels` stays the one implementation of
  that case. `Handler.routeFor` applies a route to a channel message whose
  key has no conversation. Such a message is addressed with no @-mention, and
  a route wins over autotopic. The move runs after the command dispatch, as
  the autotopic move does, and before `Journal.Ensure`, so the conversation is
  made under the final key. A failed move answers in place. Startup asks
  `ChannelMovePolicy` once, and turns the cross routes off when the answer is
  no or unknown.
- **View** (`internal/handler/views.go`). One message per view, with the
  heartbeat pattern: edit while newest, else post new and delete old. Its id
  is in the journal under the view key (`view:<at>`), so a restart edits the
  same message. `viewsDirty` is called at every place that changes what a view
  shows; it arms one refresh after `ViewDebounce`. `RunViews` refreshes at start
  and every hour, so ages and the stale marks move on.
- **Notify**. Notice ids are in the journal under the notify key
  (`notify:<at>:<states>`), per conversation, so a notice is posted once when
  a topic enters a state and deleted when it leaves it.

The relay never resolves a topic for these (a resolve always posts a
Notification Bot notice). A topic lifecycle (for example: move a done topic
away after a time) is not built. It would be one more primitive over the same
trigger points and the same journal records.

## Never drop output

Beyond rollover, two backstops:

- The relay refuses to put an oversized body on the wire at all
  (`zulipproto.SendMessage` / `EditMessage`), rather than letting Zulip truncate
  it silently. A caller that hits this has a bug.
- If posting fails anyway — the realm closed its edit window, the server is
  down, or Zulip's renderer refuses a body that is legal by length but expensive
  (HTTP 400 "Unable to render message"; ~1000 consecutive emoji is enough) — the
  handler uploads the whole transcript as `answer.md` and posts a link. Uploads
  are raw bytes and are never rendered, so that path cannot fail the same way.

## Attachments

Each conversation has a stable working directory, and attachments move through
it in both directions.

**Outbound.** Anything the agent writes into
`<cwd>/outbox/` is uploaded at the **end of the turn** and linked from the
answer, then moved to `outbox/.sent/` so a follow-up does not re-upload it.
End-of-turn only: uploading opportunistically races the agent still writing the
file. The convention is documented to the agent in the built-in system prompt —
an agent cannot use a convention it is never told about.

**Inbound** (`internal/handler/inbox.go`, on by default,
`"inbound_attachments": false` to disable). A Zulip message never carries a
file: it carries markdown containing `![a.jpg](/user_uploads/2/20/HASH/a.jpg)`,
and the bytes sit behind an authenticated endpoint. Handing that straight to the
agent hands it a path it cannot open, so the relay:

1. Extracts every `/user_uploads/…` reference from the raw markdown —
   `![alt](path)`, `[name](path)`, and the absolute
   `https://<our realm>/user_uploads/…` spelling that "Copy link" produces.
   **Any other host is refused**: the bot's credentials must never leave the
   realm they belong to.
2. Downloads each with the bot's credentials
   (`zulipproto.Client.DownloadUpload`, `GET /api/v1/user_uploads/<rest>`) into
   `<cwd>/inbox/`, keeping the human filename. The same bytes under the same
   name resolve to the same path; *different* bytes get a `-1`, `-2` suffix and
   never overwrite, because the agent may already have been told where the first
   one is.
3. Appends a `[relay]` block naming each file's **local path**, type and size,
   **keeping the Zulip link** so no context is lost.
4. Additionally sends images as ACP `ContentBlock::Image` when — and only when —
   the agent advertised `promptCapabilities.image` (`acp-kit`'s `Caps.Image`).
   Everything else is path-only, and so is an image over `inlineImageMax` (5 MB)
   or past `inlineTotalMax` (10 MB per message): a legal attachment can still be
   an illegal prompt, and the per-image ceiling alone would let four of them
   assemble one.

An image is inlined only when the bytes *agree*: Zulip serves back the
Content-Type declared at **upload**, so `image/png` is a claim by whoever posted
the file, and without a `http.DetectContentType` cross-check anyone in the realm
could push 10 MB of arbitrary bytes into the agent's context window. For the
same reason `storeAttachment` uses `os.Lstat`, not `os.Stat`: a dangling symlink
reports `ErrNotExist` to `Stat`, and `os.WriteFile` would then follow it and
create the target outside the inbox.

The displayed filename is the **sanitised** one. The name is percent-*decoded*,
so `%0A` in an upload link is a newline in the agent's prompt — anyone in the
realm could otherwise forge a `[relay]` instruction line by naming a file.

Every bound is mandatory, because anyone who can post in a served channel can
attach a file: at most 10 references per message, `max_attachment_bytes` per
file (default 20 MB), `max_attachment_total_bytes` per message (default 60 MB),
and a 60s cap on the whole ingestion. Anything refused is **skipped and named**
in the prompt. **No failure here ever fails the turn** — a download that breaks
degrades to the plain Zulip link plus a stated reason, so the agent can say what
it did not get instead of hallucinating about it.

Inbound files **persist**. The conversation's state directory is its memory, and
an agent that answered about a screenshot last week should still be able to look
at it; nothing in the relay deletes one. `!new` does not clear the directory and
must not — it retires the conv-id and mints a fresh one, so the *new*
conversation gets a new working directory and therefore an empty inbox, while
the old files stay on disk under the retired id. That is the same rule
everywhere else: ending a conversation never destroys its files.

### Inline widgets (`widgets`)

The relay adds no widget code. A zulip-lite realm with the widgets patch
renders a `widget-html` block in a bot message as a sandboxed frame, so the
only gap was that the agent did not know. `"widgets": true` closes it with
two pieces, both gated on the key:

- a short note in the system prompt (`internal/prompts/system/prompt.md`), so the
  agent knows the option exists when it chooses a deliverable. It carries the
  realm root from `site`, which the unpatched-client fallback links to;
- the bundled `widgets` skill, which holds the full format. `gateWidgets` in
  `cmd/zulip-acp` drops it from the catalog when the key is off.

Off is the default: on a stock realm the same message is only a collapsed
spoiler, and an agent that offers it there gives the user nothing. The
`src=` flow uses the existing outbox: one turn uploads the app, a later turn
names the upload path.

## What was deliberately not ported from slack-acp

| slack-acp | why not |
|---|---|
| `PostStreamer` 1/sec throttle, `maxChars` front-trimming | serves Slack limits Zulip does not have; trimming *discards output* |
| `thread_ts` plumbing | Zulip's reply target is `(channel, topic)`; there is no parent message, and porting it re-introduces state that can desync |
| Socket Mode ack semantics | meaningless here; the `last_event_id` cursor is the real contract |
| `internal/verify`, `internal/probe`, `slackproto/manifest` | Slack app manifests and request-signature verification. Basic auth has no signing secret, so there is nothing to verify — inventing an equivalent would be theatre |
| the self-drive hatch, `initcmd`, `installsvc` | accretions, not core; each is 100%-coverage surface with no demand here |

## The relay command surface

A message beginning with `!` and naming a known command is handled by the
relay and **never forwarded to the agent**. It costs no turn, which is what
makes `!stop` and `!status` useful precisely when the agent is unresponsive.

### Why it exists at all

`!new`. A channel conversation can always be replaced by opening a new topic
— the topic *is* the identity. A **direct message cannot**: its key is the
participant set (see *Conv-id indirection*), which is fixed for as long as
those people exist. Without `!new` a DM is one session forever, with no way
to clear its context. Everything else on the surface is orientation that the
chat client cannot give you: which conv-id, which state directory, which
model, is something still running.

### Where the code lives, and the cross-repo question

The broker lives in **`acp-kit/command`**, shared with `poe-acp`. What stays
here is only what Zulip knows: the `Controller` implementation over the
journal and session manager, the `/me` / `/poll` / `/todo` pre-filter, the
`!!` escape, and the unknown-command reply.

This reverses the call made in v0.5.0, and the reasoning is worth keeping
rather than deleting, because it is the *same* rule reaching the opposite
conclusion on better evidence.

v0.5.0 shipped a small hand-written parse core in `internal/command` and
argued promotion was premature: `acp-kit/statusline` looks like the
precedent — generic core there, Zulip rendering here — but it is not, because
that contract is shared *by construction*, since relays and agent must agree
on bytes on the wire. Nothing was shared yet. The stated rule was
`internal/rollover`'s: keep it local behind import discipline, and **promote
when a second consumer exists to shape the API**.

A second consumer did exist, and the v0.5.0 analysis was simply wrong about
it. `poe-acp` had already carried a mature 655-line broker for months —
`!login` with the two-call `_meta.auth.interactive` bridge, `!help`,
`!status`, `!model`, `!new`, back-compat aliases, and a curated
agent-command passthrough allowlist — all of it tested to 100%. Dismissing it
as "fused with its OAuth broker and not extractable" was an assumption, not a
measurement. The measurement: that file imported exactly **two**
non-`acp-kit` things, `router.SessionStatus` and `router.RelayInfo`, both
plain data structs living in `router` only because that is where they were
first needed. Everything else already spoke `acp-kit/client`.

So the promotion was clean, and inventing a second surface instead was the
expensive mistake — not because the invented one was bad, but because
*inventing at all* discarded a working design and would have left two
brokers to drift. The port moved the package whole, **tests included**; the
977 lines of broker tests are the real reason no copy was left behind, since
acp-kit's 100% gate means they had to land there regardless.

Rendering deliberately stayed in `acp-kit/command` rather than being
duplicated per relay. Poe, Zulip and Slack all read CommonMark-ish markdown
and the strings are legal in all three verbatim — the same alignment
`internal/statusline` already documents. Copying identical prose into each
relay would recreate exactly the fork the move exists to remove. When a
surface genuinely needs different markup, that is the moment to add a
renderer interface, and not before.

Two extension points were added while lifting, both shaped by Zulip's
differences from Poe:

- **`command.TurnStopper`** — an optional capability the `Controller` may
  implement, which is what enables `!stop`. A relay that does not implement
  it leaves `!stop` unrecognised and the text forwards as ordinary prose, so
  `poe-acp` is byte-for-byte unchanged. Only a relay that *streams* a turn has
  anything to interrupt: poe answers one HTTP request per turn, this relay
  streams into an editable message.
- **Optional `SessionStatus` fields** (`ConvID`, `StateDir`, `Where`,
  `TurnRunning`) for relays that give a conversation its own identity,
  directory and place. The renderer prints only what is set, so a Poe-shaped
  controller produces the same output as before.

The lesson recorded for next time: "promote when a second consumer exists" is
right, but it obliges you to go and *look* at the sibling repos rather than
reason about them from memory. `internal/rollover` remains a promotion
candidate on the original terms — nothing has changed there, because no
second surface with a hard message ceiling has appeared.

### The conversation token

`acp-kit/command` identifies a conversation by one opaque `convID` string it
hands straight back to the relay. The obvious thing to pass is the conv-id,
and it is the **wrong** thing: `!new` replaces the conv-id, so a broker
holding one would be holding a stale identity the moment the command it is
running finishes.

The relay passes `journal.Key.Token()` instead — the key, not the id. A key
is what a conversation is *reached* by, and it is exactly what `!new` does
not change: the topic is still the topic, the participants still the
participants; only the conv-id behind it moves. The encoding is `Key.index()`,
already canonical and already the map key, so a token cannot disagree with a
lookup. `ParseToken` is deliberately strict — a best-effort guess would attach
a command to the wrong conversation, and `!new` on the wrong conversation
destroys context the user expected to keep.

### Dispatch

Ordering in `handleMessage` is load-bearing:

1. The **bot-own-message** and **system-bot-sender** guards, unchanged and
   still first. The relay must never obey a command it wrote itself.
2. Routing (channel key or DM key) and mention gating.
3. `allowed_user_ids`.
4. `Journal.Lookup` — a *read*.
5. The `!addressed && !engaged` drop.
6. **Command dispatch.**
7. `Journal.Ensure` and the agent turn.

Dispatch sits between the lookup and the allocation on purpose: a command
must never **allocate** a conversation. `!help` in a topic the relay has
never answered in leaves nothing on disk, and `!status` there honestly
reports "none yet".

### Gating in a channel

A command is honoured exactly when a prompt would be: the message mentions
the bot, or the topic is already engaged. The alternative — honouring
`!help`/`!status` on any channel message — was rejected: the relay answering
in a topic it was never summoned to is precisely the behaviour the mention
gate exists to prevent, and a command is no less visible than prose. `!new`
in a non-engaged topic is near-meaningless anyway (a new topic *is* a new
conversation), and reports as much rather than allocating one to retire.

In a DM every message reaches the handler by construction, so commands work
there unconditionally — which is the whole point.

### Sigils, and Zulip's own slash messages

The broker accepts `/`, `!` and `.` on input and advertises `!`
(`DisplaySigil`). On Poe that is because its client intercepts `/`-prefixed
messages. On Zulip the reason is different and sharper:

- Zulip's **real** slash commands (`/ping`, `/dark`, `/light`, …) are handled
  **client-side** in `zcommands.js` against the `/json/command` endpoint and
  send no message at all. A bot never sees them, and there is no bot
  slash-command registration API to collide with.
- But `/me`, `/poll` and `/todo` **are** messages. `/me` is flagged
  `is_me_message` on the message object by the markdown processor; `/poll` and
  `/todo` become widgets.

So `/` must never be advertised, and must never shadow those three. The relay
pre-filters them before the broker sees anything — `isWidget` in
`internal/handler/command.go`, using the exported `command.StripSigil` — and
forwards them byte-for-byte. The guard runs **ahead of the pending-login
check** as well, because a `/poll` arriving mid-login must not be eaten as a
failed redirect paste.

### The grammar, and not eating prose

Command names are matched case-insensitively on the **verb only**; the
argument keeps its case, because a model id is a literal the agent must
match. (A phone keyboard capitalises the first letter of a message, so a
case-sensitive `!new` would fail silently for exactly the people typing
one-handed.)

Only a **command-shaped** token counts for the unknown-command error: an
ASCII letter followed by letters, digits, `_` or `-`. `!important: fix the
parser`, `!5 minutes` and a lone `!` are therefore prose and reach the agent
byte-for-byte. A command-shaped token naming nothing known gets a one-line
error and is *also* not forwarded — `!hepl` becoming an agent turn is worse
than a typo notice. That error is scoped to `!` alone: an unrecognised
`/foo` is far more likely to be a Zulip feature than a mistyped relay
command, and a leading `.` is ordinary punctuation.

The escape for genuine prose is a doubled bang: `!!new` arrives as `!new`.
This is relay policy, applied before the broker, not a broker knob — and
deliberately ahead of the pending-login check too. Someone typing `!!foo`
while a login is in flight is plainly not pasting a redirect URL, so the
escape is honoured and the login stays pending for the paste that follows;
consuming it as a malformed redirect would abort the login instead.

### `!new`, retirement, and the tail

`Journal.Retire` marks the old `Conv` with `retired: true`, clears its tail,
drops it from the key index, and allocates a fresh conv-id under the same
key — one atomic write. The old `state/convs/<id>/` directory is never
touched; retiring is not deleting, and the reply names the directory.

Two details are not cosmetic:

- **The tail must be cleared**, or a restart would mark, and the next turn
  could stream into, a message belonging to a conversation nobody can reach.
- **The retired entry stays in the file**, addressable by id but not by key.
  It is the record of which state directories are dead, and — because `!new`
  cancels the retired conversation's in-flight turn — it is what lets that
  turn finish unwinding through `SetTail` without hitting "unknown
  conversation". A pre-`!new` journal simply has no `retired` field, so no
  version bump is needed.

### Agent-command passthrough

An allowlisted command the agent actually advertises (`reload`, `logout`,
`compact`, `session`, `changelog`, `mcp`, `skills`) is rewritten to its slash
form and forwarded through the **normal prompt path**, so the agent runs it
and streams a reply like any other turn. Both conditions are required: in the
allowlist *and* in `AgentCommands()`.

`resume`, `continue`, `name`, `share` and `export` are deliberately excluded,
and the reasoning carries over from poe-acp unchanged because it is
structural, not surface-specific: **the relay owns the conversation → session
mapping.** Letting the agent switch its own session underneath the relay would
desync that mapping, leaving the relay prompting into a session the agent has
moved on from. `!new` is the supported way to change session state. The rest
are side-effecting or account-scoped operations that make no sense driven from
a chat turn.

### `!model`

`acp-kit`'s client surface genuinely supports a switch (`AgentProc.SetModel`,
over `session/set_config_option` or the older `session/set_model`), so it is
not faked. The choice is **sticky per conversation** and held in memory only:
it is recorded by the command and pushed to the ACP session at the start of
the next turn, at most once per session id.

Applying it lazily is deliberate. Doing it eagerly needs a live session, and
calling `GetOrCreate` outside a turn would *spawn* one — and re-register a
sink — as a side effect of what reads like a settings command. Keying the
"already applied" marker on the session id is what makes the choice survive
acp-kit's idle GC: a reaped session comes back with a new id, and the
mismatch is the signal to push again. `!new` carries the choice across to the
fresh conversation, because clearing context is not the same as reverting a
preference. A `SetModel` failure is logged and the turn proceeds on whatever
model the agent already had — refusing to answer at all over a preference
would be a worse trade.

### `!login`, and why it is kept

The login family and its two-call bridge came across with the port. It is
fair to ask whether it earns its keep on a **self-hosted** relay where the
operator can simply shell into the box and run `fir` interactively.

It is kept, for two reasons. Provider tokens **expire**, and when they do the
failure lands in a Zulip topic in front of whoever was talking to the bot —
being able to reconnect from that topic beats discovering you need SSH access
to a machine you may not have on you. And the cost of keeping it is now
almost nothing: it is shared code that `poe-acp` needs regardless, tested
there, so dropping it would mean *adding* a conditional to suppress it rather
than deleting anything.

The one command dropped from poe-acp's surface is **`!id`**. v0.5.0 had it;
the port does not, because it was a symptom of a worse `!status`. Poe's
`!status` renderer already prints the conversation id on its own line in
backticks, which is as copy-pasteable as a bare-id reply, so a whole command
existed to work around a formatting detail that turned out not to be a
problem. Deleting it keeps the two relays' surfaces identical, which is worth
more than one keystroke saved.

### `!opts`, and why it is the one command not in acp-kit

Every other `!command` lives in `acp-kit/command` so `poe-acp`, `slack-acp`
and this relay cannot drift. `!opts` is the deliberate exception: it adds no
capability at all, it *renders* the capabilities that already exist onto a
surface only Zulip has.

That surface is **`zform`**, Zulip's message-attached button widget: a bot
sends `widget_content` alongside an ordinary message and the web client draws
a heading plus buttons. Each button carries a `reply` string, and clicking it
sends that string **as an ordinary message from the clicking user**. That is
the entire mechanism, and it is what makes the feature safe to have: a button
is sugar over the existing `!` parser, so a click walks the same never-answer-
a-bot guard, the same `allowed_user_ids` check, the same engagement gate and
the same dispatch a typed command does. There is no second code path, and
every action still goes through the broker's exported actions in
`acp-kit/command/actions.go` — `!model` typed, a button clicked and the
loopback tool are one implementation.

Three constraints shaped the rest of it.

**The reader is on a phone.** `zform` renders in the Zulip **web app only**;
every other client shows the message's plain markdown. And the converse is
measured too: when a message carries `widget_content` the web client hides the
markdown body **entirely** and draws only the widget. So neither half is
decoration — the body is the whole product on every client that renders no
widget, and invisible on the one that does. Both are written to stand alone.
Widgets are
also a dev-docs *subsystem*
(`zulip.readthedocs.io/en/stable/subsystems/widgets.html`), not a versioned
API, which is why the coupling is one file — `internal/zulipproto/zform.go` —
and why a server that rejects `widget_content` outright still gets the panel,
posted without it.

**A panel is state, not scrollback — and a widget message can never be
edited.** Measured on Zulip 12.2: `PATCH /messages/<id>` on a message carrying
`widget_content` returns 400 *"Widgets cannot be edited."* A zform is a
submessage and Zulip forbids content edits on any message that has one. This
kills the obvious design outright — a PATCHed self-updating panel would fail
on the first knob change on every server where the widget actually *worked*,
and would have shipped looking fine, because the degraded plain-markdown path
is the one that still edits.

So the panel updates by **re-post plus delete of the old one**. The net effect
is what was wanted — exactly one live panel, no growing pile of stale controls
— and it is better on a phone, since the panel lands where the reader is. This
is the only place the relay deletes a message it posted; deletion is a realm
policy (`delete_own_message_policy`) and time-limited
(`message_content_delete_limit_seconds`), so a refusal is *expected*: the
fallback rewrites the old panel to a pointer line (possible only for a panel
posted without its widget) and, failing that, leaves it alone — stale but never
wrong, since every button on it is still a valid command. A change is
acknowledged with an emoji reaction on the command message rather than a reply:
a settings change should leave nothing in the topic and nothing in the
transcript the model reads. The panel's message id is persisted in the journal
beside the streaming tail, and `!new` carries it to the fresh conversation: the
panel belongs to the *place*, not to the session.

**One place repaints.** `Handler.SetModelOverride` is the single choke point
every model change passes through — typed, tapped, or made by the agent
through the `select_model` loopback tool — so the repaint lives there rather
than in the command path. A panel that could be left claiming a model the
conversation is not on would be worse than no panel, because it is also the
status line.

**A button must never offer what the agent cannot do.** Model options come
from the boot-time probe (`Agent.Models()`), capped so the menu fits one
screen, current model first, with `!model <filter>` reaching the rest. Thinking
level is offered only when the agent reports one: acp-kit's `SessionStats`
carries the session's `thought_level` config option, so the panel shows the
`!think` buttons only for a conversation whose live session reported a level
(or which already has a sticky choice). `!think` itself is a row in
`internal/handler/settings.go`'s table, which maps a command to an ACP config
option id; a further session knob is one more row.

**The phone still could not tap the buttons — so the models moved to a poll.**
Everything above makes the markdown body *readable* on a phone; none of it
makes it *tappable*. Two surfaces were tried against the live server, in this
order, and only the second works:

- **Reaction chips.** Reactions are the one interactive control Zulip renders
  on every client, so the panel seeded `one`..`six` for the model choices plus
  three session chips. It rendered — and it did not work. With all nine
  reactions present on the message (confirmed by reading them back through the
  API) the iOS client drew the row starting at `:three:`. `:one:` and `:two:`
  never appeared, so the **current** model, which is pinned first, and the one
  below it were unreachable by thumb. Cause unknown: not a count limit, not a
  seeding failure.
- **A poll.** It renders **and** is votable on iOS, proven end to end. It also
  removes the whole class of failure rather than that one instance: a poll
  option carries its own **text**, so nothing depends on a glyph drawing or on
  a positional emoji↔model mapping that a legend has to explain.

So `!opts` posts a **pair**: the model poll, then the panel under it. The split
is forced by the wire — a message carries at most one `widget_content`, and the
two controls need different widgets — and it is also the right split, since
choosing a model is the only control with more than three options and the only
one a phone reader reaches for often. The panel keeps the session controls,
which are three fixed actions and still wear a chip each (`:new:`,
`:octagonal_sign:`, `:bar_chart:`) because a poll option that *fires* an action
would be a checkbox pretending to be a button. The pair is posted together,
retired together, and recorded together — `journal.SetOpts` takes both ids in
one write, so a commit can never land for the panel and fail for the poll.

The poll goes **first** so the panel, which is the state readout, sits nearest
the reader — and so the panel's own text can say truthfully whether there is a
poll to vote in. A server that refuses `widget_content` refuses the poll (whose
whole content *is* the widget), and the panel then falls back to naming
`!model <id>` instead of pointing at a control that is not there. If the panel
itself fails to post, the poll just posted is deleted rather than orphaned.

A vote arrives as a `submessage` event, is resolved by `Handler.pollVote`, and
is dispatched as the **same** `!model <id>` string a typed command, a zform
button and the `select_model` loopback tool all end at — **verbatim**, straight
out of the journal's option table. Nothing in the vote path knows about models;
it knows about commands. It walks the same gates
in the same order reaction.go applies to a chip tap — own user id, bot-sender
set, allowlist, then the one lookup that can recognise a bot created since
startup. A vote may not be a way around the allowlist.

Three measured facts shape it, and none is optional:

- **A vote names its option by INDEX.** The event's `key` is
  `"canned,<option-index>"` for an option the poll shipped with, and
  `"<user-id>,<option-index>"` for one a participant added later — which no
  index of ours can resolve, so it is dropped. The index→command table is
  therefore **written into the journal** beside the poll's id
  (`journal.Conv.PollReplies`, one `SetOpts` commit), never recomputed at vote
  time. Two things make recomputation wrong rather than merely wasteful: the
  model list can be re-probed after `!login` without anything repainting the
  poll, and the option ORDER depends on the conversation's effective model —
  which lives in memory and does **not** survive a graceful reload. A relay
  that re-derived the table after an exec would resolve a vote to a different
  command from the one written on the option, silently — and under a filter
  (below) the order depends on a query string nothing else records at all.
  Persisting it is safe
  precisely because a widget message is sealed: the options on the server can
  never drift from what was recorded. It also means resolving a vote costs
  **no** `GET /messages/{id}`.
- **A vote toggles.** `1`, `-1`, `1`, `-1` on repeated taps of one option. The
  selection is the latest **positive** vote; a `-1` is dropped entirely, because
  reading it as a choice would let un-ticking mean "no model", which is not a
  state the relay has.
- **Only the conversation's LIVE poll is votable**, matched on `conv.PollID`
  exactly — and the same rule on `conv.OptsID` for a chip. A repaint deletes
  the old pair, but a realm that forbids deletion leaves both messages in the
  scrollback, still votable, and a vote in a month-old menu must not
  reconfigure anything.

A lesson from this that outlives the feature: the key shape above was first
written down wrong, derived from a hand-built `POST /api/v1/submessage`. That
endpoint accepts an **arbitrary** key string, so the server stored and echoed
the guess back, looking like confirmation. **The server accepting your probe
input proves nothing about what a real client sends.**

The session chips are seeded only when `"reactions"` is on, because with it off
the relay does not subscribe to `reaction` events at all: a row of buttons that
provably cannot work is worse than none, and the footer that explains them is
withheld with them. The poll is **not** gated on that setting — a poll is not a
reaction, its events arrive regardless, and a menu that silently stopped
working because emoji were turned off would be a puzzle.

Finally, an unknown `!command` now answers with the panel. It used to answer
with a one-line error, which was correct and useless: the moment a user
mistypes a command is the moment they most need the menu. It is still never
forwarded to the agent — a typo must not burn a turn.

### The poll is a PRIMITIVE, and it has three rules

Nothing in `internal/handler/poll.go` knows about models. A poll is a table of
`(label, reply)` pairs; a vote on option *N* dispatches reply *N* verbatim. The
model menu is its first caller, not its definition. Three rules bind the second
caller, and all three are load-bearing:

1. **Every persisted reply must be RELAY-AUTHORED.** Model ids from the agent's
   own model list, provider ids from `AuthMethods()` — never text taken from the
   message that triggered the poll, not even after validation, and never text
   from the agent's prose. A persisted reply is an arbitrary command replayed
   later by whoever taps an option; the *only* reason that is safe is that no
   user text ever reaches it. A poll whose options were built from a user's
   filter string would be a stored command-injection with a tap for a trigger.
   `!model <filter>` obeys this: the filter *selects* which relay-authored ids
   appear, and is never itself written into a reply.
2. **The reply must REPAINT the pair.** This is the primitive's contract, not
   the model poll's accident. A poll cannot be edited, so a tick cannot be
   cleared — two allowlisted users voting differently leaves **both** ticks
   showing, and the poll then displays a state that is not the relay's. The
   model poll self-heals only because every model change runs through
   `SetModelOverride`, which repaints: the old pair is deleted and a fresh one
   posted with the new state in its question. A poll option whose command leaves
   the pair standing shows stale ticks **forever**, and there is no way to fix it
   after the fact. Do not add one.

   One measured caveat on this deployment: `message_content_delete_limit_seconds`
   is **600**. A repaint can only *delete* a pair younger than ten minutes; an
   older poll is refused (a poll cannot be edited either, so it cannot even be
   rewritten to a pointer line) and simply stays in the scrollback. Correctness
   holds — the vote path matches `conv.PollID` exactly, so the stale poll is
   inert — but a reader of an idle topic will see two polls after voting, the
   lower one live. That is the cost of the contract, not a violation of it.
3. **An unhandled dispatch is DROPPED**, never forwarded to the agent as prose.
   The reply is relay-authored, so a dispatch that does not recognise it is a
   relay bug, and the right output of a relay bug is a log line — not a turn
   spent asking the model what `!model p/x` might have meant. Generic replies
   make forwarding more tempting and more wrong.

**Participant-added options are silently ignored, and cannot not be.** Zulip
lets any viewer add an option to a poll, and offers no way to forbid it — the
widget's `extra_data` carries a question and an options list and nothing else
(measured). An added option is keyed by the adder's *user id* rather than a
canned index, so `ParseVote` rejects it and no table of ours can resolve it. All
three available answers are taken, cheapest first: the **question line** says
*“vote, don't add options”* (shown on every client, costs no round-trip, lands
before the mistake); the addition is **logged** in `handleSubmessage`, so “I
added gpt-99 and nothing happened” is answerable; and nothing is posted in
reply, because narrating a mis-tap into the topic would put relay chatter into
the transcript the model reads.

**The option cap is a readability choice, not a server limit.** Measured against
this deployment (Zulip 12.2): a `/poll` with 6, 12, 20, 40 and 100 options was
accepted and expanded into a widget carrying every one, and 100 model-shaped
options is ~1.7k of the 10 000 code points a message may hold. `optsModelCap`
was 6 only because the surface it replaced was the `:one:`..`:six:` chips; it is
now **12**, which still scrolls as one gesture on a phone and covers every model
list this relay has been pointed at. So the filter below is a convenience for a
hundred-model catalogue, not the only way to reach model #7.

### `!model <filter>` is `!opts`, narrowed

`!model <exact-id>` is the knob fast-path and is unchanged. `!model <filter>` —
an argument that is *not* an exact id — posts the **same control pair** `!opts`
posts, with both halves narrowed: same `placePanel`, same retire, same single
`OptsID`/`PollID` slot, same persist. Not a new code path, and never a second
live poll — two polls in one topic would both look votable and only one would
resolve. It exists because the broker's prose answer left a phone user retyping
an exact id by thumb, which is the exact problem the poll was built to solve, in
the one place the panel's own *“…and N more — `!model <filter>`”* line sends
them.

Four decisions inside it:

- **The PANEL is narrowed too**, not just the poll. They are a pair: a filtered
  poll above an unfiltered twelve-item panel contradicts itself, and the panel
  body is the non-widget fallback *for* the filtered list — the only copy a
  reader whose client draws no widget can type.
- **The matcher is `command.MatchModels`, exported from acp-kit for this.** If
  zulip-acp invented its own substring or case rule, the poll and poe-acp's
  prose would disagree about what `opus` matches and a user would be told two
  different things about one filter. One matcher, one answer.
- **The current model is not forced into a filtered list**, so “option 0 is the
  current model” stops holding. That is fine *because* the table is persisted —
  a vote resolves without it — and the question line still reads `now: X`.
  Answering `!model haiku` with a sonnet nobody asked about would make the list
  something other than the matches.
- **A filter matching nothing changes nothing.** It falls through to the
  broker's `(none match …)` prose and leaves the live pair exactly where it is.
  Retiring a working control to answer a typo is the wrong trade, and
  `PollContent` refuses an empty option list anyway — which would leave the
  panel pointing at a poll that is not there. The emptiness test is made
  **inside `placePanel`, under `optsMu`**, against the very model list the pair
  would be built from — not by the caller before the lock. Testing it outside
  would be a read-modify-write across two `Agent.Models()` reads, and that list
  is re-probed after `!login`: a catalogue that lost its last match in between
  would pass the outer test and then retire the live pair to post an empty
  panel, which is the exact outcome the rule exists to prevent. An empty
  *catalogue* is different and still posts a panel — its body is what says to
  connect a provider.

Bare `!model` keeps the broker's prose, deliberately. Bare `!model` is the
**catalogue**: it names every id up to acp-kit's much larger cap, which is how a
reader learns what exists past `optsModelCap`. The pair is a **menu**: capped,
short-labelled, built to be tapped. `!opts` already posts the unfiltered pair,
so making bare `!model` post it too would add no surface while removing the only
one that spells out model #13's exact id — the id a filter then needs.

A repaint goes back to the **full** list. Nothing persists the filter, and a
repaint is triggered by a state change that has no filter in it; re-deriving one
would be guessing. Repainting wide is the honest reading, and it is what stops a
filtered pair getting stuck narrow.

### What a command reply is not

It is an ordinary message posted where the command arrived. No `:eyes:`
lifecycle, no `Thinking…` placeholder, no streaming, no tail tracking: all of
that exists to cover latency the relay does not have here, since the reply is
complete before it is composed. A reply that cannot be posted is logged and
dropped — unlike agent output, it costs nothing to ask for again, so the
`rescue` path does not apply.

## The agent→relay loopback

Off by default (`"relay_mcp": true`). It gives the agent a way to drive the
relay from inside a turn: read its own status, switch model, **post out of
band**, **schedule a prompt back into this conversation**, and **read that
conversation's earlier messages**.

### Why MCP, and not an ACP extension

ACP has no agent-initiated message. The agent speaks only inside a turn it was
prompted for, and this relay's streaming sink is bound per turn
(`handler.run` → `state.Manager.GetOrCreate`), so an out-of-turn
`session/update` has nowhere to land. But an **MCP tool call runs
agent→client**, which ACP fully supports. So the loopback needs no protocol
extension: the relay hosts an MCP server, advertises it on `session/new`, and
the agent calls into it like any other tool.

The transport is `acp-kit/mcphost`: a private 0700 directory, a 0600 unix
socket, and a redirector subprocess (`zulip-acp mcp-serve`) that the agent
spawns and that does nothing but pipe stdio to the socket after writing a
one-line token preamble.

The socket lives at `<state-dir>/mcp/mcp.sock` — a **stable** path, not a
per-process temp dir — because a graceful reload replaces the relay's process
image while the agent and its redirectors keep running. The redirector redials
(50ms→2s, giving up after ~30s) and replays `initialize` on the new
connection, the predecessor closes without unlinking the socket, and the
session→token registry crosses the exec in the environment, so the successor
honours tokens it never minted. Without all four the agent silently lost every
`mcp__relay__*` tool for the rest of its session on any self-update; see
[graceful-reload.md](graceful-reload.md) and `test/mcploopback_test.go`.

### Identity is the foundation

`mcphost` resolves the token to a **session key server-side**. A tool call
therefore already knows, unspoofably, which conversation it came from.
Nothing in the tool surface accepts a conversation as an argument — the
handler maps the session key (a conv-id) to the broker's conversation token
via `Journal.LookupID`, and every tool acts on that conversation and only that
one. `TestConversationIsNeverAnArgument` in acp-kit enforces it against the
schemas.

Take that guarantee away and `post` becomes a realm-wide megaphone for
anything that can prompt-inject the agent.

### One implementation, two front ends

The command surface and the MCP surface are **one implementation**. Both go
through the exported actions on `acp-kit/command.Broker`; the `!command`
handlers are renderers over those actions, and `acp-kit/relaytool` hands the
same results to the agent. Forking them is the mistake v0.5.0 made with the
command surface itself and v0.6.0 corrected — it must not be re-made one layer
up.

The relay-side seam is a single type: the `Controller` the `Handler` already
implemented, plus two OPTIONAL capabilities in the shape of `TurnStopper`:

| capability | enables | zulip-acp | poe-acp |
|---|---|---|---|
| `Controller` | `!status`, `!model`, `!new`, and their tools | yes | yes |
| `TurnStopper` | `!stop` | yes | no — one HTTP request per turn |
| `Poster` | `post` tool | yes | no — nothing to speak on after the response |
| `Scheduler` | `schedule` tools, `!schedules`, `!unschedule` | yes | no — same reason |

`history`, `rename_topic`, `branch` and `react` sit outside that table on
purpose: none has a Broker action, because none is a relay-generic control
at all. See below.

### What is deliberately not exposed

**A loopback tool must never destroy the turn that is calling it.** Two
commands fall foul of that one rule:

- **No `stop` tool.** An agent cancelling its own in-flight turn either does
  nothing or kills the very turn whose tool call asked for it, leaving the
  result undeliverable and the user reading *(superseded)*. Deferring it to
  end-of-turn would make it a no-op by definition. There is no coherent
  reading, so there is no tool. `!stop` remains, for the human, where it makes
  sense.
- **`new_session` is deferred.** Resetting a session cancels the turn in
  flight — the same foot-gun. So the tool records the intent and the relay
  applies it in `Handler.endTurn`, after the turn has left the inflight map.
  Same `Controller`, same implementation, honest timing. The `defer` ordering
  in `handleMessage` and `FireSchedule` is load-bearing: `endTurn` is
  registered first so it runs last.
- **`rename_topic` is deferred, for a Zulip-shaped version of the same
  reason.** See below.

### `post` and its blast radius

`post` sends a message into the current conversation, out of band. It is what
makes *"go do X and tell me when it lands"* expressible.

There is **no target parameter**, in v1 and by decision. An agent that can
post into arbitrary channels is a new and serious capability, and the
conservative form of that decision is not an `allowed_user_ids` check or a
config allowlist — both of which are one flag away from being wrong — but
making it *inexpressible*. Widening it later means adding a parameter, an
allowlist and a threat model, in that order.

It posts through the **rollover splitter**, like every agent answer. Zulip
truncates past `MAX_MESSAGE_LENGTH` silently; a `post` that called
`SendMessage` directly would be a brand-new way to lose output.

### Files: `send_file`, `list_attachments`, `fetch_attachment`

These tools are relay-generic (acp-kit `relaytool`, see acp-kit
`docs/files-oob.md`). zulip-acp implements the optional capabilities in
`internal/handler/files.go`:

- `command.FilePoster` (Handler): upload the inline bytes to `/user_uploads`,
  then post `[name](/user_uploads/…)` through the splitter.
- `command.DownloadLinker` (Handler): `AttachmentsIn` parses the upload links
  in the conversation's last 100 messages, skipping the relay's own and other
  bots' messages: the agent can `post` any upload path, and listing it would
  turn `fetch_attachment` into a realm-wide read. `DownloadLinkFor` accepts only an
  id from that list, then mints a temporary signed URL
  (`GET /api/v1/user_uploads/…`) and measures it with a HEAD sent without
  credentials. It refuses a non-https realm.
- `command.AttachmentSaver` (Handler): `SaveAttachment` takes an id from the
  same list, downloads it with the bot's credentials and stores it in `inbox/`.
  `fetch_attachment` tries this first, for every client. It reports "cannot
  save" in `cwd_mode` `agent`. It streams to disk, so it has no size cap of its
  own: the realm's upload limit is the bound.
- `DownloadLinkFor` is the last resort and is refused unless
  `files.public_download_links` is set: the URL works without a login until it
  expires. The MCP files extension has authenticated targets (`path`, or
  `credentials: "include"`), but forbids them on stdio, and the loopback server
  is stdio.
- `command.UploadTargeter`, chosen once at startup:
  1. `handler.ZliteUploads` when `zulipproto.HasUploadTargets` finds zlite's
     `POST /api/v1/zlite/upload_targets` (an empty POST; 404 or 405 means
     absent). zlite mints the credential-free PUT URL; `FinishUploadFor` reads
     `GET …/upload_targets/<token>` and accepts only a `/user_uploads/…` path.
     The contract is from the zlite design and is NOT yet verified against a
     running zlite.
  2. `handler.Uploads` (OPTIONAL, only with
  `files.public_url`; without it `send_file` is inline-only and `max_mb` does
  not apply). The URL needs to be reachable by the agent only, not the
  internet (tailnet https name, agentbox share). Zulip uploads (web and API)
  need a session or the API key, so the target is a one-shot
  relay endpoint (`internal/fileshare`): a 128-bit token, PUT only, 10 minutes,
  the exact announced size, bound to the conversation token, at most 16
  pending per conversation and 2 bodies in memory at a time. A received file
  waits 30 minutes for the retry (`mcphost.UploadStateTTL`). The relay
  forwards the bytes to `/user_uploads` with its own credentials and keeps the
  path under the token until `FinishUploadFor` collects it. Tokens are in
  memory only: a reload forgets them, and the client gets "upload again".

### `history` and `rename_topic`: the Zulip-specific tools

Every other loopback tool is relay-generic and lives in `acp-kit/relaytool`,
over a `command.Broker` action, so `poe-acp` and `slack-acp` get it too.
These two are not: one is a query against a Zulip **narrow**, the other is a
Zulip topic move, and both answer in
Zulip message shapes; the question "which conversation is this" is answered by
a `journal.Key`. So they live in `internal/zulipmcp`, which existed from the
start precisely to keep that option open, and they resolve identity
through `Handler.ConvKey` — the same server-side binding as `ConvToken`, one
layer earlier, because a narrow needs the stream id and topic (or the DM
participant set), not an opaque broker token.

It exists because the alternative was observed in the wild: an agent whose
session had been cleared shelled out to the Zulip REST API **with the bot's
own credentials** to read back its topic. That works, and it is exactly the
capability the relay should own rather than leak.

- **Channel and DM both.** `zulipproto.TopicNarrow` for a topic,
  `zulipproto.DMNarrow` for a direct message — the `dm` operator with the full
  participant set. A DM is in no channel, so a channel narrow would silently
  return nothing there.
- **Oldest first, raw markdown, bot messages included.** Recovering its own
  prior answers is half the point.
- **Bounded twice.** `MaxMessageRunes` per body (a single Zulip message can be
  10000 code points) and `MaxTotalRunes` for the whole reply. The budget is
  spent newest-first and the result reversed, so what survives a binding cap is
  the recent end; the reply says how many were dropped, whether bodies were
  truncated, and the `before_id` to page further back. An unbounded read would
  blow the agent's context window in one call.
- **`before_id` is exclusive**, so feeding back the oldest id of a page yields
  the page before it with neither overlap nor gap.
- **`origin: true` reads the conversation this topic was BRANCHED out of** —
  the one and only cross-conversation read the relay permits. See
  [Branching a topic](#branching-a-topic-branch-fork_and_knife).

`branch` is the agent twin of `!branch` and :fork_and_knife:. It takes up to
`zulipmcp.MaxBranchTasks` (10) tasks of `{title?, seed?, from_msg?}` and returns
`{topic, link, conv_id}` or `{error}` per task. Every task goes through
`branchOnce`, the same code as the two human gestures, so there is one way to
create a branch. What differs is only at the edges:

- `from_msg` is the branch point and must be a message in the caller's own
  topic; the child's `history(origin: true)` is clamped there. An id from
  another topic is refused, because it would widen that read to a conversation
  nobody granted. Omitted, it is the newest message the relay did not send —
  the newest one is usually the caller's own in-flight answer.
- `seed` omitted: the text of `from_msg` is the seed, as for the reaction.
  `title` omitted: `branchTitle`, as for `!branch`. Both still get the
  collision walk.
- There is no per-branch "branched →" line. The call posts ONE message in the
  caller's topic that lists every link with its one-line goal and, when the
  caller is itself a branch, one line in the ROOT of the branch tree. The root
  is found by walking parent pointers, each hop resolved from its branch-point
  message as `ConvOrigin` does. The walk reads only locations, so the one-hop
  read rule is unchanged.
- Nested branching is allowed. No approval gate and no rate limit; the cap per
  call is a guard against a runaway loop.
- The journal records who, when and the seed (cut to `journal.SeedAuditRunes`)
  beside every branch point, for all three entry points.

`rename_topic` exists because of `autotopic_channels`. The relay names a new
topic from the opening line of the message that starts it — a pure heuristic
over raw markdown, because at that instant nothing has read the message. It is
the *question*, verbatim, and it cannot be a title. The agent is the only thing
in the system that understands what the conversation turned out to be about, so
the name is not guessed harder: it is asked for.

- **Deferred to `Handler.endTurn`, like `new_session`, for a reason of its
  own.** A turn posts into the topic it started in: the placeholder, every
  streaming edit, each rollover message, the end-of-turn repost, all built from
  the conversation key as it was when the turn began. A topic that moves
  underneath a running turn splits the answer between two topics — the
  messages already posted travel with the move, the ones after it do not. So
  the tool ARMS a rename and the relay performs it once the answer is out.
- **The arm belongs to the TURN, not the conversation.** A follow-up cancels
  whatever is running and starts its own turn, so the cancelled turn unwinds
  while the new one is already streaming into the old topic name. An arm keyed
  on the conversation would let the dying turn move the topic out from under
  the live one — the very split the deferral exists to prevent. So it hangs off
  the turn's `inflightEntry`, and `applyRename` drops the rename if any turn
  still holds the conversation when it runs.
- **A rename is a message edit.** Zulip has no rename-topic endpoint: it is
  `PATCH /messages/{id}` with `propagate_mode=change_all` on some message in
  the topic. The anchor is the turn's triggering message, which is the one
  certain to be there — so a scheduled turn, which has none, is refused rather
  than given an invented anchor. The anchor is read back first: a human who
  moved that message elsewhere mid-turn must not have the relay rename whatever
  topic it landed in.
- **Renaming onto a live topic is refused.** `change_all` into an existing
  topic merges the two on Zulip, and `Journal.Rename` resolves the collision by
  keeping the other conversation — so the agent would lose the session it is
  running in to make a cosmetic change. The tool says so and asks for another
  title.
- **The journal is migrated inline.** The move echoes back as an
  `update_message` event and `handleUpdate` would migrate it anyway, but not
  instantly; a message arriving in the new topic inside that window would
  allocate a second conversation. Renaming the journal in place closes it, and
  the echoed event then finds nothing left to move.
- **Bounded by a short timeout, not `PromptTimeout`.** It runs in `endTurn`,
  after the turn has left the inflight map, where a wedged request would hold
  up the deferred loopback drain and, during a graceful reload, the exec. A
  reload that cuts a rename short loses the rename and nothing else.
- **Failure is cosmetic.** Moving is a realm policy
  (`can_move_messages_between_topics_group`), so a refusal is logged and the
  topic keeps its placeholder name. A turn that answered correctly is never
  reported as failed over a topic name.
- **The instruction is per-turn, not in the system prompt.** Only the message
  the autotopic move lifted out of general chat is told its topic is a
  placeholder. Saying it on every turn is how a relay ends up renaming topics
  humans named.

### The loop hazard

The agent posts → Zulip delivers that message back on the event queue → the
relay must not treat its own words as a new turn. `handleMessage`'s **first**
guard, before any allowlist, is `m.SenderID == h.cfg.BotUserID`. That guard
was always correct; the loopback is what makes it load-bearing, so it has a
test of its own — `TestLoopbackPostDoesNotFeedItselfBack` posts an
@-mention of the bot into an engaged topic, which every *other* gate would
wave through, and asserts no turn results.

### Scheduling

`schedule` / `list_schedules` / `unschedule`. On fire the relay injects the
stored text as a **prompt** into the conversation it was scheduled from — same
conv-id, same ACP session, so the agent has the topic's full history — and the
answer streams into that topic through the existing path: rollover,
statusline, attachments. Schedules live in `<state-dir>/schedules.json`,
alongside the journal, so they survive a restart.

A schedule is keyed by the conversation's key **token**, which holds the topic,
so it survives `!new`. A topic rename or move changes the token. Every journal
move therefore goes through `Handler.moveConv`, which re-keys the schedules, a
deferred `new_session` and a pending login to the new token (`Rekey` in
acp-kit's schedule store, relaytool and command broker). Never call
`Journal.Move` or `Journal.Rename` directly: a schedule left under the old
token fires into a conversation that is gone and is dropped.

This is the layer `mintick` (host-level cron) cannot serve: it can run a
command at a time, but it cannot deliver into a conversation *with context*.
The converse also holds — host chores stay in host cron. Nothing here is a
general-purpose scheduler.

**Runaway control** is first-class, because every fire costs real money.
`acp-kit/schedule` gives each item a **budget** and applies these bounds, all
on by default unless noted:

| bound | default | config |
|---|---|---|
| fires per budget | 20 | `schedule_max_fires` |
| budget lifetime (`until`) | 24h (max 7d) | `schedule_default_until` |
| silent fires in a row before stop | off | `schedule_silent_limit` |
| silent backoff cap | 6h | `schedule_max_backoff` (`off` disables) |
| re-arms after a stop, per chain | no cap | `schedule_max_rearms` (-1 never informs) |
| armed per conversation | 10 | `max_schedules_per_conv` |
| armed in total | 100 | `max_schedules_total` |
| repeat floor | 60s | `min_schedule_interval_seconds` |

The agent judges when a wait is done and unschedules it. A human turn arms a
fresh budget. A scheduled turn may re-time and re-budget its own item (an ETA
moved out), or add a one-shot that inherits the parent's remaining budget (and
spends one of its fires); it cannot start a new repeat. That attribution works
only because `Fire` blocks for the whole turn, which is why
`Handler.FireSchedule` is synchronous.

`FireSchedule` reports whether the turn was **silent** — a heartbeat (the
agent abstained) or a collapsed identical repeat. Each silent fire doubles the
next interval (cap `schedule_max_backoff`); a turn with news or a re-time
resets it. When the store stops an item (budget spent, or
`schedule_silent_limit` silent fires in a row) it fires one more turn in that
conversation saying so (`schedule.InformText`); that turn may arm a repeat
with a fresh budget, up to `schedule_max_rearms` times per chain. Old
`schedules.json` files (version 1, with `depth`) are migrated on start.

A missed window is skipped rather than replayed, so a relay that was down for a
day does not fire a minutely schedule 1440 times on startup.

None of that removes the need for a human to be able to **look and kill**:
`!schedules` lists what is armed here, `!unschedule <id>` cancels one, and
`!status` reports the count so armed work nobody started is noticed.

The user must also see a change WITHOUT asking (`internal/handler/schedmark.go`):

- A turn that changed the schedule set says so in its footer: `⏰ +1 → <time:…>`
  (with `· N pending` for the OTHER pending ones), `⏰ +2 → <time:earliest>`,
  `⏰ −1 · N pending`, or `⏰ fired · N pending` for a turn a schedule started.
  A turn that changed nothing still shows `⏰ N pending · next <time:soonest>`
  while anything is pending, so a schedule stays visible after the reply that
  armed it scrolls away; with nothing pending there is no marker. The changes are recorded in the
  Handler's own `Schedule` / `Unschedule`, which every path goes through.
- The reply that armed a schedule carries an :alarm_clock: reaction. It goes
  when the schedule is cancelled, fires as a one-shot, or is dropped because
  its conversation is gone. One reply can stand for several schedules, so the
  reaction stays until the last one goes. The schedule → message map is in the
  journal, because a graceful reload must not orphan a reaction.
- `!sched` lists the pending schedules with each due time as a Zulip
  `<time:>`, which every client shows in the reader's own time zone. It is a
  relay command, not a broker one, for that reason; it reads the broker's
  `ScheduleList` action. `!help` and `!opts` advertise it when scheduling is on.

Two semantics worth stating out loud, because both are choices:

- **Delivery is at-most-once.** A due item is claimed — advanced, or removed if
  it is a one-shot — in the same critical section that reads it, and only then
  fired. A crash in the window between loses that firing. The alternative,
  claiming after a successful fire, double-fires on every restart, and a
  duplicate unattended turn costs real money where a missed one costs a
  reminder.
- **`!new` does not cancel schedules.** They are keyed on the conversation
  KEY, which `!new` does not change, so a schedule armed before a reset still
  fires — into the fresh conversation. That is deliberate: `!new` clears
  context, it does not cancel commitments. A human who asked to be told when
  something lands did not ask to stop being told by starting a new session.
  `!unschedule` is how you cancel one, and `!status` keeps the count visible.

### A scheduled turn has no human in the loop

Every gate an interactive turn passes is re-applied at **fire** time, not arm
time, and failing one returns `schedule.ErrGone`, which disarms the item
rather than retrying it forever:

- the channel must still be served (unsubscribe and it stops firing);
- direct messages must still be enabled;
- the conversation must still exist in the journal.

The one gate with no analogue is `allowed_user_ids`: a scheduled prompt has no
sender. It needs none — it can only exist because an allowed user drove a turn
that armed it, and it re-enters that same conversation, so it can never reach
anywhere its author could not.

A scheduled turn also **never supersedes a human one**. Where a follow-up
message cancels the turn in flight, `FireSchedule` waits for the conversation
to go idle (`awaitConvIdle`, on the existing inflight condition variable) and
then runs as an ordinary addressed turn.

## Upgrading without dropping a turn

`systemctl --user reload zulip-acp` (SIGHUP) stops intake, drains the in-flight
turns, and `syscall.Exec`s the on-disk binary in place, handing the live Zulip
event queue forward in the environment. The PID never moves and no message is
lost, because the queue buffers server-side while we are not polling.

**This is deliberately NOT poe-acp's master/worker supervisor.** That exists to
hold a bound listen socket across worker generations. The one socket this relay
does hold — the MCP loopback — needs no holder: its only clients are our own
redirectors, which reconnect to the same path and replay `initialize`. The
full argument, the wire contract and the live evidence are in
[graceful-reload.md](graceful-reload.md).

## Layout

```
cmd/zulip-acp/          flags + wiring (excluded from the coverage gate)
internal/autotopic/     general-chat topic namer — pure func, NO Zulip imports
internal/command/       `!command` parse core — NO Zulip imports
internal/config/        JSON config, DisallowUnknownFields
internal/handler/       gating, commands, turn execution, streaming sink, outbox, poster
internal/handler/loopback.go
                        agent→relay loopback: conv-id → broker token / journal key,
                        out-of-band post, scheduled-prompt firing and its gates
internal/handler/opts.go
                        `!opts`: the one control PAIR per conversation —
                        the panel (zform buttons on web, session reaction
                        chips everywhere) and, in poll.go, the model poll
                        that renders and votes on a phone
internal/journal/       conv key (channel topic | DM user set) → conv-id, tail and
                        options-panel message ids
internal/reload/        graceful reload: drain in-flight turns, then re-exec in
                        place with the event-queue cursor in the environment
                        (see docs/graceful-reload.md)
internal/rollover/      pure code-point splitter — NO Zulip imports
internal/statusline/    Zulip-markdown model/mood/plan line (spinner + footer)
internal/prompts/       every model-facing text as an embedded file: the
                        system prompt, the per-turn `[relay]` notes, the
                        MCP tool and parameter descriptions
internal/sysprompt/     renders the built-in system prompt block
internal/zulipmcp/      MCP server identity (socket path under the state dir,
                        env vars, subcommand)
                        and the Zulip-specific loopback tools (`history`,
                        `list_children`, `rename_topic`, `branch`, `react`,
                        `topic_state`, `inbox`); their descriptions live in
                        internal/prompts/tools/
internal/zulipproto/    HTTP Basic client + /events long-poll runner
internal/zulipproto/zform.go
                        the ONLY coupling to Zulip's widget subsystem
test/                   live-server tests (ZULIP_LIVE=1), coverage-exempt
```

## The notes index

The relay keeps a notes store under `<state_dir>/notes/` (see the builtin
`notes` skill). Until v0.74 the store was pull-only: the skill told the agent
to read it "when you do not know". That gate failed (incident 2026-11-09). An
agent does not know what it does not know: it had a plausible guess about the
fleet, so it never felt lost, and it acted on the guess while a note held the
real answer. A store whose content the agent cannot see at decision time is
not consulted.

So the relay pushes what the store covers. `sysprompt.NotesIndex` walks the
store at every session create and resume, and adds one line per `.md` file
(path and summary: frontmatter `description`, else first heading, else first
line) under a rule that a note overrides the agent's assumptions. Nothing in
it is hardcoded: it holds for any fact anyone writes down. It follows
symlinked directories (a shared `fleet/` is often one), skips dot entries,
and is bounded (entries, summary length, block size) so a big store cannot
bloat every session.
