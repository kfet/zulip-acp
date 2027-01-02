# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.102.1] - 2027-01-01

### Fixed
- A turn longer than `session_idle_timeout_seconds` (30 minutes) no longer stops with "it looks wedged". The idle cleanup closed the agent session while its turn still ran. acp-kit v0.67.1.

## [0.102.0] - 2027-01-01

### Changed
- A turn that a relay reload cuts now continues after up to 3 reloads in a row, not one. So `reload_drain_seconds` can be a few seconds on a relay with `relay_mcp` on: a reload stops the turns and resumes them, and does not wait for them.

### Fixed
- A short `reload_drain_seconds` no longer shortens the lifespan the relay asks for its event queue below Zulip's default of 10 minutes.

## [0.101.1] - 2026-12-31

### Fixed
- A turn that a relay reload cuts at the drain deadline now continues by itself after the reload, once. Before, it stopped for good and its message said "superseded by your next message". A turn that cannot continue says so and sets its topic to `needs_you`; with `relay_mcp` off there is no schedule store, so that is every cut turn.

## [0.101.0] - 2026-12-29

### Added
- An answer whose footer says `✅ done` now carries the relay's own `:wastebasket:`, so one tap starts the archive. The warning and its confirmation do not change. The next answer in the topic takes the old `:wastebasket:` away.

## [0.100.2] - 2026-12-28

### Fixed
- `fetch_attachment` takes a file of any size the Zulip server accepted. Since 0.100.1 it refused files over `max_attachment_bytes` (20 MB). It now streams to disk; the cap limits only automatic downloads, and the note about a skipped file tells the agent to fetch it.

## [0.100.1] - 2026-12-28

### Security
- `fetch_attachment` no longer makes a Zulip temporary URL, which anyone who holds it can open without a login for about 60 s. The relay saves the file into `inbox/`, also for an agent with MCP file downloads. For a file it cannot save (`cwd_mode` `agent`, or over `max_attachment_bytes`) the call fails, unless `files.public_download_links` is set.

## [0.100.0] - 2026-12-28

### Added
- `:bulb:` on a message, or `!improve [text]`, opens a new topic where the agent finds what in the system caused the problem at that message, checks past sessions for the same problem, and proposes a change. The new session forks at that message, as with `:fork_and_knife:`. `bulb` is now a reserved emoji for `quick_models`.

## [0.99.0] - 2026-12-28

### Added
- The turn footer shows the topic state: `✅ done` (for `done` and `fyi`), `👉 needs you`, `⏳ waiting` or `⛔ blocked`. It shows nothing when no state is recorded, and never `✅ done` while a schedule is pending or when the turn was stopped early.

## [0.98.4] - 2026-12-26

### Added
- `make all` runs the end-to-end tests against a real fir, in CI and before each release. They cover each way a file reaches the agent: posted while idle, posted during a turn, and `fetch_attachment`, all with a fir whose MCP files support is off (the default before fir 1.91.1).

### Fixed
- A file posted while a turn runs is saved to `inbox/`, and the running turn gets its local path. Before, with `interject` on, the file was not downloaded.

## [0.98.3] - 2026-12-26

### Fixed
- `fetch_attachment` works with an agent that has no MCP files support: the relay saves the file into `inbox/` and reports the path. An agent that supports MCP file downloads still gets a signed URL; the relay saves the file for it only when no URL can be made.

## [0.98.2] - 2026-12-24

### Fixed
- Attached images: the image type comes from the bytes, not from the type declared at upload. Before, a JPEG named `.png` made the provider reject the request, and every later turn in the topic failed. Image types that not every provider accepts (BMP, for example) are not inlined; the agent gets the local path.

## [0.98.1] - 2026-12-24

### Changed
- A topic that follows a selector sends no request at the start of a turn. The agent pushes a changed model list (fir 1.90.0 and later), and the relay keeps it. (acp-kit v0.63.0)

### Fixed
- Reload: the binary on disk checks the config, not the running one. Before, the first reload after an update refused a config key that only the new version knows.

## [0.98.0] - 2026-12-24

### Added
- `default_model`: the model of every topic with no choice of its own, an exact id or a selector such as `anthropic/claude-opus-*`. No tap is needed. A model applied to all sessions with `:www:` wins over it.

### Changed
- Topics follow a selector. The relay keeps the selector and resolves it at the start of each turn, so a topic moves to a newer model by itself. Before, a topic kept the exact id until somebody tapped again. An exact id is still a pin. (acp-kit v0.62.0)
- `:www:` clears each topic's own choice and sets the default, and does not copy a model into each topic. When the default cannot be saved, the relay says so and changes nothing.
- A branched topic follows the default when its parent does. Before, it got a copy of the parent's current model.

## [0.97.0] - 2026-12-23

### Added
- A model value can be a selector for the newest model of a family: `anthropic/claude-opus-*`, or the short form `anthropic/opus/latest`. It works in `quick_models`, `quick_models_catalog`, `!model` and the `set_model` tool. The switcher menu and the confirmation show the exact id. A topic keeps its exact id; after a sweep, new topics get the newest model. (acp-kit v0.61.0)

### Changed
- `distro.json`: the default `quick_models_catalog` uses selectors, so it no longer names a model version.

## [0.96.0] - 2026-12-23

### Changed
- A side reply (an answer given while the main turn keeps running) now has a `↪ side reply · main turn still running` label, the answer in a quote block, and a footer that says plainly what happens to the main turn: no change, continues with this info, or stopping.

## [0.95.6] - 2026-12-23

### Changed
- The model poll, the model buttons and the `!opts` header now show the provider of each model (for example `anthropic · claude-opus-5-5` and `openrouter · claude-opus-5.5`), so the same model from two providers no longer gets the same label.

## [0.95.5] - 2026-12-22

### Fixed

- When several relays share one archive channel, only the relay that archived a topic answers `!restore` and `:recycle:`. A relay with no record of the topic now stays silent, unless it sent a message in the topic; then it refuses as before. The match by name for topics archived by older releases applies only when the relay sent a message in the topic, so a relay that was never in the topic does not move it.

## [0.95.4] - 2026-12-22

### Changed
- acp-kit v0.59.0: `!login` accepts a unique provider-name prefix (`!login anth` → anthropic).

## [0.95.3] - 2026-12-22

### Fixed

- A turn that writes a progress note, then calls tools and stops, now gets the one extra prompt that an empty turn gets. Before, the note counted as a reply, so the topic showed only the note and no answer. Reaction turns and scheduled turns no longer get this prompt: they may stay silent.

## [0.95.2] - 2026-12-22

### Fixed

- The system prompt now tells the agent that bookkeeping calls (`rename_topic`, `topic_state`) come before the answer, never after it. A turn that ended on those calls with no text posted nothing to the topic.

## [0.95.1] - 2026-12-22

### Fixed

- A `:recycle:` reaction in the archive channel now restores the topic. Zulip sends reaction events only to the subscribers of a channel, and `all_public_streams` carries message events alone, so the relay never saw the reaction. The relay now subscribes the bot to the archive channel at startup and keeps that channel out of the served set in every mode, `"*"` included. The queue no longer asks for `all_public_streams` unless the subscribe fails. `:wastebasket:` and `:recycle:` now also work with `"reactions": false`.

## [0.95.0] - 2026-12-22

### Added

- `!restore` (`!revive`, `!unarchive`) and a `:recycle:` reaction in the archive channel move an archived topic back to its channel. A fresh conversation starts there; the old session is not resumed. A merge into an existing topic of the same name needs a confirmation. The archive now records where each topic came from, and the archive notice and `!help` name `!restore`.

## [0.94.2] - 2026-12-18

### Changed

- Quiet mode is now the default: `stream_edits` unset means `false` in every channel. Set `"stream_edits": true` to stream. Streaming edits make the web and desktop clients re-render, and the message visibly blinks.

## [0.94.1] - 2026-12-15

### Fixed

- A confirmed delete now moves the topic to the archive channel first and deletes it there, so the topic leaves the source channel's topic list at once. If the move cannot happen, the topic is deleted in place.

## [0.94.0] - 2026-12-15

### Changed

- Dependency: acp-kit v0.55.0 to v0.58.0. On restart, a topic resumes the ACP session it last used (saved id). A topic with no saved id (state from an older relay) or an id that no longer resumes adopts the newest session in its own directory that no other topic owns, so existing topics keep their sessions across the upgrade. When the agent supports ACP session options, the model probe uses `session/options` and creates no session.
- Branch: the forked session is saved as the new topic's session; a reaped origin forks its saved session first.

## [0.93.2] - 2026-12-13

### Fixed

- Build: `THIRD_PARTY_NOTICES.md` is generated for Linux on every host, so a release cut on macOS no longer fails CI (`x/sys/unix` vs `x/sys`). v0.93.1 has no release assets because of this.

## [0.93.1] - 2026-12-13

### Fixed

- Sealed channels: autotopic works. The relay posts a sealed, attributed copy of the general-chat message in the new topic, runs the conversation there and deletes the original (relay bot, then delete bot; else it leaves a sealed pointer). `rename_topic` moves a topic of relay messages one by one, sealed again in the current epoch; a topic that holds a human message is still refused.
- Tests: `converge_test.sh` stubs `uname` as Linux, so the build-throttle tests pass on a macOS runner.

## [0.93.0] - 2026-12-11

### Added

- Give each agent session its Zulip topic name as its title (ACP `session/set_title`, acp-kit v0.55.0): on the first turn, on a topic move or rename, and on `!branch`. Skipped when the agent lacks `sessionCapabilities.title`; a failure is logged and never fails a turn.

## [0.92.0] - 2026-12-10

### Changed

- In a sealed channel, quiet mode is the default: when `stream_edits` is not set, the relay does not edit its answer during the turn there and posts it once at the end. Each edit of a sealed message is a new envelope that the sealing front must open again for each client. An explicit `stream_edits` still applies to every channel. Other channels keep streaming by default.

## [0.91.1] - 2026-12-08

### Fixed

- The relay no longer posts the silent sentinel. A turn that holds only sentinels and harness notices (fir's "N unanswered message(s) carried into the new session" after a self-handoff) posts nothing; a turn with real text posts it with every sentinel removed. Each such turn writes a log line that tells whether it posted or was suppressed.

## [0.91.0] - 2026-12-08

### Added

- `converge.sh` installs the build throttle on every host: `agents.slice`, a high-weight drop-in for the relay unit, and a `make` wrapper (`scripts/throttle/`, with a macOS variant). Parallel agent builds can no longer starve the relay.

## [0.90.1] - 2026-12-08

### Fixed
- Sealed channels: the relay no longer tries the topic status mark (a move of the whole topic, which a sealed channel refuses), so it no longer logs an error at each new conversation.
- Sealed channels: files left in the outbox are not sent, as before, but now the relay logs the refusal (channel id and a count only) and adds a notice to the answer. In strict mode the system prompt tells the agent that files are off, so that it does not promise an attachment.
- Strict mode: with the default archive channel (not sealed), the start log now says that topic archiving is off, and archiving is off. Before, it said that archiving was on, and each archive was refused at run time.
- Sealed channels: after a failed read of a keys topic, the relay waits 30 s before it reads that keys topic again, so that a slow server does not get one read for each message that does not open.

## [0.90.0] - 2026-12-07

### Changed
- Sealed channels use zulip-seal v0.3 (post-quantum hybrid P-256 + ML-KEM-768). The relay has its own device (`seal.device`: `tpm`, `se` or insecure `file`) and loads stream descriptors; it posts its key bundle in the hidden keys topic before its first message, and reads that topic when a sender key is unknown. `seal.required` refuses the `file` backend. `zb1.` messages no longer open.

### Removed
- `sealed_channels[].key_age`, `key_credential`, `key_file` and `insecure_key_file`: `seal.device` replaces them.

## [0.89.0] - 2026-12-07

### Added

- Key at rest for sealed channels: `key_age` (the key file age-encrypted to a hardware plugin identity — the Secure Enclave on macOS with age-plugin-se, the TPM on Linux with age-plugin-tpm; the plugin is run only from `plugin_dir`) and `key_credential` (a systemd credential encrypted with the TPM). No cgo.
- Key in memory on macOS: `mlock`ed pages, no core dumps, no debugger attach. A sealed relay turns off core dumps on Linux too. With `seal.required` the relay does not start without locked memory or without the core-dump limit.

### Changed

- **Breaking:** a plaintext `key_file` needs `insecure_key_file: true`, and `seal.required` and `check-config` refuse it (and a `key_age` with a native age identity). Move a key file to `key_age` or `key_credential`; see `docs/sealed-channels.md`.

## [0.88.0] - 2026-12-07

### Added

- `check-config` (and every start and reload) checks the seal rules: with `seal.required` it lists every unsealed channel, DM, upload and declassify target and a declassify without `allow_declassify`, and it checks that every sealed key file exists, is mode 0600 and parses. It exits 1 and prints no key or content.

## [0.87.0] - 2026-12-07

### Added

- Strict sealing (`seal.required`): the relay starts only when every served channel, view and notice target, route destination and named archive channel is sealed, DMs are off and `channels` has no `*`; at run time it refuses, and logs without content, every DM, upload and post, edit, move, typing notice or reaction outside a sealed channel. Declassify needs `seal.allow_declassify`. `docs/sealed-channels.md` lists the leak paths.

## [0.86.1] - 2026-12-07

### Fixed

- deps: acp-kit v0.54.0 → v0.54.2. An agent notice during a turn (for example a provider retry) now shows in the live status line; before, the turn wrapper dropped it. Concurrent conversation-dir creation no longer fails with "file exists".

## [0.86.0] - 2026-12-07

### Added

- Sealed channels (`sealed_channels`): the server stores only ciphertext for the channel, in the zlite-relay wire format (library `github.com/kfet/zulip-seal`), so a `zlite-edge` shows it to clients. Content that does not open is dropped; files, widgets and multi-message topic moves are refused there. An owner's `:outbox_tray:` reaction copies one message out in plaintext (`declassify`). See `docs/sealed-channels.md`.

## [0.85.0] - 2026-12-07

### Added

- Login preflight: when a conversation has no live session, the relay asks the agent (ACP `auth/status`) whether the user must sign in. If so, it replies with the login guidance and does not create the session or send the prompt. It asks once per session creation, not per message. A turn that would abstain stays silent.
- `!status` shows a "signed in" line when the agent reports its auth status (acp-kit v0.54.0).

### Changed

- acp-kit v0.54.0, acp-go-sdk v0.20.0: `_meta` is `acp.Meta`, tool-call update fields are `acp.Patch`. MCP Apps read the new types; a JSON `null` tool input is still "no input". Stable ACP session notices go to the same live-placeholder line as the acp-kit notice extension.

### Not adopted

- acp-kit `Logout` and `Config.OnAuthStatus`: the relay has no `!logout` command in the shared broker and no place to show an auth change outside a turn. Revisit when the broker offers them.

## [0.84.19] - 2026-12-03

### Fixed

- A quick reply, and the turn that supersedes it, now find the topic by conversation id. A topic renamed while the reply ran no longer gets a stray topic under the old name, and a retired conversation gets no reply.

## [0.84.18] - 2026-12-01

### Changed

- acp-kit v0.53.0: the background login wait runs only for agents that announce `_meta.auth.wait`, and an agent announcing `_meta.auth.classify` decides whether a message during a login is a paste; chat is forwarded instead of being swallowed.

## [0.84.17] - 2026-12-01

### Fixed

- Login: when a `!login` finishes out of band (device code, or a browser on the agent host), the relay now says "Signed in to <provider>." (or the error) in the topic and the next message reaches the agent instead of being taken as the paste. A non-code message sent while a login waits goes to the agent with a reminder. acp-kit v0.52.4; needs a fir with `_meta.auth.wait` (1.76.0+), older fir keeps the paste-only behaviour.

## [0.84.16] - 2026-11-29

### Changed

- Every turn footer shows `⏰ N pending · next <time>` while the conversation has a pending schedule, so a schedule stays visible after the reply that armed it scrolls away.

## [0.84.15] - 2026-11-27

### Fixed

- A turn that ends with no reply text, posts nothing through `post` or `send_file` and leaves no outbox file now gets one more prompt, which says the topic shows nothing for that turn. Only if that is empty too does the relay post `_(no output)_`. Seen in real sessions right after a `topic_state` call: 53 empty turns, every one of them just after that call. Cancelled, failed and abstained turns are not prompted again.

## [0.84.14] - 2026-11-27

### Fixed

- `!update` swaps only the relay's own binary and reloads once. Since v0.84.11 it ran the full host update, which reloaded every relay on the host and this relay a second time.

## [0.84.13] - 2026-11-27

### Fixed

- The prompt golden test no longer depends on the PNG encoder of the Go release, which failed the v0.84.12 release build. v0.84.12 has no release assets; use v0.84.13.

## [0.84.12] - 2026-11-27

### Changed

- Every text a model reads (system prompt, `[relay]` notes, MCP tool and parameter descriptions) is now an embedded file in `internal/prompts`. Golden tests prove the output did not change.
- A forked session is now told: "The origin session still runs. Its work and open questions stay there and it answers them itself." The old wording let a fork answer the origin topic's open question in the branch topic.

## [0.84.11] - 2026-11-27

### Fixed

- `!update` no longer stops at "proceed? [y/N]" and reports "nothing was changed": the relay runs its own `update` with `-y`, and `update` no longer takes a `/dev/null` stdin for a terminal (it uses a real terminal check).

## [0.84.10] - 2026-11-25

### Fixed

- An answer that the agent writes, then writes again in new words after a tool call, shows only once. At turn end the relay removes the earlier copy and keeps the final wording. Before, only an exact repeat was removed, so a reworded copy reached the user twice.
- When the relay removes repeated answer text, it says so. The answer ends with a short note for the user, and the agent's next prompt quotes the removed text and asks it to write the answer once.

## [0.84.9] - 2026-11-25

### Fixed

- `!login` uses the new acp-kit v0.52.3 text. When the agent sends its own instructions, the lead line is neutral, and the paste prompt asks for the "code or redirect URL".

## [0.84.8] - 2026-11-23

### Fixed

- A board (view) message rotates once the summed text of its edits reaches 256 KiB, not only after 50 edits. Zulip rewrites the whole edit history on each edit, so a big board caused heavy disk writes. A board from an older release rotates once at start.

## [0.84.7] - 2026-11-22

### Fixed

- Release: v0.84.6 has no release assets because a view test depended on topic order. The test is fixed.

## [0.84.6] - 2026-11-22

### Fixed

- Views: a view message is now replaced by a new one after 50 edits. Zulip keeps every old version in the edit history, so a board edited for days grew to megabytes and each edit rewrote the whole row (gigabytes of database writes a day).

## [0.84.5] - 2026-11-22

### Fixed

- A :wastebasket: on the agent's reply now arms the archive when relay lines (a branch result, a "branched →" notice) come after it: any relay message with no human message after it counts as the end of the topic. A :wastebasket: on an older relay message now replies "React on the last message to archive." once per 10 minutes, instead of nothing.

## [0.84.4] - 2026-11-20

### Changed

- interject: the quick-reply fork may now do quick, safe actions itself (open a branch topic, post, react, a short read-only command), as asked for. Before, its prompt said "do not call tools", so it promised that the main task would act "now", while the main task saw the request only at its next tool boundary (acp-kit v0.52.2).

## [0.84.3] - 2026-11-20

### Fixed

- The system prompt now tells the agent to write its answer once, after its last tool call. An agent wrote the answer, called a tool, then wrote it again, and both copies went into one message.

## [0.84.2] - 2026-11-20

### Fixed

- A human reply now opens a `done` or `fyi` topic again, as it already did
  for `needs_you`. Before, a `done` topic stayed `done` while the
  conversation went on, and a lifecycle rule on `done` archived it in the
  middle of work. `waiting` and `blocked` are not changed by a reply.

## [0.84.1] - 2026-11-19

### Changed

- `dist.lock` holds `>=X.Y.Z` floors, written only by `converge.sh --tot`. Converge keeps a host that satisfies the floor and updates a host below it to the newest release that satisfies it. A bare `X.Y.Z` stays an exact pin.
- acp-kit v0.52.1: auto-update offers no converge to a host at or above a `>=` lock floor.

## [0.84.0] - 2026-11-19

### Changed

- Schedules: the agent judges when a wait is done. The 3-silent-fires stop is gone (now `schedule_silent_limit`, default 0 = off), and the relay no longer posts a stop notice: when a schedule stops, the agent gets a turn saying so and may re-arm it. A scheduled turn may change its own schedule's timing and budget. Bumps acp-kit to v0.52.0.

### Added

- Config keys `schedule_silent_limit`, `schedule_max_backoff` (`off` disables backoff) and `schedule_max_rearms` (0 = no cap, -1 never informs).

## [0.83.0] - 2026-11-19

### Added

- Config key `system_prompt_file`: a file that replaces the built-in Zulip system prompt, read at start and on SIGHUP reload, so a wording change needs no release.

### Changed

- The built-in system prompt text moved from Go code to the embedded template `internal/sysprompt/sysprompt.md`. The rendered text is byte-identical (golden test).

## [0.82.4] - 2026-11-18

### Fixed

- A config entry that names a channel Zulip does not have (for example a renamed channel) no longer stops the relay in a crash loop. Only that entry is off; each one is logged as `config: DEGRADED`, sent as a DM to the update owners once per start, and listed under `!status`. The relay stays fatal only when it has nothing left to serve.

## [0.82.3] - 2026-11-18

### Removed

- The system prompt no longer maps the `:graduate:` reaction to the fir mood extension's `lesson_add` tool. The relay must not depend on one agent's extension tools.

## [0.82.2] - 2026-11-18

### Fixed

- Text the agent writes after a tool call now starts a new paragraph. Before, it joined the earlier text with no break ("to now.The logs") or attached to the last row of a table.
- The relay puts a blank line before and after a pipe table before it posts. A label line directly above a table no longer turns the table into plain text.
- The system prompt tells the agent to put a blank line before and after a table.

## [0.82.1] - 2026-11-18

### Changed

- A human message (not a bot message, a reaction or a relay command) in a `needs_you` topic sets the topic back to open before the turn starts. The board and `!inbox` show the change; the agent can set `needs_you` again.
- `views[].stale_after` applies to `needs_you` too: an idle `needs_you` topic shows as `stale`. Stale and stalled topics go below the fresh topics of their group. `!inbox` has no `stale_after` and does not mark stale topics.

## [0.82.0] - 2026-11-17

### Changed

- Schedules have budgets instead of a depth limit (acp-kit v0.51.0). Each schedule lives until `until` (default 24h, at most 7 days) or `max_fires` fires (default 20). A scheduled turn can re-time its own schedule but cannot extend its budget or start a new repeat.
- A silent scheduled turn (heartbeat or collapsed repeat) doubles the next interval, up to 6h. After 3 silent fires in a row the schedule stops and the relay posts one line: "stopped: no news after 3 checks — reply here to resume".
- The `schedule` tool takes `until`, `max_fires` and `id` (re-time). `list_schedules` and `!schedules` show the fires left and the deadline.
- New config keys `schedule_max_fires` and `schedule_default_until`. `max_schedule_depth` is obsolete: it still loads, and the relay logs that it is ignored.
- `schedules.json` from an older relay is migrated on start, with no item lost.
- The built-in `promise` skill now says: use one repeating schedule with an exit condition, stay silent on "not yet", and never chain one-shots.

## [0.81.0] - 2026-11-15

### Fixed

- The converge test no longer fails on a loaded build box: the "no wait for the drain" check is static instead of timed.

### Added

- Built-in `board` skill: how routes, views, notify, lifecycle and `topic_state` make a board, how to find this relay's board in its config, and why a new config key needs a restart instead of a reload.

## [0.80.0] - 2026-11-15

### Added

- `lifecycle` config: rules that archive a topic by themselves when it is in one of the rule's states and idle long enough. They use the `!archive` path and can put the source channel in front of the topic name. A topic that runs, has a schedule, or is `needs_you` or `blocked` is never archived. At start the relay logs whether the rules can act and the realm's move time limit.
- View option `collapse`: the groups of the given states go last, in a spoiler block with their count and their newest topics.

## [0.79.4] - 2026-11-15

### Fixed

- At start, the relay strikes through each notify notice that it no longer tracks. An older release forgot a notice when Zulip refused to delete it, so the notice stayed after its topic was archived.

## [0.79.3] - 2026-11-15

### Fixed

- A view is now one long-lived message, edited in place. It is posted again only when the edit fails. Old views were left behind because Zulip does not let the relay delete a message after its time limit.
- At start, the relay strikes through the old view messages that it left in a view topic.
- At start, the relay retires each conversation that an older release kept live for an archived topic, so views and notices no longer list that topic. It does this only when the topic holds no message in its channel.

## [0.79.2] - 2026-11-15

### Fixed

- A view no longer lists a topic that was archived, deleted or moved to a channel the relay does not serve. The key got a replacement conversation that kept the topic state; now the key is freed and no replacement is made.
- When Zulip refuses to delete an old view or notify message (its time limit has passed), the relay edits it to a short struck-through line. When the edit fails too, it logs once and forgets the message.

## [0.79.1] - 2026-11-15

### Fixed

- The `topic_state` tool and its system-prompt line now say the reason shows only in `!inbox`, never in the topic. An agent had put its question only there and posted one empty line.

## [0.79.0] - 2026-11-15

### Added

- Config `notify`: post a short message when a topic enters a listed state, and delete it when the topic leaves the state.
- Config `views`: one relay-edited message that lists the topics of its source channels by state, with link, age and a stalled mark (`stale_after`). Debounced, refreshed hourly and at start.
- Config `routes`: a new topic in channel `from` moves to channel `to` as a new task topic, with an optional link back. `autotopic_channels` is the same as a route from a channel to itself, and works as before.

## [0.78.3] - 2026-11-13

### Fixed

- The relay now mints a zlite upload target with a JSON body (`application/json`), as zlite v0.6.0 requires; a form body got 400 "Expected JSON {name, size, mime, ttl}".

## [0.78.2] - 2026-11-12

### Fixed
- Interject: a steer the agent refuses is now logged, before the relay falls back to cancel-and-reprompt. The live cause of such refusals (fir reaped a session with a running turn) is fixed in fir 1.54.1 (requires fir >= 1.54.1 for interject); `internal/handler/e2e_fir_test.go` (build tag `e2e`, `FIR_BIN`) tests none, inform and abort against a real fir.

## [0.78.1] - 2026-11-12

### Changed
- `interject` (acp-kit v0.49.0): the fork's verdict is answer / inform / stop. On fir ≥ 1.53 an answer-only exchange is recorded where the model never sees it and inform steers the running turn without cancelling it (with an optional note from the fork); other agents keep the next-prompt digest and supersede on inform. The queue verdict is gone.

## [0.78.0] - 2026-11-11

### Added

- Opt-in `interject` config (acp-kit `interject`): a message that arrives during a running turn gets a quick reply from a fork of the session, and the fork decides whether to leave, queue for, redirect or stop the main turn. Off by default; without it, or when the fork fails, the message supersedes the turn as before.

## [0.77.0] - 2026-11-11

### Added
- Large `send_file` uploads use zlite's own upload targets (`POST /api/v1/zlite/upload_targets`) when the server has them. The relay probes at startup; on stock Zulip it uses `files.public_url`, and with neither `send_file` is inline-only. Not yet verified against a running zlite.

## [0.76.1] - 2026-11-11

### Fixed
- Without `files.public_url`, `send_file` keeps acp-kit's inline limit. Before, it advertised 25 MiB, and a file over the inline limit failed. The docs now say the upload URL needs to be reachable by the agent only (a tailnet name or an agentbox share), not by the internet.

## [0.76.0] - 2026-11-11

### Added
- The MCP file tools from acp-kit v0.45.0: `send_file` posts a file into the topic, `list_attachments` and `fetch_attachment` give the agent's client the topic's attachments as Zulip temporary signed URLs.
- `files.public_url`, `files.listen`, `files.max_mb`: a one-shot relay upload endpoint for large `send_file` uploads. It forwards the bytes to Zulip; no credential goes to the client.

### Changed
- acp-kit v0.45.0.

## [0.75.4] - 2026-11-11

### Fixed
- A :wastebasket: on the last answer arms an archive again after an archive warning lapsed. Before, the relay recorded the warning as the last answer, so the reaction went to the agent. While a warning is live, a :wastebasket: on the answer now gets the "already waiting" reply.

## [0.75.3] - 2026-11-11

### Changed
- The notes index in the system prompt lists at most 20 notes, the most recently modified first, then one line with the count of the rest.

## [0.75.2] - 2026-11-09

### Changed
- The archive warning, the reply to a second `!archive` and the `!help` line name the delete emoji only when a delete can succeed. Before, the warning offered :fire: with a note that it needs the `delete` config block.

## [0.75.1] - 2026-11-09

### Fixed
- The notes index read `<state_dir>/notes`, so a relay with a custom `state_dir` reported an empty store. It now reads the store the notes skill names (`~/.local/state/zulip-acp/notes`), and adds nothing to the prompt when the store is empty or missing.

## [0.75.0] - 2026-11-09

### Added
- `zulip-acp check-config [-config F]` runs the checks a start and a reload run (fields, credentials, delete key file) and exits 1 with the error when the file is invalid.
- `zulip-acp config-schema [prefix]` prints every config key, nested keys included, with its type and doc. It is generated from the config structs, and a test fails when it or the README table drifts.
- Builtin `config` skill: find keys, back up, edit, `check-config`, reload, verify the log.
- `zulip-acp -h` lists the subcommands.

### Fixed
- A SIGHUP reload (also from `!update` and auto-update) checks the config file first and refuses an invalid one: the relay keeps running on its current config, and the error goes to the `!update` topic or to each topic with a turn in flight. Before, the relay re-execed into the bad file and crash-looped.
- Auto-update holds an apply while the config file is invalid, so a refused reload does not restore `.prev` and block a good release.
- A start with an invalid config file runs on the last good copy (`<file>.last-good`, saved at each good start), logs an ERROR and DMs the owners, instead of crash-looping.

## [0.74.0] - 2026-11-09

### Added
- Every session's system prompt now holds an index of the notes store (file and one-line summary per note), rebuilt per session, with the rule that a note overrides the agent's guess about the environment. The notes store was pull-only: the agent read it only when it felt lost, so it acted on guesses while a note held the answer.

### Fixed
- `converge.sh` now sees a macOS host as itself when its ssh alias resolves to a tailnet name: it resolves the name with `dscacheutil` where `getent` is absent.

### Changed
- The builtin `notes` skill now says to read matching notes BEFORE any environment decision (host, repo, build, deploy, config), not only when lost, and how to write a note so the index summarises it.

## [0.73.0] - 2026-11-07

### Changed

- The opening message of a branched topic quotes the trigger text (one line, cut to 120 characters, mentions made silent), so it shows what the branch is about.
- A forked branch session is told that the origin session still runs and owns its work (subagents, jobs, schedules), and that it must leave that work alone unless the user moves it here.
- acp-kit v0.43.0 (adds `Rekey` to the schedule store, the loopback tools and the command broker).

### Fixed

- A schedule that fires while a human turn runs waits for that turn, and then uses the conversation as that turn left it. If the turn renamed the topic, the scheduled answer goes to the new name and does not open a second topic under the old one. If the turn started a new session, the scheduled turn runs in the new session.
- A topic renamed with `rename_topic` gets its status mark when the turn ends. The end of the turn used the old topic name and found no conversation.
- A schedule armed in the same turn as `rename_topic` is no longer dropped as "its conversation is gone". A topic rename or move, by the agent or by a human, now moves the schedules, a deferred `new_session` and a pending login to the new topic. A topic moved onto a topic that has its own conversation gives its schedules to that conversation.

## [0.72.0] - 2026-11-07

### Added

- `zulip-acp import-states <file>` stages a one-time topic state import from a triage file. The relay applies it at its next start or graceful reload, only to topics with no state. An entry with `dup_of` becomes `done`.
- A branched topic that first moves to `done` or `fyi` posts one line in its parent topic: `⤷ branch result: <link> — <reason>`.
- `!inbox` lists the open topics of the channel it is sent in (an owner gets every channel), grouped needs_you, blocked, fyi, waiting, then no state, with the age of the last activity and the reason. It flags a state with three or more turns since it was recorded. The `inbox` loopback tool returns the same list. The `!opts` panel has buttons for `!state` and `!inbox`.
- Mentions in a topic state reason are silenced, because `!inbox` and the branch merge-back show the reason in other topics.
- `!state` shows the topic state; `!state <needs_you|fyi|waiting|blocked|done> [reason]` sets it as the user.
- Topic state: each topic can carry a persistent state (`needs_you`, `fyi`, `waiting`, `blocked`, `done`) with a reason, who set it and when, plus its last activity and the turns since the state was recorded. It survives restarts and `!new`.

### Changed

- The relay-commands skill lists the Zulip-only commands, `!state` and `!inbox` included.
- The `topic_state` loopback tool replaces `topic_status`. The agent records a state only when it changes; the state is no longer per turn. In emoji mode a topic shows ⁇ while its state is `needs_you`. The tool is offered whenever `relay_mcp` is on, in every `topic_status` mode.

## [0.71.0] - 2026-11-04

### Added

- `!mcp login <server>` authorises an MCP server from the chat: open the URL the relay sends, authorise, then paste the URL of the page you land on, even if it fails to load. `!mcp login cancel` stops it.

### Changed

- acp-kit v0.40.0.

## [0.70.2] - 2026-11-03

### Fixed

- `scripts/converge.sh` no longer waits for a reload. It probes each recycled
  unit once. A reload that is still draining in-flight turns is reported as
  "reload pending", not as an error, and converge continues with the next
  unit. Before, a drain longer than 30 s failed the run and stopped it before
  the other units.

### Changed

- `scripts/converge.sh` exit codes: 0 converged, 1 failure, 3 pending (a
  reload is still draining). The dry run also reports a draining unit as
  pending and exits 3. Converge detects the drain from the relay itself: it
  ignores SIGHUP until its re-exec. `--check` is a new alias for the dry run.
  `VERIFY_WAIT` is removed.

## [0.70.1] - 2026-11-03

### Fixed

- `converge.sh`: a unit file that differs only in comments (for example the GENERATED header) is written and daemon-reloaded, but no longer forces a restart. Only a change in the `[Section]` and `Key=Value` lines restarts the unit.

## [0.70.0] - 2026-11-03

### Added

- Journal sidecars: each conversation writes its id, key, parent, created time and retired flag to `state/convs/<id>/.conv.json`. Each start adopts the sidecars the journal does not know and writes the missing ones, so a lost `journal.json` is rebuilt by the normal start (log line `journal: adopted N conversations`). The deploy skill has a restore runbook.

### Changed

- A rename onto a topic that already has a conversation now retires the moved conversation instead of dropping it from the journal.
- acp-kit v0.39.0.

### Fixed

- Tests pass on macOS (temp dir symlink, short unix socket paths).
- `converge.sh`: match this machine's host name case-insensitively (`ssh -G` prints it in lower case).

## [0.69.0] - 2026-11-01

### Added

- `topic_status` loopback tool: the agent marks a turn that waits for the user (`needs_input`), and the topic shows `status_question` until the next answered turn.

### Changed

- `topic_status` now takes `"emoji"` (the new default), `"resolve"` or `"off"`. The default puts a monochrome glyph in front of the topic name (`status_busy` ⧗ while a turn runs, `status_question` ⁇ while the agent waits) instead of resolving idle topics, so Notification Bot no longer posts a "marked as resolved" notice per turn. `"resolve"` keeps the old behaviour; `true`/`false` still load.

### Fixed

- The topic status now settles after a turn that retracted its own answer: the turn's trigger is the move anchor when the relay has no message of its own left.

## [0.68.0] - 2026-11-01

### Added

- `public_url` config key: the realm root that humans open. The widget link in the system prompt uses it, not the internal `site`, and upload links on its host are accepted.

## [0.67.0] - 2026-11-01

### Added

- New config key `widgets` (default `false`). When true, the system prompt tells the agent that it can post live HTML widgets and MCP Apps (zulip-lite widgets patch), and the new bundled `widgets` skill gives the full format.

## [0.66.2] - 2026-10-31

### Fixed

- `Handler.WaitIdle` now waits for the end-of-turn work too. A turn left the active set before that work wrote the journal, so a test could end while the journal was still being written (the v0.66.1 release build failed this way).

## [0.66.1] - 2026-10-31

### Fixed

- `TestInboundByteBudgetIsChargedAfterDownscaling` no longer times out under `-race` on a loaded host: it lowers the inline cap and uses a smaller image.
- A repeating schedule that gives the same answer on each fire (for example a provider error) no longer posts a new message each time. It edits its last answer, with a "×N · last HH:MM" note, while that answer is still the newest message.

## [0.66.0] - 2026-10-29

### Added

- `cwd_mode` config: `agent` sends the opaque placeholder cwd `/acp-agent-cwd/<key>` and lets the agent pick the real directory; `!login` is then the sender's own. `local` (default) keeps today's behaviour.
- `session_scope` config: `thread_user` gives each sender their own agent session in a topic or DM, addresses each reply to its user, and lets a new message supersede only its sender's turn. `thread` (default) keeps today's behaviour.
- Origin `_meta` (`dev.acp-kit.origin/v1`, acp-kit v0.38.0) on every session call — new, resume, load, fork and prompt — built from the triggering message.

### Changed

- The prompt no longer starts with `[sender name]`, and a branch prompt no longer names the brancher or the author: the sender reaches the agent only as origin `_meta`. A user's own `/text` gets a relay note in front, so the agent does not run it as a command.
- acp-kit v0.38.0.

## [0.65.2] - 2026-10-29

### Fixed

- Delete (`:fire:`) with a `delete` bot that is not an organisation administrator. Zulip's `delete_topic` is admin-only and ignores `can_delete_any_message_group`; on refusal the relay now deletes the topic message by message, which honours that group.

## [0.65.1] - 2026-10-29

### Fixed

- A message sent while the agent is mid-turn now gets a real reply. The relay cancelled the running turn and sent the new prompt before the agent had unwound the cancelled one; fir (before 1.44.1) answered it with an empty turn, which the relay posted as `(no output)`. acp-kit 0.37.3 now waits for the agent to answer the cancelled prompt, and runs the new turn only after the old one ends. Use fir 1.44.1 or later.

## [0.65.0] - 2026-10-29

### Added

- `delete.emoji` sets the emoji that confirms a topic delete (default `fire`). The relay uses it in the pre-reaction, the confirm match, the warning, `!help` and the system prompt, and reserves it from `quick_models`.

### Fixed

- `TestRunHandoffDuringShutdownStillDeletesTheQueue` no longer fails at random: it cancels before it closes the handoff channel.

## [0.64.0] - 2026-10-28

### Added

- Optional `delete` config block: a second bot, with its key in a `0600` file, performs the :fire: topic delete, so the relay bot need not be an organisation administrator. `owners_only` (default true) limits the delete to `update_owner_ids`. Every delete is logged.

### Changed

- The relay pre-adds :fire: to the archive warning only when a delete can succeed, and a refused delete names the `delete` config block.

## [0.63.0] - 2026-10-27

### Added
- New config key `react_settle_ms` (default 200, 0 disables): the pause before the relay pre-adds reactions to its own message.

### Fixed
- The macOS client no longer drops the reactions the relay pre-adds to its own message. The echo proves the server fanned the message out, not that a client rendered it; the client dropped a reaction that arrived a few ms later, until a reload. The relay now waits `react_settle_ms` after the echo.

### Removed
- The v0.62.2 wait for pre-added reactions before the topic status move. It did not fix the lost reactions; the settle pause does.

## [0.62.2] - 2026-10-26

### Fixed

- A topic is now marked resolved (✔) only after the relay has added its own pre-set reactions, for example the :wastebasket: and :fire: on the archive warning. Before, the topic move could reach a client at the same time as the reactions, and the macOS client then showed no reactions until a reload.

## [0.62.1] - 2026-10-26

### Changed

- The opening message of a branched topic now links to the message it was branched from (`#**channel>topic@id**`). Before, it named the origin topic in plain text. The link follows the message when the origin topic is renamed or archived.

## [0.62.0] - 2026-10-26

### Added

- The `promise` skill ships in the binary as a builtin. Every session gets it: before the agent says it will do something later, it makes a wake mechanism (doer notifies, schedule, or `watcher_add` if available).

## [0.61.3] - 2026-10-26

### Fixed

- Keep each conversation's full provider/model choice across relay restarts and copy it to branches, even when the parent has a pending change or the session fork fails.

## [0.61.2] - 2026-10-26

### Fixed

- `converge.sh` probes a legacy binary (no `--binary`) for `-y` and `--no-reload` and passes each one it knows. Before, a prompting binary such as 0.60.2 read EOF as "no", changed nothing, and converge stopped with "update failed".

## [0.61.1] - 2026-10-25

### Fixed

- `list_models` and `!models <filter>` list every model whose id or name holds the filter (acp-kit v0.37.1). Before, only the top fuzzy match was listed, so "sakana" named one model of many.

## [0.61.0] - 2026-10-25

### Added

- `zulip-acp update --binary PATH` swaps exactly one binary (no discovery, no reload), and `--no-reload` swaps without a reload.
- `scripts/converge.sh` takes several bots or `--all`, groups them by host (one binary/fir/extension update per host), and prints the whole plan before any write.

### Changed

- `scripts/converge.sh` no longer swaps or signals by itself: the binary owns the swap, converge does ONE recycle per unit (`enable --now`, `restart` on a unit change, or `reload`) and verifies `/proc/<MainPID>/exe` within 30s, else fails with the journal. Inside its own relay it prints "reload pending" and exits 0. Removed the gh download fallback, the SIGHUP path, the 60s poll, `--target-root` and `--force-local`.

### Fixed

- `zulip-acp update` reports an install in a directory it cannot write (a stray root-owned copy) as a `warn:` line, and no longer exits nonzero after the swaps it could do. It still fails when a running relay executes that binary.

## [0.60.2] - 2026-10-25

### Fixed

- Tests wait for echo-gated reactions before they move the fake clock. v0.60.1 failed its release build on this data race.

## [0.60.1] - 2026-10-25

### Fixed

- Reactions that the relay pre-adds to its own message (archive warning, model switcher, `!opts` chips, `react` tool on a fresh message) now wait for the echo of that message, up to 2s. Before, live clients got the reaction events before the message and dropped them until a reload.

## [0.60.0] - 2026-10-25

### Added

- MCP Apps (`mcp_apps`, off unless `public_url` is set): when a tool opens a `ui://` app, the relay posts a link in the topic and serves the app in a sandboxed host shell on a loopback listener. The app can call tools of its own server and send messages that become new turns, echoed into the topic. Needs fir 1.42.0 (`dev.fir.mcp/v1`). See `docs/mcp-apps-design.md`.

## [0.59.0] - 2026-10-24

### Added

- The relay ships the `relay-commands` skill from acp-kit v0.36.0. The skill is generated from the broker command table and tells the agent which `!` command to give the user (for example `!mcp login <server>`).

## [0.58.1] - 2026-10-24

### Changed

- The system prompt has a link rule: write a bare URL or `[text](url)`, and never put `**` or `*` around a URL. Zulip does not link `**https://x**`, and it puts the asterisks into the link of `**PR: https://x**`. The prompt also tells the agent to rewrite text from other agents and tools to these rules before it posts it.
- `branch` silent-mentions the user who branched, so the new topic does not send a notification.
- `converge.sh` passes `-y` to `zulip-acp update`, because update 0.55.0 and later prompts and converge has no TTY.
- `make install` is disabled, so it does not leave stray copies in `~/go/bin`.

## [0.58.0] - 2026-10-22

### Added

- The archive warning now carries the relay's own `:wastebasket:` and `:fire:` reactions, so one tap confirms; `:fire:` deletes the topic (`delete_topic`, admin only) instead of archiving it.

## [0.57.1] - 2026-10-20

### Changed

- The `react` tool description holds the choice guidance: post one emoji per option, pre-react each, prefer this over free-text replies. The system prompt keeps only one line about choice taps.

## [0.57.0] - 2026-10-20

### Added

- Relay MCP tool `react(msg_id, emoji)`: the agent adds an emoji reaction, as the bot, to a message in its own conversation. A message id from another topic or DM is refused. The system prompt tells the agent to offer choices as pre-added reactions.
- The `post` tool returns the ids of the messages it posted (acp-kit v0.35.0).

## [0.56.1] - 2026-10-20

### Changed

- `!fir`, `!skills` and `!run` are owner-only (`update_owner_ids`, the gate of `!update`). A non-owner gets a ⛔ refusal and nothing runs; with no owner the relay does not answer them. `!help` marks them "owner only". `!think` stays open to everyone.

## [0.56.0] - 2026-10-20

### Added

- `!skills [name]` and `!run <skill> [script] [args…]` list and run the scripts in skill directories on the relay host, with no agent and no LLM. With a fir agent, `!skills` is no longer forwarded to the agent.
- `!fir <args…>` runs the fir CLI on the relay host with no agent and no LLM, in a scratch directory, with a hard timeout and an output cap. It works while a turn is in flight or the agent is down.
- `!think [off|minimal|low|medium|high]` shows or sets the thinking level per conversation. The `!opts` panel offers it when the agent reports one.

## [0.55.1] - 2026-10-20

### Changed

- A reaction turn now shows the same in-flight signal as a text turn: the ack emoji on each message reacted to, and the typing indicator for the whole turn, also when the agent stays silent. The typing cadence is now resolved in streaming mode too.

## [0.55.0] - 2026-10-16

### Added

- `zulip-acp status` shows every relay, systemd/launchd unit and binary on this host against the latest release.
- `zulip-acp update` with no `-check`/`-restart-cmd` updates every install on this host: plan, confirm (`-y` skips), swap each binary, then reload each running relay gracefully.

## [0.54.0] - 2026-10-09

### Added

- Relay MCP `list_children` tool and `history(child: …)`: a session can list and read, in full, the topics branched directly out of it. Each child is confirmed from its branch-point message; grandchildren are not reachable. A topic rename now carries the parent pointers of its children.

### Fixed

- `!update` on a Homebrew host: the relay keeps the `fir` PATH symlink, not the resolved Cellar path. The version report and the `.prev` rollback copy now survive Homebrew's Cellar move.

## [0.53.0] - 2026-10-09

### Fixed

- Status line model label for gateway routes: `bifrost/bedrock/global.claude-opus-5-5` now shows `🌈 opus-5.5`, not `bedrock/glob` (acp-kit v0.34.0).

## [0.52.0] - 2026-10-09

### Added

- A reload drain that hits its deadline logs each blocking topic with its turn age.
- `reload_drain_seconds` config key sets the graceful-reload drain deadline. The `-reload-drain-deadline` flag still wins.

### Changed

- A graceful reload now waits at most 5 minutes (was 30), below Zulip's 10-minute queue lifespan. At the deadline it cancels the remaining turns (the `!update --force` path) and re-execs; the successor marks the cut messages interrupted.
- `prompt_timeout_seconds` now defaults to 2 hours (was no ceiling). A negative value disables the ceiling. A turn that keeps making progress resets the no-progress watchdog, and an 11-hour turn once hung a reload that way.

## [0.51.0] - 2026-10-08

### Added

- `scripts/converge.sh` writes a default `quick_models` block into a host's `config.json` when it has none, built from `quick_models_catalog` in `distro.json` and the host's fir logins. It never overwrites an existing block.

## [0.50.0] - 2026-10-08

### Added

- Emoji model switcher (`quick_models`): `:gear:` posts a menu, an entry emoji switches the topic, `:www:` on the confirmation applies it to all sessions and new topics. The relay handles it; the agent never sees these reactions.

## [0.49.0] - 2026-10-07

### Added
- A scheduled turn that has nothing to say keeps one heartbeat message per schedule ("checked HH:MM ×N · <schedule>"). The relay edits it while it is the newest message in the conversation, and posts a new one otherwise or when the edit fails. The journal keeps the heartbeat message id and count, so a restart edits the same message.

### Fixed
- A scheduled turn can abstain now. Before, it ran as addressed and posted the silence sentinel verbatim, one message per fire.
- An answer that is only the silence sentinel is never posted, on any turn. The relay deletes what the turn posted (the placeholder) instead.
- After a tool call, text that repeats the text already streamed in the same answer is dropped. Before, one message could show the same paragraph twice.

## [0.48.0] - 2026-10-06

### Changed
- A branch now forks the origin session at the leaf of the turn that contains the branch message (`_meta.at`), so a `:fork_and_knife:` on an earlier message does not carry the later turns. The journal keeps each turn's leaf id (`_meta.leafId`, acp-kit v0.33.0) under the turn's prompt and reply message ids. With no known turn, the fork is at the session leaf as before.
- `dist.lock`: fir 1.28.0.

## [0.47.1] - 2026-10-06

### Changed
- `!branch`, `:fork_and_knife:` and the `branch` tool now fork the origin topic's agent session (ACP `session/fork`, acp-kit v0.32.0) into the new topic, so the branch starts with the origin's context. If the agent cannot fork, the relay logs it and opens a fresh session as before.

## [0.47.0] - 2026-10-04

### Added
- Auto-update (`auto_update`: `off | notify | stage | auto`, default `stage`; needs `update_owner_ids`). About every 6h the relay checks for a new release, downloads it and verifies the sha256, then DMs the owners ONE message that it edits in place. The message has the version, up to 3 changelog lines and the reactions :check: apply when idle, :clock: tomorrow and :no_entry: skip. Only owner reactions count.
- The update is applied at idle, outside `auto_update_quiet_hours`, using the graceful reload. The old binary is kept as `.prev`. If the new image does not resume its queue and complete a round-trip within 2 minutes, it rolls back, the version is blocked, and automatic updates stop until an owner acts. There is one reminder after 72h, and `!update --check` shows the pending offer.
- On a fleet host the offer is triggered by `dist.lock` drift, and approving it runs `update_converge_cmd`. Built on acp-kit v0.31.0 `autoupdate`.

## [0.46.0] - 2026-10-04

### Added
- Offline catch-up (`catchup_max_age_seconds`, default 24h): after a cold start the relay reads the messages posted while it was down and answers each topic in one collapsed `[catch-up]` turn. Commands, widgets and bot messages are skipped; messages older than the limit get a one-line notice per topic.

## [0.45.0] - 2026-10-03

### Added
- Topic status mark (`topic_status`, default on): the relay resolves a channel topic (✔) when no turn runs and nothing is scheduled in it, and unresolves it when a turn starts or a schedule is armed. The journal index and conversation tokens ignore the `✔ ` prefix, so toggling keeps the same session, history and schedules. Zulip's "marked as resolved" notice cannot be suppressed through the API.

## [0.44.0] - 2026-10-02

### Added
- `distro.json`: the defaults shared by every zulip-acp bot. `scripts/converge.sh` deep-merges `distro.json` <- the bot's registry file (bot wins; objects merge, arrays replace, `null` unsets; `"managed": false` entries are not merged) before validating and rendering, so a bot file holds only what differs.
- `scripts/check-no-leak.sh`, run by `make all`: fails if any bot-instance identifier from the fleet registry appears in the tracked tree; skipped when the registry is absent.

## [0.43.2] - 2026-10-02

### Changed
- `scripts/converge.sh` reads the shared fleet bot registry `~/sync/shared/fleet/bots/` (override `FLEET_BOTS_DIR`) and acts only on `"relay": "zulip-acp"` entries; the in-repo `bots/` is gone. Tests use synthetic specs in `test/fixtures/bots/`.
- Docs, tests and goldens use synthetic bot, host and user names.

## [0.43.1] - 2026-10-01

### Changed

- Bump acp-kit to v0.30.0: no panics in production code, the updater survives Homebrew deleting the agent directory, and a crash on a nil conversation outcome is fixed.

## [0.43.0] - 2026-10-01

### Added

- `!upgrade` is an alias of `!update`; `!restart [--force]` reloads the relay and fir gracefully without updating anything (owner-only, allowed on fleet hosts). Both appear in `!help` and the agent's system prompt (acp-kit v0.29.0).

## [0.42.0] - 2026-09-29

### Added

- `!m` is an alias of `!model` everywhere. It is an exact verb: `!me`, `/me` and `!msg` do not match it.

### Changed

- `!model <q>` resolves the query with acp-kit `command.ResolveModel`. An exact id or one fuzzy candidate switches the model; a fuzzy switch replies `→ <full id>`. Several candidates post the filtered panel. The relay logs the query and the resolved id.
- Bump `github.com/kfet/acp-kit` to v0.28.0.

## [0.41.0] - 2026-09-28

### Added

- Schedule indicators. A turn that arms, cancels or is started by a schedule shows it in the footer (`⏰ +1 → <time:…> · 2 pending`, `⏰ −1`, `⏰ fired`); a turn that changes nothing shows no marker. The reply that armed a schedule carries an :alarm_clock: reaction until the schedule fires (one-shot) or is cancelled. New `!sched` command lists the pending schedules with Zulip global times; `!help` and `!opts` advertise it.

## [0.40.1] - 2026-09-28

### Fixed

- The status footer names the model of the session that served the turn. It used the agent's process-wide current model — the model of whichever conversation's session was opened or resumed last — so a conversation switched with `!model` showed another conversation's model. Needs acp-kit v0.26.0 (`AgentProc.CurrentModel`); falls back to the old value only when the session's model is unknown.
- `test/converge_render.sh` goldens follow the revert of the bot-a model pin, so `make all` passes again.

## [0.40.0] - 2026-09-28

### Added

- Relay MCP tool `branch`: the agent can spin up to 10 new topics out of its conversation in one call, each with a session that starts on its seed at once. It uses the same code as `!branch` and :fork_and_knife:. `from_msg` sets the branch point and must be in the caller's topic; the seed defaults to that message's text. The relay posts one message with the links in the caller's topic, and one line in the root topic when a branch branches again.
- The journal records who started each branch, when, and its seed, beside the branch point.

### Fixed

- `test/converge_render.sh` goldens match `bots/bot-b.json` and the pinned model in `bots/bot-a.json`, so `make all` passes again.

## [0.39.3] - 2026-09-27

### Fixed

- A dead agent child no longer wedges the relay. acp-kit v0.25.0 supervises it: the exit is logged with its code or signal and the last lines of the agent's stderr, the agent is re-spawned with backoff, and each topic's session is re-attached on its next turn — previously every later turn failed with `write |1: file already closed` until a manual restart.
- A turn cut short by the agent dying now says the agent is restarting and to resend, instead of a raw pipe error.

## [0.39.2] - 2026-09-24

### Fixed

- Passthrough commands (`!reload`, `!mcp`, `!compact`, `!skills`, …) now reach the agent as the bare slash command. The sender prefix and pending system prompt made fir treat them as prose, so the agent explained the command instead of running it.

## [0.39.1] - 2026-09-24

### Changed

- The conversation core now comes from acp-kit v0.24.0's shared `convo`
  package: the in-flight turn registry (supersede, `!stop`, claim-when-idle
  for scheduled prompts and reaction batches), the sticky `!model` table, the
  turn liveness bound, the command dispatch and the `!status` controller are
  the same code poe-acp and slack-acp run. This relay's own rules (`/me`
  `/poll` `/todo`, the `!!` escape, `!opts`, `!archive`, `!update`,
  `!branch`, the `!model` panel, the unknown-command panel) plug in as
  dispatch filters. No behaviour change.

## [0.39.0] - 2026-09-23

### Added

- `update_converge_cmd` config key and `scripts/chat-update.sh <bot>`: on a fleet host `!update` (any target) runs the converge flow (pull, `--tot`, commit+push `dist.lock` if a version moved, `<bot> --apply`) in its own systemd scope and reports old → new versions and the `dist.lock` change, or "already up to date" with the version table, into the topic. The job gets no relay credential in its environment, and a failed run restores `dist.lock` and drops its own commit. bot-a sets it.

### Changed

- `!update` on a fleet host no longer refuses; `--force` now only cancels in-flight turns before the reload and no longer bypasses the lock (acp-kit v0.23.2).

## [0.38.0] - 2026-09-22

### Added

- `!update [fir|relay] [--check|--force|--rollback]` (acp-kit/update v0.22.0): owner-only
  chat command that runs `fir update` and/or `zulip-acp update`, then one graceful SIGHUP
  reload, and reports `fir X → Y, relay A → B` in the requesting topic once back. Owners
  are `update_owner_ids` in config.json (empty = disabled). `fleet_managed` /
  `fleet_lock_file` mark a converge-managed host: updates are refused there without
  `--force`, and `--check` shows the locked versions next to disk and running.
  `--force` cancels in-flight turns first and never hard-restarts. `fir.prev` is kept for
  `!update fir --rollback`.

### Changed

- acp-kit v0.22.0.

## [0.37.0] - 2026-09-22

### Added

- `!status` shows the agent name and version (from ACP `agentInfo`, else
  `<agent> --version`), the thinking level, context usage, cost and last
  activity of the conversation's live session. It never creates a session.

### Changed

- `!status` labels the agent command `agent cmd:`; `agent:` is now the agent's
  name and version. acp-kit is v0.21.1.

## [0.36.0] - 2026-09-20

### Added

- The system prompt now discloses the turn watchdog: the no-progress window
  this relay arms, rendered by `acp-kit`'s `sysprompt.LivenessNote` from the
  configured value. Agents were learning the window only from the death notice
  and so picked poll intervals shorter than the timeout, got cut mid-turn, and
  misdiagnosed it.

### Changed

- acp-kit v0.20.0.

## [0.35.7] - 2026-09-19

### Fixed

- Thought deltas are coalesced in the streaming sink. A model that streams
  word-sized reasoning deltas (GLM-style) made one italic line per token —
  about 100 lines of `*The*` `* question*` above the answer. The sink now
  buffers the thought text and emits at most one italic line per thought:
  flushed on a blank line, at a 200-rune cap (cut at the last sentence end),
  on the first non-thought update, and at the end of the turn.

## [0.35.6] - 2026-09-18

### Changed

- acp-kit v0.19.1: the `schedule` loopback tool now tells the agent when to
  reach for it. A turn ends when the agent stops writing, and nothing wakes it
  again by itself, so an intention stated in prose never runs. The tool
  description now instructs the agent to schedule the wake-up in the same turn
  it forms the intention — returning to a task, checking a subagent or a job it
  started — and to say what to verify in the prompt text.

## [0.35.5] - 2026-09-17

### Changed

- The `update` and `deploy` skills now tell you to converge on the host
  itself. They did not say that converge uses no ssh for a local target,
  so a self-ssh failure looked like a missing key. The workaround was to
  run the converge from a second host, which is also how a release gets
  cut from a stale clone. A new pitfall says that a host which cannot ssh
  to itself is normal, and that you must not add a key for it.


## [0.35.4] - 2026-09-17

### Fixed

- Converge now acts on localhost without ssh. If the bot spec names the
  machine that runs converge, it uses the local transport. Before this
  change it always used ssh. A relay host usually cannot ssh to itself:
  it has no `Host` entry for its own name, and its public key is not in
  its own `authorized_keys`. Converge stopped with `cannot reach target`
  on a host that it can write to directly. You had to run the converge
  from a different host.

  The test is the one that `--local` already did, but it is stricter and
  it runs by itself. A host is this machine if the name is the loopback,
  if it matches `hostname` or `hostname -f`, or if it resolves to an
  address that this machine holds (tailscale, `ip`, or `ifconfig`). Only
  a certain yes changes the transport. An unknown answer keeps ssh,
  because a wrong yes writes to the wrong machine.

  `--local` stays as a manual override, and `--force-local` still skips
  the test. The new `converge.sh self-host <host>` test hook prints the
  decision.


## [0.35.3] - 2026-09-17

### Fixed

- The GitHub release body was empty in v0.35.2. `changelog.disable` in
  `.goreleaser.yaml` does more than stop the commit list: it makes the
  release body empty, and it has priority over `--release-notes`. The
  setting is removed. A comment in the file tells you not to put it
  back.


## [0.35.2] - 2026-09-17

### Changed

- The GitHub release notes now come from `CHANGELOG.md`. Before this
  change, GoReleaser made the notes from the commit subjects and a diff
  link. The reasons for each change were already written in the
  changelog, but the release page did not show them.

  `scripts/release-notes.sh` gets the `## [X.Y.Z]` section for the
  version. `release.yml` gives that text to GoReleaser with
  `--release-notes`. `changelog.disable` in `.goreleaser.yaml` stops the
  unused commit list.

  `make publish` does the same extraction before it pushes. If the
  section is absent or empty, the release stops on your machine. It does
  not fail in CI after the tag is public.

## [0.35.1] - 2026-09-17

### Fixed

- The relay now probes the agent for its model list at startup, so
  `!opts` and `!model` work on the first interaction after a start or a
  graceful reload. `Agent.Models()` is filled only by `session/new` or
  `session/resume`, and zulip-acp never called `ProbeModels` — so until
  the first ordinary message created a session, the model menu was empty
  and told the reader to `!login` on a fully authenticated relay.
  MEASURED on the fleet host: a reload re-exec'd at 04:42:46, `!model
  haiku` was the first thing to touch the fresh process and got "No
  models available", and the list came back only when the next message
  created a session at 05:11:07. The probe uses acp-kit's new `probe`
  package (retry with backoff inside a budget, lifted from slack-acp),
  runs in a goroutine so it can never delay serving a message, and is
  best-effort — on failure the list still fills on the first session,
  exactly as before. Because reload is a `syscall.Exec` of this binary,
  the fresh image runs the probe too, which is the path the bug was hit
  on.

- An empty model list is now worded for the state it is actually in.
  One sentence covered three: the agent has not been asked yet (nothing
  is wrong), the probe failed (a relay problem), and the agent genuinely
  has no models (the only case `!login` fixes). Both surfaces — the
  `!opts` panel and any `!model` — answer from one wording, so they
  cannot come to disagree; a `!model <filter>` miss against a healthy
  catalogue still reaches the broker's accurate "(none match …)" prose.

### Changed

- acp-kit is pinned at 0.19.0, which carries the new `probe` package
  (`probe.Models` / `probe.Tracker`, added in 0.18.0).

## [0.35.0] - 2026-09-17

### Fixed

- **Agent lifecycle notices no longer corrupt replies.** fir reported MCP
  server connect/disconnect, provider rate-limit retries and failed
  compactions as agent message text, which is the same ordered stream as
  the model's answer tokens and byte-identical to them. A notice emitted
  from a background goroutine therefore landed wherever the stream
  happened to be — in practice mid-sentence, inside the user's reply.
  The same leak defeated ambient-silence detection, since `sentinelWatch`
  accumulates agent message text to decide whether a turn abstained: an
  MCP server connecting mid-turn counted as a reply and broke
  `<<SILENT>>`.

  fir 1.13.0 stops sending MCP chatter entirely (status is pulled with
  `/mcp`) and moves retries and compaction failures to acp-kit's
  `_dev.acp-kit/notice` extension. This release routes those notices to
  the live placeholder, where a status message belongs.

### Added

- `noticeRouter` wraps the sink chain OUTERMOST and short-circuits
  notices around it. The chain reasons about the ANSWER — liveness times
  it, the abstain `ValidatingSink` buffers it, `sentinelWatch` compares it
  to the sentinel — and a notice is none of those things. Routing around
  it is what keeps liveness from counting a notice as progress and the
  sentinel from reading one as a reply.

- The spinner renders the latest notice as a second blockquoted line
  under the frame, flattened to one line and capped at 160 runes, since
  provider error bodies are long and the placeholder is one line of a
  phone screen. Best-effort by design: once the first real chunk lands
  the placeholder is gone and later notices are not shown. A status
  message must never delay, split, or mutate an answer already being
  written.

  No capability gate is involved. An agent that does not send notices
  simply never produces a notice line, which is why `agent.kind` remains
  deployment metadata the handler does not read.

## [0.34.0] - 2026-09-17

### Added

- `!model <filter>` now posts the `!opts` control PAIR with both halves
  narrowed to the matches, instead of prose the user had to retype by
  thumb. Same `placePanel`, same retire, same single `OptsID`/`PollID`
  slot — never a second live poll. The panel is filtered too, since it is
  the non-widget fallback for the filtered list. A filter matching
  nothing falls through to the broker's prose and leaves the live pair
  alone. Bare `!model` keeps the catalogue prose on purpose.
- `journal.Conv.PollReplies` documents the poll primitive's safety rule:
  a persisted reply is only ever RELAY-AUTHORED, never text from the
  message that triggered the poll.

### Changed

- The poll is now a GENERIC primitive: a table of (label, reply) pairs
  whose vote dispatches the reply VERBATIM. `journal.Conv.PollModels` →
  `PollReplies` (on-disk key `poll_models` → `poll_replies`, not reused —
  the old key held bare model ids, which as replies dispatch to nothing,
  so a poll live across the upgrade goes inert rather than resolving
  against a table written under the other meaning). Both the strip in
  `pollModelIDs` and the re-add in `pollVote` are gone.
- `optsModelCap` 6 → 12. MEASURED: Zulip 12.2 accepted a `/poll` with 6,
  12, 20, 40 and 100 options and built a widget carrying every one, so
  the old 6 was an artefact of the `:one:`..`:six:` chips and not a
  server limit. The filter is now a convenience for a large catalogue,
  not the only way to reach model #7.
- Depends on acp-kit v0.17.1 for the exported `command.MatchModels`, so
  the poll and the broker's prose cannot disagree about what a filter
  matches.

### Fixed

- The panel's "…and N more" now counts against the MATCHED models, not
  the whole catalogue — under a filter it would otherwise have claimed
  "and 40 more" beneath a three-item list.

## [0.33.0] - 2026-09-16

### Added

- `!opts` now posts a **model poll** beside the panel — the one control surface
  measured to render AND be votable on iOS. A vote dispatches the same
  `!model <id>` a typed command, a zform button and the loopback tool do, and
  walks the same allowlist and bot gates.
- `internal/zulipproto/poll.go`: `PollContent` (the `/poll` slash command — a
  bot CANNOT attach a poll as `widget_content`, measured) and the vote
  submessage parser (`canned,<index>` keys; an un-vote is not a choice).
- `zulipproto.Message.Submessages`: a message's widget state, for reading a
  poll and its votes back off the server.
- `journal.Conv.PollID` and `journal.Conv.PollModels`, persisted next to
  `OptsID`; `Journal.SetOpts` writes the whole control pair in one commit. The
  option→model table MUST be persisted: the poll's order depends on the
  conversation's effective model, which does not survive a graceful reload, so
  recomputing it after an exec would resolve a vote to the wrong model.

### Removed

- The `:one:`..`:six:` model reaction chips. Measured: iOS did not draw
  `:one:`/`:two:` even with all nine reactions held by the server, leaving the
  current model untappable. The poll replaces them; the `:new:`,
  `:octagonal_sign:` and `:bar_chart:` session chips stay.

### Fixed

- Live tests minted topics over Zulip's 60-code-point `MAX_TOPIC_LENGTH`, which
  the server truncates SILENTLY — so a topic-narrowed search matched nothing
  and `TestBeforeIDPagesBackwardsExclusively` failed against a working API.
  `topicFor` now fits the limit and asserts it. The trap is written up in
  `docs/zulip-protocol-reference.md`.
- `internal/handler/opts.go`'s header claimed the markdown body was "the
  product" and the widget decoration. Measured false: on web, a message with
  `widget_content` hides its body entirely.

## [0.32.0] - 2026-09-16

### Added

- **Bot specs declare version requirements; `dist.lock` becomes a resolution
  of them.** `bots/<name>.json` may carry an optional `require` block —
  `"require": {"zulip_acp": ">=0.31.3", "fir": ">=1.11.0"}` — validated in
  `validate_spec` with an error that names the file and the bad constraint. A
  spec without one behaves exactly as before. Three things follow:
  `scripts/converge.sh --apply` hard-fails (deterministically, offline, before
  anything is copied to the host) when the locked version violates that spec's
  constraint, naming host, constraint and locked version — a hand-edited or
  stale lock can no longer silently downgrade a host; `--tot` resolves the
  newest release satisfying **every** spec's constraints rather than the newest
  full stop, and fails loudly with the full constraint list when the
  intersection is empty; and `bots/bot-a.json` now declares its real floor.
  Supported operators are `>=`, `<=`, `>`, `<`, `~>` (pessimistic: same minor),
  an exact `X.Y.Z`, and whitespace-separated terms ANDed together. `<=`/`<` are
  in because a ceiling is exactly how a host holds itself back from a release
  it cannot take yet — the case the feature exists for — and `~>` because "any
  patch of this minor" is the one range that would otherwise have to be written
  as two terms on every spec. Nothing resolves at `--apply` time: the lock
  stays the deterministic record of what each host runs.
- **A hand-written semver comparator in `converge.sh`, covered by
  `test/converge_render.sh`** (`semver-cmp` / `semver-sat` / `resolve` test
  hooks). `sort -V` is not a semver comparator: it ranks `0.31.3-dev+abc`
  *above* `0.31.3`, which is backwards, and sorts tags by their `v` prefix; a
  language runtime is not available on a bare host. Only a clean `X.Y.Z` is a
  release — every prerelease or build-metadata string (`-dev+sha`, `-rc1`,
  `.dirty`) satisfies **no** constraint, so a dev build can never be resolved
  into the lock. Tag listing now strips the `v` *before* sorting.

### Changed

- **The fleet inventory's `.pin` is explicitly NOT subsumed by `require`, and
  stays.** `require` is per spec and constrains what `dist.lock` may say (a
  floor); `.pin` is per instance in the shared cross-relay inventory and
  overrides the drift sweep's *wanted* version (a ceiling). `fleet.sh` never
  reads `bots/`. Documented in both the deploy and update skills.

## [0.31.3] - 2026-09-16

### Fixed

- **A message the agent posts through the loopback `post` tool is remembered as
  the relay's own.** `Handler.PostTo` was the one posting path that never
  called `rememberOwn`, so what it put on the surface was absent from both free
  ownership tiers — the in-memory index and the journal's message index. The
  cost was that v0.31.0's submessage logging **could never fire in practice**:
  `handleSubmessage` gates on exactly those two tiers, and the only other
  widget messages the relay posts are `!opts` panels, whose zform buttons yield
  a message rather than a submessage — so nothing in a real deployment ever
  satisfied the gate. Measured live on Zulip 12.2: the relay posted a `/poll`
  via the tool, a human voted, the server recorded the submessage, and the
  relay logged nothing. The `:wastebasket:` archive gesture on an agent-posted
  message was degraded by the same omission rather than broken — `fetchLastOwn`
  could still recover the id, at the cost of an API round trip it should not
  have needed. Every message a rolled-over post emits is recorded, not just the
  tail; a key the journal does not know is a no-op and never allocates a
  conversation.
- **The documented shape of a poll vote's `key` was wrong.** It is
  `canned,<option-index>` for an option the poll was created with — not
  `<sender-id>,<option-index>`; a participant-added option is the one keyed by
  that user's id. The error came from a hand-built probe:
  `POST /api/v1/submessage` accepts an arbitrary key string, so the synthetic
  value was stored and echoed back without complaint. Corrected in
  `docs/zulip-protocol-reference.md` and `BACKLOG.md`.

## [0.31.2] - 2026-09-16

### Added

- **`!br` is short for `!branch`.** The verb now accepts the two-letter alias,
  the way `!archive` has always accepted `!arch`. Branching destroys nothing —
  the worst case of a mistyped `!br` is one extra topic — so the abbreviation
  costs nothing and saves six characters on a phone keyboard. Help text still
  advertises the long form.

## [0.31.0] - 2026-09-16

### Added

- **`!opts` is tappable on a phone.** The options panel now seeds its own emoji
  chips — `one`..`six` for the model choices, `:new:`, `:octagonal_sign:` for
  stop and `:bar_chart:` for status — and a tap runs the same command the
  zform button beside it would have sent, through the same `!` parser. `zform`
  buttons render only in the Zulip web app, which left every mobile reader
  retyping the markdown by thumb; a reaction row renders everywhere. Only the
  conversation's LIVE panel is tappable, and only `op=add` means anything: a
  bot cannot remove somebody else's reaction, so an un-tap can never be undone
  (the panel footer says so) — and un-tapping a chip is swallowed outright
  rather than narrated to the agent the way an ordinary reaction is. Chips are
  seeded only where they can work: reactions must be on, and the conversation
  must already exist.
- The relay registers for `submessage` events and logs widget interactions —
  `/poll` votes, `/todo` ticks. It acts on none of them; this exists so a real
  deployment can show whether a poll-driven menu would be worth building. See
  `BACKLOG.md` and `docs/zulip-protocol-reference.md` § *Widget interactions*.
- `zulipproto.Message.Reactions`: the emoji a message currently wears, each
  with the user who added it. The `reaction` event reports a change and never
  the resulting state, so this is the only way to ask.

### Fixed

- **A bot created since startup could reach a relay-side reaction trigger.**
  `BotSenderIDs` is a startup snapshot, so a bot that appeared later — or a
  cross-realm system bot, which is in no user list — is recognisable only by
  resolving the reacting user, and that lookup ran *after* the triggers. An
  allowlisted one could therefore archive a topic with :wastebasket: or spin a
  new one out with :fork_and_knife:. The lookup now runs before any trigger
  (it is cached per user, so it costs nothing after the first), which is also
  what keeps the new `!opts` chips — `!new`, `!stop` — out of a bot's reach.

## [0.30.1] - 2026-09-15

### Changed

- **The fleet sweep moved out of poe-acp; the skills follow it.** Closing a
  deploy is now `~/sync/shared/fleet/fleet.sh status`, which runs from any
  host and belongs to no single relay repo — instead of a path into a
  sibling clone that had to exist beside this one. The "bump
  `poe-acp/dist.lock .relays[zulip-acp]` after releasing" step is gone: the
  sweep takes this relay's wanted version from its latest git tag, so
  cutting the tag IS the declaration.

## [0.30.0] - 2026-09-15

### Fixed

- **An inbound photo is downscaled before it is inlined into the prompt.**
  The inbox capped BYTES only, and a pixel ceiling is a separate thing: a
  provider rejects an entire request carrying several images when any one
  of them exceeds 2000 pixels on a side (`image.source.base64.data: At
  least one of the image dimensions exceed max allowed size for many-image
  requests: 2000 pixels`). A 5712x4284 phone photo compresses to well under
  every byte budget, so it killed the turn — and every LATER turn in the
  topic, because the oversized image stayed in the session's history. The
  inlined copy is now resampled (CatmullRom) so its long edge is at most
  `max_inline_image_pixels`, default 1568 — Anthropic's own recommended
  maximum useful dimension, above which an image costs tokens for no added
  detail. EXIF orientation is baked in, since re-encoding drops the tag.
  The file in `inbox/` is always the ORIGINAL: an agent doing detail work
  reads it from disk, and the prompt now says so when the two differ.
  WebP is decoded too (`golang.org/x/image/webp`): Android screenshots
  arrive in it, and a format the relay cannot decode is one it cannot
  shrink.

### Added

- **`max_inline_image_pixels`** (default `1568`, `0` disables downscaling)
  caps the long edge of an image base64'd into the prompt. The inline byte
  budget is now charged AFTER downscaling, so a photo that was over the cap
  at full size reaches the agent instead of being skipped.

## [0.29.3] - 2026-09-14

### Changed

- **Default system prompt warns that SVG attachments never preview.** Zulip
  does not thumbnail SVGs (active content), so an attached `.svg` renders as a
  loading spinner that never resolves while the original still 200s. The prompt
  now tells the agent to attach a rasterised PNG when the deliverable is meant
  to be looked at, and to include the `.svg` only alongside it as source.

## [0.29.2] - 2026-09-11

### Changed

- **Attachments are downloaded from the endpoint that actually serves
  files.** v0.29.1 fixed the symptom on the wrong primitive. Grounded in
  Zulip's own docs and the 12.2 source, the two spellings of
  `/user_uploads/…` are *different endpoints*:
  `<realm root>/user_uploads/<path>` is the download (`serve_file_backend`,
  `url_only=False`; `rest_dispatch` accepts `email:api_key` Basic auth there
  just as under `/api/v1`), while `<api base>/user_uploads/<path>` is the
  documented [get public temporary URL](https://zulip.com/api/get-file-temporary-url)
  endpoint (`url_only=True`, new in Zulip 3.0 / feature level 1) which returns
  a `/user_uploads/temporary/<token>` URL and *never* the file. The relay now
  downloads directly in one hop and keeps the temporary-URL endpoint only as a
  fallback, fetched immediately — the token is a Django `TimestampSigner`
  signature valid for `SIGNED_ACCESS_TOKEN_VALIDITY_IN_SECONDS` (60s by
  default) and the docs forbid storing it.
- **A page can no longer be saved as an attachment.** An unauthenticated
  upload request is answered with `302 → /accounts/login/?next=…`, so the
  redirect policy refuses any hop into a login path, and a 200 response that
  is `text/html` or a temporary-URL envelope is rejected rather than written
  into `inbox/`. Cross-host redirects (an S3 deployment's signed URL) are
  still followed, with Go stripping the `Authorization` header across hosts.

## [0.29.1] - 2026-09-11

### Fixed

- **Inbound attachments no longer land in `./inbox/` as a 256-byte JSON
  envelope.** `GET /api/v1/user_uploads/<path>` does not always return the
  file: it can answer with Zulip's temporary-URL envelope
  (`{"result":"success","url":"/user_uploads/temporary/<tok>/<name>"}`), and
  the bytes live only at that second URL. `DownloadUpload` assumed raw bytes
  unconditionally and wrote the envelope out as the attachment, so an agent
  handed a PDF saw JSON and could only report that the upload had failed. The
  indirection is now followed once, **unauthenticated** — the token in the
  temporary path is the credential, and forwarding the bot's API key there
  would leak it. Detection is deliberately narrow (JSON content type, success
  envelope, and a `url` that is itself a `/user_uploads/` path) so a user's own
  `.json` upload is still served through untouched.

## [0.29.0] - 2026-09-11

### Added

- **`:fork_and_knife:` branches a message into its own topic.** A second entry
  point to `!branch`, wired as a second consumer of the existing reaction seam
  (`h.ArchiveReaction(...) || h.BranchReaction(...)`). The reacted-to message
  supplies what the reaction cannot carry: its body becomes the seed, the topic
  name and the new session's first prompt, and the branch point is that message
  — so `history(origin: true)` is clamped there.
  - The branching user is the **reactor**, not the message's sender; the
    destination is the origin's own channel, so a `:fork_and_knife:` in a DM is
    not a branch trigger and falls through to the agent as ordinary signal.
  - Un-reacting never un-branches, a message branches once (a second tap is
    answered with a link to the topic that exists), and the origin's running
    turn is never interrupted — the pointer line is the only write to it.
  - The prompt says who WROTE the branched text when that is not the person who
    branched it — `allowed_user_ids` decides whose words reach the model, and
    one allowlisted tap can otherwise spin in a message under the wrong name.
  - The dedup memory stores the branched conv-id and resolves the topic from it,
    so the link follows the agent's own `rename_topic`; a retired branch forgets
    itself and a fresh tap branches again.
  - Both entry points run one `Handler.performBranch` over a `branchPlan`, so a
    typed branch and a tapped one cannot drift.

- **In-progress marker on a streaming answer.** While a turn is running the tail
  message ends in an italic `*(…)*`; it is dropped by `Close`, where the status
  footer takes its place. The last line of a message is then always a statement
  about the turn — still going, or signed off — instead of a half-written answer
  that reads like a finished one cut mid-sentence.
  - `rollover.Splitter.SetLiveSuffix` carries it: transient decoration on the
    tail only, never part of the transcript, never on a sealed message, dropped
    by `Close` (so the end-of-turn repost cannot immortalise it), suppressed on
    a tail with no text of its own and when it would not fit the budget, and
    preceded by a closing fence when the tail ends inside an open code block.
  - Costs no extra API calls of its own: the marker rides out on the streaming
    edits already happening. Quiet mode (`stream_edits: false`) is unaffected.

### Fixed

- **An acknowledgement reaction that failed to land is no longer retracted.**
  Zulip refuses a duplicate `:eyes:` with 400, so a second turn acknowledging a
  message whose own turn was still running used to strip the live turn's ack on
  the way out. Reachable as soon as one message can start two turns — which is
  what branching by reaction makes routine.

## [0.28.1] - 2026-09-09

### Fixed

- **Archiving an old topic no longer half-completes.** Zulip caps how far back a
  non-moderator may move messages between channels
  (`move_messages_between_streams_limit_seconds`, judged against the *oldest*
  message in the set). The relay checked only the *group* half of that
  permission at startup, so a topic older than the limit failed at the LAST step
  of an archive — after the conversation had been ended and retired — leaving
  the topic where it was with nothing attached to it.
  - `Client.ChannelMovePolicy` now reports permission **and** limit from one
    `/register`, reading JSON `null` as unlimited and treating moderators and
    above as exempt.
  - `Client.OldestMessage` answers "how far back does this topic reach" in one
    round trip (`anchor=oldest`).
  - The archive preflights that limit before arming, and again at confirmation:
    a topic it cannot move is refused with **nothing changed**, and the refusal
    names the two realm fixes ("any time", or the moderator role). A preflight
    that cannot answer is a refusal too.

## [0.28.0] - 2026-09-09

### Fixed

- **One answer no longer costs FOUR push notifications.** A single reply in a
  fresh topic pushed: two *empty* notifications, one reading `Thinking`, and
  finally the answer. Two causes, both fixed:
  - `Client.MoveMessage` sent neither `send_notification_to_old_thread` nor
    `send_notification_to_new_thread`, and Zulip defaults **both to true** — so
    every autotopic lift made Notification Bot post a move notice in the origin
    *and* the destination topic. Each notice opens with a markdown link, which
    a mobile push renders as a **blank** notification. Both are now sent as
    `false`, matching `MoveMessageToChannel`, which already did.
  - Quiet mode (`"stream_edits": false`) still posted the eager `Thinking…`
    placeholder. Zulip pushes on message **creation** and never on an edit, so
    the placeholder was one push and the `repost_on_close` re-post was another.

### Changed

- **Quiet mode posts no placeholder at all.** With `"stream_edits": false` the
  single message created when the turn closes *is* the finished answer: one
  create, one push, carrying the real text. `repost_on_close` becomes a no-op
  there by `rollover.Splitter`'s existing `seeded` gate. Streaming mode
  (the default) is unchanged — placeholder, spinner, coalesced edits and
  end-of-turn repost all behave exactly as before.

### Added

- **Zulip's typing indicator is quiet mode's liveness signal.**
  `POST /api/v1/typing` (`type=channel` for a topic, `type=direct` for a DM) is
  raised while the agent works and lowered on every exit path. It generates no
  message, no unread and no push. A `start` expires after
  `server_typing_started_expiry_period_milliseconds`, which the relay now reads
  from the realm at startup (`Client.TypingStartedExpiry`) and refreshes at two
  thirds of; an unreadable setting falls back to Zulip's stock 15s. The
  `ack_emoji` reaction remains the durable "seen it, working" marker.
  (The comment that justified the placeholder — "Zulip has no typing indicator"
  — was true when written and is now stale; verified live on Zulip 12.2,
  feature level 500.)

## [0.27.0] - 2026-09-09

### Changed

- **A turn is now bounded by PROGRESS, not wall-clock.** The per-turn
  bound was a plain 10-minute `context.WithTimeout` that nothing reset,
  so it punished exactly the turns working hardest: on 2026-09-08 a turn
  was killed at 10m00s while its agent was mid-tool-call, and the tool
  went on writing files a minute after the relay gave up. The bound is
  now acp-kit's `client.TurnLiveness`: a **no-progress window** reset by
  agent output and by every `tool_call` / `tool_call_update`, so a
  legitimately long-running tool is never cut, while a genuinely wedged
  agent still is.

- **`prompt_timeout_seconds` changed meaning.** It is now an OPT-IN
  absolute ceiling on a turn, enforced regardless of progress, and
  **`0`/unset means no ceiling** — it used to mean 10 minutes. The guard
  that normally fires is the new `no_progress_timeout_seconds` (default
  120). A config that sets `prompt_timeout_seconds` keeps working and
  still caps the turn at exactly that many seconds, but now also logs a
  one-line startup warning naming both bounds in effect, because the
  turn it caps behaves differently underneath.

- A cut turn now says which cut it was — "no output and no tool activity
  from the agent for 2m0s — it looks wedged" or a named ceiling — instead
  of the bare `*error: context deadline exceeded*` that told the user
  nothing. The partial answer streamed so far is preserved either way.

- **Cancelling a turn now actually reaches the agent.** Via acp-kit
  v0.16.2: abandoning the `session/prompt` request only stopped the
  relay waiting, so on every timeout path the agent ran on — the same
  incident showed a file written a full minute after the relay had
  reported the turn failed. `session/cancel` is now sent whenever the
  prompt context is cancelled, not only on a superseding message.

- Consequence worth stating: anything that waits for a conversation to
  go idle — a buffered reaction batch, a scheduled prompt — can now wait
  behind a progressing turn for as long as that turn runs, instead of at
  most 10 minutes. The SIGHUP/SIGTERM drain deadlines still bound the
  process, and `prompt_timeout_seconds` is there for an operator who
  wants a hard cap.

- Two relay-internal Zulip calls that borrowed `prompt_timeout` — the
  `post` loopback tool and the relay-MCP history/rename tools — now have
  their own 2-minute bound. They are HTTP requests, not turns, and must
  not inherit "no ceiling".

## [0.26.1] - 2026-09-08

### Fixed

- **The `:wastebasket:` archive gesture on a topic the relay has not posted in
  since it started.** "The relay's last message" lived only in an in-memory map,
  so every restart — and every `systemctl --user reload` — silently took the
  gesture away from every existing conversation: the tap fell through and was
  delivered to the agent as an ordinary reaction. `!archive` was unaffected. The
  answer is now persisted (`last_own_id` in the journal, written wherever the
  in-memory record is) and, failing that, resolved by one `GET /messages`
  narrowed to the topic and the bot. A retired conversation still resolves to
  nothing, through all three paths.

## [0.26.0] - 2026-09-08

### Added

- **`site_aliases`.** Other host names the same realm answers to. Attachment
  ingestion accepts an absolute `https://<host>/user_uploads/…` link only when
  the host is ours, which quietly excluded the common two-name setup — the relay
  dialling a Tailscale or LAN name while humans browse a vanity domain — so a
  link pasted from "Copy link" in a browser was not seen as an attachment.
  Entries may be bare hosts (optional `:port`) or full URLs. Composer-attached
  files use relative paths and were never affected.

## [0.25.0] - 2026-09-08

### Added

- **Inbound attachments.** A photo or file a human attaches to a message is now
  downloaded into `inbox/` in the conversation's working directory and its local
  path put in front of the agent — with the image itself sent as an ACP image
  content block when the agent advertises `promptCapabilities.image`. Zulip
  delivers a `/user_uploads/…` link and never the bytes, so until now an agent
  asked about an attachment could only say it could not see it. The Zulip link
  is kept alongside the local path; relative and own-realm absolute URLs are
  both recognised and any other host is refused. On by default
  (`"inbound_attachments": false` to disable), bounded by
  `"max_attachment_bytes"` (20 MB) and `"max_attachment_total_bytes"` (60 MB),
  and totally degrading: anything over cap or failing to download is skipped
  with a stated reason in the prompt, never a failed turn. Files persist; `!new`
  starts a fresh conversation with an empty inbox and leaves the old ones on
  disk.

## [0.24.0] - 2026-09-08

### Added

- **`stream_edits` and `spinner_interval_ms` — cut streaming-edit flicker.**
  `"stream_edits": false` suppresses every intra-turn edit and publishes the
  whole answer once at close; `"spinner_interval_ms"` sets the placeholder
  animation period, and `0` disables it (no spinner goroutine at all). Unset,
  the spinner follows the mode — 900ms while streaming, off in quiet mode — so
  the obvious trap (a placeholder animating for the whole turn with nothing
  streaming under it) cannot be configured by accident. `repost_on_close` is
  unchanged, as are the defaults: 300ms edits + 900ms spinner.

## [0.23.0] - 2026-09-08

### Added

- **`!branch [#**channel**] <text>` — spin an idea out into a topic of its
  own without losing the context it grew out of.** The command is intercepted
  like `!new`, so the origin agent never sees it. The relay creates a topic in
  this channel (or the one named), auto-named from `<text>`'s first line
  through the existing `internal/autotopic` path, posts one opening message
  there that @-mentions the branching user, drops a `branched → #**c>t**`
  pointer in the origin topic, and starts the new session with
  `[branched from #**channel>Origin topic@<id>**]` followed by the text.
  Collisions with an existing topic get a ` (2)` suffix, compared
  case-insensitively as Zulip does; a branch never appends into a live
  conversation. From a direct message the destination channel must be named
  explicitly.
- **`history(origin: true)` — the branched session can read the conversation
  it came from.** The journal records the origin as (channel, topic, bare
  message id), and the tool reads exactly that conversation, clamped to
  messages at or before the branch point. The origin is LOCATED by that
  message id, read back at the moment of the call, so a renamed or archived
  origin topic cannot silently redirect the read to a later topic of the same
  name; an origin that no longer resolves is refused rather than guessed at.
  One hop only: the origin's own origin is not reachable. The context is
  never pre-summarised — it is pulled by the agent that needs it, when it
  needs it, which is also what makes branching work out of a topic the relay
  was never engaged in.
- **Linked messages are hydrated into the prompt.** An incoming message
  containing `#**channel>topic@949**` or a `/near/949` link now has that
  message fetched and injected as a `[linked]` block, so "see this" means
  something. Bounded: at most three per message, each body truncated, and the
  SAME channel only — `GET /messages/{id}` runs with the bot's permissions, so
  "a channel the relay serves" would let anyone in one served channel paste a
  link and read out another they cannot see. Never a direct message, and
  deduped per conversation.

## [0.22.4] - 2026-09-08

### Fixed

- **The agent no longer loses its `mcp__relay__*` tools when the relay
  updates itself.** Observed live: a graceful reload re-execs the relay in
  place mid-session, and from then on every loopback tool call came back
  "tool not found" — so an agent that had just promised to schedule a
  follow-up had no mechanism left behind the promise. Four causes, all fixed
  in `acp-kit` v0.13.0 and adopted here: the socket now lives at the stable
  `<state-dir>/mcp/mcp.sock` instead of a per-process temp dir; the reload
  path closes the host with `CloseForExec`, which does not unlink the socket
  the agent's redirector is redialling; the session→token registry crosses
  the exec in a new environment variable `ZULIP_ACP_MCP_TOKENS`, so the
  successor honours tokens it never minted; and the redirector reconnects and
  replays `initialize`. The registry is a bearer credential for every live
  session, so it travels only in the environment of the image being exec'd
  into, is never logged or written to disk, and is scrubbed from the ACP
  agent's environment alongside the bot API key.
- **Builtin skill paths are stable and no longer leak.** The system prompt
  tells the agent that skill body paths are absolute and stable for the
  lifetime of the session; the bundle was extracted to `$TMPDIR`, so a
  self-update moved the paths mid-session and left the old extraction behind
  forever — one directory per released version. Builtins now extract under
  `<state-dir>/skills/`, re-extraction is idempotent, and superseded
  generations are removed there and in the legacy `$TMPDIR` location
  (`acp-kit` v0.14.0 `skills.LoadBuiltinIn`). The `$TMPDIR` sweep assumes
  one relay per host, which is what `bots/` and `converge.sh` deploy: a
  second instance still running an older binary would have its extraction
  collected underneath it.

### Changed

- `acp-kit` v0.10.0 → v0.14.0.

## [0.22.3] - 2026-09-07

### Fixed

- **`install.sh` now refuses a `VERSION` that walks out of this repo.** Security
  fix, from `distkit` v0.1.6: the release tag was pasted into two URL paths
  with no validation, so `VERSION=../../other/repo/releases/download/v1`
  installed another project's binary — and since `checksums.txt` came from
  that same traversed location it verified against itself and printed
  "checksum ok". The generated installer now rejects anything but
  `[A-Za-z0-9._+-]+` up front, before any download, and the `releases/latest`
  redirect parse captures the whole tag rather than the last path segment so a
  tag containing a slash cannot be silently truncated into a different real
  tag. `test/installsh_guard.sh` (new, wired into `make test-scripts`) runs the
  checked-in installer with traversing, whitespace-bearing and
  shell-metacharacter tags and asserts each is refused before any download:
  `make check-installsh` proves the file matches its generator, this proves the
  generator still emits the guard.
- **`zulip-acp update` no longer spends GitHub API quota when anonymous.**
  From `distkit` v0.1.5: v0.1.4 fixed only the shell half, so on a NAT'd fleet
  (60 requests/hour per IP) the Go path failed with a 403 that read like a
  permissions error on a public repo. A pinned tag needs no lookup, `latest`
  comes from the `releases/latest` redirect, and assets are named under
  `/releases/download/<tag>/`. Checksums are still verified and the
  private-repo token path is unchanged.
- **`update` on a developer's own build is refused again.** From `distkit`
  v0.1.7: the dev-build guard matched only bare placeholders (`dev`,
  `(devel)`), so a working tree compiled as `<tag>-dev` sailed past it and had
  a release binary renamed over it. Prerelease tags (`-rc1`, `-beta.2`) are
  real releases and still update.

## [0.22.2] - 2026-09-07

### Fixed

- **The tagged tree now carries current `THIRD_PARTY_NOTICES.md`.** `make
  publish` used to regenerate and commit the notices *after* the release commit
  was tagged, so whenever the dependency set changed the tag and the uploaded
  release asset both carried the previous revision — main alone ended up
  correct. Regeneration now happens in `make all`, before the release commit is
  created, and `publish` only verifies: it refuses to push when the notices are
  stale in `HEAD` or when the release tag does not point at `HEAD`, printing the
  amend-and-re-tag recipe. A no-op regeneration commits nothing, because publish
  no longer commits at all. Notices regeneration is unconditional rather than
  keyed on `go.mod` mtimes, `make clean` no longer deletes the checked-in file,
  and `release.yml` fails the release when `make all` leaves the tagged tree
  dirty. `make publish` additionally refuses a dirty working tree, so what is
  pushed is always the tree that was verified.

## [0.22.1] - 2026-09-07

### Fixed

- **`curl … | sh` no longer needs GitHub API quota to find the latest
  release.** distkit is bumped to v0.1.4 and `install.sh` regenerated: with no
  `GITHUB_TOKEN` the version is resolved from the `releases/latest` redirect,
  which spends no REST quota, falling back to the API when the redirect yields
  no tag. GitHub's unauthenticated limit is 60 requests/hour *per IP*, so a
  NAT'd fleet used to exhaust it between hosts and every later install aborted
  with `curl: (22) … 403`. Also picked up from distkit: a spent rate limit is
  reported as such rather than as a permissions failure, a failed release
  lookup explains itself instead of surfacing curl's bare exit 22, and
  `installsh.Write` chmods an existing non-executable file. README and the
  update skill are corrected to match.
- **`make install.sh` now depends on `go.mod`.** The template lives in distkit,
  so a version bump left make reporting "up to date" on an installer that
  `make check-installsh` then rejected.

## [0.22.0] - 2026-09-07

### Added

- **A root `install.sh`, generated rather than written.** `curl … | sh` installs
  the binary with the same asset naming and the same sha256 verification the
  self-update uses. It is produced from `install.sh.json` and distkit's
  canonical template (`make install.sh`); `make check-installsh` is part of
  `make all` and fails the build when the checked-in copy has drifted, so a
  stale installer is caught by a developer rather than by a user piping it into
  a shell.

### Changed

- **`zulip-acp update` is now `github.com/kfet/distkit`.**
  `internal/selfupdate` is deleted; `internal/updater` holds only the four
  strings that name this binary (repo, binary, asset stem, restart hint). The
  mechanism is unchanged where it was already right — GitHub REST API for the
  release *and* the asset bytes with a discovered token (`GITHUB_TOKEN` →
  `GH_TOKEN` → `gh auth token`), sha256 against `checksums.txt` hashed inline,
  ETXTBSY-safe atomic rename of a sibling temp file — and gains what a single
  relay's copy never had: a **Homebrew keg is upgraded through `brew upgrade`**
  instead of refused (a self-updated keg is silently reverted by the next brew
  upgrade), a **stall timeout** that abandons a download making no progress for
  two minutes instead of wedging a systemd timer forever, an explicit refusal
  of `/usr/bin`, `/usr/sbin`, `/bin`, `/sbin` (the ownership check alone passes
  them when run as root), a `sudo zulip-acp update` hint for a root-owned
  install dir, and a refusal to update a **dev build** over a developer's own
  binary. `update -check` now exits **3** when an update is available (0 = up
  to date), so a fleet sweep can act on the exit code without parsing stdout.
  The decision recorded in `BACKLOG.md` — promote this into `acp-kit` — was
  reversed: acp-kit is ACP-coupled, so `fir`, `harb` and `mintick` could never
  import it, and the family would have kept two implementations instead of one.

### Fixed

- **A spent GitHub rate limit no longer reads as a permissions failure.** The
  unauthenticated API limit is per *IP address*, so a fleet behind one NAT
  exhausts it between them and every host's `update` fails with a 403 that
  looks like "you cannot read this repo". Fixed upstream in distkit v0.1.2 (a
  403/429 without a token now names the rate limit, and `install.sh` — where
  `set -e` used to abort on curl's bare `error: 22` before anything could be
  explained — now says the same; distkit v0.1.3). The stale "while this repo
  is private" advice in the README, both skills and `scripts/converge.sh` is
  corrected with it: `kfet/zulip-acp` has been public since v0.12.1, so no
  token is required for either install path.

### Removed

- **`make deploy`.** Cross-building and `scp`-ing a binary into `~/.local/bin`
  is not how a host is updated: it skips the checksum, is not an atomic swap,
  and leaves a version invisible to `dist.lock` so the next converge disagrees
  with the host. The verbs are `zulip-acp update`, `scripts/converge.sh <bot>
  --apply` for a host with a spec in `bots/`, and `install.sh` for a first
  install. Stripped from the README, both skills and the fleet notes with it.

## [0.21.0] - 2026-09-07

### Added

- **React-to-archive: end a conversation and file its topic away.** React
  `:wastebasket:` to the relay's last message in a topic — or type `!archive`
  (`!arch`) — and the relay posts a warning; a second `:wastebasket:` **on that
  warning** moves the whole topic to `archive_channel` (default `archive`) with
  `propagate_mode=change_all`. Nothing is deleted: the messages travel with the
  topic and the conversation's `state/convs/<id>/` directory stays on disk,
  unreachable because `Journal.Retire` mints a fresh conv-id for the key. The
  destination must be a channel the relay does **not** serve — that is what
  makes an archived topic unable to re-engage it, and recovery one move back.
  The order is load-bearing and not an implementation detail: closing message,
  cancel the turn, stop the ACP session, retire the journal entry, and only
  *then* move — a cross-channel move arrives as the same `update_message` event
  a rename does, so moving first would make the session follow the topic into
  the archive instead of ending. An unconfirmed arming expires after two
  minutes and is logged; a later tap is never a late confirmation, it starts a
  fresh cycle. The trigger runs on the relay's own reaction seam
  (`Config.ReactionTrigger`), ahead of the agent: a destructive control must
  never depend on the model choosing to call a tool. Asking twice does not
  re-post the warning or park a second timer, and a tap on a warning the
  conversation has since moved past archives nothing and arms nothing.
  `!purge` is deliberately not a synonym — nothing is purged.

- **Archiving is proved possible at startup, not on the tap.** The relay
  resolves `archive_channel`, refuses it if it is in the served set, and checks
  the realm's `can_move_messages_between_channels_group` (via `POST /register`
  with `fetch_event_types` plus a user-group membership lookup) before it starts
  listening. Any "no" — including "cannot tell", which is what a server older
  than Zulip 12.0 answers about a *bot's* group membership — disables the
  control with an explanatory log line, rather than posting a warning for an
  action that cannot happen.

### Fixed

- **A topic moved out of the served set no longer orphans its session.**
  `handleUpdate` previously treated every `update_message` as a rename within
  one channel, so a cross-channel move either left the conversation running
  under a key the allowlist refuses or created a ghost, depending on which
  stream id the guard saw. It now reads `new_stream_id`: a destination the relay
  serves migrates the conversation across channels (`Journal.Move`, of which
  `Journal.Rename` is now the same-channel case), and a destination it does not
  serve **retires** the conversation — files untouched — instead of following
  it. This was a real defect independent of archiving; archiving just made it
  impossible to ignore.

## [0.20.1] - 2026-09-06

### Fixed

- **Replacing an unresumable event queue is now lossless.** v0.19.1 refused to
  resume a queue whose registration changed — correctly — but then *deleted it
  and called `/register`*, which hands back the server's **current**
  `last_event_id`: everything posted between the predecessor's last poll and
  that instant was behind the new cursor and never delivered. The swap now
  overlaps instead. The replacement queue is registered **first**, while the old
  one is still alive and still buffering; the old queue is then drained (`GET
  /events` from the inherited cursor until it yields nothing, bounded per poll
  and overall) and its events dispatched in order; only then is it deleted and
  the replacement polled. Event ids are per-queue, so the window both queues saw
  is de-duplicated on event **identity** — message id, `(message id, edit
  timestamp)`, `(message id, user, emoji, op)` — through a bounded 512-entry
  FIFO, armed only for the swap and retired after the first poll of the
  replacement queue (an identity can legitimately recur — a reaction removed
  and re-added — so a permanent dedup set would swallow it). The drain polls
  with **`dont_block=true`** (`Client.DrainEvents`), so "the queue is empty" is
  the server's answer rather than a timeout guess that a slow server would make
  wrong. A reload signal landing mid-drain abandons the swap the *other* way —
  the replacement is deleted and the **old** queue handed to the successor with
  its own registration fingerprint, because it still holds what the drain never
  reached. Only five consecutive `/register` failures, or a drain that exceeds
  its budget, fall back to the old lossy behaviour, and both log the gap
  loudly. See `docs/graceful-reload.md`.

- **A long reload drain no longer loses the event queue to the server's
  garbage collector.** `-reload-drain-deadline` is 30 minutes and a Zulip queue
  is collected after ~10 minutes untouched, so a long turn silently cost the
  handoff its queue. The relay now registers with `queue_lifespan_secs` =
  drain deadline + 5m. Polling cannot substitute for this: Zulip refreshes a
  queue's clock only in `connect_handler`, which runs only when a poll actually
  blocks. A server that ignores the parameter says so in
  `ignored_parameters_unsupported`, and that is now warned about instead of
  assumed away.

## [0.20.0] - 2026-09-06

### Added

- **`rename_topic` — the agent names its own topic.** `autotopic_channels`
  moves a general-chat message into a topic of its own before answering it,
  but the name it picks has always been a pure heuristic over the raw
  markdown: the opening line, stripped and truncated. That is the *question*,
  verbatim — typos and all — and it never was a title, because at that instant
  nothing had read the message. The seam for an agent-generated name has been
  open in `internal/autotopic` since the feature shipped; this closes it.

  With `relay_mcp` on, the turn that opens an auto-named topic is told so, and
  the agent replaces the placeholder through a new Zulip-specific loopback
  tool. The rename is **deferred to the end of the turn**, like `new_session`
  and for a Zulip-shaped version of the same reason: a turn posts into the
  topic it started in — placeholder, streaming edits, rollovers, repost — so a
  topic that moved underneath it would split its own answer between two
  topics. On the wire it is `propagate_mode=change_all`, so the whole topic
  travels and the conversation's session follows it; the journal is migrated
  inline rather than waiting for the `update_message` echo, which closes the
  window in which a message in the new topic would allocate a second
  conversation. The arm belongs to the *turn*, not the conversation: a
  superseded turn unwinds while its replacement is already streaming into the
  old topic name, and it must not move the topic out from under it. Renaming
  onto a topic that already holds a conversation is refused rather than
  attempted — Zulip would merge them and the journal would orphan one session —
  and the anchor message is read back before the move, so a human who moved it
  elsewhere mid-turn cannot make the relay rename an unrelated topic. A rename
  refused by realm policy is logged and the topic keeps its placeholder name — a turn that answered correctly is never failed over a
  topic name. A scheduled turn cannot rename: a rename is a message edit, and
  a scheduled turn has no triggering message to anchor one on.

## [0.19.1] - 2026-09-06

### Fixed

- **A graceful reload no longer resumes an event queue that cannot carry the
  events the new image wants.** A Zulip queue's `event_types` and `narrow` are
  frozen at `/register`, and the reload cursor was only
  `(queue_id, last_event_id)` — so every reload resumed the *predecessor's*
  registration, forever, until a hard restart. On v0.18.1 that made emoji
  reaction delivery silently dead in production: the queue predated the
  feature, so no `reaction` event could ever reach it. The cursor now carries a
  registration fingerprint (`zulipproto.RegistrationFingerprint`, canonical
  JSON of the sorted event types + narrow) through
  `ZULIP_ACP_QUEUE_REGISTRATION`, and a successor that wants a different
  registration deletes the stale queue and registers fresh, with a WARN naming
  the difference. An absent fingerprint counts as different — otherwise the
  very reload installing this fix would resume the broken queue. A fresh
  registration loses whatever was posted before it; that cost is stated in the
  log line and in `docs/graceful-reload.md`.

## [0.19.0] - 2026-09-06

### Added

- **`zulip-acp update` — self-update.** Resolves the latest (or a pinned)
  release through the GitHub **API**, verifies the asset against
  `checksums.txt`, and renames it over the running binary from a temp dir
  beside it: the `ETXTBSY`-safe atomic swap, in the binary, where it belongs.
  `--check` reports without installing, `--version` pins, `--repo` overrides
  the source, `--restart-cmd` recycles afterwards (prefer
  `systemctl --user reload zulip-acp`). It refuses to replace a
  package-manager-managed install and names the command to use instead. The
  API path matters here specifically: while `kfet/zulip-acp` is private the
  plain release-download URL and `brew install` both 404 on the asset, but the
  API serves it to a token (`GITHUB_TOKEN`, `GH_TOKEN`, or a logged-in `gh`).
  It also refuses an install directory owned by another user — the swap needs
  to write there, and a distro-packaged binary is not ours to move. New
  `internal/selfupdate`.
- **`scripts/converge.sh` + `dist.lock` + `bots/<name>.json` — fleet
  convergence**, ported from `poe-acp` and adapted to this relay's shape.
  `--tot` resolves latest-of-everything into the lock (and never converges);
  `<bot> --apply` makes one host match the lock: binary, `fir`, fir
  extensions, `config.json`, the systemd unit, then the recycle. **Converge is
  the only sanctioned way to touch a fleet host.** It reads the version of the
  image the RUNNING process executes (`/proc/<MainPID>/exe`), not the on-disk
  file, so a binary swapped but never recycled is reported as stale; it selects
  the graceful reload only when that live image can actually handle SIGHUP
  (>= 0.12.0, unit has `ExecReload`, unit unchanged, service up) and otherwise
  says why it must hard-restart. On the host it drives `zulip-acp update`
  rather than fetching the asset itself. poe-acp's master/worker supervisor
  model is deliberately NOT ported: a reload here holds the PID and re-execs in
  place, so the verification is "pid held, running image moved", and a reload
  still draining an in-flight turn is reported as pending, not as a failure.
  Offline tests in `test/converge_render.sh` (`make test-scripts`, part of
  `make all`) cover the renderers, the recycle matrix, and both mechanisms
  against a stubbed systemd and `/proc`. `--apply` refuses a host whose
  `EnvironmentFile` is missing before it writes anything, and says out loud
  that a hard restart drops in-flight turns and the messages behind them.

### Changed

- **The bundled `update` skill no longer tells anyone to hand-place a binary.**
  The documented order is now: converge for a host with a `bots/` spec →
  `zulip-acp update` everywhere else → `make deploy` / `brew` as fallbacks for
  an unreleased build or a brew-managed install. The stage-and-`mv -f` dance
  (and its matching pitfall bullet) is gone; `Text file busy` now points at the
  subcommand that solves it. `skills/deploy/SKILL.md`, `README.md` and
  `AGENTS.md` say the same thing.

## [0.18.1] - 2026-09-06

### Fixed

- **A latent test race turned into a CI failure.**
  `TestAmbientPlaceholderGoesUpBeforeTheTurnEnds` watched the Zulip surface for
  the ambient placeholder and then asserted the journal tail, but posting and
  recording the tail are two steps and only the first is observable there. The
  window widened in 0.18.0 (`trackTail` now also indexes the message id for the
  reaction path), and CI caught it. The handler gained an `OnEarlyPlaceholder`
  test hook that fires once BOTH steps are done, so the assertion no longer
  races the goroutine it is about.

## [0.18.0] - 2026-09-06

### Added

- **Emoji reaction REMOVALS are delivered too.** Un-reacting is real signal — an
  approval withdrawn, a trigger retracted — and reads as `removed :x: from …`
  against the add's `added :x: to …`. Same gates, same silence-by-default norm.
- **Reaction bursts are coalesced into one turn.** Reactions are buffered per
  conversation for `reactionDebounce` (4s) and delivered together as
  `[reactions] N in this conversation:` with one line each, capped at 20 lines
  plus a count of the rest. Ten people reacting to the same message now costs
  one agent turn instead of ten, which is what makes `"reactions"` affordable as
  a default-on feature. A reaction arriving while a turn is running — or while
  the flush waits for it — is folded into the same delivery rather than
  cancelling the turn or being dropped; the wait and the claim are one critical
  section (`claimConvIdle`, shared with scheduled prompts). Coalescing applies
  to reactions ONLY: inbound human messages are never delayed, and a message
  burst still supersedes turn-by-turn.

### Changed

- `"reactions"` is documented as default-on with opting **out** as the
  deliberate act, now that a pile-on costs one turn.

### Fixed

- **A queued turn was charged for its own wait.** A scheduled prompt — and now a
  coalesced reaction burst — waits for the conversation to go idle, but its
  `PromptTimeout` context was created *before* that wait. Behind a human turn
  longer than `prompt_timeout_seconds` (exactly when reactions pile up) the turn
  started already expired and posted `*error: context deadline exceeded*` into
  the topic. The clock now starts when the conversation is claimed.
- Buffered reactions are dropped when polling stops (`SIGHUP`/`SIGTERM`), so a
  debounce cannot expire mid-drain and start a turn the re-exec kills; a flush
  that wakes to an emptied buffer releases the conversation instead of prompting
  the agent with nothing. Documented in `docs/graceful-reload.md`.

## [0.17.1] - 2026-09-06

### Changed

- **The injected system prompt now sets the reaction norm explicitly.** Which
  reactions deserve a reply is the agent's judgement and never a relay-side
  heuristic — the relay delivers every gate-passing reaction faithfully — so the
  built-in block spells out the posture instead of hinting at it: a reaction is
  ambient signal and not a request, most deserve no reply at all, emitting the
  silent sentinel is the normal and expected outcome rather than a failure, a
  reply is warranted only when the reaction plainly changes something or plainly
  asks for something (a rejection on a proposal just made, an agreed trigger
  emoji), and a "thanks!"-style acknowledgement is never sent. With no sentinel
  configured the agent cannot decline, so the instruction asks for the shortest
  possible reply instead of demanding something impossible.

## [0.17.0] - 2026-09-06

### Added

- **Emoji reactions reach the agent** (`"reactions"`, default **on**). A
  reaction on a message in a conversation the relay is already engaged in is
  delivered as one compact ambient turn — `[reaction] Ada Lovelace added
  :tada: to your own message 1234 ("…")` — which the agent may decline with the
  silent sentinel, and the built-in system prompt says silence is the normal
  answer. Gating, in order and all mandatory: `op` must be `add`; the relay's
  own reactions (`ack_emoji`, the `!opts` tick) and other bots' are dropped
  before any allowlist; `allowed_user_ids` applies; the message must resolve to
  an **already-engaged** conversation, so a reaction can never create one or
  summon the bot. Resolution is an in-memory index of the relay's own messages
  first (no API call), then the journal's recorded ids, then one
  rate-limited, negatively-cached `GET /messages/{id}` — because Zulip's
  `/register` narrow does **not** filter `reaction` events (measured: a queue
  narrowed to one channel still receives reactions from every channel the bot
  can see). A reaction never supersedes a running turn, and a bot that
  appeared after startup is caught by the same user lookup that names the
  reactor.
- `zulipproto`: the `reaction` event type and its fields (`op`, `user_id`,
  `message_id`, `emoji_name`, `emoji_code`, `reaction_type`), plus
  `Client.UserByID` — a reaction event carries only ids, so naming the reactor
  needs a lookup. Both documented with the live-measured payload in
  `docs/zulip-protocol-reference.md`.

### Fixed

- A `Runner` with `Handoff` armed now waits for its watcher goroutine before
  returning. Whether that goroutine ever reached its `pollCtx.Done()` branch
  was previously a scheduling race, which made the 100% coverage gate fail at
  random; it is now deterministic, and the goroutine can no longer outlive
  `Run`.

## [0.16.3] - 2026-09-06

### Fixed

- **Autotopic never fired in a channel whose general chat was already
  engaged.** The move ran inside `if !engaged`, so a conversation the journal
  already held for the `(stream, "general chat")` key — a legacy one from
  before the feature shipped, as in `#chan-a`, or one a failed move had just
  left behind — routed every later general-chat message straight past the move,
  disabling the feature in that channel permanently. A single transient API
  error was enough. General chat in an autotopic channel is now a **lobby**,
  never a conversation: the journal entry under the lobby key is not
  engagement, the move runs on every general-chat message, and the lookup is
  done against the FINAL key. The pre-existing lobby conversation is left
  untouched — it simply stops receiving new messages. The gates that must
  precede a move (channel allowlist, `AllowedUsers`, command dispatch) still
  do, and an unaddressed general-chat message in a non-ambient channel is still
  not moved.

## [0.16.2] - 2026-09-06

### Fixed

- **Every attachment was served as `application/octet-stream`.**
  `Client.Upload` built its multipart part with `CreateFormFile`, which
  hardcodes that type; Zulip stores the declared type verbatim and serves the
  file back with it, so nothing the relay uploaded ever previewed inline — a
  `.log` or `.png` was a forced download, which is worst on mobile. `Upload`
  now takes an explicit `contentType`, and new `zulipproto.ContentType`
  resolves it: an explicit text-extension table first (determinism — otherwise
  the answer comes from the host's `/etc/mime.types`), then
  `mime.TypeByExtension`, then `http.DetectContentType` over the first 512
  bytes, with every `text/*` flattened to `text/plain; charset=utf-8` because
  that is what Zulip's inline allowlist renders. Declared types are normalised
  through `mime.ParseMediaType` + `FormatMediaType` before reaching the
  header, so a caller cannot inject one.

### Changed

- The built-in system prompt now tells the agent that an outbox file's
  extension decides how Zulip serves it. It is the only lever the agent has
  over the attachment's content type.

## [0.16.1] - 2026-09-06

### Fixed

- **`autotopic_channels` was dead code against a real server.** The general-chat
  test was `topic == ""`, but Zulip only sends the empty string for the empty
  topic to clients that declare the `empty_topic_name` client capability in
  `POST /register`; to everyone else it substitutes the translated display
  name. Measured on Zulip 12.2 (feature level 500), `GET /messages` returns
  `"subject": "general chat"`, so the check never fired. New
  `autotopic.IsGeneralChat` recognises both spellings (trimmed,
  case-insensitive) and is used ONLY in `Handler.autotopic` — the capability is
  deliberately not declared, because it would flip every empty-topic
  conversation's journal key at once and orphan live sessions. Every other
  topic comparison, and the journal key itself, is unchanged. `autotopic.NameAt`
  also refuses to generate the name `general chat` for the same reason it never
  generated `""`: it would mean "did not move". Note the display name is
  translated and only the English one is matched, so a non-English realm still
  needs the capability route.

## [0.16.0] - 2026-09-05

### Added

- **`autotopic_channels`: general chat gets a topic of its own.** Zulip 11's
  "general chat" is literally the empty topic, so a conversation held there
  buries itself in the channel's one shared feed. In a channel listed in the
  new `autotopic_channels` key, an accepted general-chat message is MOVED to a
  topic generated from its text (`PATCH /messages/{id}` with
  `propagate_mode=change_one`) and the conversation is opened there. The move
  happens before the conversation is allocated, so no journal migration is
  involved, and any failure — realm
  `can_move_messages_between_topics_group`, an older server — is logged and
  answered in place, never dropped. A generated name that would collide with
  an existing conversation gets the message id appended, so two people opening
  general chat with the same words never share one session (`config`:
  `AutotopicChannels` + `ResolveAutotopic`; `channels.Set`: static autotopic id
  set + `Autotopic(id)`; `zulipproto`: `MoveMessage` + `MaxTopicLength`, which
  Zulip enforces by silent truncation exactly as it does `MAX_MESSAGE_LENGTH`;
  new `internal/autotopic`: pure heuristic namer, first usable line, mentions
  and markdown stripped, word-boundary truncation to 60 code points,
  `chat <timestamp>` fallback).

## [0.15.0] - 2026-09-04

First release carrying **both** lines of work that were briefly cut as two
different `v0.14.0`s. The published `v0.14.0` (italic status footer + model
short name, acp-kit v0.10.0) is unchanged and is included below it in this
file; `ambient_channels`, which had only ever existed in an unpushed local
`v0.14.0`, is released here for the first time.

### Added

- **`ambient_channels`: engage a channel without an @-mention.** In a channel
  the relay only wakes when @-mentioned or when the topic is already engaged,
  so the opening bare message of a fresh topic was dropped before any session
  existed and a reply-to-everything `system_prompt` never applied. Channels
  listed in the new `ambient_channels` config key behave like DMs: every
  message is addressed, so the first message of a new topic summons the relay
  with no mention. Names or ids, resolved with the same rules as `channels`;
  an empty list is fine and means "mention-gate everywhere" (`config`:
  `AmbientChannels` + `ResolveAmbient`; `channels.Set`: static ambient id set
  + `Ambient(id)` predicate, keyed by id so a rename cannot drop it;
  `handler`: `addressed = Channels.Ambient(stream) || mentioned(text)`).

### Changed

- The status line is an italic footer naming the model — see [0.14.0] below.
  It reached this host's line of history only in this release.

## [0.14.0] - 2026-09-04

### Changed

- **The status line moved from a header to an italic footer, and now names the
  model.** It is appended once at the END of the answer
  (`\n\n*🏛️ opus-4.5 • steady • 2/5*`) instead of being prepended to the first
  user-visible chunk. `mood` and `plan` are agent-supplied and normally arrive
  mid-turn, so a header rendered on the first chunk showed a status the agent
  had not published yet — usually the emoji alone; the footer is rendered from
  the final snapshot. It is suppressed on turns that produced no user-visible
  content and on error turns, it goes on before `split.Close` flushes so the
  end-of-turn repost carries it exactly once, and the live `Thinking…`
  placeholder gains the model too.
- `streamingSink.SetProviderEmoji(emoji)` widened to
  `SetModelInfo(emoji, model)`; the model identity is resolved a second time
  after `applyModel`, so the line names the model that actually served the turn.
- acp-kit bumped to v0.10.0 for `statusline.ShortModelName` /
  `statusline.Status.Model`.

## [0.13.0] - 2026-09-03

### Added

- **Push notifications carry the answer, not `Thinking...`.** Zulip generates a
  mobile notification when a message is CREATED and never when one is edited,
  so every push showed the eager streaming placeholder. A finished streamed
  turn now re-posts its whole message chain as new messages and deletes the
  originals (`rollover.Splitter.Repost`). New copies go up *before* any old one
  comes down, so output can never be lost; a refused delete trips a
  process-wide circuit breaker that disables reposting (logged once) rather
  than doubling every future turn. New `repost_on_close` config key, default
  `true`.

## [0.12.1] - 2026-09-03

### Changed

- `BACKLOG.md`: recorded why `poe-acp`'s master/worker supervisor is **not**
  being promoted to `acp-kit` to give this relay a zero-latency upgrade. The
  blocker is not the supervisor (though `Config.Addr` and the inherited
  listener fd, which doubles as the worker discriminant, are less generic than
  its package doc claims) — it is that two workers cannot share a conversation
  without breaking the follow-up-supersedes guarantee in `cancelInflight`.
  Promotion needs a measured drain tail, not symmetry with poe-acp.

## [0.12.0] - 2026-09-02

### Added

- Graceful reload: `systemctl --user reload zulip-acp` (SIGHUP) now stops
  polling **without deleting the Zulip event queue**, drains the in-flight
  agent turns, and re-execs the on-disk binary in place — same PID, cursor
  carried forward in `ZULIP_ACP_QUEUE_ID` / `ZULIP_ACP_LAST_EVENT_ID`. Nothing
  posted during the window is lost and nothing is delivered twice, and an agent
  hosted by the relay can reload **inline, mid-turn**, and still finish its
  reply. New `internal/reload`; see `docs/graceful-reload.md`.
- `zulipproto.RunnerConfig.Handoff` / `ResumeQueueID` / `ResumeLastEventID` and
  `Runner.Cursor`: stop the loop leaving the queue alive, and resume an
  inherited queue instead of registering a fresh one. `OnRegister` still fires
  once on resume, so a followed-channel set is resynced.
- `-reload-drain-deadline` (30m) and `-drain-deadline` (30s) bound the reload
  and stop drains.
- Live test `TestEventQueueSurvivesReExec`: proves against a real server, across
  an actual `syscall.Exec`, that a resumed queue still delivers a message posted
  during the window while a freshly registered one never sees it.
- `packaging/systemd/zulip-acp.service` gained `ExecReload` and
  `TimeoutStopSec`.

### Security

- The reload cursor is scrubbed from the ACP agent's environment
  (`reload.AgentEnvNames`, wired through `Config.AgentClientConfig` beside the
  bot API key). A live `queue_id` is a relay capability, not configuration:
  combined with any credential it lets its holder poll the relay's own event
  queue and take delivery of messages meant for the relay — and the agent is
  driven by text from people who are not the operator.

### Fixed

- A `SIGTERM` arriving during a reload drain now wins: the re-exec is abandoned,
  the remaining turns get the short stop budget and the event queue is torn
  down. Previously `systemctl stop` issued during a reload was ignored for up to
  `-reload-drain-deadline` (30m) until systemd SIGKILLed the cgroup.
- A second `SIGHUP` arriving during the (invisible, minutes-long) drain no
  longer risks killing the new image: `signal.Ignore` is armed before the exec,
  and `SIG_IGN` is inherited across `execve`, so a HUP delivered mid-exec is
  dropped instead of hitting the default action before the new image has
  installed its handler.
- A `SIGTERM` arriving mid-reload while nothing was in flight would still
  re-exec, so `systemctl stop` on an idle relay restarted it in place and was
  then SIGKILLed at `TimeoutStopSec`. Pre-emption is now decided by the signal
  context, not by whether the drain came out clean.
- A reload that finds no live queue to hand on (it had just expired) now logs a
  WARN saying the new image will register fresh and miss messages, instead of
  degrading silently.

### Changed

- The bundled `update` skill now teaches `reload` as the default verb. The
  `systemd-run --user --collect --on-active=N` transient-unit workaround and the
  surrounding `setsid` discussion are **deleted**: they existed only because a
  hard restart killed the agent that requested it, and `setsid` never escaped
  the cgroup anyway. Hard restart is kept for a unit-file change, a stopped
  service, and the first cutover onto a reload-capable build.

## [0.11.0] - 2026-09-02

### Added

- `!opts`: an interactive options panel. One live control message per
  conversation — Zulip `zform` buttons in the web app, an equivalent plain
  markdown command list everywhere else (the phone included), with graceful
  degradation when a server refuses `widget_content`. Model buttons are drawn
  from the agent's own probe, so a button can never offer a model the agent
  does not have. Because Zulip refuses every content edit on a message carrying
  a widget ("Widgets cannot be edited.", measured on 12.2), the panel updates by
  being re-posted with the old one deleted — the only message this relay ever
  deletes — falling back to a pointer line, and then to leaving it, when the
  realm forbids that.
- `!model <exact-id>` is now acknowledged with an emoji reaction instead of a
  reply message: configuration chatter stays out of the topic, and out of the
  transcript the model reads. Every model change — typed, tapped, or made by the
  agent through its loopback tool — refreshes the panel from one choke point.
- `zulipproto.DeleteMessage`, `zulipproto.RejectedByServer` (tells a 4xx
  refusal from a transport failure, so only a refusal is retried differently)
  and `zulipproto.IsMissing`.
- Live test `TestWidgetMessageCannotBeEdited`, and a
  `docs/zulip-protocol-reference.md` section on widgets — the edit refusal fails
  in the cruel direction (the degraded, widget-less path edits fine), so it is
  pinned as evidence rather than left as a comment.
- The journal records each conversation's panel message id (`opts_id`), and
  carries it across `!new` — the panel belongs to the place, not the session.

### Changed

- An unknown `!command` now answers with the options panel rather than a
  one-line error. The failure mode teaches; it is still never forwarded to the
  agent.
- `!help` lists `!opts`, appended by the relay since the shared `acp-kit`
  broker cannot know about a Zulip-only surface.
- The built-in system prompt names `!opts` among the relay commands.

### Fixed

- A turn's deferred loopback actions (`new_session`) run after the turn leaves
  the inflight map, so `WaitIdle` could return while the turn was still writing
  the journal — which raced the test harness's own temp-dir cleanup. `Handler`
  now offers an `OnTurnEnd` hook (nil in production) that makes the window
  observable, and the loopback tests wait on it.

## [0.10.0] - 2026-09-02

### Added

- Loopback `history` tool: with `relay_mcp` on, the agent can read its own
  conversation's earlier messages — oldest first, raw markdown, its own past
  replies included — instead of shelling out to the Zulip API with the bot's
  credentials after a session reset. Channel topics and DMs both, identity
  resolved server-side from the connection token, output bounded per message
  and in total with a `before_id` anchor to page further back.
- `zulipproto.Messages` with typed narrow terms (`TopicNarrow`, `DMNarrow`)
  and exclusive `before_id` paging.

### Removed

- `zulipproto.TopicMessages`, superseded by `Messages` + `TopicNarrow`. It had
  no production caller.

## [0.9.0] - 2026-09-02

### Added

- Builtin `update` skill: the update/restart procedure now ships **inside the
  binary** and is injected into every session's catalog, so a relay can be asked
  to update itself. Moved from `skills/update/` and corrected — see below.

### Changed

- The built-in system prompt now teaches Zulip's **actual** markdown dialect
  rather than "CommonMark-flavoured". Verified against
  `/api/v1/messages/render`: underscore emphasis (`_x_`, `__x__`) does not
  render, a single newline is a hard line break, nested lists require exactly
  two spaces (four emits a literal `- `), and headings, spoilers, `$$KaTeX$$`,
  mentions, channel/topic links and `<time:…>` are all available.
- The `update` skill's claim that a hard restart is redriven by Zulip was
  **wrong** and is removed. `queue_id`/`last_event_id` are in-memory by design,
  so a restarting relay registers a fresh queue at the server's current
  `last_event_id`: the message that triggered an in-flight turn is behind that
  cursor and is never re-delivered. The skill now documents the one sanctioned
  way for an agent to restart the relay hosting it — a `systemd-run --user
  --on-active=N` transient unit, which lands in its own cgroup and so survives
  the teardown that kills `setsid`.

## [0.8.0] - 2026-09-02

### Added

- Skills catalog injection, ported from poe-acp. The relay now merges an
  embedded builtin bundle (`internal/skills/bundle/`) with a host directory at
  `<config-dir>/skills/` and injects a fir-style `<available_skills>` block into
  every session's system prompt. Host skills override same-named builtins, which
  doubles as the disable mechanism.
- Builtin `notes` skill: points the agent at `~/.local/state/zulip-acp/notes/`
  as persistent cross-conversation scratch, and documents `notes/fleet/` as the
  Syncthing-shared fleet-wide subdirectory.

### Changed

- The durable system prompt is now supplied via `state.SystemPromptProvider`
  rather than a fixed string, so a skill added to the host dir after startup is
  visible to the next session without a relay restart. Builtins are extracted
  once per process; `disable_system_prompt` short-circuits before any skill dir
  is read. `system_prompt` and `disable_system_prompt` behave exactly as before.

## [0.7.0] - 2026-09-01

### Added

- **The agent→relay loopback (`"relay_mcp": true`, off by default).** The
  relay hosts an MCP server on a private unix socket and advertises it to its
  own child agent, so the agent can drive the relay from inside a turn. ACP
  has no agent-initiated message and the streaming sink is bound per turn, but
  an MCP tool call runs agent→client — so this needs no protocol extension.
  Tools: `status`, `list_models`, `set_model`, `new_session`, `post`,
  `schedule`, `list_schedules`, `unschedule`.
- **`post`** — send a message into the current conversation out of band:
  progress on a long task, or a result that arrives after the turn that
  started it has ended. It posts through the rollover splitter like every
  agent answer, so a long post cannot be silently truncated by Zulip.
- **Scheduled prompts.** A schedule fires as a prompt back into the
  conversation it was armed in — same conv-id, same ACP session, so the agent
  has the topic's full history — and the answer streams into the topic
  through the existing path. Persisted in `<state-dir>/schedules.json`
  alongside the journal, so they survive a restart. Bounded by
  `max_schedule_depth` (3), `max_schedules_per_conv` (10),
  `max_schedules_total` (100) and `min_schedule_interval_seconds` (60).
- `!schedules` and `!unschedule <id>`, so a human can see and kill work the
  agent armed; `!status` now reports how many schedules are armed here.
- `internal/zulipmcp`: the MCP server's Zulip-side identity (socket naming,
  env vars, the `mcp-serve` redirector subcommand). It owns no tools — those
  are `acp-kit/relaytool`'s, because every one is relay-generic.
- `journal.LookupID`: resolves a conv-id back to its conversation, which is
  what turns an MCP session key into a broker conversation token.

### Security and safety

- **A tool call never names its conversation.** `mcphost` binds the session
  key server-side from the connection token, so the conversation a tool acts
  on is unspoofable. `post` deliberately has **no target parameter** — an
  agent that could post into arbitrary channels would be a realm-wide
  megaphone for anything that can prompt-inject it, so in v1 that is not a
  config toggle, it is inexpressible.
- **No `stop` tool, and `new_session` is deferred**, under one rule: a
  loopback tool must never destroy the turn that is calling it.
- **The own-sender guard is now load-bearing.** The agent posting into its own
  topic produces an event from the bot's own user id; `handleMessage` drops it
  before any allowlist. Covered by `TestLoopbackPostDoesNotFeedItselfBack`,
  which posts an @-mention into an engaged topic — every other gate would let
  it through.
- **A scheduled turn re-applies every gate at fire time**, not arm time: the
  channel must still be served, DMs must still be enabled, and the
  conversation must still exist. Failing one disarms the schedule instead of
  retrying it forever. A scheduled turn also never supersedes a human one — it
  waits for the conversation to go idle.

### Changed

- **AGENTS.md no longer says "no MCP surface".** That line described a
  deliberate constraint which this change deliberately lifts, for the one
  case the protocol makes correct: a private, single-consumer, token-scoped
  server offered only to the relay's own child agent. The relay still exposes
  no MCP surface to anything outside its own process.
- `!schedules` and `!unschedule` appear only when `relay_mcp` is on. The
  Handler implements `command.Scheduler` unconditionally, so the capability is
  gated on `CanSchedule()` rather than on the type assertion.
- Requires `acp-kit` v0.9.1.

## [0.6.0] - 2026-09-01

### Changed

- **The `!command` surface is now `acp-kit/command`, ported from `poe-acp`
  rather than invented here.** v0.5.0 shipped a small hand-written broker;
  `poe-acp` already had a mature, fully tested 655-line one. That package
  moved to acp-kit whole — tests included — and both relays now consume it, so
  the two surfaces cannot drift. `poe-acp` deletes its copy in the same
  change. See the design doc for why v0.5.0's "promotion is premature" call
  was wrong: the second consumer already existed and had not been looked at.
- **New commands inherited from `poe-acp`:** `!login [provider|cancel]` with
  the two-call `_meta.auth.interactive` bridge (paste the redirect URL back as
  your next message), `!model <filter>` for narrowing the model list, and
  **agent-command passthrough** — `!reload`, `!logout`, `!compact`,
  `!session`, `!changelog`, `!mcp`, `!skills` are forwarded to the agent as
  `/reload` etc. when it advertises them. `resume`, `continue`, `name`,
  `share` and `export` are deliberately excluded: the relay owns the
  conversation → session mapping, and letting the agent switch its own session
  underneath it would desync that mapping.
- **Back-compat aliases** now work: `!models`, `!relay`, `!bot`, `!whoami`,
  `!reset`, `!cancel-login`.
- **`!status` gained relay version, uptime and agent command**, and now
  reports the conversation and its state directory as optional fields on the
  shared renderer.
- **Sigils `/` and `.` are accepted** alongside `!`, which stays the
  advertised one. Zulip's `/me`, `/poll` and `/todo` are pre-filtered and
  always reach the agent untouched — they are real messages and widgets, not
  client-side slash commands — including mid-login, where a `/poll` must not
  be mistaken for a pasted redirect URL.
- Command names are matched case-insensitively on the verb; the argument keeps
  its case, since a model id is a literal the agent must match.

### Fixed

- `!status` no longer counts **retired** conversations in "active
  conversations". Retired entries stay in the journal as the record of which
  state directories are dead, so the number only ever grew with every `!new`.

### Removed

- **`!id`**, added in v0.5.0. `!status` already prints the conversation id on
  its own line in backticks, which is just as copy-pasteable, so the command
  existed to work around a formatting detail that was not actually a problem.
  Dropping it keeps this relay's surface identical to `poe-acp`'s.
- **`!cancel` as an alias for `!stop`.** `!login cancel` and `!cancel-login`
  own that word, and a `!cancel` that sometimes aborts a login and sometimes
  kills a turn is the worst possible ambiguity in the one command a user
  reaches for when something has gone wrong. `!stop` is the only spelling.

### Added

- `journal.Key.Token` / `journal.ParseToken`: an opaque, round-trippable
  conversation token. The broker identifies a conversation by one string it
  hands back, and it must be the **key**, not the conv-id — `!new` replaces
  the conv-id, so a broker holding one would be holding a stale identity.

## [0.5.0] - 2026-09-01

### Added

- **Relay `!command` surface, in channel topics and DMs alike.** `!help`,
  `!status`, `!id`, `!model [id]`, `!new` (`!reset`) and `!stop` (`!cancel`)
  are handled by the relay itself: they never reach the agent and consume no
  turn, so `!stop` and `!status` still work when the agent is wedged. Replies
  are ordinary messages posted where the command arrived — no placeholder, no
  streaming, no `:eyes:` lifecycle.
- **`!new` (`!reset`) retires a conversation and allocates a fresh conv-id.**
  This is the only way to start over in a **direct message**, whose key is the
  participant set and therefore fixed forever. The retired conversation keeps
  its `state/convs/<id>/` directory — the reply names it — and its recorded
  tail message is cleared so the next turn cannot stream into it. Any turn
  running in the retired conversation is cancelled first. A `!model` choice
  carries over; the history does not.
- **`!model [id]` shows the agent's models or switches this conversation to
  one**, via acp-kit's `AgentProc.SetModel`. The choice is sticky per
  conversation, in memory only, and pushed to the ACP session at the start of
  the next turn — re-applied automatically if idle GC swaps the session out.
- `journal.Journal.Retire` and the `retired` field on a journal entry. A
  retired conversation stays addressable by id but never re-claims its key, so
  a turn still unwinding in it resolves cleanly and the file records which
  state directories are dead. Absent in a pre-`!new` journal, so no version
  bump.
- `zulipproto.Message.RecipientNames`, for rendering DM participants in human
  terms in `!status`.

### Fixed

- **A journal write that fails no longer half-applies.** `Ensure`, `SetTail`,
  `Rename` and the new `Retire` all mutated the in-memory maps before
  attempting to persist, so a failed write returned an error while the relay
  went on behaving as though the change had succeeded — until a restart
  reloaded the untouched file and silently undid it. Every mutation now rolls
  back on a failed write. Most visible on `!new`, which tells the user it
  failed and must therefore actually have failed.

### Changed

- The built-in system prompt tells the agent that `!`-commands are handled by
  the relay and never reach it, so it points users at `!help` instead of
  inventing commands.
- A message that merely *starts* with `!` is still ordinary prose and reaches
  the agent byte-for-byte: only a command-shaped first token (a letter, then
  letters/digits/`_`/`-`) is parsed as a command. `!important: fix this` and
  `!5 minutes` are forwarded unchanged. A command-shaped token naming nothing
  known gets a short error and is not forwarded either. To send prose that
  really does begin with a command name, double the bang — `!!new` arrives as
  `!new`.

## [0.4.0] - 2026-09-01

### Added

- **Direct-message support, opt-in with `"dms": true`.** 1:1 and group DMs with
  the bot each map to their own ACP session. Mention-gating is off in a DM —
  every message there is addressed to the bot by construction — so there is no
  ambient/abstain path; streaming, 10k rollover, `outbox/` attachments and
  interrupted-turn marking all work as they do in a topic. `channels` does not
  gate DMs (a DM is in no channel); `allowed_user_ids` does. `"dms": true` with
  no `channels` is a valid DM-only relay.

### Changed

- The journal is keyed on a typed `journal.Key` expressing both conversation
  shapes — `(stream_id, topic)` for a channel, the sorted participant user-id
  set for a DM — rather than a stringly `(stream_id, topic)` pair. The on-disk
  shape is unchanged for channel conversations and needs no version bump: a DM
  is the entry that carries `user_ids`.
- The event queue is no longer narrowed to a single channel when DMs are
  served: a `/register` channel narrow is a conjunction and would silently
  exclude every DM.

## [0.3.0] - 2026-09-01

### Added

- **`"*"` in `channels` serves every channel the bot is subscribed to, and
  tracks it at runtime.** Adding the bot to a channel starts serving it within
  seconds — no config edit and no restart — and unsubscribing stops it; both
  are logged. The sentinel may stand alone or be mixed with explicit names and
  ids, which stay served regardless of subscription state. An empty `channels`
  list remains a fatal error. The relay registers the `subscription` and
  `stream` event types in that mode, and resyncs the set from
  `GET /users/me/subscriptions` on every queue registration, so the set cannot
  drift silently across the event gap a dead queue leaves behind.

### Changed

- The handler's channel allowlist is now a `ChannelSet` interface consulted per
  event (`internal/channels`), instead of a map snapshotted at boot. Configs
  that list channels explicitly behave exactly as before, including the
  single-channel event-queue narrow.

## [0.2.0] - 2026-09-01

### Added

- **Immediate acknowledgement by emoji reaction.** The instant a message is
  accepted for handling — mentioned *or* ambient — the relay reacts to it with
  `:eyes:` and removes the reaction when the turn ends. Zulip has no typing
  indicator, and a reaction is the only feedback that is instant, costs no
  message in the topic, and can be retracted even when the turn ends in
  silence. Configurable via `ack_emoji`; set it to `""` to disable. Reaction
  failures are logged and never fail a turn, and removal runs on a detached
  context so a cancelled or superseded turn still cleans up. `ack_emoji` is
  validated at load: Zulip's UI writes reactions as `:eyes:` but the API takes
  a bare `emoji_name`, and a colonised value would otherwise fail silently on
  every turn.
- **Early `Thinking…` placeholder on the ambient path.** An ambient turn used
  to post nothing at all until the agent's abstain verdict was in, which on a
  long turn meant minutes of silence. The verdict is knowable much sooner: the
  moment the streamed message text is non-empty and is no longer a prefix of
  the silent sentinel, a reply is certain. A new `sentinelWatch` sink observes
  the stream above acp-kit's `ValidatingSink` and puts the placeholder (and its
  spinner) up at that point. The answer still lands via the normal end-of-turn
  commit, so an abstaining turn still posts nothing.
- `deploy` and `update` skills (`skills/`), modelled on poe-acp's, defining
  the canonical deployment layout: binary in `~/.local/bin`, config/env/state
  under `~/.config/zulip-acp/`, supervision by a systemd user unit, logs to
  journald. The unit **must** set `Environment=PATH=%h/.local/bin:...`: systemd
  user units do not inherit the login shell PATH, so the relay would otherwise
  start, authenticate, resolve channels and then die with
  `exec: "fir": executable file not found in $PATH`. The deploy skill also
  documents the message gating rule (a new topic requires an @-mention;
  already-engaged topics do not) — a non-mention in a fresh topic is dropped
  silently with no log line, which is easily mistaken for a broken relay.
- `packaging/systemd/zulip-acp.service` — ready-to-install unit template.
- `docs/config.example.json`.
- README "Deployment" section.

### Changed

- Removed `BRIEF.md` and `REPORT.md` from the repository and from its whole
  history. They were agent build-session scaffolding — a task brief and a
  status report — not project documentation. Everything durable they recorded
  already lives in `docs/zulip-protocol-reference.md`, `docs/zulip-acp-design.md`
  and `BACKLOG.md`.
- `.gitignore` brought to parity with the sibling relays (`.env`, `.envrc`,
  `*.local.json`, `.DS_Store`, `/.fir/`, `*.test`).
- Skills moved from `.fir/skills/` to **`skills/`**, and `.fir/` is now ignored
  wholesale. Agent configuration is per-deployment, so the repository ships the
  content and each deployment wires it up locally. One line of global fir
  config does it — `{"skills": ["skills"]}` in `~/.config/fir/settings.json`,
  where relative paths resolve against the working directory, so `./skills/`
  is discovered in every project that has one. A `.fir/skills -> ../skills`
  symlink also works. Nothing agent-specific is tracked.

## [0.1.1] - 2026-08-31

### Changed

- The Homebrew tap push now authenticates with an ssh **write deploy key** on
  `kfet/homebrew-ai` (`HOMEBREW_TAP_SSH_KEY`) instead of a personal access
  token. A deploy key is scoped to one repository and does not expire, where a
  fine-grained PAT is account-wide, opaque once created, and capped at a
  one-year lifetime — it breaks silently, later. `skip_upload` keys off the
  new secret, so an unconfigured clone still skips the tap rather than failing
  the release.

### Fixed

- The Homebrew formula's `desc` said "HTTP relay between Poe server bots and
  ACP-speaking agents" — inherited verbatim when the release scaffolding was
  mirrored from `poe-acp`, and about to be published to a user-facing tap for
  the first time.

## [0.1.0] - 2026-08-30

### Added

- Initial release: a relay bridging a self-hosted Zulip server to an
  ACP-speaking coding agent (`fir --mode acp`) over stdio.
- `zulipproto.NarrowChannels`, which encodes two Zulip `/register` traps that
  both fail by silently delivering nothing: the channel operand must be a NAME,
  and narrow terms are a conjunction (so more than one channel cannot be
  narrowed at all — the queue is left unnarrowed and the channel allowlist
  filters).
- `internal/zulipproto`: HTTP Basic API client (send/edit/get messages,
  one-shot multipart uploads, stream resolution) plus the
  `POST /register` + `GET /events` long-poll runner with `last_event_id`
  cursor discipline, `BAD_EVENT_QUEUE_ID` re-registration, heartbeat
  liveness and jittered backoff.
- `internal/rollover`: a pure, surface-agnostic message splitter that
  keeps every posted message under Zulip's 10000 **code point**
  `MAX_MESSAGE_LENGTH` — Zulip truncates silently, so the relay counts
  for itself. Fence-aware (closes and reopens fenced code blocks with
  their language tag across a seal), line-boundary preferring, and
  never re-edits a sealed message.
- `internal/journal`: durable `(stream_id, topic)` → conversation-id
  alias map, so a topic rename migrates the session instead of
  orphaning it, plus the owned tail-message id used for crash backfill.
- `internal/handler`: inbound-event gating, ACP prompt dispatch, and a
  streaming sink that coalesces edits on a ~300ms tick.
- `internal/statusline`: Zulip-markdown renderer for the
  `dev.acp-kit.status-line/v1` mood/plan header.
- Outbox attachments: files the agent leaves in `<cwd>/outbox/` are uploaded
  at the end of the turn and linked from the answer.
- Output rescue: if a message cannot be posted inline — a closed edit window, a
  server hiccup, or Zulip refusing a legal-length body it cannot render — the
  whole transcript is uploaded as `answer.md` and linked, so no output is lost.
- A turn superseded by a follow-up reads as `*(superseded by your next
  message)*` rather than leaking `error: context canceled`.
- On startup any unsealed tail message the relay authored is marked
  `*(relay restarted — turn interrupted)*`.
- `test/live_test.go`: integration tests against a real server (`ZULIP_LIVE=1`)
  pinning silent truncation, code-point counting, edit throughput, upload
  round-trips and event-queue semantics. Excluded from the coverage gate.
- `docs/zulip-acp-design.md` and `docs/zulip-protocol-reference.md`.

[Unreleased]: https://github.com/kfet/zulip-acp/compare/v0.86.1...HEAD
[0.86.1]: https://github.com/kfet/zulip-acp/compare/v0.86.0...v0.86.1
[0.86.0]: https://github.com/kfet/zulip-acp/compare/v0.85.0...v0.86.0
[0.85.0]: https://github.com/kfet/zulip-acp/compare/v0.84.19...v0.85.0
[0.84.19]: https://github.com/kfet/zulip-acp/compare/v0.84.18...v0.84.19
[0.84.18]: https://github.com/kfet/zulip-acp/compare/v0.84.17...v0.84.18
[0.84.17]: https://github.com/kfet/zulip-acp/compare/v0.84.16...v0.84.17
[0.84.16]: https://github.com/kfet/zulip-acp/compare/v0.84.15...v0.84.16
[0.84.15]: https://github.com/kfet/zulip-acp/compare/v0.84.14...v0.84.15
[0.84.14]: https://github.com/kfet/zulip-acp/compare/v0.84.13...v0.84.14
[0.84.13]: https://github.com/kfet/zulip-acp/compare/v0.84.12...v0.84.13
[0.84.12]: https://github.com/kfet/zulip-acp/compare/v0.84.11...v0.84.12
[0.84.11]: https://github.com/kfet/zulip-acp/compare/v0.84.10...v0.84.11
[0.84.10]: https://github.com/kfet/zulip-acp/compare/v0.84.9...v0.84.10
[0.84.9]: https://github.com/kfet/zulip-acp/compare/v0.84.8...v0.84.9
[0.84.8]: https://github.com/kfet/zulip-acp/compare/v0.84.7...v0.84.8
[0.84.7]: https://github.com/kfet/zulip-acp/compare/v0.84.6...v0.84.7
[0.84.6]: https://github.com/kfet/zulip-acp/compare/v0.84.5...v0.84.6
[0.84.5]: https://github.com/kfet/zulip-acp/compare/v0.84.4...v0.84.5
[0.84.4]: https://github.com/kfet/zulip-acp/compare/v0.84.3...v0.84.4
[0.84.3]: https://github.com/kfet/zulip-acp/compare/v0.84.2...v0.84.3
[0.84.2]: https://github.com/kfet/zulip-acp/compare/v0.84.1...v0.84.2
[0.84.1]: https://github.com/kfet/zulip-acp/compare/v0.84.0...v0.84.1
[0.84.0]: https://github.com/kfet/zulip-acp/compare/v0.83.0...v0.84.0
[0.83.0]: https://github.com/kfet/zulip-acp/compare/v0.82.4...v0.83.0
[0.82.4]: https://github.com/kfet/zulip-acp/compare/v0.82.3...v0.82.4
[0.82.3]: https://github.com/kfet/zulip-acp/compare/v0.82.2...v0.82.3
[0.82.2]: https://github.com/kfet/zulip-acp/compare/v0.82.1...v0.82.2
[0.82.1]: https://github.com/kfet/zulip-acp/compare/v0.82.0...v0.82.1
[0.82.0]: https://github.com/kfet/zulip-acp/compare/v0.81.0...v0.82.0
[0.81.0]: https://github.com/kfet/zulip-acp/compare/v0.80.0...v0.81.0
[0.80.0]: https://github.com/kfet/zulip-acp/compare/v0.79.4...v0.80.0
[0.79.4]: https://github.com/kfet/zulip-acp/compare/v0.79.3...v0.79.4
[0.79.3]: https://github.com/kfet/zulip-acp/compare/v0.79.2...v0.79.3
[0.79.2]: https://github.com/kfet/zulip-acp/compare/v0.79.1...v0.79.2
[0.79.1]: https://github.com/kfet/zulip-acp/compare/v0.79.0...v0.79.1
[0.79.0]: https://github.com/kfet/zulip-acp/compare/v0.78.3...v0.79.0
[0.78.3]: https://github.com/kfet/zulip-acp/compare/v0.78.2...v0.78.3
[0.78.2]: https://github.com/kfet/zulip-acp/compare/v0.78.1...v0.78.2
[0.78.1]: https://github.com/kfet/zulip-acp/compare/v0.78.0...v0.78.1
[0.78.0]: https://github.com/kfet/zulip-acp/compare/v0.77.0...v0.78.0
[0.77.0]: https://github.com/kfet/zulip-acp/compare/v0.76.1...v0.77.0
[0.76.1]: https://github.com/kfet/zulip-acp/compare/v0.76.0...v0.76.1
[0.76.0]: https://github.com/kfet/zulip-acp/compare/v0.75.4...v0.76.0
[0.75.4]: https://github.com/kfet/zulip-acp/compare/v0.75.3...v0.75.4
[0.75.3]: https://github.com/kfet/zulip-acp/compare/v0.75.2...v0.75.3
[0.75.2]: https://github.com/kfet/zulip-acp/compare/v0.75.1...v0.75.2
[0.75.1]: https://github.com/kfet/zulip-acp/compare/v0.75.0...v0.75.1
[0.75.0]: https://github.com/kfet/zulip-acp/compare/v0.74.0...v0.75.0
[0.74.0]: https://github.com/kfet/zulip-acp/compare/v0.73.0...v0.74.0
[0.73.0]: https://github.com/kfet/zulip-acp/compare/v0.72.0...v0.73.0
[0.72.0]: https://github.com/kfet/zulip-acp/compare/v0.71.0...v0.72.0
[0.71.0]: https://github.com/kfet/zulip-acp/compare/v0.70.2...v0.71.0
[0.70.2]: https://github.com/kfet/zulip-acp/compare/v0.70.1...v0.70.2
[0.70.1]: https://github.com/kfet/zulip-acp/compare/v0.70.0...v0.70.1
[0.70.0]: https://github.com/kfet/zulip-acp/compare/v0.69.0...v0.70.0
[0.69.0]: https://github.com/kfet/zulip-acp/compare/v0.68.0...v0.69.0
[0.68.0]: https://github.com/kfet/zulip-acp/compare/v0.67.0...v0.68.0
[0.67.0]: https://github.com/kfet/zulip-acp/compare/v0.66.2...v0.67.0
[0.66.2]: https://github.com/kfet/zulip-acp/compare/v0.66.1...v0.66.2
[0.66.1]: https://github.com/kfet/zulip-acp/compare/v0.66.0...v0.66.1
[0.66.0]: https://github.com/kfet/zulip-acp/compare/v0.65.2...v0.66.0
[0.65.2]: https://github.com/kfet/zulip-acp/compare/v0.65.1...v0.65.2
[0.65.1]: https://github.com/kfet/zulip-acp/compare/v0.65.0...v0.65.1
[0.65.0]: https://github.com/kfet/zulip-acp/compare/v0.64.0...v0.65.0
[0.64.0]: https://github.com/kfet/zulip-acp/compare/v0.63.0...v0.64.0
[0.63.0]: https://github.com/kfet/zulip-acp/compare/v0.62.2...v0.63.0
[0.62.2]: https://github.com/kfet/zulip-acp/compare/v0.62.1...v0.62.2
[0.62.1]: https://github.com/kfet/zulip-acp/compare/v0.62.0...v0.62.1
[0.62.0]: https://github.com/kfet/zulip-acp/compare/v0.61.3...v0.62.0
[0.61.3]: https://github.com/kfet/zulip-acp/compare/v0.61.2...v0.61.3
[0.61.2]: https://github.com/kfet/zulip-acp/compare/v0.61.1...v0.61.2
[0.61.1]: https://github.com/kfet/zulip-acp/compare/v0.61.0...v0.61.1
[0.61.0]: https://github.com/kfet/zulip-acp/compare/v0.60.2...v0.61.0
[0.60.2]: https://github.com/kfet/zulip-acp/compare/v0.60.1...v0.60.2
[0.60.1]: https://github.com/kfet/zulip-acp/compare/v0.60.0...v0.60.1
[0.60.0]: https://github.com/kfet/zulip-acp/compare/v0.59.0...v0.60.0
[0.59.0]: https://github.com/kfet/zulip-acp/compare/v0.58.1...v0.59.0
[0.58.1]: https://github.com/kfet/zulip-acp/compare/v0.58.0...v0.58.1
[0.58.0]: https://github.com/kfet/zulip-acp/compare/v0.57.1...v0.58.0
[0.57.1]: https://github.com/kfet/zulip-acp/compare/v0.57.0...v0.57.1
[0.57.0]: https://github.com/kfet/zulip-acp/compare/v0.56.1...v0.57.0
[0.56.1]: https://github.com/kfet/zulip-acp/compare/v0.56.0...v0.56.1
[0.56.0]: https://github.com/kfet/zulip-acp/compare/v0.55.1...v0.56.0
[0.55.1]: https://github.com/kfet/zulip-acp/compare/v0.55.0...v0.55.1
[0.55.0]: https://github.com/kfet/zulip-acp/compare/v0.54.0...v0.55.0
[0.54.0]: https://github.com/kfet/zulip-acp/compare/v0.53.0...v0.54.0
[0.53.0]: https://github.com/kfet/zulip-acp/compare/v0.52.0...v0.53.0
[0.52.0]: https://github.com/kfet/zulip-acp/compare/v0.51.0...v0.52.0
[0.51.0]: https://github.com/kfet/zulip-acp/compare/v0.50.0...v0.51.0
[0.50.0]: https://github.com/kfet/zulip-acp/compare/v0.49.0...v0.50.0
[0.49.0]: https://github.com/kfet/zulip-acp/compare/v0.48.0...v0.49.0
[0.48.0]: https://github.com/kfet/zulip-acp/compare/v0.47.1...v0.48.0
[0.47.1]: https://github.com/kfet/zulip-acp/compare/v0.47.0...v0.47.1
[0.47.0]: https://github.com/kfet/zulip-acp/compare/v0.46.0...v0.47.0
[0.46.0]: https://github.com/kfet/zulip-acp/compare/v0.45.0...v0.46.0
[0.45.0]: https://github.com/kfet/zulip-acp/compare/v0.44.0...v0.45.0
[0.44.0]: https://github.com/kfet/zulip-acp/compare/v0.43.2...v0.44.0
[0.43.2]: https://github.com/kfet/zulip-acp/compare/v0.43.1...v0.43.2
[0.43.1]: https://github.com/kfet/zulip-acp/compare/v0.43.0...v0.43.1
[0.43.0]: https://github.com/kfet/zulip-acp/compare/v0.42.0...v0.43.0
[0.42.0]: https://github.com/kfet/zulip-acp/compare/v0.41.0...v0.42.0
[0.41.0]: https://github.com/kfet/zulip-acp/compare/v0.40.1...v0.41.0
[0.40.1]: https://github.com/kfet/zulip-acp/compare/v0.40.0...v0.40.1
[0.40.0]: https://github.com/kfet/zulip-acp/compare/v0.39.3...v0.40.0
[0.39.3]: https://github.com/kfet/zulip-acp/compare/v0.39.2...v0.39.3
[0.39.2]: https://github.com/kfet/zulip-acp/compare/v0.39.1...v0.39.2
[0.39.1]: https://github.com/kfet/zulip-acp/compare/v0.39.0...v0.39.1
[0.39.0]: https://github.com/kfet/zulip-acp/compare/v0.38.0...v0.39.0
[0.38.0]: https://github.com/kfet/zulip-acp/compare/v0.37.0...v0.38.0
[0.37.0]: https://github.com/kfet/zulip-acp/compare/v0.36.0...v0.37.0
[0.36.0]: https://github.com/kfet/zulip-acp/compare/v0.35.7...v0.36.0
[0.35.7]: https://github.com/kfet/zulip-acp/compare/v0.35.6...v0.35.7
[0.35.6]: https://github.com/kfet/zulip-acp/compare/v0.35.5...v0.35.6
[0.35.5]: https://github.com/kfet/zulip-acp/compare/v0.35.4...v0.35.5
[0.35.4]: https://github.com/kfet/zulip-acp/compare/v0.35.3...v0.35.4
[0.35.3]: https://github.com/kfet/zulip-acp/compare/v0.35.2...v0.35.3
[0.35.2]: https://github.com/kfet/zulip-acp/compare/v0.35.1...v0.35.2
[0.35.1]: https://github.com/kfet/zulip-acp/compare/v0.35.0...v0.35.1
[0.35.0]: https://github.com/kfet/zulip-acp/compare/v0.34.0...v0.35.0
[0.34.0]: https://github.com/kfet/zulip-acp/compare/v0.33.0...v0.34.0
[0.33.0]: https://github.com/kfet/zulip-acp/compare/v0.32.0...v0.33.0
[0.32.0]: https://github.com/kfet/zulip-acp/compare/v0.31.3...v0.32.0
[0.31.3]: https://github.com/kfet/zulip-acp/compare/v0.31.2...v0.31.3
[0.31.2]: https://github.com/kfet/zulip-acp/compare/v0.31.0...v0.31.2
[0.31.0]: https://github.com/kfet/zulip-acp/compare/v0.30.1...v0.31.0
[0.30.1]: https://github.com/kfet/zulip-acp/compare/v0.30.0...v0.30.1
[0.30.0]: https://github.com/kfet/zulip-acp/compare/v0.29.3...v0.30.0
[0.29.3]: https://github.com/kfet/zulip-acp/compare/v0.29.2...v0.29.3
[0.29.2]: https://github.com/kfet/zulip-acp/compare/v0.29.1...v0.29.2
[0.29.1]: https://github.com/kfet/zulip-acp/compare/v0.29.0...v0.29.1
[0.29.0]: https://github.com/kfet/zulip-acp/compare/v0.28.1...v0.29.0
[0.28.1]: https://github.com/kfet/zulip-acp/compare/v0.28.0...v0.28.1
[0.28.0]: https://github.com/kfet/zulip-acp/compare/v0.27.0...v0.28.0
[0.27.0]: https://github.com/kfet/zulip-acp/compare/v0.26.1...v0.27.0
[0.26.1]: https://github.com/kfet/zulip-acp/compare/v0.26.0...v0.26.1
[0.26.0]: https://github.com/kfet/zulip-acp/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/kfet/zulip-acp/compare/v0.24.0...v0.25.0
[0.24.0]: https://github.com/kfet/zulip-acp/compare/v0.23.0...v0.24.0
[0.23.0]: https://github.com/kfet/zulip-acp/compare/v0.22.4...v0.23.0
[0.22.4]: https://github.com/kfet/zulip-acp/compare/v0.22.3...v0.22.4
[0.22.3]: https://github.com/kfet/zulip-acp/compare/v0.22.2...v0.22.3
[0.22.2]: https://github.com/kfet/zulip-acp/compare/v0.22.1...v0.22.2
[0.22.1]: https://github.com/kfet/zulip-acp/compare/v0.22.0...v0.22.1
[0.22.0]: https://github.com/kfet/zulip-acp/compare/v0.21.0...v0.22.0
[0.21.0]: https://github.com/kfet/zulip-acp/compare/v0.20.1...v0.21.0
[0.20.1]: https://github.com/kfet/zulip-acp/compare/v0.20.0...v0.20.1
[0.20.0]: https://github.com/kfet/zulip-acp/compare/v0.19.1...v0.20.0
[0.19.1]: https://github.com/kfet/zulip-acp/compare/v0.19.0...v0.19.1
[0.19.0]: https://github.com/kfet/zulip-acp/compare/v0.18.1...v0.19.0
[0.18.1]: https://github.com/kfet/zulip-acp/compare/v0.18.0...v0.18.1
[0.18.0]: https://github.com/kfet/zulip-acp/compare/v0.17.1...v0.18.0
[0.17.1]: https://github.com/kfet/zulip-acp/compare/v0.17.0...v0.17.1
[0.17.0]: https://github.com/kfet/zulip-acp/compare/v0.16.3...v0.17.0
[0.16.3]: https://github.com/kfet/zulip-acp/compare/v0.16.2...v0.16.3
[0.16.2]: https://github.com/kfet/zulip-acp/compare/v0.16.1...v0.16.2
[0.16.1]: https://github.com/kfet/zulip-acp/compare/v0.16.0...v0.16.1
[0.16.0]: https://github.com/kfet/zulip-acp/compare/v0.15.0...v0.16.0
[0.15.0]: https://github.com/kfet/zulip-acp/compare/v0.14.0...v0.15.0
[0.14.0]: https://github.com/kfet/zulip-acp/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/kfet/zulip-acp/compare/v0.12.1...v0.13.0
[0.12.1]: https://github.com/kfet/zulip-acp/compare/v0.12.0...v0.12.1
[0.12.0]: https://github.com/kfet/zulip-acp/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/kfet/zulip-acp/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/kfet/zulip-acp/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/kfet/zulip-acp/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/kfet/zulip-acp/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/kfet/zulip-acp/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/kfet/zulip-acp/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/kfet/zulip-acp/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/kfet/zulip-acp/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/kfet/zulip-acp/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/kfet/zulip-acp/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/kfet/zulip-acp/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/kfet/zulip-acp/releases/tag/v0.1.0
