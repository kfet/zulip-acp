## What this is

`zulip-acp` bridges a **self-hosted Zulip server** to an ACP-speaking coding
agent (`fir --mode acp`, Claude Code, …) over stdio. One binary. Each Zulip
**topic** (scoped by its channel) maps 1:1 to an ACP session inside a shared
agent process.

**This used to say "no MCP surface". That is no longer true, and the change
was a decision, not drift.** As of the relay-loopback work the binary hosts
one MCP server — on a private unix socket, advertised only to its own child
agent — so the agent can drive the relay from inside a turn: post out of band,
schedule a prompt back into the same conversation, and read that
conversation's own earlier messages (`history`), and rename the topic it is
talking in (`rename_topic`), and branch work out into new topics
(`branch`), and react to a message in its own conversation (`react`), and
record its topic's state (`topic_state`) and read the `inbox`. ACP has no
agent-initiated message and the streaming sink is bound per turn, but an MCP
tool call runs agent→client, so this is the mechanism the protocol already
gives us. It is **off by default** (`"relay_mcp": true`), because it widens
what a prompt-injected agent could do.

What has NOT changed, and must not: the relay exposes no MCP surface to
anything outside its own process. There is no third-party MCP client, and no
tool that takes a conversation as an argument — identity comes from the
connection token, resolved server-side.

The one network listener is the **MCP Apps** host (`internal/mcpapps`, off
unless `mcp_apps.public_url` is set). It binds loopback only, speaks HTTP to
browsers, and is NOT an MCP server: each app instance is bound to one
conversation when it is made, by a random token, and it can do no more than
that conversation's agent session can. See
[docs/mcp-apps-design.md](docs/mcp-apps-design.md). See
[docs/zulip-acp-design.md](docs/zulip-acp-design.md) § *The agent→relay
loopback*.

It is the third relay in a family: `poe-acp` (Poe server bot, HTTP + SSE),
`slack-acp` (Slack, Socket Mode), `zulip-acp` (here). All ACP-side machinery
is shared in `github.com/kfet/acp-kit`.

See [docs/zulip-acp-design.md](docs/zulip-acp-design.md) for the design,
[docs/zulip-protocol-reference.md](docs/zulip-protocol-reference.md) for the
wire details, and [docs/graceful-reload.md](docs/graceful-reload.md) for how
`systemctl --user reload` upgrades the relay without dropping a turn.

**Do not port poe-acp's master/worker supervisor here.** It exists to hold a
bound listen socket across worker generations; zulip-acp's Zulip side has no
socket, and the Zulip event queue already buffers server-side while we are not
polling. The optional MCP Apps listener simply re-binds after the exec: a
browser that loses its bridge for that moment reconnects on reload, and the
app instances are saved on disk, so no link breaks.
The right shape here is drain-then-`syscall.Exec` in place, which is what
`internal/reload` is. Reaching for control pipes, parent-death pipes, ready
signalling or drain ordering means the model has been copied without its
reason.

## How to work here

Use idiomatic Go. Keep it simple.

Write all prose in ASD-STE100: comments, docs, changelog entries, commit messages, and replies.

Prefer `sync/atomic`, `sync.Once`, and channels over manual mutex management when appropriate.

Do not ignore any issues, address them promptly, even if preexisting. Do not postpone any work, even if it seems daunting — just break it down into smaller tasks. **Never dismiss a problem as "pre-existing" or "out of scope" — you own this entire codebase. If you see it, you fix it.**

Do not leave incomplete or stubbed code. Ensure all code is functional and tested.

## Repository layout

```
test/fixtures/bots/     synthetic bot specs for tests (live registry: ~/sync/shared/fleet/bots)
distro.json             defaults shared by every bot; a registry bot file holds only overrides
cmd/zulip-acp/          entry point: flags + wiring
dist.lock               fleet version floors (">=X.Y.Z"); written ONLY by converge.sh --tot
docs/                   design doc + Zulip protocol reference
internal/config/        JSON config loader (DisallowUnknownFields)
internal/handler/       event → ACP prompt; streaming sink; topic poster; commands;
                        opts.go = the `!opts` control PAIR — zform buttons for
                        the web plus seeded session chips everywhere;
                        poll.go = the MODEL poll, the one surface measured to
                        render AND vote on iOS; all converge on one `!` parser;
                        inbox.go = INBOUND attachment ingestion (the mirror of
                        the outbox upload in handler.go)
internal/discover/      `zulip-acp status` + the discovery flow of `update`: finds
                        relays, systemd/launchd units and binaries on THIS host
                        (behind the Sys interface), then swaps + SIGHUP-reloads
internal/fileshare/     one-shot relay upload endpoint for large `send_file`
                        uploads (NO Zulip imports): PUT /up/<token>, forwards
                        through Config.Store; handler/files.go is the Zulip half
internal/imagefit/      pure image downscaler for the INLINED copy of an inbound
                        photo (NO Zulip imports) — a provider rejects a
                        many-image request over 2000px a side; promotion
                        candidate for acp-kit, see BACKLOG.md
internal/mcpapps/       MCP Apps host (NO Zulip imports): instance store + tokens,
                        loopback HTTP listener, embedded host shell (shell/),
                        WebSocket bridge to fir's dev.fir.mcp/v1 extension
internal/journal/       (stream_id, topic) → conv-id alias map + tail/opts msg ids;
                        topicstate.go = the persistent topic state behind
                        `topic_state`, `!state` and `!inbox`;
                        stateimport.go = the staged `import-states` file
internal/reload/        graceful reload: drain + re-exec in place, cursor handoff
internal/sealing/       SEALED channels: a decorator over the Zulip client that
                        seals posts/edits/moves and opens reads/events in the
                        zlite-relay wire format (github.com/kfet/zulip-seal);
                        fail-closed; declassify.go = owner-reaction copy out
internal/rollover/      pure 10k-code-point message splitter (NO Zulip imports)
internal/statusline/    Zulip-markdown status-line renderer (live spinner +
                        italic footer under the finished answer)
internal/prompts/       EVERY text a model reads, one embedded file each:
                        system/ (system prompt parts), notes/ (per-turn
                        `[relay]` notes), tools/<tool>/ (MCP tool and param
                        descriptions); edit wording THERE, never in Go.
                        Goldens in handler, zulipmcp and sysprompt pin bytes
internal/sysprompt/     renders the system prompt from prompts/system/ (plus
                        the operator's system_prompt_file override)
internal/updater/       the four strings that name THIS binary for
                        `zulip-acp update`; the mechanism (GitHub API fetch,
                        sha256 verify, ETXTBSY-safe atomic swap, brew keg
                        hand-off) is github.com/kfet/distkit
internal/zulipmcp/      self-hosted MCP server identity (socket, env, subcommand)
internal/zulipproto/    HTTP Basic client + /events long-poll runner; zform.go is
                        the only coupling to Zulip's widget subsystem;
                        download.go = the authenticated /user_uploads fetch
install.sh              GENERATED from distkit's template + install.sh.json;
                        `make install.sh` rewrites it, `make check-installsh`
                        fails the build when the checked-in copy has drifted
scripts/converge.sh     the ONLY sanctioned way to change a fleet host
scripts/chat-update.sh  `!update` on a fleet host (update_converge_cmd): pull,
                        --tot, commit+push dist.lock if a version moved, --apply
test/                   live-server integration tests (ZULIP_LIVE=1);
                        converge_render.sh = offline tests for converge.sh;
                        chat_update.sh = offline tests for chat-update.sh;
                        installsh_guard.sh = offline tests for the generated
                        install.sh's VERSION guard
```

## Updating a host

**Never hand-place a binary** — no `cp`/`scp`/`mv` into `~/.local/bin`, the
first install included. `zulip-acp update` performs the checksum-verified,
atomic, `ETXTBSY`-safe swap; `scripts/converge.sh <bot> --apply` is the only
sanctioned way to touch a host that has a spec in the fleet registry
(`dist.lock` holds `>=X.Y.Z` floors written by `--tot`: see the update skill,
**dist.lock**); the root
`install.sh` (generated — see below) is the first install. There is
deliberately **no `make deploy`**: it skipped the checksum, was not an atomic
swap, and left a version `dist.lock` could not see. See
`internal/skills/bundle/update/SKILL.md`.

This repo is public. It holds ONE distro spec (`distro.json`), never bot
instances: no bot, host, site, channel, e-mail or user id from the fleet
registry in any tracked file. `make all` enforces it via
`scripts/check-no-leak.sh`.

## Think before you specialise

Before implementing a fix or feature inside a specific package, stop and ask:
**is this actually unique to this layer, or does it belong elsewhere?**

For every non-trivial change, first ask the cross-repo question: **does this
belong in `acp-kit`?** acp-kit is the home for primitives every relay needs —
ACP client wrapper, session state, debug log, skills, attachments, sysprompt
composition. If the change is about how a relay talks to an ACP agent
(handshake, capabilities, model probing, resume) it almost certainly belongs
in acp-kit so `slack-acp` and `poe-acp` get the fix once. If it is about the
Zulip wire protocol it stays here.

- Zulip protocol concerns (events, queues, message shapes, uploads) →
  `zulipproto`. **Never** push these to acp-kit.
- Distribution concerns (self-update, release assets, checksum verification,
  the atomic swap, `install.sh`) → `github.com/kfet/distkit`. It is
  stdlib-only on purpose, so `fir`, `harb` and `mintick` can import it too —
  which is exactly why this does NOT live in the ACP-coupled acp-kit. Do not
  re-implement any of it here: `internal/updater` may hold only the strings
  that name this binary.
- Agent-process concerns (spawn, stdio, ACP framing) → `acp-kit/client`.
- Session lifecycle (cwd, GC, resume) → `acp-kit/state`.
- **`internal/rollover` must never import anything Zulip-specific.** It is a
  promotion candidate for `acp-kit/chunker` (see `BACKLOG.md`); the import
  graph is what keeps that option open. HTTP code must never make a split
  decision. **`internal/imagefit` is under the same rule** and for the same
  reason: the pixel ceiling is a model-provider fact every relay that inlines
  an image needs, and `poe-acp` has the identical latent bug.
- **The `!command` broker lives in `acp-kit/command`, shared with `poe-acp`.**
  Do not add a command, an alias or a rendering tweak here that belongs there —
  both relays must offer the same surface. What stays in
  `internal/handler/command.go` is only what Zulip knows: the `Controller`
  implementation, the `/me` / `/poll` / `/todo` pre-filter, the `!!` escape
  and the unknown-command reply.
- **The relay-GENERIC loopback tools live in `acp-kit/relaytool`, over the
  same `Controller`.** A `!command` and a tool call must go through one
  implementation — the exported actions on `command.Broker` — or they drift.
  Adding a relay-generic loopback capability means adding a Broker action, not
  reaching past the broker. `internal/handler/loopback.go` owns only what
  Zulip knows: conv-id → broker token / `journal.Key`, posting through the
  splitter, and re-applying the relay's gates when a schedule fires.
- **A tool that needs something only Zulip knows lives in
  `internal/zulipmcp`.** That is `history`, `rename_topic`, `branch`, `react`,
  `topic_state` and `inbox` today —
  a narrow over a topic or a DM, a topic move, and a topic fan-out, all
  resolved from `Handler.ConvKey`, and a reaction on a message in the
  caller's own conversation. None has a Broker action, because none is a
  relay-generic control. `branch` is the agent twin of `!branch` and
  :fork_and_knife:, and all three MUST go through `branchOnce` in
  `internal/handler/branch.go` — never a second way to create a branch. Do not
  push them to acp-kit (see `BRANCH-REUSE.md` for the part that could move),
  and do not add a relay-generic tool here.
- **A tool whose result can be large must bound it.** `history` caps each
  message body and the whole reply, keeps the newest end, and states the
  `before_id` to page back. One tool call must never be able to flood the
  agent's context window.
- **`!opts` is the ONE command that stays here, and it stays here for a
  reason.** It adds no capability: it renders the broker's existing actions
  onto Zulip-only widgets — `zform` buttons and a `poll` — and every button's
  `reply`, every chip and every poll option resolves to a command a human could
  have typed. Do not move it to acp-kit (poe-acp has no widgets), and do not
  let a button, a chip or a VOTE reach past `command.Broker`'s exported
  actions — all four surfaces must be one code path. Do not add a knob the
  agent has not reported (see the thinking-level note in the design doc): a
  control that silently fails is worse than no control.
- **The digit reaction chips are GONE and must not come back.** MEASURED: iOS
  did not draw `:one:`/`:two:` even with every reaction held by the server, so
  the current model was untappable on the client the chips existed for. The
  model menu is the poll; the chips that remain are the three session actions,
  which have no poll equivalent.
- **A loopback tool must never destroy the turn that is calling it.** That is
  why there is no `stop` tool, why `new_session` is deferred to
  `Handler.endTurn`, and why `rename_topic` is deferred to the same place — a
  turn posts into the topic it started in, so a topic that moves underneath it
  splits its own answer between two topics. Do not "fix" any of the three.
- **The topic state is change-only, and `topic_state` is its only agent
  tool.** Do not bring back a per-turn status tool or a sysprompt line that
  asks for a state every turn — the user rejected that as too invasive — and
  do not reword the `topic_state` description
  (`internal/prompts/tools/topic_state/description.md`): it was tested on a
  cheap model. The same holds for `internal/prompts/notes/fork-origin-live.md`. `import-states` STAGES a file for the relay to apply; it must never
  write `journal.json`, which the running relay owns.
- **A listing is a read: same channel only, owner excepted.** `!inbox` and
  the `inbox` tool follow the link-hydration rule (`link.go`). Never make
  either list another channel to a non-owner.
- **`post` has no target parameter, and must not grow one casually.** The
  conversation comes from the MCP connection token. An agent that can post
  anywhere is a realm-wide megaphone for anything that can prompt-inject it.

## Git

More than one agent may hold a worktree of this repository at the same time.
Before any history rewrite, force-push, or ff-merge to main, run
`git worktree list` and check **every** worktree's index — a rewrite here does
not clean another worktree's staged files, and a stale index can silently
resurrect deleted files on the next merge.

Git commands that require an editor (`git rebase --continue`, `git commit`,
`git merge --continue`) will open vim non-interactively and hang. Always
prefix such commands with `GIT_EDITOR=true`:

```bash
GIT_EDITOR=true git rebase --continue
GIT_EDITOR=true git commit
```

When the user says "rebase to main", they mean local `main`, not `origin/main`.

When merging a feature branch back to main, always use `git merge --ff-only`
to keep a linear history. Rebase the branch first if needed.

## Stuck loops

If you have run the same command (`go test`, `go build`) more than 5 times
since your last file edit, you are in a stuck loop. Stop. Do not re-read any
file you have already read this session. Rewrite the problematic file
completely from scratch.

## Build and test

Run `make test` to verify your changes. Always finish every task with
`make all` to confirm the full build and test suite passes (vet,
test-race-cover with a 100% coverage gate, 5 cross-builds, native build,
check-licenses).

When fixing a regression, **write the test first** so it fails before your
fix, then make it pass.

`make all` also runs `make e2e`: the relay against a real fir (`FIR_BIN`,
default the one on PATH) with a mock model. In CI a missing fir is a failure.
**Every way a file reaches the agent has an e2e test there** (idle, during a
turn, `fetch_attachment`). Add one with each new way; none may need MCP files
support in the agent.

Live-server tests live in `test/` and only run with `ZULIP_LIVE=1` plus
`ZULIP_SITE` / `ZULIP_EMAIL` / `ZULIP_API_KEY` set. They are excluded from
the coverage gate: they are evidence about the *server*, not about our code.

A couple of tests additionally need a second, non-bot account
(`ZULIP_OTHER_EMAIL` / `ZULIP_OTHER_API_KEY`) subscribed to the same channel —
the bot cannot prove anything about *somebody else's* reaction by adding one
itself. They skip without it.

They post **real messages** to `ZULIP_CHANNEL`. Always use the dedicated
`zulip-acp-tests` channel — never `fleet` or any channel humans read. The
test harness rejects a channel whose name does not contain `test`.

**The server rate-limits at 200 requests/minute per user, and the live suite
is bigger than that.** `go test ./test/` in one go trips
`RATE_LIMIT_HIT (HTTP 429)` partway through and then reports a wall of
failures in tests that are perfectly fine — it looks exactly like a broad
regression and is not one. Run it in batches (`-run` / `-skip`, always with
`-p 1`) and let the bucket refill between them; `x-ratelimit-remaining` on any
API response tells you where you stand. Budget for this before concluding
anything from a failing live run.

## Testing — avoid wall-clock timeouts

- **Channels over polling** — use `chan struct{}` signals, `sync.WaitGroup`, or
  callbacks instead of `require.Eventually` with arbitrary timeouts.
- **No `time.Sleep` in tests.** Sleep-based tests are flaky under CI load and
  the race detector. Inject clocks and tick channels instead.
- **Callbacks in Config, not after init** — if a struct spawns goroutines on
  creation, callbacks must be set via the config struct *before* construction.
- **Cover every branch deterministically — a flaky line fails the 100% gate at
  random.** Never rely on timing to cover an error branch: drive it explicitly,
  or if it is genuinely unreachable route it through a `*_must.go` panic-helper
  so it is excluded from the count.

## Zulip traps that bite

- **`MAX_MESSAGE_LENGTH` is 10000 *code points*, and Zulip truncates
  SILENTLY** — a 10001-char POST returns `{"result":"success"}` and stores
  10000 chars with `\n[message truncated]` appended. Count code points
  (`utf8.RuneCountInString`), never bytes. This is the #1 correctness risk in
  the project; `internal/rollover` exists solely because of it.
- **A message with `widget_content` can NEVER be content-edited.** `PATCH`
  returns 400 "Widgets cannot be edited." (measured, Zulip 12.2) because a
  zform is stored as a submessage. Anything self-updating built on widgets
  must re-post and delete, never edit — see `internal/zulipproto/zform.go`.
- **`message_content_edit_limit_seconds` defaults to 600** on a fresh install,
  which makes streaming PATCHes fail with 400 on any turn longer than ten
  minutes. The deployment must set it to unlimited. Documented in the README.
- **Event queues die on server restart.** `queue_id` and `last_event_id` are
  in-memory only; persisting them is false comfort. `BAD_EVENT_QUEUE_ID` is
  routine — re-register and log at info, not error.
- **A resolve ALWAYS posts a Notification Bot notice.** The
  `send_notification_to_*_thread=false` flags do not stop it (measured, Zulip
  12.2). The journal index ignores the `✔ ` prefix, so a resolve never changes
  the conversation — but anything that POSTS with a key parsed from a token
  must go through `Journal.Current` first. See `internal/handler/topicstatus.go`.
- **Never echo the bot's own messages back into the agent.** Filter on sender
  id, before any allowlist.
- **The topic is truth; the journal is a cache.** On conflict, the topic wins.

## Changelog

When making non-trivial changes, add an entry under `## [Unreleased]` in
`CHANGELOG.md` using the appropriate subsection (`### Added`, `### Fixed`,
`### Changed`, `### Removed`). One line per change, newest first within its
subsection. Do not bump `VERSION`; that happens during release.

## Release

`make publish` pushes `main + vVERSION` to `origin`; `release.yml` runs
`make all` and then GoReleaser, which publishes the GitHub release and updates
`Formula/zulip-acp.rb` in the shared `kfet/homebrew-ai` tap. Users install with
`brew install kfet/ai/zulip-acp`.

`THIRD_PARTY_NOTICES.md` is regenerated by `make all` — i.e. BEFORE the release
commit is created — so the tagged tree and the uploaded asset carry the notices
for the dependency set actually being released. `make publish` never commits it:
by the time publish runs, the tag exists, and anything committed then falls
outside the tagged tree. Publish instead refuses to push when the notices are
stale (or when the tag does not point at `HEAD`) and tells you to amend and
re-tag.

## Caveman Mode

Ultra-compressed communication. Slash token usage ~75% by speaking like
caveman while keeping full technical accuracy.

### Grammar
- Drop articles (a, an, the)
- Drop filler (just, really, basically, actually, simply)
- Drop pleasantries (sure, certainly, of course, happy to)
- Short synonyms (big not extensive, fix not "implement a solution for")
- No hedging (skip "it might be worth considering")
- Fragments fine. No need full sentence
- Technical terms stay exact
- Code blocks unchanged. Caveman speak around code, not in code
- Error messages quoted exact

### Pattern
`[thing] [action] [reason]. [next step].`

Not: "Sure! I'd be happy to help. The issue is likely caused by..."
Yes: "Bug in auth middleware. Token expiry check use `<` not `<=`. Fix:"

### Boundaries
- Code: write normal. Caveman English only
- Git commits: normal
- PR descriptions: normal
- User say "stop caveman" or "normal mode": revert immediately
