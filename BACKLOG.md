# Backlog

Things deliberately not done in v1, with the reason.

## Fleet versioning: what `require` deliberately did NOT become

The registry spec now declares `require` constraints and `dist.lock` is their
resolution (`--tot` resolves, `--apply` enforces). Two adjacent ideas were left
out of that change on purpose, and both would have to be argued for on their
own merits:

- **Resolving versions at `--apply` time.** Tempting — the spec already states
  what is acceptable, so converge could pick a satisfying release per host and
  skip the lock. It must not. The lock is the only *deterministic record of
  what each host runs*: with apply-time resolution two converges of the same
  commit, minutes apart, can legitimately install different binaries, and the
  git history stops answering "what was this host running on Tuesday?". The
  constraint says what is acceptable; the lock says what was chosen. Keep the
  two separable.
- **Auto-land / post-release triggers that run `--tot` automatically.** A
  release cutting its own lock bump means the fleet's wanted version moves with
  no human reading the diff — and `--tot` is precisely the step whose output is
  meant to be reviewed and committed. It would also make a bad release
  self-propagating up to the next `--apply`. If this is ever wanted, the thing
  to automate is *opening a PR* with the resolved lock, never writing it on
  `main`.

A third was considered and rejected outright: constraining `fir-exts` in
`require`. It is pinned by git rev, not by semver — there is no version to
compare — so the block has no key for it.

## acp-kit promotion candidates

> **Done, v0.6.0:** the `!command` broker was promoted to `acp-kit/command`
> — ported from `poe-acp`, which deleted its copy in the same change. The
> lesson is recorded in the design doc: "promote when a second consumer
> exists" obliges you to go and *look* at the sibling repos rather than
> reason about them from memory. The entry below was written on the
> assumption that no second consumer existed; one had for months.

> **Done, v0.22.0 — and NOT into acp-kit.** `internal/selfupdate` is gone;
> `zulip-acp update` is now `github.com/kfet/distkit`, a standalone
> stdlib-only module, wired up by `internal/updater` (four strings: repo,
> binary, asset stem, restart hint). The entry that stood here proposed
> `acp-kit/selfupdate`; that was the wrong home, and the decision was
> reversed rather than merely deferred. acp-kit is ACP-coupled — it carries
> the ACP client, session state and prompt machinery — so `fir`, `harb` and
> `mintick` could never
> import it, and they have the same problem. A self-update module that only
> the relays can use would have left the family with two shared
> implementations instead of one. distkit depends on nothing but the
> standard library, and it also owns the generated `install.sh` (see
> `install.sh.json` and `make check-installsh`), which acp-kit had no
> business owning either. The GitHub-API-with-token path this repo
> contributed — the part poe-acp's copy lacked — is distkit's default and
> only path. Remaining work is in the sibling repos, not here: `poe-acp`
> still has its own `internal/selfupdate` to delete, and `slack-acp` still
> has no self-update at all.

- **`sysprompt.NotesIndex` → `acp-kit/sysprompt`.** It has no Zulip
  coupling: an fs.FS and a path in, a prompt block out. `poe-acp` and
  `slack-acp` agents have the same pull-only notes gap. Move it when a second
  relay adopts a notes store.
- **`internal/imagefit` → `acp-kit` (a second consumer already exists).**
  The pixel ceiling is a MODEL-provider fact, not a Zulip one: Anthropic
  rejects a whole many-image request over 2000px a side, and `poe-acp`'s
  `internal/router` inlines images through the same shape of code with the
  same byte-only cap, so it has the identical latent bug. The package is
  written with zero chat-protocol imports for exactly this reason — it is
  `([]byte, mime, maxEdge) → ([]byte, mime)` and nothing else. Promotion is
  held only by the release cycle, not by design doubt: promote it next to
  `acp-kit/attachments`, delete this package, and fix poe-acp with the
  bump. Until then the two must not be allowed to drift — if the default,
  the JPEG quality or the EXIF handling changes here, it changes there.

- **`internal/rollover` → `acp-kit/chunker`.** The splitter is written with
  zero Zulip imports precisely so it can move. It is not promoted in v1: a
  new, unproven design earns its API in one consumer first. Promote once a
  second surface with a hard message ceiling needs it (Matrix, Discord,
  SMS-style gateways) — at which point the `Poster` interface and the
  seal/continuation markers become the negotiated API, not an accident of
  Zulip's 10k limit.

- **`internal/reload` is transport-generic — but promoting it would be
  premature, and possibly wrong.** Nothing in it imports Zulip: it is a
  cursor struct, an env round-trip, a bounded `WaitIdle`, and a
  `syscall.Exec` that resolves its own binary through the `"(deleted)"`
  trap. `slack-acp` could use it almost verbatim. What would have to change
  first is the shape of the thing being carried: `Cursor` is
  `(queue_id, last_event_id)` because that is what Zulip's `/register`
  hands back, and Slack's Socket Mode has no cursor at all — it has a
  WebSocket that simply reconnects, so a promoted package would carry an
  opaque `map[string]string` (or a `Resumer` interface) instead, and each
  relay would own the encode/decode. Worth doing at the second consumer,
  not before. **`poe-acp` is explicitly NOT that consumer**: it is an HTTP
  server whose scarce resource is a bound listen socket, so it needs a
  master/worker supervisor and drain-then-exec cannot replace it. See
  `docs/graceful-reload.md` for why the two relays diverge here.

- **The reverse promotion — `poe-acp/internal/supervisor` → `acp-kit`, to give
  this relay a zero-latency upgrade — is blocked on conversation concurrency,
  not on the supervisor.** `reload` drains before it execs, so a reload issued
  while some *other* topic is mid-turn stops polling until that turn ends
  (bounded by `-reload-drain-deadline`, default 30m). A master/worker swap
  would remove that wait entirely: W2 takes the cursor and polls immediately
  while W1 finishes its tails. Two things stand in the way, and the second is
  the real one.

  First, the supervisor is less generic than its package doc claims. It says it
  is "transport-generic and knows only about a `net.Listener`", but
  `Config.Addr` is required, `supervisorListen` calls `net.Listen("tcp", addr)`
  unconditionally, and the inherited listener fd **is** the worker discriminant
  (`POE_ACP_WORKER_FD` present ⇒ I am a worker). A relay with no listener at all
  needs that contract re-cut — in a package currently running poe-acp in
  production.

  Second, and decisively: **two workers cannot share a conversation.** This
  relay guarantees that a follow-up supersedes whatever is still running in the
  same topic (`cancelInflight`, `internal/handler/handler.go`). Under a swap W1
  must stop polling — one queue, one poller — so every new message *including a
  follow-up in a topic W1 is still draining* lands on W2, which can neither see
  nor cancel W1's in-flight turn. Two agent processes would then own one conv
  directory and stream edits into one Zulip topic. poe-acp is immune because its
  unit of work is an HTTP stream that its client redrives; a chat topic is
  stateful, shared, and visibly wrong when two workers write it. Closing that
  gap needs cross-process cancellation plus per-conversation locking, which is
  the expensive part — the fork/signal choreography is the part that already
  exists.

  Do not promote on symmetry with poe-acp. The trigger is a *measured* drain
  tail that hurts; until then the cheap mitigation is a shorter
  `-reload-drain-deadline`, and the common case — the agent reloading the relay
  that hosts it — drains in seconds because the only in-flight turn is the one
  that just finished replying.

- **The `sink` + streaming layers are being written for the third time.**
  `poe-acp`, `slack-acp` and now `zulip-acp` each carry a near-identical
  `streamingSink` (render an `acp.SessionNotification` into surface text,
  suppress thoughts on `hide_thinking`, cache `statusline` `_meta`, append a
  status footer once at the end of the answer). Three copies is the signal:
  this belongs in acp-kit as a renderer with a per-surface markup strategy.
  Recorded, not done — the v1 design is explicit that the third copy is
  the *evidence*, and the extraction is its own change with its own tests.

## Deferred features

- **`~/.zuliprc` support.** Zulip's own tooling reads an ini file with
  `email` / `key` / `site`. We accept config JSON + env only. Cheap to add.
- **Startup model probe.** `slack-acp` probes the agent at boot purely so the
  provider emoji can render on turn one. Cosmetic; we resolve the emoji
  lazily from `agent.Models()` instead and skip ~150 lines of
  retry/backoff code that would need 100% coverage.
- **Attachment *inbound* handling.** The relay uploads agent-produced files
  and interpolates the `/user_uploads/...` URL. Fetching user-attached files
  back down and handing them to the agent as `acp-kit/attachments` blocks is
  a natural next step.
- **`installsvc` / `init` wizard subcommands.** `slack-acp` has both. They
  are accretions, not core; a systemd unit is documented in the README.
- **Self-drive escape hatch.** `slack-acp`'s sentinel-gated hatch that lets
  the bot act on its own messages. Deliberately absent: it reopens the
  bot-message boundary, and there is no demand for it here yet.
- **Mid-line split fidelity for inline code spans.** The splitter tracks
  fenced-block state but not single-backtick spans. A mid-line split (only
  possible when one line exceeds the whole budget) can break a span. Cosmetic
  and rare; documented rather than fixed.

## Recorded from the v1 design, not built

- **Relay-initiated session naming.** The v1 design prescribes `<slug> · <4-char-id>`
  for topics the *relay* creates. v1 has no code path that starts a topic — the
  human always names it — so the rule has nothing to apply to. It is recorded
  here so that whenever a relay-initiated path appears (a scheduled digest, an
  agent proactively opening a session) it uses that convention rather than
  inventing another.

## Known limits, accepted

- **Messages posted while the event queue is dead are never seen.** Between a
  queue expiring (`BAD_EVENT_QUEUE_ID`, server restart, idle GC) and the
  re-register, anything posted is missed: the new queue starts at its own
  `last_event_id` and the relay never learns those messages existed. This is
  exactly the cursor discipline the v1 design prescribes, and persisting the old
  cursor would not help — the queue backing it is gone. A future backfill has an
  anchor if it wants one: `/register` returns `max_message_id`, so a relay could
  diff it against the last id it processed and replay the gap through
  `/messages`. Not done: it needs a dedup rule and a bound on how much history
  to replay, and neither is obvious. **A planned upgrade no longer hits this**:
  `systemctl --user reload` hands the LIVE queue to the successor image rather
  than letting it die (`internal/reload`, `docs/graceful-reload.md`). What is
  left here is the unplanned case — a server restart or an idle GC — which no
  amount of cursor handoff can cover, because the queue itself is gone.

- **A service STOP still cuts an in-flight turn; only a reload preserves one.**
  The ACP agent is spawned with `exec.CommandContext(ctx, …)` (acp-kit
  `client.Start`), so a cancelled signal context kills it immediately and
  `-drain-deadline` can only cover flushing output the agent had already
  produced. The reload path sidesteps this by never cancelling `ctx` — it stops
  *intake* through a separate channel — which is exactly why a reply survives a
  reload and not a restart (`docs/graceful-reload.md`). Making a stop drain for
  real would mean giving the agent a context that outlives the signal and
  closing it explicitly in teardown; that trades a guaranteed kill for a
  best-effort one, and every `log.Fatalf` path would then be able to orphan a
  live agent process. Not done deliberately: the answer to "I want my turn to
  survive" is `reload`, which is now the documented default verb.

- **Bot senders are snapshotted at startup.** `GET /users` is read once to
  learn which realm users are bots, so a bot created while the relay is running
  is not recognised until it restarts. The bots that actually post unprompted —
  Zulip's cross-realm system bots — are caught by their sender realm instead,
  so the practical gap is narrow.
- **Zulip can refuse a legal-length message.** ~1000 consecutive emoji trips
  the server-side renderer with HTTP 400 "Unable to render message" even though
  the body is far under 10000 code points (9000 CJK characters render fine).
  The relay does not try to be clever about it: it uploads the whole answer as
  `answer.md` and posts a link, so no output is lost. Pinned by
  `test/live_test.go:TestRenderCanFailBelowTheLengthLimit`.

## Remote agent hosts

- **The per-conversation cwd and staged attachments are created on THIS host,
  not the agent's.** Same bug `poe-acp` fixed in v0.68.1: with an agent spawned
  over ssh (`--agent-cmd "ssh -T box fir --mode acp"`) the relay sends a `cwd`
  on `session/new` that exists only on its own disk, and the agent — which
  takes `cwd` as-is, with no stat and no mkdir — silently falls back to `$HOME`.
  Every conversation then shares one directory, staged input attachments are
  absent, and files the agent writes for upload cannot be read back. Nothing
  errors anywhere. The primitive is already shared: `acp-kit/remotefs`
  (`Mkdir` / `Push` / `Fetch`, ssh+tar, BatchMode, bounded, `Local` = no-op).
  Adopt the same operator key, `agent_ssh_host`, provision before session
  ACQUISITION (load and resume carry the cwd too, not just new), and fail
  session creation loudly rather than falling through to a wrong cwd.

## Operational

- > **Resolved.** `kfet/zulip-acp` is now **public**, so the first option below
  > was taken and `brew install kfet/ai/zulip-acp` works. Re-verified on
  > 2026-09-03: an unauthenticated fetch of
  > `…/download/v0.12.1/zulip-acp-darwin-arm64` returns **HTTP 200**, and the
  > tap formula on `kfet/homebrew-ai` is at `0.12.1` with sha256s for all five
  > targets. The entry is kept for the reasoning, not as an open question.

  **~~`brew install kfet/ai/zulip-acp` will 404 while this repo is private.~~** The
  tap push now works (v0.1.1's formula is live on `kfet/homebrew-ai`, which is
  public, with sha256s matching the published assets), but the `url` lines it
  contains point at release assets in `kfet/zulip-acp`, and **release-asset
  downloads from a private repo require authentication**. Verified: an
  unauthenticated fetch of
  `…/zulip-acp/releases/download/v0.1.1/zulip-acp-darwin-arm64` returns **HTTP
  404**, where the equivalent `poe-acp` URL (public repo) returns 200.

  So the formula is correct and the plumbing is proven, but it is not yet
  installable. Two ways out, both the operator's call:
  - **Make `kfet/zulip-acp` public**, like `poe-acp` and `slack-acp` already
    are. Nothing further changes; the formula starts working immediately.
  - **Keep it private** and have installers export a `HOMEBREW_GITHUB_API_TOKEN`
    with read access. That works but is not "brew install and go", and the
    formula sitting in a public tap advertises a download nobody else can
    fetch.

  Not decided here: repository visibility is not a change to make on someone's
  behalf.

- > **Done.** Both migrated on 2026-08-31. Verified against the *remotes* on
  > 2026-09-03: `poe-acp` and `slack-acp` both carry
  > `brews[].repository.git.private_key` reading `HOMEBREW_TAP_SSH_KEY`, no
  > repo still holds a `HOMEBREW_TAP_TOKEN` secret, and `kfet/homebrew-ai` has
  > five separate write deploy keys — `zulip-acp`, `poe-acp`, `slack-acp`,
  > `fir`, `airan` — so the own-key-per-repo rule held.
  >
  > **Check the remote, not a local clone.** This entry was first re-read from
  > a stale `~/src/slack-acp` (HEAD at v0.4.1, repo shipping v0.4.3) and
  > wrongly reported as still open.

  **~~`poe-acp` and `slack-acp` should migrate to this repo's deploy-key scheme
  for their Homebrew tap push.~~** Both authenticated to `kfet/homebrew-ai`
  with a `HOMEBREW_TAP_TOKEN` personal access token. That is worse on three
  counts, and the third one is a scheduled outage:
  - **Unreadable.** A GitHub secret is write-only, so nobody can inspect what
    those PATs actually are without rotating them.
  - **Unknown scope.** A classic PAT with `repo` is account-wide: it can write
    every repository the account can, not just the tap. A deploy key cannot
    leave the one repo it is attached to.
  - **They expire.** Fine-grained PATs are capped at a one-year lifetime, and
    a classic PAT may have been created with any expiry at all. When it lapses
    the release job fails at the formula step — or, worse, silently stops
    updating the tap — long after anyone remembers why.

  `zulip-acp` uses a write **deploy key** on `kfet/homebrew-ai` instead
  (`.goreleaser.yaml` `brews[].repository.git`, secret `HOMEBREW_TAP_SSH_KEY`):
  repo-scoped, non-expiring, and revocable on its own without touching anything
  else. The migration is a three-line diff per repo plus one secret, and each
  needs its **own** key — sharing one across repos would re-create the
  blast-radius problem the change exists to remove. Not done here: this task is
  scoped to `zulip-acp`, and those repos are not to be touched from it.

- **The panel's zform may now be dead weight.** With the models moved to the
  poll, the zform carries exactly three buttons — `!new`, `!stop`, `!status` —
  and each already has a reaction chip that renders on EVERY client including
  the web. Dropping it would delete the widget-refused fallback, the
  `postPanel` retry, and the whole "a widget message cannot be edited"
  constraint *for the panel*: a plain-markdown panel can be PATCHed, so it
  could go back to being self-updating in place. What it does NOT buy is the
  end of the re-post dance, which the POLL still forces — a poll is sealed
  whatever the panel does. Worth measuring whether anyone clicks the three
  buttons on web before deleting a working surface.

- **Mobile push notifications are OFF.** Self-hosted Zulip cannot push to iOS
  without registering with Zulip's Mobile Push Notification Service, which
  sees notification metadata (sender/channel/topic/volume). That is an
  undecided privacy trade-off for the operator; the relay takes no position
  and the server is not registered.

- **A poll-driven `!opts` menu — BUILT.** This was filed as the runner-up to
  the reaction chips. It is now the shipped design (`internal/handler/poll.go`,
  `internal/zulipproto/poll.go`) and the digit chips are gone, because the
  measurement that decided the original comparison turned out to be wrong in
  both directions:

  - The chips did not actually work on iOS. With all nine reactions present on
    the panel — confirmed held by the server via the API — the client drew the
    row starting at `:three:`, leaving the current model and the one below it
    untappable. Cause unknown; not a count limit, not a seeding failure.
  - The poll DOES render and IS votable on iOS, proven end to end.
  - The key shape this entry gave as an objection was measured against a
    synthetic `POST /api/v1/submessage`, which accepts an arbitrary key string
    and echoed the guess back. A real client's vote is always
    `"canned,<option-index>"` for an option the poll shipped with.

  The three objections that were real are answered rather than dismissed: the
  index→command table is RECORDED IN THE JOURNAL beside the poll's message id
  (`journal.Conv.PollReplies`) so no `GET /messages/{id}` is ever spent, no
  re-probe can make an option drift, and a graceful reload cannot silently
  re-order it; the accumulating scoreboard is disposed of by the re-post-and-retire
  dance the panel already did; and a vote is not a third encoding of the
  command list — it dispatches the same `!model <id>` string a chip, a button
  and a typed command do.

- **A schedule does not follow its topic when the topic is renamed or moved.**
  `schedule.Item.Conv` is the conversation token, and the token is the
  (channel, topic) key. After `rename_topic`, a human rename or `!archive`, the
  next fire parses the OLD key, `Journal.Lookup` misses, and `FireSchedule`
  returns `ErrGone`: the schedule is dropped (its :alarm_clock: reaction goes
  with it). Fix needs a re-key action in `acp-kit/schedule` (for example
  `Store.Rekey(old, new string)`), called from the journal's `Rename`/`Move`
  paths in the handler. Found while adding the schedule indicators.

## Promote `!think` and the ops commands to acp-kit

`!think` (`internal/handler/settings.go`) and `!fir` / `!skills` / `!run`
(`internal/handler/ops.go`) hold nothing Zulip-specific except the reply
path. They live here first so the design can settle on one relay. Move the
settings table and the runner/discovery to `acp-kit/command` so `poe-acp`
offers the same surface.

## acp-kit: note config options from the set_config_option response

`client.AgentProc.SetConfigOption` drops the response. fir returns the full
option set there, including a CLAMPED thinking level when the model does not
support the one asked for. Until acp-kit records it (`noteConfig`), `!status`
shows the old level until the agent sends a `config_option_update`, and
`!think` shows the level asked for, not the clamped one.

## Loopback turn lookup with per-user sessions

`inflightOf(conv.ID)` returns the first running turn of ANY of the
conversation's session keys. With per-user sessions, `RenameTopic` can
therefore tag another user's concurrent turn in the same topic.
(`topic_state` arms no per-turn state, so it is not affected.) Fix: resolve the entry from the
caller's own session key. This touches every loopback tool that arms
per-turn state, so do it as one change.

## `!mcp login` and `!status` with per-user sessions

Known issue. With `session_scope: "thread_user"` (`PerUserSessions`), the
session key is `conv.ID-u<user>`, not `conv.ID`. The lookups use
`Live(conv.ID)` — acp-kit's `convo` controller, in `ACPSessionID` for
`!mcp login` and in `addSession` for `!status` — so they find no live
session. The result: `!mcp login` asks the user to send a message
first even when a session is live, and `!status` shows no session. Fix:
resolve the live session from the sender's own session key. The fix belongs
in acp-kit, so `poe-acp` gets it too. The loopback lookup above has the same
cause but lives in this repo; fix each on its own.

## Handler tests: `deliverDM` waits on a wall-clock deadline

`deliverDM` (internal/handler/dm_test.go) gives `WaitIdle` a fixed 10 s
deadline. On 2026-12-08, with the build host at load 15, `make all` failed once on
`TestWidgetRefusalIsToldFromAnUnreachableServer` ("turn did not finish:
context deadline exceeded", 35 s wall time). 300+ later runs, also under CPU
hogs, passed. This breaks the repo rule against wall-clock waits in tests.
Fix: wait on a turn-done signal from the harness, with no deadline (the
`go test -timeout` catches a real hang).
