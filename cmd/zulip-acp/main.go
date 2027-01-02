// zulip-acp bridges a self-hosted Zulip server to an ACP-speaking
// coding agent (fir --mode acp, Claude Code, …). Each Zulip topic,
// scoped by its channel, maps to one ACP session.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/kfet/acp-kit/interject"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/command"
	kitlog "github.com/kfet/acp-kit/log"
	"github.com/kfet/acp-kit/mcphost"
	"github.com/kfet/acp-kit/probe"
	"github.com/kfet/acp-kit/relaytool"
	"github.com/kfet/acp-kit/schedule"
	"github.com/kfet/acp-kit/state"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/zulip-acp/internal/catchup"
	"github.com/kfet/zulip-acp/internal/channels"
	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/discover"
	"github.com/kfet/zulip-acp/internal/fileshare"
	"github.com/kfet/zulip-acp/internal/handler"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/mcpapps"
	"github.com/kfet/zulip-acp/internal/reload"
	"github.com/kfet/zulip-acp/internal/updater"
	"github.com/kfet/zulip-acp/internal/zulipmcp"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

var version = "dev"

func main() {
	// `update` is the canonical way to move this binary to a new
	// release: it verifies a checksum and swaps the file atomically
	// under the running process (ETXTBSY-safe), so nobody has to
	// hand-place a binary. Dispatched before flag parsing, like every
	// other subcommand.
	//
	// With no -check / -restart-cmd, `update` covers every install on
	// THIS host (discover): plan, confirm, swap each binary, then reload
	// each running relay gracefully. `status` is the read-only half.
	if len(os.Args) > 1 && (os.Args[1] == "update" || os.Args[1] == "status") {
		deps := discover.Default(updater.Config, func(args []string, stdout, stderr io.Writer) int {
			return updater.Main(args, version, stdout, stderr)
		})
		if os.Args[1] == "status" {
			os.Exit(discover.Status(os.Args[2:], version, os.Stdout, os.Stderr, deps))
		}
		os.Exit(discover.Update(os.Args[2:], version, os.Stdin, os.Stdout, os.Stderr, deps))
	}

	// `import-states` stages a one-time topic state import for the
	// running relay to apply; it never writes the journal itself.
	if len(os.Args) > 1 && os.Args[1] == importStatesCmd {
		os.Exit(runImportStates(os.Args[2:], os.Stdout, os.Stderr))
	}

	// The config subcommands: check a file before a reload, and list
	// every key.
	if len(os.Args) > 1 && os.Args[1] == checkConfigCmd {
		os.Exit(runCheckConfig(os.Args[2:], os.Getenv, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == configSchemaCmd {
		os.Exit(runConfigSchema(os.Args[2:], os.Stdout, os.Stderr))
	}

	// The redirector subcommand must be intercepted before anything
	// else: the agent spawns THIS binary as the MCP stdio server, and
	// that process must not parse flags, read config or start a relay.
	if handled, err := mcphost.MaybeRunRedir(zulipmcp.RedirConfig()); handled {
		if err != nil {
			log.Fatalf("mcp-serve: %v", err)
		}
		return
	}

	configPath := flag.String("config", "", "path to JSON config file")
	agentCmd := flag.String("agent-cmd", "", "agent argv (default: fir --mode acp); space-separated; overrides config")
	stateDir := flag.String("state-dir", "", "root directory for per-conversation state")
	channelsFlag := flag.String("channels", "", "comma-separated Zulip channel names or ids to serve; overrides config")
	showVersion := flag.Bool("version", false, "print version and exit")
	printPaths := flag.Bool("print-paths", false, "print resolved config, state dir and agent command, then exit")
	reloadDrain := flag.Duration("reload-drain-deadline", 0,
		"how long a SIGHUP graceful reload waits for in-flight turns before it cancels them and re-execs "+
			"(default: config reload_drain_seconds, else 5m). Keep it under the server's event-queue lifespan "+
			"(about 10m when the server ignores queue_lifespan_secs)")
	stopDrain := flag.Duration("drain-deadline", reload.DefaultStopDrain,
		"how long a SIGINT/SIGTERM shutdown waits for in-flight turns to finish posting. Something external IS waiting "+
			"(systemd SIGKILLs the cgroup at TimeoutStopSec), so keep it comfortably underneath that")
	flag.Usage = func() { usage(os.Stderr, flag.CommandLine) }
	flag.Parse()

	kitlog.Register("ZULIP_ACP_DEBUG")

	if *showVersion {
		fmt.Println(version)
		return
	}

	// A config that fails the checks falls back to the last good copy,
	// so a bad edit does not take the relay down (incident 2026-11-09:
	// a bad SIGHUP reload crash-looped it). The fallback is reported
	// loudly below, once the relay can post.
	cfg := &config.Config{}
	var cfgFallback error
	if *configPath != "" {
		c, fellBack, err := config.LoadOrLastGood(*configPath, os.Getenv, log.Printf)
		if err != nil {
			log.Fatalf("config: %v", err)
		}
		cfg, cfgFallback = c, fellBack
		if fellBack != nil {
			log.Printf("config: ERROR %s", fallbackNotice(*configPath, fellBack))
		}
	}
	// Name both turn bounds once at startup, so a cut turn is never
	// the first an operator hears of them.
	if *reloadDrain <= 0 {
		*reloadDrain = cfg.ReloadDrain()
	}
	ceiling := "none (prompt_timeout_seconds < 0)"
	if d := cfg.TurnCeiling(); d > 0 {
		ceiling = d.String()
	}
	log.Printf("config: turn ceiling %s (prompt_timeout_seconds), no-progress watchdog %s, reload drain %s",
		ceiling, cfg.NoProgressTimeout(), *reloadDrain)
	// Environment overrides, so the API key never has to live in a
	// config file on the host.
	// LoadOrLastGood applied the environment to a config file; this
	// covers a start with no file.
	cfg.ApplyEnv(os.Getenv)
	if *agentCmd != "" {
		cfg.AgentCmd = strings.Fields(*agentCmd)
	}
	if *channelsFlag != "" {
		cfg.Channels = splitList(*channelsFlag)
	}
	if *stateDir != "" {
		cfg.StateDir = *stateDir
	}
	if cfg.StateDir == "" {
		cfg.StateDir = config.DefaultStateDir()
	}

	if *printPaths {
		cp := *configPath
		if cp == "" {
			cp = "(none; using env + defaults)"
		}
		fmt.Printf("config:     %s\n", cp)
		fmt.Printf("state-dir:  %s\n", cfg.StateDir)
		fmt.Printf("agent-cmd:  %s\n", strings.Join(cfg.GetAgentCmd(), " "))
		fmt.Printf("site:       %s\n", cfg.Site)
		fmt.Printf("channels:   %s\n", strings.Join(cfg.Channels, ", "))
		fmt.Printf("dms:        %t\n", cfg.DMs)
		fmt.Printf("relay-mcp:  %t\n", cfg.RelayMCP)
		fmt.Printf("mcp-apps:   %t\n", cfg.MCPAppsEnabled())
		return
	}

	if err := config.ValidateCredentials(cfg.Site, cfg.BotEmail, cfg.BotAPIKey); err != nil {
		log.Fatalf("zulip-acp: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		log.Fatalf("config: %v", err)
	}
	if err := os.MkdirAll(cfg.StateDir, 0o755); err != nil {
		log.Fatalf("state dir: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// SIGHUP is the graceful reload: stop all INTAKE — the event poll and
	// the schedule timers — let the in-flight turns finish, then exec the
	// on-disk binary in place. Nothing accumulates locally meanwhile: the
	// Zulip event queue buffers server-side, and an overdue schedule is
	// claimed by the successor image on its next tick.
	//
	// Only intake stops. Turns already running are on contexts detached
	// from it (handler.handleMessage uses context.WithoutCancel), which
	// is what lets an agent reload the relay hosting it from inside its
	// own turn and still finish its reply.
	//
	// Closing the channel is idempotent via sync.Once, so a burst of
	// reloads is one reload.
	hupSig := make(chan os.Signal, 1)
	signal.Notify(hupSig, syscall.SIGHUP)
	defer signal.Stop(hupSig)
	handoff := make(chan struct{})
	intakeCtx, stopIntake := context.WithCancel(ctx)
	defer stopIntake()
	var hupOnce sync.Once
	// refusedReload reports a refused reload in the conversations that
	// have a turn in flight. It is set once the handler exists.
	var refusedReload atomic.Pointer[func(string)]
	go func() {
		for range hupSig {
			// The gate: an invalid config file never gets as far as the
			// re-exec. The relay keeps intake and its current config, and
			// a later SIGHUP tries again.
			if err := checkForReload(*configPath, os.Getenv); err != nil {
				log.Printf("zulip-acp: ERROR SIGHUP %v", err)
				if f := refusedReload.Load(); f != nil {
					(*f)("❌ " + err.Error())
				}
				continue
			}
			hupOnce.Do(func() {
				log.Printf("zulip-acp: SIGHUP — graceful reload: no longer polling, draining in-flight turns (up to %s), then re-exec", *reloadDrain)
				close(handoff)
				stopIntake()
				// Ignore every SIGHUP from here on, and do it via
				// signal.Ignore so the SIG_IGN disposition is INHERITED
				// ACROSS THE EXEC. The drain can run for minutes and it
				// is invisible from outside, so an impatient operator
				// reloading a second time is expected — and a SIGHUP
				// that arrives while execve(2) is running would
				// otherwise be delivered to the new image before it has
				// installed a handler, whose default action is to kill
				// it. The new image's own signal.Notify resets the
				// disposition, so at worst a redundant reload is
				// dropped.
				signal.Ignore(syscall.SIGHUP)
			})
		}
	}()

	// A graceful reload exec's this binary in place and hands the live
	// Zulip event queue forward in the environment. Read it before
	// anything else touches the network: registering a fresh queue when
	// one was inherited would skip every message posted during the
	// reload window.
	cursor, err := reload.Inherited()
	if err != nil {
		log.Printf("zulip-acp: WARN %v — registering a fresh event queue; messages posted during the reload are lost", err)
	}

	zc, err := zulipproto.New(zulipproto.Config{Site: cfg.Site, Email: cfg.BotEmail, APIKey: cfg.BotAPIKey})
	if err != nil {
		log.Fatalf("zulip: %v", err)
	}
	me, err := zc.Me(ctx)
	if err != nil {
		log.Fatalf("zulip: cannot authenticate as %s: %v\n  → check site, bot_email and bot_api_key.", cfg.BotEmail, err)
	}
	log.Printf("zulip-acp %s: authenticated as %s (user %d)", version, me.FullName, me.UserID)

	// Snapshot the realm's bots so the relay never answers one. The
	// cross-realm system bots are not in this list; they are caught by
	// their sender realm instead.
	users, err := zc.Users(ctx)
	if err != nil {
		log.Fatalf("zulip: list users: %v", err)
	}
	bots := map[int64]struct{}{}
	for _, u := range users {
		if u.IsBot {
			bots[u.UserID] = struct{}{}
		}
	}

	streams, err := zc.Streams(ctx)
	if err != nil {
		log.Fatalf("zulip: list channels: %v", err)
	}
	explicit, err := cfg.ResolveChannels(streams)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	sealedChans, err := cfg.ResolveSealed(streams)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	var sealDev *config.SealDevice
	if cfg.Seal != nil {
		sealDev = cfg.Seal.Device
	}
	sealedClient, releaseKeys, err := openSealed(sealDev, sealedChans, zc, me.UserID, cfg.SealRequired(), log.Printf)
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	defer releaseKeys()
	// poster is what every reader and writer of conversations uses: in
	// a sealed channel it seals and opens; elsewhere it is zc.
	var poster interface {
		handler.Poster
		catchup.Source
	} = zc
	var sealedFn func(int64) bool
	if sealedClient != nil {
		poster, sealedFn = sealedClient, sealedClient.Sealed
	}
	ambient := cfg.ResolveAmbient(streams)
	autotopic := cfg.ResolveAutotopic(streams)
	routes := resolveRoutes(ctx, cfg, zc, streams, explicit, autotopic, me)
	follow := cfg.FollowsSubscriptions()
	if err := servesSomething(explicit, follow, cfg.DMs, cfg.Degraded()); err != nil {
		log.Fatalf("config: %v", err)
	}
	served := channels.New(channels.Config{Explicit: explicit, Ambient: ambient, Autotopic: autotopic, Follow: follow, Logf: log.Printf})
	if follow {
		// The set itself is seeded by the OnRegister hook below, which
		// fires on the first registration too — one code path for the
		// boot case and the queue-died case both.
		log.Printf("zulip-acp: following the bot's subscriptions (%q in channels); subscribe it to a channel to have it served, no restart needed", config.ChannelSentinel)
	}
	labels := make([]string, 0, len(explicit))
	for id, name := range explicit {
		labels = append(labels, fmt.Sprintf("#%s (%d)", name, id))
	}
	sort.Strings(labels)
	if len(labels) > 0 {
		log.Printf("zulip-acp: serving %s", strings.Join(labels, ", "))
	}
	if cfg.DMs {
		log.Printf("zulip-acp: serving direct messages (every DM is addressed to the bot, so mention-gating is off)")
	}
	if len(ambient) > 0 {
		albls := make([]string, 0, len(ambient))
		for id, name := range ambient {
			albls = append(albls, fmt.Sprintf("#%s (%d)", name, id))
		}
		sort.Strings(albls)
		log.Printf("zulip-acp: ambient channels (engage with no @-mention, like a DM): %s", strings.Join(albls, ", "))
	}
	if len(autotopic) > 0 {
		tlbls := make([]string, 0, len(autotopic))
		for id, name := range autotopic {
			tlbls = append(tlbls, fmt.Sprintf("#%s (%d)", name, id))
		}
		sort.Strings(tlbls)
		log.Printf("zulip-acp: autotopic channels (general chat is moved to a generated topic): %s", strings.Join(tlbls, ", "))
	}
	// Narrowing the event queue is an optimisation, not the allowlist:
	// a /register narrow cannot express a union of channels, so with
	// more than one served channel the queue is left unnarrowed and
	// the handler filters. A followed set can grow at any moment, so
	// it is never narrowed — and a channel narrow would drop every DM
	// on the floor, so serving DMs drops it too. See
	// zulipproto.NarrowChannels.
	var narrow [][2]string
	if !follow {
		narrow = zulipproto.NarrowChannels(served.Names(), cfg.DMs)
	}
	switch {
	case follow:
		log.Printf("zulip-acp: the event queue is not narrowed: the served set follows the bot's subscriptions and can change at any moment")
	case narrow == nil && cfg.DMs:
		log.Printf("zulip-acp: the event queue is not narrowed: a channel narrow would exclude direct messages; the allowlists filter")
	case narrow == nil:
		log.Printf("zulip-acp: the event queue is not narrowed (%d channels served); the channel allowlist filters", served.Len())
	}

	eventTypes := []string{zulipproto.EventMessage, zulipproto.EventUpdateMessage, zulipproto.EventSubmessage}
	if cfg.GetReactions() {
		// Reaction events are NOT filtered by the queue's narrow and
		// carry no channel or topic, so this subscribes to the whole
		// realm's reaction traffic; the handler's gates are what make
		// that affordable. See internal/handler/reaction.go.
		eventTypes = append(eventTypes, zulipproto.EventReaction)
		log.Printf("zulip-acp: emoji reactions are delivered to the agent as ambient turns (set \"reactions\": false to disable)")
	}
	// The auto-updater's offers are answered by reaction, so it needs
	// reaction events even with ambient reactions off; the handler
	// gates those down to the offer before anything else sees them.
	if !cfg.GetReactions() && autoUpdateWanted(cfg) {
		eventTypes = append(eventTypes, zulipproto.EventReaction)
	}
	// queueUp is the auto-update health gate's "inherited queue
	// resumed": OnRegister fires once for a resumed queue too.
	var queueUp atomic.Bool
	var onRegister func(context.Context)
	if follow {
		// Subscription changes are what move the served set, and
		// stream events carry renames and archivals of channels
		// already in it.
		eventTypes = append(eventTypes, zulipproto.EventSubscription, zulipproto.EventStream)
		// Events are lost while a queue is dead, so resync the set on
		// every registration rather than let it drift until restart.
		onRegister = func(ctx context.Context) {
			subs, err := zc.Subscriptions(ctx)
			if err != nil {
				log.Printf("zulip: resync subscriptions: %v", err)
				return
			}
			served.Sync(subs)
		}
	}
	resync := onRegister
	onRegister = func(ctx context.Context) {
		queueUp.Store(true)
		if resync != nil {
			resync(ctx)
		}
	}

	// Before the journal opens: its index is built on BaseTopic, which
	// must already strip the status glyphs. In EVERY mode, and with the
	// defaults too: a topic left as "⁇ foo" must stay the conversation
	// "foo" after the operator changes the mode or the glyphs.
	statusMode := statusModeOf(cfg.GetTopicStatus())
	journal.SetStatusPrefixes(cfg.GetStatusBusy(), cfg.GetStatusQuestion(),
		config.DefaultStatusBusy, config.DefaultStatusQuestion)
	jr, err := journal.Open(filepath.Join(cfg.StateDir, "journal.json"))
	if err != nil {
		log.Fatalf("journal: %v", err)
	}
	// A state import staged by `zulip-acp import-states`, applied once.
	if n, err := jr.ApplyStagedImport(); err != nil {
		log.Printf("journal: WARN %v", err)
	} else if n > 0 {
		log.Printf("journal: imported the topic state of %d conversations", n)
	}

	// The offline catch-up. A fresh /register starts at the server's
	// CURRENT event id, so whatever was posted while the relay was down
	// is never delivered as an event; the mark is how it is read back.
	var mark *catchup.Store
	if maxAge := cfg.CatchupMaxAge(); maxAge > 0 {
		mark, err = catchup.Open(filepath.Join(cfg.StateDir, "catchup.mark"))
		if err != nil {
			log.Fatalf("catchup: %v", err)
		}
		log.Printf("zulip-acp: offline catch-up on (messages up to %s old are answered after a cold start)", maxAge)
	}

	// The archive control is resolved HERE, at startup, and left off
	// unless every precondition holds: the channel exists, the relay
	// does not serve it, and realm policy lets this bot move messages
	// between channels. Discovering any of that at the moment somebody
	// taps :wastebasket: would mean a warning posted for an action the
	// relay cannot perform.
	archiveID, archiveName, archiveLimit := resolveArchive(ctx, cfg, zc, streams, served, me)
	// `!restore` is typed in the archive channel and :recycle: is
	// tapped there, so the queue must carry both: no narrow, the bot
	// subscribed (Zulip sends reaction events to subscribers only), and
	// reaction events. The served set never includes the channel.
	allPublic := false
	if archiveID != 0 {
		narrow = nil
		served.Exclude(archiveID)
		allPublic = subscribeArchive(ctx, zc, streams, archiveID, archiveName)
		if !slices.Contains(eventTypes, zulipproto.EventReaction) {
			eventTypes = append(eventTypes, zulipproto.EventReaction)
		}
	}
	views, notifies := resolveViews(cfg, streams, served)
	// Strict mode: refuse to start unless every channel served and
	// every channel posted to is sealed.
	if err := cfg.CheckSealRequired(explicit, sealedChans, sealTargets(views, notifies, routes, explicitArchive(cfg, archiveID))); err != nil {
		log.Fatalf("config: %v", err)
	}
	lifecycle := resolveLifecycle(cfg, streams, archiveID, archiveLimit)
	degraded := cfg.Degraded()
	logDegraded(degraded, log.Printf)
	deleter, deleteReady, err := resolveDeleter(ctx, cfg, me)
	if sealedClient != nil && err == nil {
		deleter = sealedClient.Deleter(deleter)
	}
	if err != nil {
		log.Fatalf("zulip-acp: %v", err)
	}

	// The typing indicator (every quiet-mode turn, every reaction
	// turn) has a cadence that must stay inside the realm's expiry
	// period — so it is read from the server rather than guessed.
	typingInterval := resolveTypingInterval(ctx, zc)

	// Teardown is explicit rather than purely deferred: a graceful
	// reload ends in syscall.Exec, which replaces the process image and
	// runs no deferred functions. Everything that owns a child process
	// or a socket must be closed BEFORE that, or the exec'd image
	// inherits an orphaned ACP agent. sync.Once keeps the deferred call
	// harmless once the reload path has already run it.
	var closeOnce sync.Once
	var closers []func()
	cleanup := func() {
		closeOnce.Do(func() {
			// Reverse order: the agent must go before the MCP host it
			// dials, and after the session manager that drives it.
			for i := len(closers) - 1; i >= 0; i-- {
				closers[i]()
			}
		})
	}
	defer cleanup()

	// The self-hosted MCP server must exist before the agent starts:
	// its per-session config is minted at session/new, so the client
	// needs the hook wired at construction.
	//
	// reexec is read by the MCP closer below: on the reload path the
	// socket file must SURVIVE, because the agent's redirector is
	// already reconnecting to that exact path and the successor image
	// binds it. It is set once, on the way out, from this same
	// goroutine.
	// The token blob is a bearer credential for every live session, and
	// once the host below has been seeded from it nothing else may read
	// it. Dropping it unconditionally — even when the loopback is off
	// and there is nothing to seed — means no later child can inherit
	// it by accident. It is NOT redacted from /proc/self/environ, which
	// reads the exec-time stack; that is same-uid readable, the same
	// trust boundary as the state dir itself. The successor gets a
	// freshly exported blob, not this one.
	mcpTokenSeed := os.Getenv(reload.EnvMCPTokens)
	if err := os.Unsetenv(reload.EnvMCPTokens); err != nil {
		log.Printf("zulip-acp: WARN could not clear %s from the environment: %v", reload.EnvMCPTokens, err)
	}

	var reexec bool
	var mcpHost *mcphost.Host
	if cfg.RelayMCP {
		mcpHost, err = mcphost.New(zulipmcp.HostConfig(cfg.StateDir))
		if err != nil {
			log.Fatalf("relay-mcp: %v", err)
		}
		closers = append(closers, func() {
			if reexec {
				_ = mcpHost.CloseForExec()
				return
			}
			_ = mcpHost.Close()
		})
	}

	clientCfg := cfg.AgentClientConfig(os.Stderr)
	if mcpHost != nil {
		clientCfg.MCPServersForSession = func(cwd string) []acp.McpServer {
			// A fresh token per session, bound server-side to the
			// conv-id. The conversation is never sent by the client,
			// so a tool call cannot claim to be from another topic.
			return mcpHost.ServerConfigForSession(filepath.Base(cwd))
		}
	}
	agent, err := client.Start(ctx, clientCfg)
	if err != nil {
		log.Fatalf("agent start: %v", err)
	}
	closers = append(closers, func() { agent.Close() })
	log.Printf("zulip-acp: agent up (caps=%+v)", agent.Caps())

	// Learn the model list NOW, rather than waiting for the first
	// conversation to create the session that happens to carry it.
	//
	// agent.Models() is filled only by session/new or session/resume,
	// so before this the `!opts` / `!model` panel had no models to
	// list and told the reader to `!login` on a fully authenticated
	// relay. MEASURED on the fleet host: a graceful reload re-exec'd
	// at 04:42:46, `!model haiku` was the first thing to touch the
	// fresh process, and it answered "No models available". Because
	// reload is a syscall.Exec of this same binary, the new image runs
	// main() from the top and this probe runs again — which is the
	// path the bug was actually hit on, and the reason this sits here
	// and not behind a cold-start-only guard.
	//
	// Deliberately a goroutine: the probe waits on agent readiness
	// (`fir --mode acp --wait-mcp` blocks until every MCP server is
	// up) and must never delay serving messages — refusing to answer
	// until a cosmetic menu is ready would be a worse bug than the one
	// this fixes. It is also best-effort: on failure the list still
	// fills on the first real session, exactly as it did before.
	//
	// When the agent advertises session options, the probe asks
	// session/options and creates no session. Otherwise it opens a
	// throwaway session in a temp dir and drops its sink. ACP has no
	// session/delete, so that session stays idle in the agent for the
	// agent's lifetime. That cost is accepted and is already paid by
	// poe-acp and slack-acp; do not "optimise" it away by skipping the
	// probe.
	var probed probe.Tracker
	go func() {
		if err := probe.Models(ctx, probe.Config{
			Prober:  agent,
			Tracker: &probed,
			Logf:    log.Printf,
		}); err != nil {
			log.Printf("zulip-acp: WARN model probe: %v (the model list will fill on the first session)", err)
			return
		}
		models, current := agent.Models()
		log.Printf("zulip-acp: model probe: %d model(s), current=%q", len(models), current)
	}()

	sessions, err := state.New(state.Config{
		Agent:                agent,
		StateDir:             cfg.StateDir,
		IdleTimeout:          cfg.IdleTimeout(),
		SystemPromptProvider: systemPromptProvider(*configPath, cfg),
		CwdFor:               cwdFor(cfg),
		// Each conversation has its own cwd (convs/<key> or
		// AgentCwd(key)), so adopting the newest unowned session there
		// is safe: it keeps pre-v0.55.1 state and unsaved forks.
		AdoptUnownedSessions: true,
	})
	if err != nil {
		log.Fatalf("state: %v", err)
	}
	closers = append(closers, func() { _ = sessions.Close() })
	go sessions.Run(ctx)

	// The chat-command broker is shared with poe-acp (acp-kit/command).
	// handler.New wires the Handler in as its Controller, so nothing
	// here calls SetController.
	broker := command.New(agent)

	// The loopback: the schedule store fires back into the Handler and
	// the tools resolve conversations through it, while the Handler
	// holds both. The cycle is broken by capturing h, which is assigned
	// below before any event, tool call or tick can reach it.
	var h *handler.Handler
	// MCP Apps: built before the handler, which observes tool calls
	// through it, and served after, because its backend is the handler.
	var apps *mcpapps.Apps
	var appObserver handler.AppObserver
	if cfg.MCPAppsEnabled() {
		apps, err = mcpapps.New(mcpapps.Config{
			PublicURL:   cfg.MCPApps.PublicURL,
			ContentURL:  cfg.MCPApps.ContentURL,
			TTL:         cfg.MCPAppsTTL(),
			Backend:     appsBackend{h: &h},
			HostVersion: version,
			StatePath:   filepath.Join(cfg.StateDir, "mcp-apps.json"),
			Logf:        log.Printf,
		})
		if err != nil {
			log.Fatalf("mcp_apps: %v", err)
		}
		appObserver = apps
	}
	var schedules *schedule.Store
	var tools *relaytool.Tools
	var uploadVia string
	var maxFileBytes int64
	if cfg.RelayMCP {
		if cfg.MaxScheduleDepth != 0 {
			log.Printf("zulip-acp: WARN max_schedule_depth is obsolete and ignored; schedules are bounded by schedule_max_fires and schedule_default_until")
		}
		schedules, err = schedule.Open(schedule.Config{
			Path: filepath.Join(cfg.StateDir, "schedules.json"),
			Fire: func(ctx context.Context, it schedule.Item) (schedule.Result, error) { return h.FireSchedule(ctx, it) },
			// Off the tick loop: it calls Zulip, and a slow server
			// must not hold up every other schedule.
			Stopped:         func(it schedule.Item, why schedule.Stop) { go h.ScheduleStopped(it, why) },
			MaxPerConv:      cfg.MaxSchedulesPerConv,
			MaxTotal:        cfg.MaxSchedulesTotal,
			MinInterval:     cfg.MinScheduleInterval(),
			DefaultUntil:    cfg.ScheduleUntil(),
			DefaultMaxFires: cfg.ScheduleMaxFires,
			SilentLimit:     cfg.ScheduleSilentLimit,
			MaxBackoff:      cfg.MaxScheduleBackoff(),
			MaxRearms:       cfg.ScheduleMaxRearms,
			Logf:            log.Printf,
		})
		if err != nil {
			log.Fatalf("schedules: %v", err)
		}
		// Large uploads: zlite's own targets when the server has them,
		// else the static files endpoint, else inline-only.
		probeCtx, cancelProbe := context.WithTimeout(ctx, config.DefaultZulipCallTimeout)
		zliteUploads, perr := zc.HasUploadTargets(probeCtx)
		cancelProbe()
		if perr != nil {
			log.Printf("zulip-acp: WARN upload-target probe: %v", perr)
		}
		switch {
		case cfg.SealRequired():
			// A file is never sealed: no upload path at all.
		case zliteUploads:
			uploadVia = "zlite"
		case cfg.FilesEnabled():
			uploadVia = "endpoint"
		}
		if uploadVia != "" {
			maxFileBytes = cfg.FilesMaxBytes()
		}
		if uploadVia == "" {
			log.Printf("zulip-acp: send_file is inline-only (no zlite upload targets, no files.public_url)")
		} else {
			log.Printf("zulip-acp: send_file uploads via %s", uploadVia)
		}
		tools, err = relaytool.New(relaytool.Config{
			Broker:    broker,
			ConvToken: func(k string) (string, bool) { return h.ConvToken(k) },
			// The handler is the FilePoster and the DownloadLinker;
			// large uploads need files.public_url (below).
			MaxFileBytes: maxFileBytes,
			Logf:         log.Printf,
		})
		if err != nil {
			log.Fatalf("relay-mcp: %v", err)
		}
	}

	agentVersion := handler.AgentVersionFromCmd(cfg.GetAgentCmd())
	agentBin := agentBinFor(cfg.GetAgentCmd())
	upd := newUpdater(cfg, version, agentBin, func() string {
		if v := agent.AgentInfo().Version; v != "" {
			return v
		}
		f := strings.Fields(agentVersion())
		if len(f) == 0 {
			return ""
		}
		return f[len(f)-1]
	},
		// h is assigned just below, before any event can arrive.
		func() []string { return h.CancelAll() },
		func(ctx context.Context) error { return h.WaitCancelled(ctx) },
		// A refused reload is the `!update` reply: "❌ Reload failed: …".
		gatedReload(*configPath, os.Getenv, func() error { return syscall.Kill(os.Getpid(), syscall.SIGHUP) }))

	selfBin, _ := os.Executable()
	au, err := newAutoUpdater(cfg, autoUpdateDeps{
		zc: poster, botID: me.UserID, version: version,
		relayBin: strings.TrimSuffix(selfBin, " (deleted)"), agentBin: agentBin,
		agentVersion: func() string { return agent.AgentInfo().Version },
		upd:          upd,
		idle:         readyToApply(*configPath, os.Getenv, func() bool { return h.Idle() }, log.Printf),
		health: func(ctx context.Context) error {
			if !queueUp.Load() {
				return errors.New("event queue not resumed yet")
			}
			if _, err := zc.Me(ctx); err != nil {
				return fmt.Errorf("zulip round-trip: %w", err)
			}
			if agent.AgentInfo().Version == "" {
				return errors.New("agent not initialised")
			}
			return nil
		},
		reload: gatedReload(*configPath, os.Getenv, func() error { return syscall.Kill(os.Getpid(), syscall.SIGHUP) }),
		logf:   log.Printf,
	})
	if err != nil {
		log.Fatalf("auto_update: %v", err)
	}
	var updateDecide func(context.Context, int64, int64, string) bool
	var updateStatus func() string
	if au != nil {
		updateDecide, updateStatus = updateDecider(au), au.Status
	}

	h, err = handler.New(handler.Config{
		Client:              poster,
		Sealed:              sealedFn,
		UpdateDecide:        updateDecide,
		UpdateStatus:        updateStatus,
		Degraded:            degradedLines(degraded),
		Mark:                markOrNil(mark),
		Updater:             upd,
		Agent:               agent,
		Commands:            broker,
		Schedules:           schedules,
		Loopback:            tools,
		Version:             version,
		AgentCmd:            strings.Join(cfg.GetAgentCmd(), " "),
		FirCmd:              firCmdFor(agentBin, cfg.GetAgentCmd()),
		OpsOwners:           cfg.UpdateOwnerIDs,
		AgentVersion:        agentVersion,
		StartTime:           time.Now(),
		Sessions:            sessions,
		Journal:             jr,
		ProbeStatus:         probed.Status,
		BotUserID:           me.UserID,
		BotFullName:         me.FullName,
		BotSenderIDs:        bots,
		Channels:            served,
		AllowedUsers:        cfg.AllowedUsers(),
		DMs:                 cfg.DMs,
		NoProgressTimeout:   cfg.NoProgressTimeout(),
		TurnCeiling:         cfg.TurnCeiling(),
		ZulipCallTimeout:    config.DefaultZulipCallTimeout,
		EditInterval:        cfg.EditInterval(),
		BatchEdits:          !cfg.GetStreamEdits(),
		TopicStatus:         statusMode,
		StatusBusy:          cfg.GetStatusBusy(),
		StatusQuestion:      cfg.GetStatusQuestion(),
		SpinnerInterval:     ptr(cfg.SpinnerInterval()),
		ReactSettle:         cfg.ReactSettle(),
		TypingInterval:      typingInterval,
		Budget:              cfg.Budget(),
		SealMarker:          cfg.SealMarker,
		ContinuationMarker:  cfg.ContinuationMarker,
		SilentSentinel:      cfg.GetSilentSentinel(),
		HideThinking:        cfg.HideThinking,
		PerUserSessions:     cfg.PerUserSessions(),
		AgentCwd:            cfg.AgentCwd(),
		PublicDownloadLinks: cfg.FilesPublicDownloadLinks(),
		Interject:           interject.New(agent, interjectConfig(cfg.Interject)),
		RepostOnClose:       cfg.GetRepostOnClose(),
		AckEmoji:            cfg.GetAckEmoji(),
		Reactions:           cfg.GetReactions(),
		Views:               views,
		Notifies:            notifies,
		Lifecycle:           lifecycle,
		Routes:              routes,
		ArchiveStreamID:     archiveID,
		ArchiveChannel:      archiveName,
		ArchiveMoveLimit:    archiveLimit,
		Deleter:             deleter,
		DeleteReady:         deleteReady,
		DeleteOwnersOnly:    cfg.Delete != nil && cfg.Delete.GetOwnersOnly(),
		DeleteEmoji:         cfg.DeleteEmoji(),

		Site:                    cfg.Site,
		SiteAliases:             cfg.GetSiteAliases(),
		InboundAttachments:      cfg.GetInboundAttachments(),
		MaxAttachmentBytes:      cfg.MaxAttachmentBytes,
		MaxAttachmentTotalBytes: cfg.MaxAttachmentTotalBytes,
		MaxInlineImagePixels:    cfg.GetMaxInlineImagePixels(),
		// The reaction seam, wired to the two relay-side reaction
		// controls. Capturing h is the same trick the loopback uses:
		// it is assigned below, before any event can arrive.
		// ArchiveReaction is inert when the control is disabled, so
		// this needs no condition; archive is tried FIRST because it
		// owns a confirmation cycle whose arming message must not be
		// shadowed by anything.
		ReactionTrigger: func(ctx context.Context, conv journal.Conv, ev zulipproto.Event, m *zulipproto.Message) bool {
			return h.ArchiveReaction(ctx, conv, ev, m) || h.BranchReaction(ctx, conv, ev, m)
		},
		QuickModels:     quickModels(cfg.QuickModels),
		QuickMenuEmoji:  cfg.GetQuickModelsMenuEmoji(),
		QuickSweepEmoji: cfg.GetQuickModelsSweepEmoji(),
		DefaultModel:    cfg.DefaultModel,
		Apps:            appObserver,
		Logf:            log.Printf,
	})
	if err != nil {
		log.Fatalf("handler: %v", err)
	}
	notify := func(text string) {
		if h.NotifyBusy(context.Background(), text) == 0 {
			log.Printf("zulip-acp: no turn in flight to report the refused reload to")
		}
	}
	refusedReload.Store(&notify)
	if cfgFallback != nil {
		reportFallback(ctx, poster.SendDirectMessage, cfg.UpdateOwnerIDs, fallbackNotice(*configPath, cfgFallback), log.Printf)
	}
	if len(degraded) > 0 {
		dmOwners(ctx, poster.SendDirectMessage, cfg.UpdateOwnerIDs, degradedNotice(*configPath, degraded), log.Printf)
	}
	var appServer *http.Server
	if apps != nil {
		ln, err := net.Listen("tcp", cfg.MCPAppsListen())
		if err != nil {
			log.Fatalf("mcp_apps listener: %v", err)
		}
		appServer = &http.Server{Handler: apps.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := appServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("zulip-acp: WARN mcp_apps listener: %v", err)
			}
		}()
		log.Printf("zulip-acp: MCP Apps on %s, links at %s", ln.Addr(), cfg.MCPApps.PublicURL)
	}
	// A restart killed the child agent, so any turn that was in flight
	// is dead. Say so rather than leaving a truncated answer that looks
	// complete.
	h.MarkInterrupted(ctx)
	go h.RunViews(ctx)
	// An `!update` that reloaded us left a marker: report the outcome
	// into the conversation that asked for it.
	if upd != nil {
		if err := upd.Resume(ctx, h.PostTo); err != nil {
			log.Printf("zulip-acp: WARN !update report: %v", err)
		}
	}
	if au != nil {
		// Health gate for an auto-applied update, then the poll loop.
		// Intake's context: a reload stops polling, and an interrupted
		// gate is re-run by the next image.
		go au.Run(intakeCtx)
		log.Printf("zulip-acp: auto_update=%s", au.Mode())
	}

	// Tools are registered only once the Handler exists: handler.New is
	// what wires it in as the broker's Controller, and relaytool asks
	// the broker which optional capabilities that Controller has.
	var filesServer *http.Server
	if uploadVia == "zlite" {
		broker.SetUploadTargeter(handler.NewZliteUploads(func() *handler.Handler { return h }, zc, config.DefaultZulipCallTimeout))
	}
	if uploadVia == "endpoint" {
		fs, err := fileshare.New(fileshare.Config{
			PublicURL: cfg.Files.PublicURL,
			Store: func(ctx context.Context, name, mimeType string, data []byte) (string, error) {
				return poster.Upload(ctx, name, zulipproto.ContentType(name, data), bytes.NewReader(data))
			},
			Logf: log.Printf,
		})
		if err != nil {
			log.Fatalf("files: %v", err)
		}
		broker.SetUploadTargeter(handler.NewUploads(func() *handler.Handler { return h }, fs))
		ln, err := net.Listen("tcp", cfg.FilesListen())
		if err != nil {
			log.Fatalf("files listener: %v", err)
		}
		filesServer = &http.Server{Handler: fs.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: fileshare.DefaultTTL}
		go func() {
			if err := filesServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("zulip-acp: WARN files listener: %v", err)
			}
		}()
		log.Printf("zulip-acp: upload endpoint on %s, targets at %s", ln.Addr(), cfg.Files.PublicURL)
	}
	if cfg.RelayMCP {
		tools.Register(mcpHost)
		// The Zulip-specific half: `history` and `rename_topic` need a
		// journal.Key, not a broker token, so they resolve identity
		// through ConvKey — the same server-side binding, one layer
		// earlier.
		zulipTools, err := zulipmcp.NewTools(zulipmcp.Config{
			Client:   poster,
			ConvKey:  func(k string) (journal.Key, bool) { return h.ConvKey(k) },
			Origin:   func(k string) (journal.Parent, bool) { return h.ConvOrigin(k) },
			Children: func(k string) ([]zulipmcp.Child, bool) { return h.ConvChildren(k) },
			Rename:   func(k journal.Key, title string) (string, error) { return h.RenameTopic(k, title) },
			Branch: func(k string, tasks []zulipmcp.BranchTask) ([]zulipmcp.BranchResult, error) {
				return h.BranchTasks(k, tasks)
			},
			React:      func(k string, id int64, emoji string) error { return h.ReactTo(k, id, emoji) },
			TopicState: h.SetTopicState,
			Inbox:      h.Inbox,
			Timeout:    config.DefaultZulipCallTimeout,
			Logf:       log.Printf,
		})
		if err != nil {
			log.Fatalf("relay-mcp history: %v", err)
		}
		zulipTools.Register(mcpHost)
		// The registry the predecessor image handed us across the
		// exec, BEFORE Listen so the first redirector to reconnect
		// already resolves. Seeding merges and supersedes; on a cold
		// start the var is unset and SeedTokens("") is a no-op.
		//
		// A malformed blob is NOT fatal, deliberately. It can only be
		// produced by our own predecessor (or by an operator setting
		// the var by hand), and the choice is between a relay that
		// refuses to come up — a hard outage, looped on by
		// Restart=on-failure, taking every conversation down — and one
		// that comes up with a fresh registry, where the only casualty
		// is the loopback tools of sessions that predate the exec:
		// exactly the (bounded, pre-existing) failure this feature
		// fixes. Degrade, and say so loudly.
		if err := mcpHost.SeedTokens(mcpTokenSeed); err != nil {
			log.Printf("zulip-acp: WARN relay-mcp token registry from the previous image is unusable (%v); sessions started before this reload have lost their relay tools until they are re-created", err)
		}
		// Everything between the exec and this line is a window in
		// which a redirector left over from the previous image cannot
		// reach anyone: it redials on a 50ms→2s schedule and gives up
		// after ~30s, at which point the agent's tools are gone for
		// good. Startup is sub-second normally, but it does talk to
		// Zulip (Me, streams, archive probe, MarkInterrupted) and
		// spawn the agent first, so a very sick server could eat that
		// budget. Nothing before this line may grow a long retry loop.
		if err := mcpHost.Listen(); err != nil {
			log.Fatalf("relay-mcp listener: %v", err)
		}
		go schedules.Run(intakeCtx)
		log.Printf("zulip-acp: relay MCP loopback on %s — the agent can post, schedule, read history and rename the topic in its own conversation", mcpHost.SocketPath())
	}

	// The catch-up runs only after a registration that starts with a
	// gap: a resumed or swapped queue still holds everything.
	var onFresh func(context.Context, zulipproto.RegisterResult)
	if mark != nil {
		onFresh = func(ctx context.Context, res zulipproto.RegisterResult) {
			if err := catchup.Run(ctx, catchup.Config{
				Source: poster,
				Store:  mark,
				Newest: res.MaxMessageID,
				Deliver: func(ctx context.Context, msgs []zulipproto.Message) {
					h.CatchUp(ctx, msgs, cfg.CatchupMaxAge())
				},
				Logf: log.Printf,
			}); err != nil {
				log.Printf("zulip-acp: WARN %v (messages posted while the relay was down are not answered)", err)
			}
		}
	}

	runner, err := zulipproto.NewRunner(zulipproto.RunnerConfig{
		Client:             zc,
		EventTypes:         eventTypes,
		Narrow:             narrow,
		AllPublicStreams:   allPublic,
		OnRegister:         onRegister,
		OnFreshRegister:    onFresh,
		Handoff:            handoff,
		ResumeQueueID:      cursor.QueueID,
		ResumeLastEventID:  cursor.LastEventID,
		ResumeRegistration: cursor.Registration,
		// The queue must outlive the longest a reload can hold it
		// unpolled: a turn drains for up to -reload-drain-deadline,
		// and the server collects an unpolled queue after ten
		// minutes. A short drain must not ask for less than those
		// ten: a network outage leaves the queue unpolled too.
		QueueLifespan: max(*reloadDrain, reload.DefaultReloadDrain) + 5*time.Minute,
		Handle: func(ctx context.Context, ev zulipproto.Event) {
			// The served set is updated from the same goroutine that
			// dispatches messages, so a message can never be judged
			// against a set older than the subscription event that
			// preceded it.
			if sealedClient != nil {
				// Open first, so nothing past this line sees
				// ciphertext; content that does not open is dropped.
				var ok bool
				if ev, ok = sealedClient.OpenEvent(ctx, ev); !ok {
					return
				}
				sealedClient.Declassify(ctx, ev)
			}
			served.Apply(ev)
			h.Handle(ctx, ev)
		},
		Logf: log.Printf,
	})
	if err != nil {
		log.Fatalf("events: %v", err)
	}

	log.Printf("zulip-acp: listening")
	runErr := runner.Run(ctx)
	reloading := errors.Is(runErr, zulipproto.ErrHandoff)

	// Polling has stopped, so nothing new is coming in — and a reaction
	// still sitting in its coalescing buffer is not a turn anybody is
	// waiting on. Drop those before the drain, or a debounce could
	// expire mid-drain and start a turn that the re-exec then kills.
	if n := h.DropPendingReactions(); n > 0 {
		log.Printf("zulip-acp: dropped %d buffered reaction(s) on shutdown", n)
	}

	// Let in-flight turns finish posting before the agent is closed. On
	// a reload this is the step that makes an agent's own reply survive
	// its own `systemctl --user reload`: the signal has already been
	// delivered and the call has already returned, and we are waiting
	// here for exactly that turn.
	reloading = reload.Finish(ctx, reload.FinishConfig{
		Reloading:      reloading,
		Idle:           h,
		ReloadDeadline: *reloadDrain,
		StopDeadline:   *stopDrain,
		DiscardQueue:   runner.Discard,
		Logf:           log.Printf,
		Busy:           h.Busy,
		CancelAll:      h.CancelForReload,
		WaitCancelled:  h.WaitCancelled,
	})

	if filesServer != nil {
		_ = filesServer.Close()
	}
	if appServer != nil {
		_ = appServer.Close()
	}
	if !reloading {
		log.Printf("zulip-acp: stopped")
		return
	}

	// Everything holding a child process or socket must go before the
	// exec: it runs no deferred functions. The MCP token registry is
	// read out first — cleanup closes the host — and travels ONLY in
	// the environment of the image we are becoming.
	reexec = true
	var mcpTokens string
	if mcpHost != nil {
		mcpTokens = mcpHost.ExportTokens()
	}
	cleanup()
	qid, last := runner.Cursor()
	c := reload.Cursor{QueueID: qid, LastEventID: last, Registration: runner.Registration()}
	if !c.Valid() {
		// The queue had already died (expired, or a silence
		// re-registration was in flight) when the reload landed. The
		// successor registers fresh, which skips everything posted
		// since — the one case where a reload is as lossy as a restart.
		log.Printf("zulip-acp: WARN no live event queue to hand on; the new image will register a fresh one and miss anything posted in the meantime")
	}
	log.Printf("zulip-acp: re-exec with %s", c)
	// Only returns on failure. The queue is still alive server-side, so
	// a failed exec strands it — say so, and exit non-zero so
	// Restart=on-failure brings the relay back.
	log.Fatalf("zulip-acp: %v (the event queue is orphaned; a fresh registration will miss messages posted since %d)", reload.Exec(c, mcpTokens), last)
}

// appsBackend gives mcpapps the handler, which exists only after the
// Apps store it observes through has been built.
type appsBackend struct{ h **handler.Handler }

func (b appsBackend) ReadResource(ctx context.Context, conv, server, uri string) (json.RawMessage, error) {
	return (*b.h).ReadResource(ctx, conv, server, uri)
}

func (b appsBackend) CallTool(ctx context.Context, conv, server, name string, args json.RawMessage) (json.RawMessage, error) {
	return (*b.h).CallTool(ctx, conv, server, name, args)
}

func (b appsBackend) Message(ctx context.Context, conv, label, text string) error {
	return (*b.h).Message(ctx, conv, label, text)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ptr returns a pointer to v. The relay resolves the spinner period
// itself — including the 0 that means "do not animate" — so it must
// hand the handler an explicit value, never a nil "use your default".
func ptr[T any](v T) *T { return &v }

// quickModels converts the config shortlist to the handler's type. The
// handler does not import config.
func quickModels(in []config.QuickModel) []handler.QuickModel {
	out := make([]handler.QuickModel, 0, len(in))
	for _, q := range in {
		out = append(out, handler.QuickModel{Emoji: q.Emoji, Model: q.Model, Label: q.Label})
	}
	return out
}

// interjectConfig adds the relay log to the operator's interject
// config, so a steer the agent refuses is never silent.
func interjectConfig(c interject.Config) interject.Config {
	c.Logf = log.Printf
	return c
}
