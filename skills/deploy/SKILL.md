---
name: deploy
description: Deploy zulip-acp to a host as a systemd/launchd service that relays a Zulip realm's channels to spawned ACP agents. Covers the canonical file layout, the dial-out (no-funnel) model, secrets, and end-to-end verification.
---

# Deploy Skill

Deploy `zulip-acp` to a host where it relays one **Zulip realm** to ACP agents.
Unlike `poe-acp`, the relay **dials out**: it long-polls the Zulip
`GET /api/v1/events` queue over HTTPS and posts replies back with the bot's API
key. **There is no inbound HTTP listener, no port to open, and no Tailscale
Funnel** — the host needs only outbound reachability to the Zulip site. That is
the whole reason a tailnet-only Zulip works as a surface.

**Agent process model.** The relay spawns **one long-lived ACP agent process**
(`fir --mode acp`, ...) shared by every conversation. A Zulip **topic** maps to
an ACP **session** and to its own cwd — *not* its own process. The topic string
*is* the session id (no thread-id mapping table; topics can even be renamed).
Consequence: replacing the agent binary on disk changes nothing for running
conversations — you must restart the service to pick it up.

## Canonical file layout (do not deviate — this is the whole point of this skill)

```
~/.local/bin/zulip-acp                        # binary, on PATH; first install from
                                              # install.sh/brew, upgrades via
                                              # `zulip-acp update` or converge
~/.config/zulip-acp/config.json               # site, bot_email, channels, agent_cmd, state_dir
~/.config/zulip-acp/env                        # ZULIP_API_KEY=...   (mode 0600)
~/.config/zulip-acp/state/                     # per-conversation state + journal.json
~/.config/systemd/user/zulip-acp.service       # supervisor unit (Linux)
```

Logs go to journald (`journalctl --user -u zulip-acp`), **not** to hand-rotated
`relay.log*` files. Never run the relay as a bare `./zulip-acp` from a checkout
or a home-root folder: the binary belongs on PATH, config under `~/.config`,
state under the config dir, supervision to systemd.

Multi-bot on one host: give each its own `~/.config/zulip-acp/bot-<name>/`
(config.json + env + state/) and a `zulip-acp-<name>.service` unit, exactly like
poe-acp's multi-bot layout.

## Confirm with the user before acting

1. **Host** — ssh target (`user@host`), or `local`.
2. **Zulip site** — realm base URL, e.g. `https://zulip.example.ts.net`.
3. **Bot** — a Zulip **generic bot**: its `bot_email` and API key. Create under
   Zulip → Settings → Personal/Org → Bots. The key lands in `ZULIP_API_KEY`.
4. **Channels** — comma-separated channel **names** the bot serves. The bot must
   be *subscribed* to each. An empty list is a deliberate fatal error (a relay
   that answers in every channel of a realm is a footgun).
5. **ACP agent command** — default `fir --mode acp`.

## Steps

### 1. Ship the binary

A **first** install is the one moment there is nothing on the host yet to
update itself. It is still not a hand-placed binary: `install.sh` resolves the
release over the GitHub API, verifies its sha256 against `checksums.txt`, and
installs it atomically — the same asset, the same verification, the same
naming as `zulip-acp update`.

```bash
ssh <host> 'curl -fsSL https://raw.githubusercontent.com/kfet/zulip-acp/main/install.sh \
              | BIN_DIR=$HOME/.local/bin sh'
```

**Pass `BIN_DIR` explicitly.** The script defaults to `/usr/local/bin` when
that is writable, and everything else here — the unit's `ExecStart`, converge's
path resolution, the update skill's version probe — is hard-wired to
`~/.local/bin/zulip-acp`. `VERSION=vX.Y.Z` pins a release.

On macOS, prefer the tap:

```bash
ssh <host> 'brew install kfet/ai/zulip-acp'
```

> **Rate limits, not permissions.** `kfet/zulip-acp` is public — both
> `install.sh` and `brew install` work with no token. But GitHub's
> *unauthenticated* API limit is per IP address, so a fleet behind one NAT can
> exhaust it and get a **403 that reads like an auth failure**. With `gh`
> logged in on the host, `$(gh auth token)` inside the single quotes expands
> there:
>
> ```bash
> ssh <host> 'curl -fsSL https://raw.githubusercontent.com/kfet/zulip-acp/main/install.sh \
>               | GITHUB_TOKEN=$(gh auth token) BIN_DIR=$HOME/.local/bin sh'
> ```
>
> With `gh` only on **your** machine, expand it locally and send it in:
> `TOK=$(gh auth token); ssh <host> "curl -fsSL … | GITHUB_TOKEN=$TOK BIN_DIR=\$HOME/.local/bin sh"`.

**Every subsequent upgrade is `zulip-acp update` on the host, or converge for
a fleet host with a fleet registry spec — never another hand-placed
binary.** See the `update` skill; it owns the upgrade order. Converge runs on
the target host itself — it uses no ssh when the spec names the machine it
runs on. Converge swaps the binary with `zulip-acp update --binary
<path> --no-reload`, then does ONE recycle per unit (`reload`; `restart` only
when the unit file changed) and verifies the running image. A reload re-execs
with the OLD argv and environment, so a unit change always needs a restart.

Add the host to the fleet registry while you are here (the spec holds only
what differs from `distro.json`): a spec plus `dist.lock` is what
makes `scripts/converge.sh <bot> --apply` able to hold it at a known state.
The spec declares **requirements** (an optional `"require": {"zulip_acp":
">=X.Y.Z", "fir": ">=X.Y.Z"}`); `dist.lock` records the **resolution** of
those requirements as `>=X.Y.Z` floors. `--tot` is the only writer (see the
update skill, **dist.lock**); `--apply` hard-fails offline when the lock
violates this host's `require`.

### 2. Confirm the ACP agent is on the host PATH

```bash
ssh <host> 'command -v fir && fir --version'
```

### 3. Install config + secret

```bash
ssh <host> 'mkdir -p ~/.config/zulip-acp/state'
```

Write `~/.config/zulip-acp/config.json`:

```json
{
  "site": "https://zulip.example.ts.net",
  "bot_email": "fir-relay-bot@zulip.example.ts.net",
  "channels": ["fleet"],
  "ambient_channels": [],
  "autotopic_channels": [],
  "agent_cmd": ["fir", "--mode", "acp"],
  "state_dir": "/home/<you>/.config/zulip-acp/state",
  "hide_thinking": false
}
```

`"channels": ["*"]` instead of a list serves every channel the bot is
subscribed to, and follows subscription changes at runtime — adding the bot to
a channel starts serving it with no config edit and no restart. An empty list
is still a fatal error.

`ambient_channels` (names or ids, a subset of the served set — an empty list or
an absent key is fine) lists channels that behave like DMs: **every** message
is addressed, so the first message of a fresh topic summons the relay with no
@-mention. Everywhere else the mention gate below still applies. Use it for a
dedicated single-purpose channel; do not use it for a busy general channel.

`autotopic_channels` (same shape) lists channels where a message posted to
**general chat** — Zulip 11's empty topic — is moved to a topic named after it
before the relay answers, so conversations do not pile up in one shared feed.
The bot needs permission to move messages within a channel
(`can_move_messages_between_topics_group`); without it the
relay logs the refusal and answers in general chat.

Write `~/.config/zulip-acp/env` (mode **0600**):

```
ZULIP_API_KEY=<bot-api-key>
```

```bash
ssh <host> 'chmod 600 ~/.config/zulip-acp/env'
```

Sanity-check what the binary will actually resolve:

```bash
ssh <host> '~/.local/bin/zulip-acp --config ~/.config/zulip-acp/config.json --print-paths'
```

### 4. Install the service (Linux: systemd user unit)

`zulip-acp` is a plain long-poll client — **no sd_notify and no master/worker
supervisor** (that shim is poe-acp-only). It is a `Type=simple` service.

Since v0.12.0 it does support a **graceful reload**: `systemctl --user reload`
sends SIGHUP, and the process stops polling, drains in-flight turns (up to
30m), then re-execs in place handing its Zulip event queue to the new binary —
so nothing posted during the swap is lost, and the MainPID does not change.
Prefer `reload` over `restart` for a version cutover. Two caveats: the
**running** process must already be ≥ v0.12.0 for SIGHUP to mean this (a binary
older than that has no such handler, so the first cutover onto v0.12.0+ must be
a plain `restart`), and `restart` is still a hard restart — an in-flight turn is
dropped, though conversation state is on disk and Zulip re-delivers, so the next
event redrives it. Keep hard restarts for quiet moments where you can.

Write `~/.config/systemd/user/zulip-acp.service`:

```ini
[Unit]
Description=zulip-acp (fir fleet relay)
After=network-online.target
Wants=network-online.target

[Service]
# systemd user units do NOT inherit your login shell PATH. The ACP agent
# (fir) lives in ~/.local/bin, so it MUST be set explicitly, or the relay
# starts, authenticates, resolves channels - and then dies with
#   agent start: start agent: exec: "fir": executable file not found in $PATH
# looping on Restart=on-failure. Hit for real on the first deployment.
Environment=PATH=%h/.local/bin:/usr/local/bin:/usr/bin:/bin
EnvironmentFile=%h/.config/zulip-acp/env
ExecStart=%h/.local/bin/zulip-acp --config %h/.config/zulip-acp/config.json
# Graceful version swap: drain in-flight turns, then re-exec in place.
ExecReload=/bin/kill -HUP $MAINPID
Restart=on-failure
RestartSec=2s
# Memory pressure: agent sessions inherit this score, so the kernel kills a
# big agent session before anything else on the box. OOMPolicy=continue keeps
# the relay running when one child is OOM-killed (the default stops the unit).
OOMScoreAdjust=500
OOMPolicy=continue

[Install]
WantedBy=default.target
```

Enable + start + survive logout:

```bash
ssh <host> 'systemctl --user daemon-reload && \
  systemctl --user enable --now zulip-acp && \
  loginctl enable-linger $USER'
```

macOS: a launchd user agent, same shape as poe-acp's `deploy` skill — wrap in
`sh -c 'set -a; . ~/.config/zulip-acp/env; set +a; exec /opt/homebrew/bin/zulip-acp --config ~/.config/zulip-acp/config.json'`,
set `PATH` to include the agent binary dir, `RunAtLoad`+`KeepAlive` true.

### 4b. Build throttle (converge installs it; idempotent)

Why: parallel worktree agents each ran `make all` at full width. The box
went to load 34 on 4 cores and the relay stopped answering chat. The relay
must win the CPU over agent builds.

`scripts/converge.sh` installs these files from `scripts/throttle/` on every
host. A host that has them already stays byte-for-byte unchanged.

| File | Linux | macOS |
|---|---|---|
| `~/.config/systemd/user/agents.slice` (`CPUWeight=20 IOWeight=20 MemoryHigh=60% MemorySwapMax=2G`) | yes | no (no slice) |
| `~/.config/systemd/user/<unit>.service.d/priority.conf` (`CPUWeight=1000 IOWeight=1000`) | yes | no |
| `~/.local/bin/make` wrapper | `make.linux` | `make.darwin` |

A slice or drop-in change needs only `systemctl --user daemon-reload`; it
never restarts the relay. The fir `wt` skill starts worktree agents in
`agents.slice` (a separate fir change); this repo only installs the slice.

The wrapper queues top-level builds into `MAKE_SLOTS` slots (default 2),
sets `-j` and `GOFLAGS=-p` to a fixed share (`nproc / MAKE_SLOTS`, not
load-based), and runs the build at low priority. The top level passes
`MAKE=<wrapper>` and exports `MAKE_WRAP_J`, so a nested `$(MAKE)`
(`MAKELEVEL` set) takes no slot but its `-j` is capped at the same share.
`MAKE_WRAP=0` goes straight to the real make. Bench: 2 concurrent fir `make all` at nice 19 kept chat p99
latency at 4 ms, so keep the default of 2.

macOS differences (`make.darwin`, tested on a real Mac): the real make is the
next `make` on `PATH` after the wrapper; cores from `sysctl -n hw.ncpu`; load
from `sysctl -n vm.loadavg`; slots in `$TMPDIR`; `taskpolicy -b` instead of
nice+ionice. The slot lock is a kernel `flock(2)` lock: `flock(1)` if it is
installed, else perl's `flock` on the same fd. A killed build releases its
slot automatically — no stale lock files.

### 5. Verify end-to-end (do NOT trust the process being up)

```bash
ssh <host> 'systemctl --user is-active zulip-acp'          # active
ssh <host> 'journalctl --user -u zulip-acp -n 30 --no-pager'  # event queue registered, channels resolved
```

### The gating rule you MUST know before testing

`handler.handleMessage` gates every message:

```go
addressed := h.cfg.Channels.Ambient(m.StreamID) || h.mentioned(text)
existing, engaged := h.cfg.Journal.Lookup(key)   // skipped for a lobby message
if !addressed && !engaged { return }   // silent: no log line, no reply
```

- In a **new** topic the bot must be **@-mentioned** (`@**<bot-full-name>**`)
  to be summoned — unless the channel is in `ambient_channels`, where every
  message is addressed.
- In a topic it is **already engaged in** (present in `state/journal.json`) it
  answers plain messages with no mention.
- In an `autotopic_channels` channel, **general chat is a lobby**: whatever the
  journal holds for it is not engagement, so every addressed general-chat
  message is named and moved to its own topic, every time.
- A non-mention in a fresh topic is dropped **silently** - no journal line at
  all. Do not read that as a broken relay: it is the designed behaviour, and it
  is the single easiest way to waste an hour "debugging" a healthy deploy.

Two probes give full coverage - one proves the relay works, the other proves
migrated state was actually read:

```bash
Z=<site>; A="<your-email>:<your-api-key>"; C=fleet; BOT="fir-relay"
T="deploy smoke $(date +%s)"

# A) NEW topic -> MUST @-mention, else it is silently ignored
curl -sS -u "$A" "$Z/api/v1/messages" -d type=stream -d "to=$C" \
  --data-urlencode "topic=$T" \
  --data-urlencode "content=@**$BOT** run this and reply with ONLY the raw output: echo OK-\$(hostname)" >/dev/null

# B) EXISTING engaged topic -> no mention needed; proves journal/state was read
curl -sS -u "$A" "$Z/api/v1/messages" -d type=stream -d "to=$C" \
  --data-urlencode "topic=<a topic already in state/journal.json>" \
  --data-urlencode "content=ping" >/dev/null

sleep 30
# NOTE: -G is required, else curl POSTs the params and the read returns no messages
curl -sS -u "$A" -G "$Z/api/v1/messages" --data-urlencode anchor=newest \
  -d num_before=5 -d num_after=0 -d apply_markdown=false \
  --data-urlencode "narrow=[{\"operator\":\"channel\",\"operand\":\"$C\"},{\"operator\":\"topic\",\"operand\":\"$T\"}]" \
  | python3 -c 'import sys,json;[print(m["sender_full_name"],"|",m["content"][:80]) for m in json.load(sys.stdin)["messages"]]'
```

Expect a real reply to (A) containing the executed output, and a reply to (B)
with no mention. `journalctl` should show
`handler: new conversation <id> in #<channel> > "<topic>"` for (A). Note Zulip
anonymises sender emails (`user8@...`) when email visibility is restricted -
match on `sender_full_name`, not the address.

### 6. Retire any old deployment

If a previous bare-process deploy exists (e.g. `~/zulip-acp/` with a committed
binary and `relay.log*`), migrate its `state/` into `~/.config/zulip-acp/state`
**before** first start (preserves conversation continuity), then remove the old
dir once the systemd service is verified live.

## A sealed work relay

When the relay runs on a work machine and talks to a server that must not
see work text, seal its channel (`sealed_channels`). Follow
`docs/sealed-channels.md` in this repo: make a device for the relay, put
its public key in the stream descriptor with the edge's (pass the
descriptor out of band, never through the server), give the channel by id in the relay config, and check the
start log for `channel <id> is SEALED`. Keep the device key in hardware, never
as a plain file: `seal.device.backend` `se` (Secure Enclave) on a Mac,
`tpm` on Linux — see "Device backends" in that doc — and set
`seal.required`. Hosts, channel ids, owner ids and
key paths come from the operator: never write them into this repo.

## Realm one-time settings (bite once, documented forever)

- **Message length**: Zulip truncates content past **10,000 chars silently**
  (returns success, appends `[message truncated]`). The relay rolls over across
  multiple messages; nothing to configure, but know the ceiling.
- **Edit window**: a fresh realm defaults `Settings → Organization → Message
  editing` to a finite window (e.g. 600s). The relay streams by *editing* one
  message, so a turn longer than the window starts failing edits with 400. Set
  **"Allow message editing" with no time limit** (or a very large one) for the
  bot's realm.
- **Push**: self-hosted Zulip cannot push to iOS directly; it registers with the
  Zulip bouncer, which sees metadata. This is a policy decision — the relay takes
  no position. Leave push off unless the user opts in.

## Finish on the FLEET, not on one host

**A deploy is done when the fleet is converged, not when a host is.** This relay
is listed in the shared fleet bot registry (`~/sync/shared/fleet/bots/<name>.json`).
That registry is shared across all three relays and belongs to none of
them; deploying is this repo's job, above. Close every
release/deploy/update with the read-only sweep:

```bash
~/sync/shared/fleet/fleet.sh status        # runs from any host
```

It reports every relay instance on every host — poe-acp, slack-acp and
zulip-acp — with wanted vs **running** version (read from the live process,
never the on-disk binary) and drift. Do not say "released" or "deployed" until
the `bot-a` row is `ok`. Paste the output into your reply.

Nothing to bump after a release: the sweep takes this relay's wanted
version from its latest git tag, so cutting the tag IS the declaration.
(An instance can hold back with `.pin` in its registry entry, which
requires a `.notes` reason.)

**`.pin` is NOT subsumed by a spec's `require` block, and stays.** They answer
different questions in different systems. `require` is this repo's, per bot
spec, and constrains *resolution*: what `--tot` may write into `dist.lock` and
what `--apply` will accept — a floor ("this host needs at least X"). `.pin` is
read by the shared fleet sweep, per *instance*, and overrides the sweep's
**wanted** version for all three relays — a ceiling, held by a host that must
stay behind the tag for a stated reason. `fleet.sh` ignores `require`, so a
`require` cannot hold an instance back in the sweep, and a `.pin` cannot stop
converge applying a lock. Removing either would lose a real capability.

Canonical note: `~/sync/shared/docs/notes/relays.md` (on a bot host:
`~/.local/state/poe-acp/notes/fleet/docs/notes/relays.md`).

### Two traps this sweep exists to catch

- **Never infer presence from a binary or a glob.** Every fleet host runs zsh,
  where `ls ~/.local/bin/*-acp` **aborts the whole command** when it matches
  nothing — and the empty output reads as "not installed". That is how a live
  `slack-acp` was declared absent. Ask the supervisor:
  `systemctl --user list-units --type=service --all --no-legend --plain | awk '$1 ~ /acp/'`
  or `launchctl list | awk '$3 ~ /acp/'`. Match the unit **name**, not the
  Description.
- **A repo can have two live clones and you will release from the stale one.**
  `git fetch origin`, then `git status -sb` and read *ahead/behind*, before you
  trust any clone. Release from the clone on the host that RUNS the relay —
  `host-a`, the only host that runs it. (2026-09-04: a `zulip-acp` release cut from the stale host-b
  clone produced two different v0.14.0s.)


## Restore a relay from backup

The relay rebuilds `state/journal.json` from the per-conversation sidecars
(`state/convs/<id>/.conv.json`) on every start. The code that does this runs
on every normal start, so restore needs no special tool. Do these steps only:

1. Stop the relay unit.
2. Unpack the relay state dir (`~/.config/zulip-acp/state/`, including
   `convs/`) to its usual path. If `journal.json` is lost, that is OK.
3. Unpack the fir session dirs to `~/.config/fir/sessions/`. Their names are
   `--<encoded path of state/convs/<id>>--`. Do not move them into the relay
   state dir.
4. Start the relay unit.
5. Check the log for `journal: adopted N conversations`. N is the number of
   conversations that were not in the journal. With a full journal N is 0.

## Pitfalls

- **Bare-process deploy** — the classic mistake: `./zulip-acp --config config.json`
  from `~/zulip-acp/`. No supervision (dies on reboot), binary committed in home,
  hand-rotated logs, state buried in a home-root folder. Use the canonical layout.
- **Channel not subscribed** — the bot must be *subscribed* to every served
  channel or its events never arrive. Subscribe the bot, don't just name it.
- **Stale binary shadowing** — verify the version the service execs by absolute
  path (`~/.local/bin/zulip-acp --version`) or the running image
  (`readlink /proc/<pid>/exe`), not a bare `zulip-acp --version` that PATH may
  resolve to a checkout copy.
- **Hand-placed upgrades** — after the first install, never `cp`/`scp` a binary
  onto a host again. `zulip-acp update` does the atomic swap safely, and a
  fleet host must go through `scripts/converge.sh` so `dist.lock` stays true.
- **state_dir in config vs `--state-dir`** — if both are set the flag wins. Keep
  state under `~/.config/zulip-acp/state`; never leave it defaulting into a cwd.

## Handoff checklist

- [ ] `~/.local/bin/zulip-acp --version` is the intended release.
- [ ] `~/.config/zulip-acp/{config.json,env,state}` present; `env` is mode 0600.
- [ ] `--print-paths` shows the expected site, channels, state dir, agent cmd.
- [ ] systemd user unit enabled + `loginctl enable-linger`.
- [ ] Real message into a served channel round-trips to an agent reply.
- [ ] Realm edit window is unlimited; 10k truncation understood.
- [ ] Any old bare-process deploy retired, state migrated first.
- [ ] Instance is listed in `~/sync/shared/fleet/bots/`.
- [ ] **`fleet.sh status` run, and the `bot-a` row is `ok`.**
