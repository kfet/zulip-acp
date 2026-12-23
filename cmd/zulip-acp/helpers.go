package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kfet/acp-kit/state"
	"github.com/kfet/acp-kit/update"
	"github.com/kfet/zulip-acp/internal/updater"

	kit "github.com/kfet/acp-kit/sysprompt"
	"github.com/kfet/zulip-acp/internal/catchup"
	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/handler"
	"github.com/kfet/zulip-acp/internal/skills"
	"github.com/kfet/zulip-acp/internal/sysprompt"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// Test seams. Production points these at the real loaders.
var (
	loadBuiltinSkills = skills.LoadBuiltin
	loadDirSkills     = skills.LoadDir
)

// archiveProbe is the Zulip surface resolveArchive needs: whether this
// bot may move messages between channels, and how far back it may
// reach when it does.
type archiveProbe interface {
	ChannelMovePolicy(ctx context.Context, user zulipproto.User) (zulipproto.MovePolicy, error)
}

// channelLookup is the served-channel allowlist, narrowed to the one
// question resolveArchive asks it.
type channelLookup interface {
	Name(streamID int64) (string, bool)
}

// resolveArchive settles, at startup, whether the archive control can
// work — and returns (0, "") when it cannot, so the relay simply does
// not offer it.
//
// Three preconditions, each with its own log line, because "archiving
// is off" is useless to an operator who cannot see WHY:
//
//  1. a destination channel is configured and visible to the bot;
//  2. the relay does not SERVE that channel — an archived topic must
//     not be able to re-engage the relay, which is the entire reason
//     the destination is an unserved channel rather than a topic
//     prefix;
//  3. realm policy lets this bot move messages between channels
//     (can_move_messages_between_channels_group).
//
// An UNKNOWN answer to (3) — an older server, a locked-down API — is
// treated as no. The point of checking here is that nobody should
// discover the answer by tapping :wastebasket: and watching a warning
// be posted for an action that cannot happen.
//
// It also returns the realm's move TIME limit as it applies to this
// bot (zero when none does). That one cannot disable the feature —
// whether a given topic is young enough is a per-topic question — but
// carrying it into the handler is what lets the archive refuse a topic
// it cannot move BEFORE it ends the conversation.
func resolveArchive(ctx context.Context, cfg *config.Config, probe archiveProbe, streams []zulipproto.Stream, served channelLookup, bot zulipproto.User) (int64, string, time.Duration) {
	want := cfg.GetArchiveChannel()
	if want == "" {
		log.Printf("zulip-acp: topic archiving is disabled (\"archive_channel\": \"\")")
		return 0, "", 0
	}
	if cfg.SealRequired() && cfg.ArchiveChannel == nil {
		log.Printf("zulip-acp: topic archiving is OFF in strict mode: the default archive channel #%s is not sealed, "+
			"and a move out of a sealed channel is refused. Name a sealed channel in \"archive_channel\" to archive.", want)
		return 0, "", 0
	}
	s, ok := cfg.ResolveArchiveChannel(streams)
	if !ok {
		log.Printf("zulip-acp: topic archiving is OFF: no channel %q is visible to the bot. "+
			"Create it (a channel this relay does NOT serve; the relay subscribes the bot to it) or set \"archive_channel\".", want)
		return 0, "", 0
	}
	if name, isServed := served.Name(s.StreamID); isServed {
		log.Printf("zulip-acp: topic archiving is OFF: the archive channel #%s (%d) is one this relay serves, "+
			"so an archived topic could just re-engage it. Point \"archive_channel\" at a channel outside the served set.", name, s.StreamID)
		return 0, "", 0
	}
	policy, err := probe.ChannelMovePolicy(ctx, bot)
	if err != nil {
		log.Printf("zulip-acp: topic archiving is OFF: cannot tell whether this bot may move messages between channels (%v). "+
			"Zulip 12.0+ is needed to answer that for a bot user; until then, leave it off rather than fail on the tap.", err)
		return 0, "", 0
	}
	if !policy.Allowed {
		log.Printf("zulip-acp: topic archiving is OFF: realm policy (%s) does not let this bot move messages between channels. "+
			"Add it to that group to enable archiving.", zulipproto.RealmMoveBetweenChannels)
		return 0, "", 0
	}
	if policy.Limit > 0 {
		log.Printf("zulip-acp: topic archiving is on, but bounded: this realm (%s) only lets this bot move messages sent within %s, "+
			"so a topic reaching further back is refused rather than half-archived. Set that limit to \"any time\", or give the bot the moderator role, to lift it.",
			zulipproto.RealmMoveBetweenChannelsLimit, policy.Limit)
	}
	log.Printf("zulip-acp: topic archiving is on: :wastebasket: on my last message, or !archive, moves a topic to #%s (%d) after a confirmation", s.Name, s.StreamID)
	return s.StreamID, s.Name, policy.Limit
}

// archiveSubscriber subscribes the bot to a channel.
type archiveSubscriber interface {
	Subscribe(ctx context.Context, name string) error
}

// subscribeArchive subscribes the bot to the archive channel, and
// returns whether the event queue must still ask for
// all_public_streams.
//
// Zulip sends a reaction event only to the subscribers of the
// message's channel. all_public_streams brings in the MESSAGE events
// of an unsubscribed public channel, never its reaction events, so
// without the subscription :recycle: is never seen. The served set
// excludes the channel (channels.Set.Exclude), so the subscription
// does not make an archived topic engage the relay again.
//
// When the subscription fails, the relay falls back to
// all_public_streams for a public channel: `!restore` then still
// works, :recycle: does not.
func subscribeArchive(ctx context.Context, sub archiveSubscriber, streams []zulipproto.Stream, archiveID int64, name string) bool {
	err := sub.Subscribe(ctx, name)
	if err == nil {
		log.Printf("zulip-acp: the bot is subscribed to the archive channel #%s (%d) so that :recycle: and !restore reach it; every other message and reaction there is ignored", name, archiveID)
		return false
	}
	allPublic := archivePublic(streams, archiveID)
	log.Printf("zulip-acp: WARN cannot subscribe the bot to the archive channel #%s (%d): %v. "+
		":recycle: will not restore a topic (Zulip sends reaction events to subscribers only); !restore still works when the channel is public (all_public_streams=%t). "+
		"Subscribe the bot to #%s to fix it.", name, archiveID, err, allPublic, name)
	return allPublic
}

// archivePublic reports whether the channel is public: only then does
// all_public_streams carry its messages to an unsubscribed bot.
func archivePublic(streams []zulipproto.Stream, archiveID int64) bool {
	for _, s := range streams {
		if s.StreamID == archiveID {
			return !s.InviteOnly
		}
	}
	return false
}

// resolveRoutes resolves the routes at startup. A route that names a
// missing channel is off (see config.Degraded). A route from a channel to
// itself is autotopic: it is added to autotopic and to explicit, and
// its link_back is ignored. A route to another channel is returned in cross, and its
// from channel is added to explicit, because the relay must read it.
// A cross route whose to channel is not served, nor the from of a
// route, (and the relay does not
// follow its subscriptions) is dropped: the moved topic would have no
// conversation. When the bot may not move messages between channels,
// or that cannot be told, every cross route is dropped.
func resolveRoutes(ctx context.Context, cfg *config.Config, probe archiveProbe, streams []zulipproto.Stream,
	explicit, autotopic map[int64]string, bot zulipproto.User) map[int64]handler.Route {
	routes := cfg.ResolveRoutes(streams)
	names := map[int64]string{}
	for _, s := range streams {
		names[s.StreamID] = s.Name
	}
	name := func(id int64) string { return names[id] }
	// The from channel of every route is served, whatever the order.
	froms := map[int64]bool{}
	for _, r := range routes {
		froms[r.From] = true
	}
	served := func(id int64) bool {
		_, ok := explicit[id]
		return ok || froms[id] || cfg.FollowsSubscriptions()
	}
	cross := map[int64]handler.Route{}
	for _, r := range routes {
		if r.From == r.To {
			autotopic[r.From] = name(r.From)
			explicit[r.From] = name(r.From)
			log.Printf("zulip-acp: route #%s → #%s is autotopic", name(r.From), name(r.To))
			continue
		}
		if !served(r.To) {
			log.Printf("zulip-acp: route #%s → #%s is OFF: the relay does not serve #%s. Add it to \"channels\".", name(r.From), name(r.To), name(r.To))
			continue
		}
		cross[r.From] = handler.Route{To: r.To, LinkBack: r.LinkBack}
	}
	if len(cross) == 0 {
		return nil
	}
	policy, err := probe.ChannelMovePolicy(ctx, bot)
	if err != nil || !policy.Allowed {
		why := fmt.Sprintf("realm policy (%s) does not let this bot move messages between channels", zulipproto.RealmMoveBetweenChannels)
		if err != nil {
			why = fmt.Sprintf("cannot tell whether this bot may move messages between channels (%v)", err)
		}
		log.Printf("zulip-acp: routes between channels are OFF: %s", why)
		return nil
	}
	for from, r := range cross {
		explicit[from] = name(from)
		log.Printf("zulip-acp: route on: a new topic in #%s moves to #%s (link_back %v)", name(from), name(r.To), r.LinkBack)
	}
	return cross
}

// resolveViews resolves the views and notify entries at startup. An
// entry that names a missing channel is off (see config.Degraded). A
// view at a channel the relay serves is logged: humans posting there
// would start turns.
func resolveViews(cfg *config.Config, streams []zulipproto.Stream, served channelLookup) ([]config.ResolvedView, []config.ResolvedNotify) {
	views, notes := cfg.ResolveViews(streams)
	for _, v := range views {
		if _, ok := served.Name(v.StreamID); ok {
			log.Printf("zulip-acp: WARN %s is in a served channel: a message posted there starts a turn.", v.Key)
		}
		log.Printf("zulip-acp: %s on", v.Key)
	}
	for _, n := range notes {
		log.Printf("zulip-acp: %s on", n.Key)
	}
	return views, notes
}

// resolveLifecycle resolves the lifecycle rules at startup and logs
// whether they can act: they need archiving on, and the realm's move
// time limit bounds how old a topic they can move.
func resolveLifecycle(cfg *config.Config, streams []zulipproto.Stream, archiveID int64, limit time.Duration) []config.ResolvedLifecycle {
	rules := cfg.ResolveLifecycle(streams)
	if len(rules) == 0 {
		return rules
	}
	switch {
	case archiveID == 0:
		log.Printf("zulip-acp: lifecycle is OFF: %d rule(s), but topic archiving is off (see above)", len(rules))
	case limit > 0:
		log.Printf("zulip-acp: lifecycle on: %d rule(s); the bot can only move topics whose oldest message is within %s — older topics are skipped", len(rules), limit)
	default:
		log.Printf("zulip-acp: lifecycle on: %d rule(s); the bot can move topics of any age", len(rules))
	}
	return rules
}

// typingProbe is the Zulip surface resolveTypingInterval needs: how
// long this server keeps a typing `start` alive.
type typingProbe interface {
	TypingStartedExpiry(ctx context.Context) (time.Duration, error)
}

// resolveTypingInterval settles the typing-refresh cadence at startup,
// from the realm's own expiry period. Every mode needs it: quiet mode
// types for every turn, and a reaction turn types in streaming mode
// too, because it posts no placeholder.
//
// A probe that fails is NOT fatal and does not disable liveness: the
// stock 15s expiry is what an unpatched realm uses anyway, so the
// fallback cadence is right far more often than it is wrong, and the
// worst case is an indicator that blinks rather than one that is
// missing.
func resolveTypingInterval(ctx context.Context, probe typingProbe) time.Duration {
	expiry, err := probe.TypingStartedExpiry(ctx)
	if err != nil {
		log.Printf("zulip-acp: could not read %s (%v); refreshing the typing indicator every %s",
			zulipproto.ServerTypingExpirySetting, err, handler.TypingIntervalFor(zulipproto.DefaultTypingExpiry))
		expiry = zulipproto.DefaultTypingExpiry
	}
	d := handler.TypingIntervalFor(expiry)
	log.Printf("zulip-acp: the typing indicator is refreshed every %s (server expiry %s)", d, expiry)
	return d
}

// systemPromptProvider returns a func evaluated at every session
// create/resume, so a skill dropped into <config-dir>/skills/ is picked
// up without restarting the relay.
//
// The embedded bundle cannot change at runtime, so builtins are loaded
// exactly once, here: LoadBuiltin extracts files under the state dir
// with a non-atomic read-compare-write, and calling it from
// concurrently created sessions could let the agent observe a
// half-written SKILL.md.
// Only the host dir — a read-only walk — is rescanned per session.
func systemPromptProvider(cfgPath string, cfg *config.Config) func() string {
	if cfg.DisableSystemPrompt {
		// No prompt at all, so never touch the skill dirs.
		return func() string { return "" }
	}
	builtin, err := loadBuiltinSkills(cfg.StateDir)
	if err != nil {
		log.Printf("skills: builtin load failed (continuing): %v", err)
	}
	builtin = gateWidgets(builtin, cfg.Widgets)
	widgetsSite := ""
	if cfg.Widgets {
		widgetsSite = cfg.GetPublicURL()
	}
	dir := config.DefaultConfigDir()
	if cfgPath != "" {
		dir = filepath.Dir(cfgPath)
	}
	hostDir := filepath.Join(dir, "skills")
	notesDir := config.NotesDir()
	tmpl, err := sysprompt.Load(promptFile(cfgPath, cfg.SystemPromptFile))
	if err != nil {
		log.Printf("system_prompt_file: %v (using the built-in prompt)", err)
		tmpl = sysprompt.Default
	}
	return func() string {
		// The watchdog note is acp-kit's, rendered from the window
		// this relay actually arms, so the agent knows the window
		// before it picks a poll interval.
		return kit.Compose(tmpl.Resolve(cfg.SystemPrompt, false,
			buildSkillsCatalog(builtin, hostDir), cfg.GetSilentSentinel(), cfg.GetReactions(), cfg.DeleteEmoji(), widgetsSite, cfg.RelayMCP),
			kit.Compose(kit.LivenessNote(cfg.NoProgressTimeout()), sealedFilesNote(cfg), ""),
			// Rebuilt per session: notes change while the relay runs.
			sysprompt.NotesIndex(os.DirFS(notesDir), notesDir))
	}
}

// sealedFilesNote tells the agent that files are off, in strict mode
// (every channel is sealed, and every upload is refused). Without it the
// agent writes to the outbox and promises an attachment that never comes.
func sealedFilesNote(cfg *config.Config) string {
	if !cfg.SealRequired() {
		return ""
	}
	return "Files are off: every channel here is sealed, and the server would keep a file in plaintext. " +
		"Do not write files to ./outbox/ and do not promise an attachment: give the content in the message text."
}

// promptFile resolves a relative system_prompt_file against the
// directory of the config file, like the host skills dir.
func promptFile(cfgPath, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	dir := config.DefaultConfigDir()
	if cfgPath != "" {
		dir = filepath.Dir(cfgPath)
	}
	return filepath.Join(dir, p)
}

// widgetsSkill is the bundled skill that only a widgets realm lists.
const widgetsSkill = "widgets"

// gateWidgets drops the widgets skill unless the realm has widgets on.
// On a stock realm a widget is only a collapsed spoiler, so the skill
// would teach the agent to post something nobody can use.
func gateWidgets(builtin []skills.Skill, on bool) []skills.Skill {
	if on {
		return builtin
	}
	out := make([]skills.Skill, 0, len(builtin))
	for _, s := range builtin {
		if s.Name != widgetsSkill {
			out = append(out, s)
		}
	}
	return out
}

// buildSkillsCatalog renders the <available_skills> block injected into
// every session's system prompt. Host skills, read from
// <hostDir>/*/SKILL.md, override same-named builtins — that is the
// disable mechanism.
//
// A host-dir failure is logged and swallowed: a missing or malformed
// skill dir must never cost the relay its system prompt, since the
// agent is still usable without a catalog.
func buildSkillsCatalog(builtin []skills.Skill, hostDir string) string {
	host, err := loadDirSkills(hostDir)
	if err != nil {
		log.Printf("skills: host dir %s: %v (continuing)", hostDir, err)
	}
	merged := skills.Merge([][]skills.Skill{builtin, host}, nil)
	if len(merged) == 0 {
		return ""
	}
	names := make([]string, 0, len(merged))
	for _, s := range merged {
		names = append(names, s.Name)
	}
	log.Printf("skills: %d builtin + %d host -> injected %d (%s)",
		len(builtin), len(host), len(merged), strings.Join(names, ","))
	return skills.FormatCatalog(merged)
}

// selfUpdateArgs is the relay's own `update` for `!update`: swap only
// this binary, ask nothing, reload nothing. The Updater owns the one
// reload; discovery would SIGHUP this relay (and others) a second time,
// before the reload marker exists.
func selfUpdateArgs(self string) []string { return []string{"update", "-binary", self} }

// newUpdater builds the `!update` command for this relay, or nil when no
// owner is configured (the command then stays unrecognised).
func newUpdater(cfg *config.Config, version string, agentBin string, agentVersion func() string, cancelAll func() []string, waitIdle func(context.Context) error, reload func() error) *update.Updater {
	if len(cfg.UpdateOwnerIDs) == 0 {
		return nil
	}
	self, _ := os.Executable()
	// After an on-disk swap Linux reports the running image as
	// "<path> (deleted)"; the path is what `update` must exec.
	self = strings.TrimSuffix(self, " (deleted)")
	u := update.Config{
		RelayName:    updater.Binary,
		RelayVersion: version,
		RelayBin:     self,
		AgentBin:     agentBin,
		Owners:       cfg.UpdateOwners(),
		StateDir:     cfg.StateDir,
		Fleet:        cfg.IsFleetManaged(),
		LockFile:     cfg.FleetLockFile,
		ConvergeCmd:  cfg.UpdateConvergeCmd,
		ConvergeWrap: convergeWrap(os.Getenv, resolveBin),
		// The job needs no relay credential; same list the agent loses.
		SecretEnvNames: cfg.AgentClientConfig(nil).SecretEnvNames,
		Logf:           log.Printf,
		UpdateSelf:     update.CommandHook(self, selfUpdateArgs(self)...),
		AgentVersion:   agentVersion,
		AgentPID:       func() int { return childPID(procRoot, os.Getpid(), agentBin) },
		CancelAll:      cancelAll,
		WaitIdle:       waitIdle,
		Reload:         reload,
	}
	if agentBin != "" {
		u.UpdateAgent = update.CommandHook(agentBin, "update")
	}
	return update.New(u)
}

// convergeWrap returns the argv prefix for the `!update` converge job.
// Under systemd the job runs in its own transient scope: converge may
// hard-restart this unit, and that kills every process in the unit's
// cgroup — the job itself included, before it can report.
func convergeWrap(getenv func(string) string, lookup func(string) string) []string {
	if getenv("INVOCATION_ID") == "" {
		return nil
	}
	if bin := lookup("systemd-run"); bin != "" {
		return []string{bin, "--user", "--scope", "--quiet", "--collect"}
	}
	return nil
}

// procRoot is /proc, a test seam.
var procRoot = "/proc"

// childPID returns the pid of this process's child running bin (by
// resolved executable path), or 0.
func childPID(root string, self int, bin string) int {
	if bin == "" {
		return 0
	}
	// bin may be a symlink (Homebrew's bin/fir -> Cellar/<ver>/bin/fir);
	// /proc/<pid>/exe is always the resolved file.
	if r, err := filepath.EvalSymlinks(bin); err == nil {
		bin = r
	}
	tasks, _ := filepath.Glob(filepath.Join(root, strconv.Itoa(self), "task", "*", "children"))
	for _, t := range tasks {
		b, _ := os.ReadFile(t)
		for _, f := range strings.Fields(string(b)) {
			exe, _ := os.Readlink(filepath.Join(root, f, "exe"))
			if strings.TrimSuffix(exe, " (deleted)") == bin {
				pid, _ := strconv.Atoi(f)
				return pid
			}
		}
	}
	return 0
}

// agentBinFor resolves the agent binary from agent_cmd, or "" when the
// command is not fir itself (an ssh or wrapper command): updating
// `ssh` would be wrong, so the agent half of `!update` is then refused.
func agentBinFor(argv []string) string {
	if len(argv) == 0 || filepath.Base(argv[0]) != "fir" {
		return ""
	}
	// Keep the symlink: Homebrew moves the real file to a new Cellar
	// version directory on update, so a resolved path goes stale
	// (lost version, no .prev copy).
	p, err := exec.LookPath(argv[0])
	if err != nil {
		return ""
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	return p
}

// resolveBin resolves a command name to an absolute, symlink-free path,
// or "" when it cannot be found.
func resolveBin(name string) string {
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	return p
}

// markOrNil keeps a nil *catchup.Store from becoming a non-nil
// handler.Mark interface.
func markOrNil(s *catchup.Store) handler.Mark {
	if s == nil {
		return nil
	}
	return s
}

// firCmdFor is the argv prefix for `!fir`, `!skills` and `!run`: the
// agent's own fir binary, with the agent's --agent-dir when it has one,
// so the CLI sees the same config, credentials and skills as the agent.
// It is nil when the agent is not fir.
func firCmdFor(bin string, agentArgv []string) []string {
	if bin == "" {
		return nil
	}
	out := []string{bin}
	for i, a := range agentArgv {
		switch {
		case a == "--agent-dir" && i+1 < len(agentArgv):
			out = append(out, a, agentArgv[i+1])
		case strings.HasPrefix(a, "--agent-dir="):
			out = append(out, a)
		}
	}
	return out
}

// deleteBot is what the `delete` block's second client must do: prove
// its key at startup, then delete topics.
type deleteBot interface {
	Me(ctx context.Context) (zulipproto.User, error)
	handler.TopicDeleter
}

// newDeleteBot builds the `delete` block's client. A seam for tests.
var newDeleteBot = func(site, email, key string) (deleteBot, error) {
	return zulipproto.New(zulipproto.Config{Site: site, Email: email, APIKey: key})
}

// resolveDeleter decides who performs the delete-emoji delete, and whether
// the relay may offer it.
//
// With a `delete` block, a second client built from its key file does
// the delete. The key stays in this process: it is not in the config,
// the agent's environment or any log line. Without the block, the
// relay bot tries itself, and the relay offers the delete emoji only when the
// bot is an administrator.
func resolveDeleter(ctx context.Context, cfg *config.Config, me zulipproto.User) (handler.TopicDeleter, bool, error) {
	d := cfg.Delete
	if d == nil {
		admin := me.Role > 0 && me.Role <= zulipproto.RoleAdministrator
		if !admin {
			log.Printf("zulip-acp: topic delete (:%s:) is not offered: there is no \"delete\" config block and this bot is not an administrator", cfg.DeleteEmoji())
		}
		return nil, admin, nil
	}
	key, err := d.ReadDeleteKey()
	if err != nil {
		return nil, false, err
	}
	bot, err := newDeleteBot(cfg.Site, d.BotEmail, key)
	if err != nil {
		return nil, false, fmt.Errorf("delete: %w", err)
	}
	who, err := bot.Me(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("delete: cannot authenticate as %s: %w", d.BotEmail, err)
	}
	log.Printf("zulip-acp: topic delete (:%s:) is on: %s (user %d) performs it; owners only: %t", cfg.DeleteEmoji(), who.Email, who.UserID, d.GetOwnersOnly())
	return bot, true, nil
}

// cwdFor is the state manager's cwd layout. cwd_mode "local" keeps the
// default (a directory per session under the state dir). cwd_mode
// "agent" sends the opaque handler.AgentCwd placeholder and creates
// nothing on this host.
func cwdFor(cfg *config.Config) state.CwdFor {
	if !cfg.AgentCwd() {
		return nil
	}
	return func(_, key string) (string, error) { return handler.AgentCwd(key), nil }
}

// statusModeOf maps the config's topic status mode to the handler's.
func statusModeOf(m config.TopicStatusMode) handler.StatusMode {
	switch m {
	case config.TopicStatusResolve:
		return handler.StatusResolve
	case config.TopicStatusEmoji:
		return handler.StatusEmoji
	}
	return handler.StatusOff
}
