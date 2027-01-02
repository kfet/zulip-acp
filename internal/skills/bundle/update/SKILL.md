---
builtin: true
name: update
description: Update zulip-acp on a host, or recycle a running relay. The upgrade verb is `zulip-acp update` (self-update with an atomic swap), or `scripts/converge.sh` for a fleet host — never a hand-placed binary. Covers the graceful SIGHUP reload (drain in-flight turns, then re-exec in place — no lost messages), when a hard restart is still required, and how to reload the relay you are yourself running inside.
---

# Update Skill

Upgrade `zulip-acp` on **one** host and recycle it, or just recycle a running
relay. See the `deploy` skill for the canonical file layout; this skill owns the
upgrade/recycle mechanics.

> **Fleet hosts: converge is the only sanctioned way to touch a host.** For a
> bot with a spec in the fleet registry (`$FLEET_BOTS_DIR`, default `~/sync/shared/fleet/bots/<name>.json`), version moves go through the lock:
> `scripts/converge.sh --tot` (rewrites `dist.lock`; commit + push), then
> `scripts/converge.sh <bot> --apply` per host (see **dist.lock** below). Everywhere else the verb is
> `zulip-acp update`. **Never place a binary by hand** — no `cp`, no staged
> `.new` file, no `mv` into `~/.local/bin`.


> **From chat:** an owner (`update_owner_ids`) can send `!update` (fir + relay),
> `!update fir`, `!update relay`, `!update --check`, or `!update fir --rollback`.
> It updates on disk, then does the same graceful SIGHUP reload described below
> and reports the version change in the topic afterwards. `--force` cancels
> in-flight turns first. On a fleet host (`fleet_managed` / `fleet_lock_file` /
> `update_converge_cmd`) every form except `--check` runs `update_converge_cmd`
> instead — for host-a, `scripts/chat-update.sh bot-a`: pull, `--tot`, commit
> and push `dist.lock` if a version moved, `bot-a --apply`. The topic gets
> the old → new versions and the `dist.lock` change, or "already up to date"
> with the version table. A fleet host with no converge command refuses, and
> `--rollback` is refused there (write an exact `=X.Y.Z` in `dist.lock` instead).

> **Auto-update (`auto_update`, acp-kit/autoupdate).** With `update_owner_ids`
> set, the relay checks for a release every ~6h. Modes: `off`, `notify`,
> `stage` (default: download + sha-verify first), `auto` (no prompt; refused on
> a fleet host). The owners get ONE DM, edited in place: `:package: zulip-acp vX
> staged, sha verified (running vY)` + up to 3 changelog lines (breaking first),
> with reactions :check: apply when idle · :clock: tomorrow · :no_entry: skip
> version. Only `update_owner_ids` reactions count. The apply waits for idle and
> `auto_update_quiet_hours` (`"HH:MM-HH:MM"`), keeps `zulip-acp.prev`, then does
> the graceful reload. The new image must resume its queue and complete a Zulip +
> agent round-trip within 2 min, or it restores `.prev`, blocks that version,
> reloads, and the DM says "rolled back: <reason>"; automatic applies then stop
> until an owner approves one. Max one automatic apply per 24h; one reminder after
> 72h, then silence. A release whose notes say `requires fir >= X` updates fir in
> the same reload. On a fleet host the offer is `dist.lock` drift ("lock wants vX,
> running vY") and :check: runs `update_converge_cmd`. `!update --check` shows the
> pending offer. State: `<state_dir>/autoupdate.json`.

## dist.lock — who writes it, when, what

- **Who:** only `scripts/converge.sh --tot`. You run it by hand, or `!update`
  runs it (`scripts/chat-update.sh`). Do not hand-edit a version.
- **When:** before a fleet `--apply` that must pick up a new release. Run it
  again just before `--apply` if a release landed after the last `--tot`.
- **What:** a floor. `"zulip_acp": ">=X.Y.Z"`, `"fir": ">=X.Y.Z"`;
  `fir-exts` is a git rev.
- **Converge:** a host that satisfies the entry stays (never downgraded). A
  host below it updates to the newest release that satisfies it.
- **Exact pin:** `X.Y.Z` or `=X.Y.Z` — the one hand edit, only to hold the
  fleet on a version. Say why in the commit.
- **Spec `require`** (e.g. `"fir": ">=1.59.0 <2.0.0"`) limits what `--tot` may
  write. Edit it to hold back or to force a minimum, then `--tot`.
- **Steps:** `--tot` → commit + push `dist.lock` → `converge.sh <bot> --apply`.

## reload vs restart — pick the right verb

> **`systemctl --user reload zulip-acp` is the default verb.** SIGHUP makes the
> relay stop polling the Zulip event queue *without deleting it*, wait up to
> the drain deadline for in-flight agent turns to finish posting, and then re-exec the on-disk binary
> **in place, same PID**. The queue keeps buffering server-side across the
> window and the new image resumes it at the exact same `last_event_id`, so
> **nothing posted during the reload is lost and nothing is delivered twice**.
> See `docs/graceful-reload.md`.

Use **reload** for:

- a new binary staged on disk;
- an edited `config.json` — run `zulip-acp check-config -config <file>` first
  and reload only on `OK` (see the `config` skill);
- picking up a newly-installed `fir` (the relay holds one long-lived agent
  process; the exec starts a fresh one).

Use **restart** — a hard, destructive restart — only for:

- a change to the **unit file** itself (after `daemon-reload`);
- a service that is **stopped or dead** (there is no process to signal);
- the **first cutover** onto a build that has reload support at all. The older
  binary has no SIGHUP handler; sending it one just kills it. Cut over once
  with `restart`, and every recycle after that is a `reload`.

> **A hard restart loses messages, silently.** The `queue_id` /
> `last_event_id` cursor is in-memory by design
> (`internal/zulipproto/client.go`: *"persisting them is false comfort"*), so on
> a cold start `Runner.register` (`internal/zulipproto/events.go`) takes a
> **fresh queue at the server's current `last_event_id`**. Every message posted
> before that instant — including the one that triggered the turn the restart
> just killed — is behind the cursor and is never delivered. Conversation state
> on disk survives, so nothing is corrupted, but the user gets silence and must
> re-send. This is exactly what `reload` exists to avoid.

## The canonical order — pick the FIRST one that applies

1. **Fleet host with a spec in the fleet registry (`$FLEET_BOTS_DIR`, default `~/sync/shared/fleet/bots/<name>.json`) → converge, always.**
   `scripts/converge.sh --tot` rewrites `dist.lock` (review + commit), then
   `scripts/converge.sh --all --apply` (or `<bot>... --apply`) converges the
   fleet. **Converge is the only sanctioned way to touch a fleet host** — it
   moves the binary, `fir`, the fir extensions, `config.json` and the unit to
   the locked state, then does ONE recycle per unit and checks it once (no
   wait). Exit 0 = converged, 1 = failure, 3 = pending: a reload is still
   draining in-flight turns. On 3, re-run converge (the dry run is enough)
   later to confirm. Never
   hand-upgrade a fleet host to an unlocked version.

   **Ownership.** The binary owns the file swap: converge runs
   `zulip-acp update --binary <path> --version vX --no-reload -y` (one file,
   no discovery, no reload). Converge owns the recycle: per unit it picks
   exactly one of `enable --now` (not active), `restart` (unit file changed —
   a SIGHUP re-exec keeps the old argv and environment), `reload` (binary,
   config or fir moved, or the running image is old), or nothing. Then it
   checks once that `/proc/<MainPID>/exe --version` is the installed version:
   a draining reload is pending (exit 3); any other mismatch fails with the
   last journal lines. Bots that
   share a host share ONE binary / fir / extension update. See
   `docs/converge-design.md`.

   **Run it on the host itself.** Converge does not need ssh to reach the
   machine it runs on. Since v0.35.4 it tests the spec host against this
   machine (loopback, `hostname`/`hostname -f`, or an address this machine
   holds) and switches to the local transport by itself. It prints the
   evidence:

   ```text
   == local target: host-a -> chat-a.example.invalid matches this machine's hostname — no ssh
   ```

   Only a certain yes changes the transport, so every other host still goes
   over ssh. Do **not** drive a converge from a second host to work around a
   self-ssh failure: that was a bug, and it is fixed. `--local` is the manual
   override ("this host is me") when the test cannot tell.

   **Converge from inside the relay** (`!update`, `update_converge_cmd`):
   converge sees that it runs in the unit's cgroup. It sends the reload, prints
   `reload pending: this relay reloads when the current turn ends`, and exits
   0. When the UNIT file changed it writes the files and refuses the restart —
   run `systemctl --user restart <unit>` from outside the relay.

   **Spec = constraint, lock = resolution** (see **dist.lock** above). A bot
   spec may declare what its host needs:

   ```json
   "require": { "zulip_acp": ">=0.31.3", "fir": ">=1.11.0" }
   ```

   `--tot` then resolves the newest release that satisfies **every** spec's
   constraints — not the newest full stop — and writes `>=` that version into
   `dist.lock`. `--apply` hard-fails, before it copies anything to the host, if
   the lock's floor violates that host's `require`.
   That is what stops a hand-edited or stale lock silently downgrading a host.
   A spec without a `require` block behaves exactly as before.

   Supported constraints: `>=X.Y.Z`, `<=X.Y.Z`, `>X.Y.Z`, `<X.Y.Z`,
   `~>X.Y.Z` (same minor), an exact `X.Y.Z`, and whitespace-separated terms
   ANDed together (`">=1.0.0 <2.0.0"`). A `-dev+<sha>` or `-rc` build
   satisfies **nothing**: a dev binary can never be resolved into the lock.

2. **Any other host → `zulip-acp update`.** The binary updates itself: it
   resolves the release over the GitHub API, verifies the sha256 against
   `checksums.txt`, and swaps the file atomically underneath the running
   process. This is what converge itself runs on the host.
3. **Nothing installed yet → `install.sh`.** It places the first binary,
   checksum-verified, with the same asset naming as the self-update; after
   that the host updates itself. Pass `BIN_DIR` — the unit, converge and the
   version probe all expect `~/.local/bin/zulip-acp`, while the script
   defaults to `/usr/local/bin` when that is writable:

   ```bash
   ssh <host> 'curl -fsSL https://raw.githubusercontent.com/kfet/zulip-acp/main/install.sh \
                 | BIN_DIR=$HOME/.local/bin sh'
   ```

   Sweeping the whole fleet this way is safe without a token: anonymous
   `install.sh` resolves the version from the `releases/latest` redirect and
   spends no GitHub API quota. Before distkit v0.1.4 it used the REST API,
   whose unauthenticated limit is 60 requests/hour *per IP*, so hosts behind
   one NAT exhausted it partway through the sweep and the rest died on a 403.

There is no fourth option. A build that is not released yet is not a thing to
ship to a host: **cut the release** and then `zulip-acp update`. A
brew-managed install needs nothing special either — `zulip-acp update` detects
the keg and runs `brew upgrade` for you.

**Never hand-place a binary.** No `cp`/`mv` into `~/.local/bin`, no staged
`.new` file, no `scp` of a locally built binary onto a fleet host. There is
deliberately no `make deploy` target for this reason. The atomic,
`ETXTBSY`-safe swap lives *inside* the binary (`github.com/kfet/distkit`,
wired up in `internal/updater`) precisely so nobody has to reproduce it by
hand — and a hand-placed binary is invisible to `dist.lock`, so the next
converge silently disagrees with the host.

## The `quick_models` block (emoji model switcher)

Converge completes `config.json` with a `quick_models` block. It never
replaces a block that the user owns. It decides in this order:

1. The merged spec's `config.quick_models` is set: converge renders it as it is.
2. The host's current `config.json` has `quick_models`: converge keeps it,
   with `quick_models_menu_emoji` and `quick_models_sweep_emoji`.
3. Neither: converge builds a default block from `quick_models_catalog` in
   `distro.json` (or the bot spec). It keeps only the entries whose `provider`
   has a fir login on THAT host — the key names of `~/.config/fir/auth.json`,
   `provider#account` counts as `provider` — in catalog order, at most 5. No
   secret crosses the wire, only the key names. No match: no block, and
   converge says so.

The models are configuration, never code: edit the catalog to change the
default, and edit the host's block (or set one in the spec) to change one host.
To regenerate a host's default, delete its block and converge again. Converge
rejects a catalog entry without a provider, emoji or model, and a duplicate
emoji. `converge.sh render <bot> config` does not show a host-derived block,
because it does not read the host.

After you add a login on a host, the default does NOT grow by itself: the
host already has a block, and converge keeps it. Delete the block first.

## Inputs

Confirm with the user before acting:

1. **Host** — `local` or `user@host`. Default local. If it has a spec in
   the fleet registry, use converge (rule 1) and stop reading the per-host steps.
2. **Target version** — default: latest `vX.Y.Z` release. Override only if
   asked. If `VERSION` is ahead of every pushed tag, an unpublished release
   exists — run the `release` flow first.

## Steps

### 1. Determine target version

```bash
gh release view --repo kfet/zulip-acp --json tagName -q .tagName
```

`git tag --sort=-v:refname | head -1` after a `git fetch --tags` answers the
same question from a checkout.

### 2. Probe the host

```bash
ssh <host> '~/.local/bin/zulip-acp --version 2>/dev/null || echo not-installed'
ssh <host> 'brew list --versions zulip-acp 2>/dev/null'       # brew install?
ssh <host> 'systemctl --user is-active zulip-acp 2>/dev/null' # Linux supervisor
```

If installed already equals target, say so and stop unless a forced recycle is
wanted.

A version string like `0.8.0-dev+<sha>.dirty` is **not** a release build — it
came from a working tree, not the tag. Treat it as stale regardless of the
number.

Check whether the running image can reload at all:

```bash
ssh <host> 'systemctl --user cat zulip-acp | grep -c ExecReload'
```

Zero means the unit predates reload support: install the new unit, `restart`
once, and reload from then on.

### 3. Upgrade

**Fleet host (has a fleet registry spec):**
```bash
scripts/converge.sh --tot                    # resolve the newest releases that
                                             # satisfy every spec's `require`,
                                             # write ">=X.Y.Z" floors to dist.lock;
                                             # commit + push
git diff dist.lock
scripts/converge.sh --all                    # dry run: the full plan, every host
scripts/converge.sh --all --apply            # plan, then update + ONE recycle
                                             # per unit + verify
```

`--apply` refuses, before it touches the host, when `dist.lock` violates that
spec's `require` — the error names the host, the constraint and the locked
version. Fix by re-running `--tot` (or by correcting the lock and committing
it); do not relax the spec to make a bad lock pass.

Converge refuses to guess: it reads the version of the image the *running*
process is executing (via `/proc/<MainPID>/exe`), not the on-disk file, and
prints the recycle it will do (`start`, `restart`, `reload`) before it acts.
A second `--apply` on a converged fleet writes nothing and recycles nothing.
A binary older than 0.19.0 cannot update itself: converge refuses and prints
the `install.sh` command.

**Any other host — the binary updates itself, and finds every install:**
```bash
zulip-acp status            # relays (systemd / launchd / bare process), units, binaries vs latest; exit 3 = behind
zulip-acp update            # plan → confirm → swap each binary → reload each running relay
zulip-acp update -y         # same, no question — REQUIRED from an agent turn or script:
                            # with no tty and no -y it is the old single-binary update
```

`update` without `-check`/`-restart-cmd` discovers what is on THIS host only
(never over ssh — a fleet host is converge's), swaps every distinct binary that
is behind (brew keg → `brew upgrade`), then reloads each running relay:
`systemctl [--user] reload <unit>` for systemd, `SIGHUP` to the PID for launchd
or a bare process. All of them end in the graceful drain + re-exec. A unit with
no `ExecReload` is reported, not restarted. The relay that runs the command
(your own, from a turn) reloads last and re-execs once the turn ends.

**macOS (Homebrew + launchd, e.g. `brew services`):**
```bash
zulip-acp status    # finds ~/Library/LaunchAgents/*.plist (homebrew.mxcl.zulip-acp) and the running PID
zulip-acp update    # brew upgrade kfet/ai/zulip-acp, then kill -HUP <pid>
```
Do not use `brew services restart` or `launchctl kickstart -k`: both are hard
restarts and drop the messages posted before the new queue registers.

Single-binary forms (no discovery):
```bash
ssh <host> 'zulip-acp update'                        # latest
ssh <host> 'zulip-acp update --check'                # report only, install nothing
ssh <host> 'zulip-acp update --version v0.19.0'      # pin
ssh <host> 'zulip-acp update --restart-cmd "systemctl --user reload zulip-acp"'
ssh <host> 'systemctl --user reload zulip-acp'       # if no --restart-cmd
```

> **Everything goes through the GitHub API**, asset bytes included. That is
> what made this work while `kfet/zulip-acp` was private, and it is unchanged
> now that the repo is public: a token (`GITHUB_TOKEN`, `GH_TOKEN`, then a
> logged-in `gh`, in that order) is used when present and is not required.
> Keep `gh` logged in on a host behind a shared IP anyway — the
> **unauthenticated API rate limit** is per-address, and a 403 from a sweep of
> hosts looks exactly like a permissions failure.

`zulip-acp update` handles a **Homebrew** install by upgrading it through brew
(`brew update && brew upgrade <formula>`) rather than swapping the keg
underneath the package manager — a self-updated keg is silently reverted by
the next `brew upgrade`, leaving a host that reports one version and runs
another. It **refuses** an install directory not owned by you (a distro
package, `/usr/bin`, a shared `/opt` tree): it would have to write there to
swap the file. The refusal is deliberate and names the command to use
instead — a root-owned `/usr/local/bin` says `sudo zulip-acp update`. Do not
work around it by hand.

`--check` exits **3** when a newer release exists, 0 when up to date, so a
sweep across hosts can act on the exit code without parsing stdout.

**Unreleased build (hotfix from a working tree):** there is no supported path
for this, and no `make deploy` — cut the release (see the release flow), then
`zulip-acp update`. A binary built from a working tree reports
`X.Y.Z-dev+<sha>.dirty`, is invisible to `dist.lock`, and the next converge
silently disagrees with the host.

**Brew-managed host:** the verb is still `zulip-acp update`. It detects the keg
and runs `brew update && brew upgrade kfet/ai/zulip-acp` itself — the
fully-qualified formula out of the keg's install receipt, so a same-named
formula from another tap cannot bind. Recycle afterwards as usual.

`daemon-reload` is only needed when the **unit file itself** changed, and that
is one of the cases that needs a hard restart:
```bash
ssh <host> 'systemctl --user daemon-reload && systemctl --user restart zulip-acp'
```

Config- or channel-only change (edited `config.json`): `reload`, after
`zulip-acp check-config -config <file>` says `OK`. The relay checks the file
again on SIGHUP and refuses an invalid one: it keeps running on its current
config and posts the error into each topic with a turn in flight. A start
with an invalid file runs on `<file>.last-good` and DMs the owners. Either
way the edit has NOT taken effect until the check passes.

### 4. Reloading the relay you are running inside

**Run it inline, as the last command of your turn.**

```bash
systemctl --user reload zulip-acp
```

This is the case the reload was built for. You are the agent this relay hosts,
so your process is a child of the relay inside its cgroup — but `reload` never
tears that cgroup down. The `ExecReload` is a bare `kill -HUP`, so the command
returns immediately, and the relay then waits for your turn to finish posting
before it re-execs, up to the drain deadline (`reload_drain_seconds` in
`config.json`, 5 minutes when unset).

- Your turn ends in time: your reply is complete, and the user's next message
  is waiting in the queue the new image resumes.
- The deadline comes first: the relay cuts your turn and kills the commands it
  still runs. The new image starts a turn about 30 s later with a note that says
  so, up to 3 cuts in a row. Verify the reload in that turn. With `relay_mcp`
  off nothing resumes, and the topic waits for the user.

A deadline of a few seconds is normal where turns resume. Before you reload,
finish and save all other work.

Do **not** detach it, schedule it, or wrap it. No `setsid`, no `sleep N &`, no
`systemd-run --on-active=N` transient unit. Those were workarounds for
`restart` killing the caller, and they are obsolete — `setsid` never worked
anyway (it escapes the process *group*, not the cgroup, so `KillMode=control-group`
still kills it; it only appeared to work because it survived the agent
harness's per-call process-group cleanup).

If you genuinely need a **hard restart** from inside — a unit-file change —
then you cannot survive it: say so, post your reply first, and let the user run
it, or accept that the turn ends there.

> **macOS:** `launchctl kill SIGHUP gui/$UID/<label>` is the equivalent, and is
> untested from inside. Prefer running it from a shell outside the relay.

### 5. Verify

```bash
ssh <host> '~/.local/bin/zulip-acp --version'                 # == target
ssh <host> 'systemctl --user is-active zulip-acp'              # active
ssh <host> 'journalctl --user -u zulip-acp -n 30 --no-pager'
```

A successful reload leaves a distinctive trail in the journal:

```
zulip-acp: SIGHUP — graceful reload: no longer polling, draining in-flight turns …
zulip-acp: re-exec with queue <uuid> at event <n>
zulip-acp: resuming inherited event queue <uuid> (last_event_id=<n>) …
```

Seeing `event queue … registered` instead of `resuming inherited event queue`
means the cursor did not survive — the reload degraded into a cold start and
messages in the window were dropped. Read the preceding WARN.

Confirm the running image, not just the on-disk binary. The PID is **unchanged**
across a reload, so check the exe link rather than the PID:

```bash
ssh <host> 'pid=$(systemctl --user show -p MainPID --value zulip-acp); readlink /proc/$pid/exe; /proc/$pid/exe --version'
```

For real confidence, post a message into a served channel and confirm a reply
(see the `deploy` skill's smoke test).

### 6. Report

One line: `<host>: <old> → <new>, reloaded, service active`. On failure, surface
the error and stop — do not paper over.

## Pitfalls

- **Stale tap** — `brew upgrade` is a no-op until `brew update` refreshes the tap.
- **A host usually cannot ssh to itself** — it has no `Host` stanza for its own
  name, and its public key is not in its own `authorized_keys`. That is normal
  and it is not a fault to repair. Converge detects the local target and needs
  no key. If some other tool fails this way, run it locally; do not add a key
  and do not drive it from a second host.
- **Missed recycle** — swapping the binary on disk does nothing to the running
  process; you must `systemctl --user reload zulip-acp`.
- **`Text file busy`** — a running executable cannot be written in place, which
  is exactly why `zulip-acp update` exists: it stages the download beside the
  binary and `rename(2)`s it over, replacing the directory entry while the live
  process keeps its old inode. Do not reproduce that by hand — use the
  subcommand. (The reload copes with the unlinked inode: `reload.SelfPath`
  strips the `"(deleted)"` marker `/proc/self/exe` reports.)
- **A hand-placed binary is invisible to the lock** — `dist.lock` is what
  converge believes a fleet host runs. Anything installed around converge makes
  the next `--apply` disagree with the host, or silently "downgrade" it back to
  the locked version.
- **Unchanged PID is expected** — a reload re-execs in place, so `MainPID` does
  not move and neither does uptime in `systemctl status`. Use the journal lines
  above, or `/proc/<pid>/exe --version`, to confirm the new image is running.
- **Upgrading the *agent* binary (`fir update`)** — the relay holds ONE
  long-lived agent process shared by all conversations. A new `fir` on disk is
  inert until the relay re-execs. A `reload` picks it up. Verify with
  `readlink /proc/<agent-pid>/exe`, not `fir --version` on disk.
- **Bare-process leftover** — if the host still runs `./zulip-acp` from a home
  folder instead of the systemd unit, neither verb touches it. `kill -HUP` on
  its PID still performs a graceful reload; then migrate to the canonical
  deploy (see `deploy` skill).
- **A reload waits for the drain** — if some other conversation is mid-turn, the
  exec does not happen until that turn finishes (up to `-reload-drain-deadline`,
  5m by default). At the deadline the relay cancels the remaining turns and
  re-execs; they continue in the new image (§4). The queue buffers throughout.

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
  trust any clone. Release **and converge** from the clone on the host that
  RUNS the relay — `host-a`, the only host that runs it. Converge needs no
  ssh there, so there is no reason to go to a second box. (2026-09-04: a
  `zulip-acp` release cut from the stale host-b clone produced two
  different v0.14.0s.)


## Checklist

- [ ] Target version confirmed (latest release).
- [ ] Fleet host? → converge (`--tot`, commit the lock, `<bot> --apply`) and nothing else.
- [ ] Otherwise: `zulip-acp update` — never a hand-placed binary.
- [ ] Install method + supervisor identified; `ExecReload` present in the unit.
- [ ] Relay recycled with `reload` (or `restart`, if unit-file/first-cutover/dead).
- [ ] `/proc/<MainPID>/exe --version` matches target; service active; journal
      shows `resuming inherited event queue`.
- [ ] **`fleet.sh status` run, and the `bot-a` row is `ok`** (one host is not the job).
- [ ] Nothing to bump — the sweep reads the wanted version from the git tag.
