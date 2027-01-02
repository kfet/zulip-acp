// Package config loads the zulip-acp JSON config file.
package config

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/kfet/acp-kit/autoupdate"
	"github.com/kfet/acp-kit/interject"
	"github.com/kfet/acp-kit/schedule"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/statusline"
	"github.com/kfet/zulip-acp/internal/imagefit"
	"github.com/kfet/zulip-acp/internal/reload"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// Defaults for the tunables an operator rarely needs to touch.
const (
	DefaultIdleTimeout = 30 * time.Minute
	// DefaultCatchupMaxAge is how far back the offline catch-up reads
	// when the config does not say.
	DefaultCatchupMaxAge = 24 * time.Hour
	// DefaultNoProgressTimeout bounds a WEDGED turn: two minutes with
	// no agent output and no tool activity at all. It is not a working
	// bound — see Config.NoProgressTimeout.
	DefaultNoProgressTimeout = 2 * time.Minute
	// DefaultZulipCallTimeout bounds a single relay-initiated Zulip API
	// call made outside a turn (the `post` loopback tool, the relay-MCP
	// history/rename tools). These used to borrow prompt_timeout, which
	// no longer has a default to borrow; they are HTTP requests, not
	// turns, and one wedged request must not hang the agent forever.
	DefaultZulipCallTimeout = 2 * time.Minute
	// DefaultTurnCeiling is the absolute wall-clock cap on one turn
	// when prompt_timeout_seconds is unset. The no-progress watchdog
	// cannot stop a turn that keeps making progress; an 11-hour turn
	// once hung a graceful reload that way.
	DefaultTurnCeiling = 2 * time.Hour
	// minInlineImagePixels floors a non-zero max_inline_image_pixels.
	// 64px on the long edge is already unreadable; below it the
	// operator meant 0.
	minInlineImagePixels = 64
	// DefaultEditInterval coalesces streaming edits. Zulip sustains
	// ~15 edits/sec without complaint, so this is a kindness to the
	// reader (every edit re-renders the whole message, on the server
	// and again on the phone) rather than a rate limit.
	DefaultEditInterval = 300 * time.Millisecond
	// DefaultSpinnerInterval animates the "Thinking…" placeholder
	// while the agent has produced nothing yet. Same reasoning as
	// DefaultEditInterval: readability, not a rate limit.
	DefaultSpinnerInterval = 900 * time.Millisecond

	// DefaultReactSettle is the pause before pre-added reactions.
	DefaultReactSettle = 200 * time.Millisecond
	// DefaultSilentSentinel matches slack-acp and poe-acp so one fir
	// agent can serve every relay.
	DefaultSilentSentinel = "<<SILENT>>"
	// DefaultAckEmoji is the reaction the relay puts on a message the
	// moment it accepts it for handling, and removes when the turn
	// ends. Zulip has no typing indicator and a reaction is the only
	// acknowledgement that costs no message and can be retracted.
	DefaultAckEmoji = "eyes"
	// ChannelSentinel in the channels list means "also serve every
	// channel the bot is subscribed to, as that changes". It may stand
	// alone or sit alongside explicit names and ids.
	ChannelSentinel = "*"
	// DefaultArchiveChannel is where `!archive` (and the :wastebasket:
	// reaction) moves a topic when archive_channel is unset. The
	// feature stays off unless a channel of this name actually exists
	// and the bot may move messages into it — see
	// Config.GetArchiveChannel.
	DefaultArchiveChannel = "archive"
	// DefaultQuickModelsMenuEmoji opens the emoji model switcher.
	DefaultQuickModelsMenuEmoji = "gear"
	// DefaultQuickModelsSweepEmoji applies a switch to all sessions.
	DefaultQuickModelsSweepEmoji = "www"
	// MaxQuickModels caps the switcher shortlist. A menu longer than
	// this is not quick, and each entry costs one reaction on the menu.
	MaxQuickModels = 5
)

// QuickModel is one entry of the emoji model switcher.
type QuickModel struct {
	// Emoji is the bare Zulip emoji name, e.g. "fish".
	Emoji string `json:"emoji"`
	// Model is the agent model id, e.g. "sakana/ultra", or a selector
	// for the newest model of a family: "anthropic/claude-opus-*" or
	// "anthropic/opus/latest".
	Model string `json:"model"`
	// Label is the human name shown in the menu. Unset = Model.
	Label string `json:"label,omitempty"`
}

// Route moves a new human post from one channel to another as a new
// task topic. See Config.Routes.
type Route struct {
	// From is the channel, by name or id, where a post is taken.
	From string `json:"from"`
	// To is the channel, by name or id, where the task topic is made.
	To string `json:"to"`
	// LinkBack posts a link to the new topic where the post was.
	LinkBack bool `json:"link_back,omitempty"`
}

// View is one relay-edited message that lists topics by state. See
// Config.Views.
type View struct {
	// At is where the message is: "channel/topic". The channel is a
	// name or an id; the text up to the first "/" is the channel.
	At string `json:"at"`
	// Sources are the channels, by name or id, whose topics are listed.
	// More than one makes a roll-up.
	Sources []string `json:"sources"`
	// Groups are the sections, in order. Unset = DefaultViewGroups.
	Groups []ViewGroup `json:"groups,omitempty"`
	// StaleAfter is how long a waiting or needs_you topic may be idle
	// before it shows as stalled (waiting) or stale (needs_you), below
	// the fresh topics of its group, as a Go duration such as "72h".
	// Unset = never.
	StaleAfter string `json:"stale_after,omitempty"`
	// Collapse folds the groups that list one of its states into a
	// spoiler block at the end of the view. Unset = nothing folds.
	Collapse *ViewCollapse `json:"collapse,omitempty"`
}

// ViewCollapse is View.Collapse.
type ViewCollapse struct {
	// States are the states whose groups fold.
	States []string `json:"states"`
	// Show is how many of the newest topics a folded group lists.
	// Unset = DefaultCollapseShow.
	Show int `json:"show,omitempty"`
}

// DefaultCollapseShow is ViewCollapse.Show when unset.
const DefaultCollapseShow = 5

// Lifecycle is one rule that acts on a topic by itself. See
// Config.Lifecycle.
type Lifecycle struct {
	// When is the condition: the topic is in one of the states and has
	// been idle at least that long.
	When LifecycleWhen `json:"when"`
	// Action is what is done. Only "archive": the topic moves to
	// archive_channel, as `!archive` does.
	Action string `json:"action"`
	// PrefixSource puts the source channel name in front of the topic
	// name when the topic moves, as "channel: topic".
	PrefixSource bool `json:"prefix_source,omitempty"`
	// Sources are the channels whose topics the rule acts on. Unset =
	// every channel the relay serves.
	Sources []string `json:"sources,omitempty"`
}

// LifecycleWhen is the condition of a Lifecycle rule. Both must hold.
type LifecycleWhen struct {
	// States are the topic states the rule acts on: LifecycleStates.
	States []string `json:"states"`
	// Idle is how long the topic must have had no message, as a Go
	// duration such as "168h".
	Idle string `json:"idle"`
}

// LifecycleStates are the states a lifecycle rule may act on. A topic
// that needs the user (needs_you, blocked) or runs is never acted on.
var LifecycleStates = []string{"done", "fyi", "waiting", "open"}

// LifecycleArchive is the one Lifecycle action.
const LifecycleArchive = "archive"

// ResolvedLifecycle is a Lifecycle with channel ids. Sources nil = all.
type ResolvedLifecycle struct {
	States       []string
	Idle         time.Duration
	PrefixSource bool
	Sources      []int64
}

// ResolveLifecycle maps the lifecycle rules onto channel ids. Validate
// has already checked their shape. A rule that names a missing channel
// is turned off and recorded (see Degraded).
func (c *Config) ResolveLifecycle(available []zulipproto.Stream) []ResolvedLifecycle {
	var out []ResolvedLifecycle
	for i, l := range c.Lifecycle {
		src, ok := c.lookupList(fmt.Sprintf("lifecycle[%d].sources", i), l.Sources,
			fmt.Sprintf("lifecycle[%d] is OFF: this rule archives no topic", i), available)
		if !ok {
			continue
		}
		idle, _ := time.ParseDuration(l.When.Idle)
		out = append(out, ResolvedLifecycle{States: l.When.States, Idle: idle, PrefixSource: l.PrefixSource, Sources: src})
	}
	return out
}

func (c *Config) validateLifecycle() error {
	for i, l := range c.Lifecycle {
		if l.Action != LifecycleArchive {
			return fmt.Errorf("lifecycle[%d]: action %q is not %q", i, l.Action, LifecycleArchive)
		}
		if len(l.When.States) == 0 {
			return fmt.Errorf("lifecycle[%d]: when.states is empty", i)
		}
		for _, st := range l.When.States {
			if !slices.Contains(LifecycleStates, st) {
				return fmt.Errorf("lifecycle[%d]: %q is not one of %s", i, st, strings.Join(LifecycleStates, ", "))
			}
		}
		if d, err := time.ParseDuration(l.When.Idle); err != nil || d <= 0 {
			return fmt.Errorf("lifecycle[%d]: when.idle %q is not a positive duration such as \"168h\"", i, l.When.Idle)
		}
	}
	return nil
}

// ViewGroup is one section of a view.
type ViewGroup struct {
	// Title is the section heading.
	Title string `json:"title"`
	// States are the topic states in this section: needs_you, fyi,
	// waiting, blocked, done, plus "running" (a turn runs now) and
	// "open" (no state yet). A topic in no listed state is not shown.
	States []string `json:"states"`
}

// Notify posts a short message when a topic enters a state. See
// Config.Notify.
type Notify struct {
	// At is where the message is posted: "channel/topic", as View.At.
	At string `json:"at"`
	// OnEnter are the topic states that post a message.
	OnEnter []string `json:"on_enter"`
	// Sources are the channels whose topics are watched. Unset = every
	// channel the relay serves.
	Sources []string `json:"sources,omitempty"`
}

// ViewStates are the states a view group may list: every topic state,
// plus "running" and "open".
var ViewStates = []string{"needs_you", "fyi", "waiting", "blocked", "done", "running", "open"}

// NotifyStates are the states notify on_enter may list.
var NotifyStates = []string{"needs_you", "fyi", "waiting", "blocked", "done"}

// DefaultViewGroups are View.Groups when unset.
var DefaultViewGroups = []ViewGroup{
	{Title: "Needs you", States: []string{"needs_you"}},
	{Title: "Blocked", States: []string{"blocked"}},
	{Title: "Running", States: []string{"running"}},
	{Title: "Waiting", States: []string{"waiting"}},
	{Title: "Open", States: []string{"open"}},
	{Title: "Done", States: []string{"done", "fyi"}},
}

// reservedQuickEmojis are emojis that already mean something on a relay
// message. A shortlist entry may not take one.
// The !opts chips, the !opts tick and the schedule mark are included.
// The delete emoji is configurable; validateQuickModels adds it.
var reservedQuickEmojis = []string{"wastebasket", "fork_and_knife", "bulb", "gear", "www",
	"new", "octagonal_sign", "bar_chart", "check", "alarm_clock"}

// Config is the operator-facing JSON config.
type Config struct {
	// degraded collects the entries the Resolve* calls turned off.
	degraded []Degraded

	// Site is the Zulip base URL, e.g. https://zulip.example.com.
	Site string `json:"site,omitempty"`

	// SiteAliases are OTHER host names the same realm answers to.
	//
	// A realm is routinely reachable under more than one name — a
	// Tailscale or LAN name the relay dials, and a public vanity
	// domain the humans browse. Attachment ingestion accepts an
	// ABSOLUTE `https://<host>/user_uploads/…` link only when <host> is
	// one of ours, so a link someone pasted from "Copy link" in a
	// browser on the OTHER name is otherwise silently not an
	// attachment. Composer-attached files use relative paths and are
	// unaffected.
	//
	// Entries may be bare hosts ("zulip.example.com", with an optional
	// :port) or full URLs; only the host part is used.
	SiteAliases []string `json:"site_aliases,omitempty"`

	// PublicURL is the realm root that humans open, e.g.
	// https://zulip.example.com/. Set it when Site is an internal name
	// (a Tailscale or LAN host) that a phone outside that network
	// cannot reach. Links the agent gives to humans use it. Unset
	// means Site.
	PublicURL string `json:"public_url,omitempty"`
	// BotEmail is the relay bot's e-mail, half of its HTTP Basic
	// credentials. ZULIP_EMAIL overrides it.
	BotEmail string `json:"bot_email,omitempty"`
	// BotAPIKey is the relay bot's API key, the other half.
	// ZULIP_API_KEY overrides it; prefer the environment.
	BotAPIKey string `json:"bot_api_key,omitempty"`

	// Channels lists the Zulip channels the relay serves, by name or
	// by numeric id. Names are resolved to ids once at startup, and
	// the resolved set doubles as the channel allowlist: the relay
	// never answers anywhere else.
	Channels []string `json:"channels,omitempty"`

	// AmbientChannels lists channels the relay engages WITHOUT an
	// @-mention: in these, every message opens or continues the
	// topic's conversation, exactly as a DM does. Elsewhere a new
	// topic must @-mention the bot to summon it (the mention is the
	// membership record). Entries are names or ids, resolved like
	// Channels, and must also be served (via `channels` or "*").
	//
	// Same exposure as DMs: anyone who can post in an ambient channel
	// can summon an agent with a shell, no mention required.
	// allowed_user_ids still gates it.
	AmbientChannels []string `json:"ambient_channels,omitempty"`

	// AutotopicChannels lists channels where a "general chat" message
	// — Zulip 11's empty topic ("") — is MOVED to a freshly named
	// topic before the relay answers, so the conversation happens
	// there instead of in the channel's undifferentiated feed.
	//
	// Entries are names or ids, resolved like Channels, and must also
	// be served (via `channels` or "*"). Everywhere else general chat
	// behaves exactly as any other topic.
	AutotopicChannels []string `json:"autotopic_channels,omitempty"`

	// SealedChannels makes served channels SEALED: the server stores
	// only ciphertext for them (zlite-relay wire format; a zlite-edge
	// opens it for clients). Content that does not open is dropped.
	// Each channel must also be served. See docs/sealed-channels.md.
	SealedChannels []SealedChannel `json:"sealed_channels,omitempty"`
	// Seal is the global sealing policy: `required` is strict mode,
	// where nothing leaves the relay unsealed except an explicitly
	// allowed declassify. See docs/sealed-channels.md.
	Seal *SealPolicy `json:"seal,omitempty"`

	// DMs enables direct-message conversations: 1:1 and group DMs with
	// the bot. Default FALSE — serving DMs is an explicit decision.
	//
	// The `channels` allowlist cannot gate a DM (a DM is in no
	// channel), so with DMs on, anyone in the realm who is not
	// excluded by allowed_user_ids can open a session with an agent
	// that has a shell. Same reasoning as requiring `channels` to be
	// set explicitly: "everything" must be asked for, never defaulted
	// into. allowed_user_ids applies to DMs unchanged.
	DMs bool `json:"dms,omitempty"`

	// AllowedUserIDs, if non-empty, restricts who the relay answers,
	// in channels and in DMs alike.
	AllowedUserIDs []int64 `json:"allowed_user_ids,omitempty"`

	// UpdateOwnerIDs lists the Zulip user ids allowed to run `!update`
	// (acp-kit/update). Empty disables the command for everyone.
	UpdateOwnerIDs []int64 `json:"update_owner_ids,omitempty"`

	// AutoUpdate is acp-kit/autoupdate's mode: "off", "notify",
	// "stage" (default) or "auto". It needs UpdateOwnerIDs: offers are
	// a DM to the owners, and only their reactions decide. "auto" is
	// refused (downgraded to stage) on a fleet-managed host, where an
	// offer is dist.lock drift and approval runs UpdateConvergeCmd.
	// AutoUpdateQuietHours ("HH:MM-HH:MM", local) holds applies.
	AutoUpdate           string `json:"auto_update,omitempty"`
	AutoUpdateQuietHours string `json:"auto_update_quiet_hours,omitempty"`

	// FleetManaged marks a host whose versions are owned by
	// converge/dist.lock: `!update` then runs UpdateConvergeCmd (a
	// shell command) instead of updating binaries in place, and refuses
	// when it is unset. FleetLockFile, if set, is that host's
	// dist.lock, shown by `!update --check` and diffed in the report.
	// Setting either FleetLockFile or UpdateConvergeCmd implies
	// FleetManaged.
	FleetManaged      bool   `json:"fleet_managed,omitempty"`
	FleetLockFile     string `json:"fleet_lock_file,omitempty"`
	UpdateConvergeCmd string `json:"update_converge_cmd,omitempty"`

	// AgentCmd is the argv used to spawn the ACP agent.
	// Default: ["fir", "--mode", "acp"].
	AgentCmd []string `json:"agent_cmd,omitempty"`

	// StateDir roots per-conversation state. Each conversation gets a
	// stable cwd so agent state (e.g. .fir/) survives restarts and
	// idle GC. Default $XDG_STATE_HOME/zulip-acp.
	StateDir string `json:"state_dir,omitempty"`

	// SessionScope picks what one agent session serves: "thread"
	// (default) = one session per topic or DM; "thread_user" = one
	// session per (topic, sender). See SessionScopeThreadUser.
	SessionScope string `json:"session_scope,omitempty"`
	// CwdMode picks the cwd the relay sends to the agent: "local"
	// (default) = a directory under StateDir on this host; "agent" =
	// an opaque placeholder (AgentCwdPlaceholder), and the agent side
	// picks the real directory. See CwdModeAgent.
	CwdMode string `json:"cwd_mode,omitempty"`

	// SessionIdleTimeoutSeconds GCs idle sessions. 0 = 30 minutes.
	SessionIdleTimeoutSeconds int `json:"session_idle_timeout_seconds,omitempty"`
	// NoProgressTimeoutSeconds cuts a turn that has gone silent: no
	// agent output and no tool activity for this long. Tool calls count
	// as progress, so a legitimately long tool is never cut. 0 = 2
	// minutes.
	NoProgressTimeoutSeconds int `json:"no_progress_timeout_seconds,omitempty"`
	// PromptTimeoutSeconds is the absolute ceiling on one agent turn,
	// enforced regardless of progress. 0 (unset) = DefaultTurnCeiling
	// (2 hours); a negative value disables the ceiling. The guard that
	// normally fires is NoProgressTimeoutSeconds; this one stops a turn
	// that keeps making progress for hours.
	PromptTimeoutSeconds int `json:"prompt_timeout_seconds,omitempty"`
	// ReloadDrainSeconds bounds how long a SIGHUP graceful reload waits
	// for in-flight turns before it cancels them and re-execs. 0 =
	// reload.DefaultReloadDrain (5 minutes). A cut turn continues after the
	// reload when relay_mcp is on, so a few seconds are enough there; 1 is
	// the shortest. The -reload-drain-deadline
	// flag, when given, wins.
	ReloadDrainSeconds int `json:"reload_drain_seconds,omitempty"`

	// SystemPrompt is appended to the built-in Zulip-formatting
	// instructions and injected into every ACP session.
	SystemPrompt string `json:"system_prompt,omitempty"`
	// SystemPromptFile, if set, names a file that replaces the
	// built-in Zulip block. It is a Go text/template with the fields
	// of internal/prompts/system/prompt.md; a relative path is resolved
	// against the config file's directory. The relay reads it at start
	// and on each SIGHUP reload. check-config and the reload gate
	// refuse a bad file; at start it is logged and the built-in block
	// is used.
	SystemPromptFile string `json:"system_prompt_file,omitempty"`
	// DisableSystemPrompt skips system-prompt injection entirely,
	// including the built-in formatting block.
	DisableSystemPrompt bool `json:"disable_system_prompt,omitempty"`

	// HideThinking suppresses agent thought chunks from the posted
	// message.
	HideThinking bool `json:"hide_thinking,omitempty"`

	// SilentSentinel is the exact agent output that means "do not
	// reply". Only consulted for ambient (non-mention) turns.
	// Default "<<SILENT>>".
	SilentSentinel string `json:"silent_sentinel,omitempty"`

	// MaxMessageChars budgets one Zulip message, in CODE POINTS.
	// 0 uses rollover.DefaultBudget (9500), deliberately below Zulip's
	// hard 10000 so a server-side change in counting cannot cost
	// output.
	MaxMessageChars int `json:"max_message_chars,omitempty"`
	// SealMarker closes a message that has rolled over. This is a UX
	// choice, not a protocol one — change it freely.
	SealMarker string `json:"seal_marker,omitempty"`
	// ContinuationMarker opens every message after the first.
	ContinuationMarker string `json:"continuation_marker,omitempty"`

	// EditIntervalMs coalesces streaming edits. 0 = 300ms.
	EditIntervalMs int `json:"edit_interval_ms,omitempty"`

	// StreamEdits publishes the answer AS IT ARRIVES, by editing the
	// relay's own message every EditInterval. Unset = false: "quiet"
	// (batch) mode, in every channel. Set it to true to stream.
	//
	// In quiet mode nothing is edited during the turn and the whole
	// answer is published once, when the turn closes. The web and
	// desktop clients re-render a message on every edit, so a streamed
	// turn visibly blinks; quiet mode trades live streaming for a still
	// screen. In a sealed channel each edit is also a new sealed
	// envelope that a sealing front opens again for each client.
	//
	// EditIntervalMs is then unused: there is no coalescing tick left
	// to set the period of.
	//
	// It is a pointer so "unset" and an explicit false stay
	// distinguishable, exactly like RepostOnClose.
	//
	// Quiet mode also turns the placeholder spinner OFF by default —
	// see SpinnerIntervalMs. Animating a placeholder for a whole turn
	// with no streamed text under it is the WORST case, not a
	// compromise, so the two settings are resolved together.
	StreamEdits *bool `json:"stream_edits,omitempty"`

	// TopicStatus shows in the topic list whether agent work is live in
	// a topic: "emoji" (the default), "resolve" or "off". The old
	// boolean form still loads: true is the default, false is off.
	//
	// "emoji" puts StatusBusy in front of the topic name while a turn
	// runs and StatusQuestion while the agent waits for the user; an
	// idle topic has no prefix. A plain topic move posts no notice
	// (measured, Zulip 12.2).
	//
	// "resolve" uses Zulip's own resolve mark (✔): resolved when no
	// turn runs and nothing is scheduled. Notification Bot posts a
	// "marked as resolved" notice for every resolve, and no API flag
	// suppresses it. Use it only when is:resolved matters to you.
	TopicStatus *TopicStatusMode `json:"topic_status,omitempty"`

	// StatusBusy and StatusQuestion are the "emoji" mode glyphs. Unset =
	// DefaultStatusBusy / DefaultStatusQuestion. Literal Unicode: a
	// topic name does not expand :name: emoji.
	StatusBusy     *string `json:"status_busy,omitempty"`
	StatusQuestion *string `json:"status_question,omitempty"`

	// SpinnerIntervalMs animates the "Thinking…" placeholder until the
	// first chunk of the answer replaces it.
	//
	// Unset = 0 when StreamEdits is off (the default), and 900ms when
	// it is set to true. An
	// explicit 0 means DO NOT ANIMATE: the placeholder is posted once
	// and never edited again — no spinner goroutine is started at all.
	// An explicit positive value is honoured in quiet mode too, which
	// is then the only edit the relay makes during a turn; that is a
	// deliberate choice, so it is not overridden.
	//
	// It is a pointer so "unset" and an explicit 0 stay
	// distinguishable, exactly like AckEmoji.
	SpinnerIntervalMs *int `json:"spinner_interval_ms,omitempty"`

	// ReactSettleMs is the pause between the echo of the relay's own
	// message and the first reaction the relay pre-adds to it. The echo
	// proves the server fanned the message out, not that a client
	// rendered it: the macOS client drops a reaction that arrives a few
	// ms after the message, until a reload. Unset = 200ms; 0 = no pause.
	// It is a pointer so "unset" and an explicit 0 stay distinguishable.
	ReactSettleMs *int `json:"react_settle_ms,omitempty"`

	// AckEmoji names the Zulip emoji reaction the relay adds to a
	// message it has accepted, and removes when the turn ends.
	// Unset = DefaultAckEmoji ("eyes"); an explicit "" disables the
	// acknowledgement entirely. It is a pointer precisely so those two
	// cases stay distinguishable.
	AckEmoji *string `json:"ack_emoji,omitempty"`

	// RepostOnClose re-posts the finished answer as NEW messages at the
	// end of a streamed turn, deleting the placeholder-seeded originals.
	//
	// Zulip generates a mobile push notification when a message is
	// CREATED and never when it is edited, so without this every push
	// reads "Thinking…". Unset = true; set it to false to keep the
	// streamed messages exactly where they are (older clients, or a
	// realm where the bot may not delete its own messages — though the
	// relay also disables reposting by itself the first time a delete
	// is refused).
	RepostOnClose *bool `json:"repost_on_close,omitempty"`

	// Reactions delivers Zulip emoji reactions to the agent as a
	// synthetic user turn ("[reaction] Ada added :tada: to …"),
	// additions and removals alike.
	//
	// Unset = TRUE, and opting OUT is the deliberate act. It only ever
	// fires in a conversation the relay is ALREADY engaged in, for a
	// user the allowlist already permits — a deliberate signal from
	// someone mid-conversation, not a new way in — it never creates a
	// conversation or a session, and a burst of reactions is coalesced
	// into ONE turn, so a pile-on costs what a single reaction costs.
	// Set it to false if you do not want a stray :+1: to cost a turn
	// at all.
	Reactions *bool `json:"reactions,omitempty"`

	// Widgets tells the agent that this realm runs the zulip-lite
	// widgets patch, so a bot message can carry a live, sandboxed HTML
	// widget or an MCP App. When true, the system prompt gets a short
	// "Inline widgets" note and the bundled widgets skill is listed.
	// Default false: on a stock realm the widget shows only as a
	// collapsed spoiler, so the agent must not offer it there.
	Widgets bool `json:"widgets,omitempty"`

	// DefaultModel is the model of every topic that has no model choice of
	// its own: an exact id, or a selector for the newest model of a family
	// such as "anthropic/claude-opus-*". The relay resolves it at each
	// turn, so all topics move to a newer model by themselves. A model
	// applied to all sessions with QuickModelsSweepEmoji wins over it.
	// Unset = the agent's own default.
	DefaultModel string `json:"default_model,omitempty"`

	// QuickModels is the emoji model switcher: a short list of
	// provider/account/model combos, each bound to one emoji. A
	// reaction with QuickModelsMenuEmoji on any relay message posts a
	// menu; a shortlist emoji switches that topic; QuickModelsSweepEmoji
	// on the confirmation applies the choice to every session and to new
	// topics. The relay handles all of it; the agent never sees these
	// reactions. Empty = off. At most MaxQuickModels entries.
	QuickModels []QuickModel `json:"quick_models,omitempty"`

	// QuickModelsMenuEmoji opens the switcher menu. Unset =
	// DefaultQuickModelsMenuEmoji ("gear").
	QuickModelsMenuEmoji string `json:"quick_models_menu_emoji,omitempty"`

	// QuickModelsSweepEmoji, tapped on a switch confirmation, applies
	// that model to all sessions. Unset = DefaultQuickModelsSweepEmoji
	// ("www").
	QuickModelsSweepEmoji string `json:"quick_models_sweep_emoji,omitempty"`

	// CatchupMaxAgeSeconds bounds the offline catch-up. On a cold
	// start the relay reads the messages that arrived while it was
	// down and gives each topic ONE collapsed turn for them; messages
	// older than this are skipped with a one-line notice in the topic.
	//
	// Unset = DefaultCatchupMaxAge (24h); an explicit 0 turns the
	// catch-up off. It is a pointer so those two cases stay
	// distinguishable.
	CatchupMaxAgeSeconds *int `json:"catchup_max_age_seconds,omitempty"`

	// ArchiveChannel names the channel a topic is MOVED to when
	// somebody archives it — by reacting :wastebasket: to the relay's
	// last message, or by typing `!archive`.
	//
	// Unset = DefaultArchiveChannel ("archive"); an explicit "" turns
	// the feature off. It is a pointer so those two cases stay
	// distinguishable, exactly like AckEmoji.
	//
	// The destination MUST be a channel the relay does not serve. That
	// is what makes an archive final: an unserved channel is outside
	// the allowlist by construction, so the topic cannot re-engage the
	// relay, and recovery is one move back. The relay checks this at
	// startup — along with whether the channel exists and whether realm
	// policy lets the bot move messages between channels — and disables
	// the feature with a log line if any of it does not hold, rather
	// than failing at the moment someone taps the emoji.
	//
	// Nothing is deleted: the topic and its messages travel intact, and
	// the conversation's state/convs/<id>/ directory stays on disk.
	ArchiveChannel *string `json:"archive_channel,omitempty"`

	// Routes move a new human post in channel `from` (a new topic, or
	// general chat) to channel `to` as a NEW task topic, where a turn
	// starts. A post in a new named topic keeps its name; a post in
	// general chat gets a name made from its first line. A post in
	// `from` is taken with no @-mention. With link_back the relay posts
	// a link to the new topic where the post was. A route serves its
	// from channel. Its to channel must be served (or be the from of
	// a route) and realm policy must let the bot move messages
	// between channels: the relay checks this at startup and turns the
	// routes off with a log line when it does not hold. A route with
	// from equal to to is the same as listing the channel in
	// autotopic_channels (link_back is not used there).
	Routes []Route `json:"routes,omitempty"`

	// Views are relay-edited messages that list the topics of their
	// source channels, grouped by state. Each line has a link, the age
	// and the state. The relay edits the message in place while it is
	// the newest message of its topic, and posts a new one (deleting
	// the old one) when it is not. Use a channel only the relay writes
	// in, and pin it in the Zulip sidebar.
	Views []View `json:"views,omitempty"`

	// Notify posts a short message when a topic enters one of the
	// on_enter states, and deletes it when the topic leaves the state.
	// The unread count of the `at` topic then counts those topics.
	Notify []Notify `json:"notify,omitempty"`

	// Lifecycle rules archive a topic by themselves when it is in one
	// of the rule's states and idle long enough. A topic that runs, has
	// a schedule, or needs the user is never archived.
	Lifecycle []Lifecycle `json:"lifecycle,omitempty"`

	// InboundAttachments downloads the files a human attaches to a
	// message into the conversation's working directory (`inbox/`) and
	// tells the agent where they are — with images additionally sent
	// as ACP image content blocks when the agent advertises support.
	//
	// Unset = TRUE. A Zulip message carries a LINK, never a file, and
	// the bytes sit behind an authenticated endpoint, so without this
	// an agent asked about an attached photo can only say it cannot
	// see it. Set it to false to keep the relay from fetching anything
	// a message points at.
	//
	// The files persist: they live in the conversation's state
	// directory, like everything else the conversation owns, and
	// nothing deletes them. `!new` mints a fresh conversation with a
	// fresh directory, so the new session starts with an empty inbox
	// while the old files stay on disk.
	InboundAttachments *bool `json:"inbound_attachments,omitempty"`

	// MaxAttachmentBytes caps ONE inbound attachment and
	// MaxAttachmentTotalBytes caps a whole message's worth. 0 uses the
	// handler defaults (20 MB and 60 MB).
	//
	// These are caps on AUTOMATIC downloads. Anything over cap is SKIPPED
	// and named in the prompt — the turn still happens, and the agent can
	// get the file with fetch_attachment, which has no cap.
	MaxAttachmentBytes      int64 `json:"max_attachment_bytes,omitempty"`
	MaxAttachmentTotalBytes int64 `json:"max_attachment_total_bytes,omitempty"`

	// MaxInlineImagePixels caps the LONG EDGE, in pixels, of an image
	// inlined into the prompt. Unset = 1568, Anthropic's recommended
	// maximum useful dimension. 0 disables downscaling.
	//
	// A byte cap is not a pixel cap, and the providers enforce the
	// latter: Anthropic refuses a whole request carrying several
	// images when any one of them exceeds 2000 pixels on a side. A
	// phone photo is 5712x4284 and compresses small enough to pass
	// every byte budget, so without this it kills the turn — and every
	// later turn in the topic, because the oversized image stays in
	// the session's history.
	//
	// Only the INLINED copy is downscaled. The file in `inbox/` is
	// always the original, because an agent doing detail work reads it
	// from disk.
	MaxInlineImagePixels *int `json:"max_inline_image_pixels,omitempty"`

	// RelayMCP enables the agent→relay loopback: the relay hosts an
	// MCP server on a private unix socket and advertises it to the
	// agent, so the agent can read its own status, switch model, post
	// out of band, and schedule prompts back into this conversation.
	//
	// Default FALSE, and deliberately so. It hands the agent a way to
	// speak into the chat outside a turn and to arm work that runs
	// with no human watching, which is a real widening of what a
	// prompt-injected agent could do. Turn it on knowingly.
	RelayMCP bool `json:"relay_mcp,omitempty"`

	// Interject answers a message that arrives during a running turn
	// from a fork of the session, and lets the fork decide whether to
	// stop the turn. Off by default. Without it, such a message
	// supersedes the turn.
	Interject interject.Config `json:"interject,omitempty"`

	// MaxSchedulesPerConv and MaxSchedulesTotal bound how many
	// scheduled prompts are armed at once. 0 uses acp-kit/schedule's
	// defaults (10 / 100).
	MaxSchedulesPerConv int `json:"max_schedules_per_conv,omitempty"`
	MaxSchedulesTotal   int `json:"max_schedules_total,omitempty"`
	// MaxScheduleDepth is obsolete and ignored: schedules are bounded
	// by their budgets now. It is still accepted so an old config
	// loads; the relay logs a warning when it is set.
	MaxScheduleDepth int `json:"max_schedule_depth,omitempty"`

	// ScheduleMaxFires and ScheduleDefaultUntil are the default budget
	// of a schedule armed by a human turn: how many times it may fire
	// and how long it lives (a Go duration, at most 168h). A schedule
	// is removed when either is spent. 0 / "" use acp-kit/schedule's
	// defaults (20 / 24h).
	ScheduleMaxFires     int    `json:"schedule_max_fires,omitempty"`
	ScheduleDefaultUntil string `json:"schedule_default_until,omitempty"`

	// MinScheduleIntervalSeconds floors a repeating schedule. 0 uses
	// acp-kit/schedule's default of 60s.
	MinScheduleIntervalSeconds int `json:"min_schedule_interval_seconds,omitempty"`

	// ScheduleSilentLimit stops a schedule after that many silent fires
	// in a row. 0 (default) is off: the agent decides when a wait is
	// done and unschedules it.
	ScheduleSilentLimit int `json:"schedule_silent_limit,omitempty"`
	// ScheduleMaxBackoff caps how far silent fires stretch a repeat
	// (a Go duration). "" uses acp-kit/schedule's default (6h); "off"
	// disables backoff.
	ScheduleMaxBackoff string `json:"schedule_max_backoff,omitempty"`
	// ScheduleMaxRearms caps how often a chain may be re-armed from the
	// turn that tells the agent its schedule stopped. 0 (default) is no
	// cap; -1 never runs that turn.
	ScheduleMaxRearms int `json:"schedule_max_rearms,omitempty"`

	// MCPApps hosts MCP Apps (internal/mcpapps): a tool call that
	// declares a `ui://` resource gets a link in the topic to a page
	// the relay serves. Off unless mcp_apps.public_url is set. See
	// docs/mcp-apps-design.md.
	MCPApps *MCPApps `json:"mcp_apps,omitempty"`

	// Files configures large out-of-band `send_file` uploads. A zlite
	// server mints the upload URLs itself and needs no config here. On
	// stock Zulip, files.public_url turns on a one-shot relay endpoint
	// that forwards the bytes to Zulip. Neither means inline-only. Inline `send_file`
	// and the attachment download tools need only relay_mcp. See
	// docs/zulip-acp-design.md.
	Files *Files `json:"files,omitempty"`

	// Delete names a second Zulip bot that performs the delete-emoji topic
	// delete, so the relay bot need not be an administrator. Absent =
	// the relay bot tries itself. See Delete and docs/zulip-acp-design.md.
	Delete *Delete `json:"delete,omitempty"`
}

// DefaultMCPAppsListen is the loopback address the MCP Apps listener
// binds when mcp_apps.listen is unset.
const DefaultMCPAppsListen = "127.0.0.1:8737"

// MCPApps configures the MCP Apps host.
type MCPApps struct {
	// PublicURL is the origin a reverse proxy serves the listener at,
	// for example "https://apps.example.com". REQUIRED: without it the
	// feature is off, because a link must point somewhere a phone can
	// reach.
	PublicURL string `json:"public_url,omitempty"`
	// ContentURL is an optional second origin for the app HTML.
	ContentURL string `json:"content_url,omitempty"`
	// Listen is the address the HTTP listener binds. It must be a
	// loopback address: the relay never listens on the network itself.
	Listen string `json:"listen,omitempty"`
	// TTLHours is how long an app link stays valid. 0 is 24.
	TTLHours int `json:"ttl_hours,omitempty"`
}

// DefaultFilesListen is the loopback address the upload endpoint
// binds when files.listen is unset.
const DefaultFilesListen = "127.0.0.1:8738"

// DefaultFilesMaxMB is the largest file `send_file` takes when
// files.max_mb is unset. It matches Zulip's default upload limit.
const DefaultFilesMaxMB = 25

// Files configures the one-shot upload endpoint.
type Files struct {
	// PublicURL is the https origin that serves the upload listener.
	// Only the agent (the MCP client) must reach it, not the internet:
	// a tailnet https name (tailscale serve) or an agentbox share is
	// enough. Unset means off, and `send_file` stays inline-only.
	PublicURL string `json:"public_url,omitempty"`
	// Listen is the address the upload listener binds. It must be a
	// loopback address.
	Listen string `json:"listen,omitempty"`
	// MaxMB is the largest file `send_file` takes, in MiB, when the
	// relay has an upload target (zlite's own, or public_url). 0 is 25.
	// Keep it at or under the realm's max_file_upload_size.
	MaxMB int `json:"max_mb,omitempty"`
	// PublicDownloadLinks lets `fetch_attachment` hand out a Zulip
	// temporary URL for a file the relay cannot save for the agent
	// (cwd_mode "agent"). Off by default:
	// anyone who holds that URL can download the file, without a login,
	// for about 60 seconds.
	PublicDownloadLinks bool `json:"public_download_links,omitempty"`
}

// FilesEnabled reports whether the upload endpoint is on.
func (c *Config) FilesEnabled() bool {
	return c.Files != nil && c.Files.PublicURL != ""
}

// FilesPublicDownloadLinks reports whether `fetch_attachment` may hand
// out a download URL that needs no login.
func (c *Config) FilesPublicDownloadLinks() bool {
	return c.Files != nil && c.Files.PublicDownloadLinks
}

// FilesListen is the upload listener address.
func (c *Config) FilesListen() string {
	if c.Files == nil || c.Files.Listen == "" {
		return DefaultFilesListen
	}
	return c.Files.Listen
}

// FilesMaxBytes is the largest file `send_file` takes when the relay
// has an upload target (zlite's, or the files endpoint). Without one,
// the caller keeps the acp-kit inline limit: a file over it cannot go
// inline, so a larger cap would only advertise a size that fails.
func (c *Config) FilesMaxBytes() int64 {
	if c.Files == nil {
		return DefaultFilesMaxMB << 20
	}
	if c.Files.MaxMB == 0 {
		return DefaultFilesMaxMB << 20
	}
	return int64(c.Files.MaxMB) << 20
}

// validateFiles refuses a non-https public URL, a listener off
// loopback and a negative size.
func (c *Config) validateFiles() error {
	if c.Files == nil {
		return nil
	}
	if c.Files.MaxMB < 0 {
		return fmt.Errorf("files.max_mb must be >= 0")
	}
	if c.Files.PublicURL != "" && !strings.HasPrefix(c.Files.PublicURL, "https://") {
		return fmt.Errorf("files.public_url %q must be https", c.Files.PublicURL)
	}
	return checkLoopback("files.listen", c.FilesListen())
}

// checkLoopback refuses a listen address that is not on loopback.
func checkLoopback(key, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("%s %q must be a loopback address; put a reverse proxy in front of it", key, addr)
	}
	return nil
}

// MCPAppsEnabled reports whether MCP Apps are on.
func (c *Config) MCPAppsEnabled() bool {
	return c.MCPApps != nil && c.MCPApps.PublicURL != ""
}

// MCPAppsListen is the listener address.
func (c *Config) MCPAppsListen() string {
	if c.MCPApps == nil || c.MCPApps.Listen == "" {
		return DefaultMCPAppsListen
	}
	return c.MCPApps.Listen
}

// MCPAppsTTL is the app link lifetime.
func (c *Config) MCPAppsTTL() time.Duration {
	if c.MCPApps == nil || c.MCPApps.TTLHours == 0 {
		return 24 * time.Hour
	}
	return time.Duration(c.MCPApps.TTLHours) * time.Hour
}

// validateMCPApps refuses a listener that is not on loopback and a
// negative TTL.
func (c *Config) validateMCPApps() error {
	if c.MCPApps == nil {
		return nil
	}
	if c.MCPApps.TTLHours < 0 {
		return fmt.Errorf("mcp_apps.ttl_hours must be >= 0")
	}
	return checkLoopback("mcp_apps.listen", c.MCPAppsListen())
}

// Load reads and validates the config file. Unknown fields are an
// error: a typo in a config key must not be silently ignored.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return &c, c.Validate()
}

// Validate checks the fields that can be wrong on their own.
// Credentials may arrive from the environment instead, so they are
// checked separately by ValidateCredentials.
func (c *Config) Validate() error {
	if err := c.validateTopicStatus(); err != nil {
		return err
	}
	if err := c.validateSealed(); err != nil {
		return err
	}
	if err := c.validateSealRequired(); err != nil {
		return err
	}
	if _, err := autoupdate.ParseMode(c.AutoUpdate); err != nil {
		return err
	}
	if c.SessionIdleTimeoutSeconds < 0 {
		return fmt.Errorf("session_idle_timeout_seconds must be >= 0")
	}
	if c.CatchupMaxAgeSeconds != nil && *c.CatchupMaxAgeSeconds < 0 {
		return fmt.Errorf("catchup_max_age_seconds must be >= 0")
	}
	if c.ReloadDrainSeconds < 0 {
		return fmt.Errorf("reload_drain_seconds must be >= 0")
	}
	if c.NoProgressTimeoutSeconds < 0 {
		return fmt.Errorf("no_progress_timeout_seconds must be >= 0")
	}
	if c.EditIntervalMs < 0 {
		return fmt.Errorf("edit_interval_ms must be >= 0")
	}
	if c.ReactSettleMs != nil && *c.ReactSettleMs < 0 {
		return fmt.Errorf("react_settle_ms must be >= 0")
	}
	if c.SpinnerIntervalMs != nil && *c.SpinnerIntervalMs < 0 {
		return fmt.Errorf("spinner_interval_ms must be >= 0")
	}
	if c.MaxMessageChars < 0 {
		return fmt.Errorf("max_message_chars must be >= 0")
	}
	if c.MaxSchedulesPerConv < 0 || c.MaxSchedulesTotal < 0 || c.ScheduleMaxFires < 0 {
		return fmt.Errorf("schedule limits must be >= 0")
	}
	if c.ScheduleDefaultUntil != "" {
		d, err := time.ParseDuration(c.ScheduleDefaultUntil)
		if err != nil || d <= 0 || d > schedule.MaxUntil {
			return fmt.Errorf("schedule_default_until must be a positive Go duration up to %s, got %q", schedule.MaxUntil, c.ScheduleDefaultUntil)
		}
	}
	if c.MinScheduleIntervalSeconds < 0 {
		return fmt.Errorf("min_schedule_interval_seconds must be >= 0")
	}
	if c.ScheduleSilentLimit < 0 {
		return fmt.Errorf("schedule_silent_limit must be >= 0")
	}
	if c.ScheduleMaxRearms < -1 {
		return fmt.Errorf("schedule_max_rearms must be >= -1")
	}
	if c.ScheduleMaxBackoff != "" && c.ScheduleMaxBackoff != "off" {
		if d, err := time.ParseDuration(c.ScheduleMaxBackoff); err != nil || d <= 0 {
			return fmt.Errorf("schedule_max_backoff must be \"off\" or a positive Go duration, got %q", c.ScheduleMaxBackoff)
		}
	}
	if c.MaxAttachmentBytes < 0 || c.MaxAttachmentTotalBytes < 0 {
		return fmt.Errorf("attachment size caps must be >= 0")
	}
	// A positive-but-tiny ceiling is a mistake worth naming: below
	// this the downscaled image carries no legible detail at all, and
	// the operator almost certainly meant 0 (off).
	if c.MaxInlineImagePixels != nil && *c.MaxInlineImagePixels != 0 && *c.MaxInlineImagePixels < minInlineImagePixels {
		return fmt.Errorf("max_inline_image_pixels (%d) must be 0 (no downscaling) or >= %d — anything smaller reaches the model as an unreadable thumbnail",
			*c.MaxInlineImagePixels, minInlineImagePixels)
	}
	// A per-message total below the per-file cap is not an error but
	// it is certainly a mistake: the first attachment would be capped
	// at the total and every later one refused, which reads to the
	// operator as "large attachments randomly fail".
	if c.MaxAttachmentBytes > 0 && c.MaxAttachmentTotalBytes > 0 && c.MaxAttachmentTotalBytes < c.MaxAttachmentBytes {
		return fmt.Errorf("max_attachment_total_bytes (%d) must be >= max_attachment_bytes (%d) — a message budget smaller than one file's cap would refuse files the per-file cap allows",
			c.MaxAttachmentTotalBytes, c.MaxAttachmentBytes)
	}
	if c.MaxMessageChars > zulipproto.MaxMessageLength {
		return fmt.Errorf("max_message_chars %d exceeds Zulip's MAX_MESSAGE_LENGTH of %d — Zulip would silently truncate every message at the limit and the relay would lose output",
			c.MaxMessageChars, zulipproto.MaxMessageLength)
	}
	// Zulip's UI writes reactions as `:eyes:`, but the API field is a
	// bare emoji_name. A colonised or spaced value would fail on every
	// single turn, non-fatally, with nothing but a log line to say so.
	if e := c.GetAckEmoji(); strings.ContainsAny(e, ": \t") {
		return fmt.Errorf("ack_emoji %q must be a bare Zulip emoji name such as %q — no colons, no spaces", e, DefaultAckEmoji)
	}
	for _, ch := range c.Channels {
		if strings.TrimSpace(ch) == "" {
			return fmt.Errorf("channels must not contain empty entries")
		}
	}
	for _, ch := range c.AmbientChannels {
		if strings.TrimSpace(ch) == "" {
			return fmt.Errorf("ambient_channels must not contain empty entries")
		}
	}
	for _, ch := range c.AutotopicChannels {
		if strings.TrimSpace(ch) == "" {
			return fmt.Errorf("autotopic_channels must not contain empty entries")
		}
	}
	if err := c.validateQuickModels(); err != nil {
		return err
	}
	if err := c.validateViews(); err != nil {
		return err
	}
	if err := c.validateMCPApps(); err != nil {
		return err
	}
	if err := c.validateFiles(); err != nil {
		return err
	}
	if err := c.validateDelete(); err != nil {
		return err
	}
	if err := c.validateScope(); err != nil {
		return err
	}
	// A splitter built from these markers must still be constructible;
	// catching it here beats failing at the first long answer.
	if _, err := rollover.New(rollover.Config{
		Poster:     noopPoster{},
		Budget:     c.Budget(),
		SealMarker: c.SealMarker,
		ContMarker: c.ContinuationMarker,
	}); err != nil {
		return fmt.Errorf("message budget/markers: %w", err)
	}
	return nil
}

// noopPoster satisfies rollover.Poster for the constructor check in
// Validate. It is never driven.
type noopPoster struct{}

func (noopPoster) Post(context.Context, string) (int64, error) { return 0, nil }
func (noopPoster) Edit(context.Context, int64, string) error   { return nil }

// ValidateCredentials returns an operator-friendly error when the
// Zulip connection details are missing.
func ValidateCredentials(site, email, apiKey string) error {
	var missing []string
	if site == "" {
		missing = append(missing, "site (ZULIP_SITE)")
	}
	if email == "" {
		missing = append(missing, "bot_email (ZULIP_EMAIL)")
	}
	if apiKey == "" {
		missing = append(missing, "bot_api_key (ZULIP_API_KEY)")
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("missing Zulip credentials: %s.\n"+
		"  Create a bot at <site>/#organization/bots (type: Generic), then copy its email and API key.\n"+
		"  Set them in the config file or in the environment.", strings.Join(missing, ", "))
}

// Budget returns the configured per-message code-point budget.
func (c *Config) Budget() int {
	if c.MaxMessageChars <= 0 {
		return rollover.DefaultBudget
	}
	return c.MaxMessageChars
}

// IdleTimeout returns the session GC timeout.
func (c *Config) IdleTimeout() time.Duration {
	if c.SessionIdleTimeoutSeconds <= 0 {
		return DefaultIdleTimeout
	}
	return time.Duration(c.SessionIdleTimeoutSeconds) * time.Second
}

// NoProgressTimeout returns the per-turn no-progress window.
func (c *Config) NoProgressTimeout() time.Duration {
	if c.NoProgressTimeoutSeconds <= 0 {
		return DefaultNoProgressTimeout
	}
	return time.Duration(c.NoProgressTimeoutSeconds) * time.Second
}

// TurnCeiling returns the absolute per-turn cap: DefaultTurnCeiling
// when unset, 0 (none) when prompt_timeout_seconds is negative.
func (c *Config) TurnCeiling() time.Duration {
	switch {
	case c.PromptTimeoutSeconds < 0:
		return 0
	case c.PromptTimeoutSeconds == 0:
		return DefaultTurnCeiling
	}
	return time.Duration(c.PromptTimeoutSeconds) * time.Second
}

// ReloadDrain returns the graceful-reload drain deadline.
func (c *Config) ReloadDrain() time.Duration {
	if c.ReloadDrainSeconds <= 0 {
		return reload.DefaultReloadDrain
	}
	return time.Duration(c.ReloadDrainSeconds) * time.Second
}

// EditInterval returns the streaming coalescing period.
func (c *Config) EditInterval() time.Duration {
	if c.EditIntervalMs <= 0 {
		return DefaultEditInterval
	}
	return time.Duration(c.EditIntervalMs) * time.Millisecond
}

// GetStreamEdits reports whether the answer is published as it
// arrives (streaming edits) rather than once at the end of the turn.
// Unset means false (quiet mode).
func (c *Config) GetStreamEdits() bool {
	return c.StreamEdits != nil && *c.StreamEdits
}

// SpinnerInterval returns the placeholder animation period, or 0 for
// "do not animate".
//
// Unset follows the streaming mode: 900ms while streaming, off in
// quiet mode — a spinner is the only thing left editing there, and a
// placeholder that animates for a whole turn is exactly the flicker
// quiet mode exists to remove. An explicit value always wins.
func (c *Config) SpinnerInterval() time.Duration {
	if c.SpinnerIntervalMs == nil {
		if !c.GetStreamEdits() {
			return 0
		}
		return DefaultSpinnerInterval
	}
	return time.Duration(*c.SpinnerIntervalMs) * time.Millisecond
}

// ReactSettle returns the pause before the relay pre-adds reactions to
// its own message: DefaultReactSettle when unset, 0 for none.
func (c *Config) ReactSettle() time.Duration {
	if c.ReactSettleMs == nil {
		return DefaultReactSettle
	}
	return time.Duration(*c.ReactSettleMs) * time.Millisecond
}

// MinScheduleInterval returns the configured repeat floor, or 0 to let
// acp-kit/schedule apply its own default.
func (c *Config) MinScheduleInterval() time.Duration {
	return time.Duration(c.MinScheduleIntervalSeconds) * time.Second
}

// ScheduleUntil returns the configured default budget lifetime, or 0
// to let acp-kit/schedule apply its own default. Validate has checked
// the value.
func (c *Config) ScheduleUntil() time.Duration {
	d, _ := time.ParseDuration(c.ScheduleDefaultUntil)
	return d
}

// MaxScheduleBackoff maps schedule_max_backoff onto
// schedule.Config.MaxBackoff: 0 for the default, negative for "off".
func (c *Config) MaxScheduleBackoff() time.Duration {
	if c.ScheduleMaxBackoff == "off" {
		return -1
	}
	d, _ := time.ParseDuration(c.ScheduleMaxBackoff)
	return d
}

// GetSilentSentinel returns the configured sentinel or the default.
func (c *Config) GetSilentSentinel() string {
	if c.SilentSentinel == "" {
		return DefaultSilentSentinel
	}
	return c.SilentSentinel
}

// GetAckEmoji returns the acknowledgement reaction emoji: the default
// when unset, or the configured value — including "" for "disabled".
func (c *Config) GetAckEmoji() string {
	if c.AckEmoji == nil {
		return DefaultAckEmoji
	}
	return *c.AckEmoji
}

// GetQuickModelsMenuEmoji returns the emoji that opens the switcher.
func (c *Config) GetQuickModelsMenuEmoji() string {
	if c.QuickModelsMenuEmoji == "" {
		return DefaultQuickModelsMenuEmoji
	}
	return c.QuickModelsMenuEmoji
}

// GetQuickModelsSweepEmoji returns the emoji that applies a switch to
// all sessions.
func (c *Config) GetQuickModelsSweepEmoji() string {
	if c.QuickModelsSweepEmoji == "" {
		return DefaultQuickModelsSweepEmoji
	}
	return c.QuickModelsSweepEmoji
}

// validateQuickModels rejects a shortlist that would be ambiguous on a
// phone: a duplicate emoji, an emoji that already is a relay control,
// or an entry with no model. It also checks default_model. Whether the agent offers each model is
// known only at run time; the menu marks an unknown one and a tap on it
// is refused with the reason.
func (c *Config) validateQuickModels() error {
	if strings.Count(c.DefaultModel, "*") > 1 {
		return fmt.Errorf("default_model %q has more than one '*'", c.DefaultModel)
	}
	if len(c.QuickModels) > MaxQuickModels {
		return fmt.Errorf("quick_models: %d entries, the maximum is %d", len(c.QuickModels), MaxQuickModels)
	}
	menu, sweep := c.GetQuickModelsMenuEmoji(), c.GetQuickModelsSweepEmoji()
	if menu == sweep {
		return fmt.Errorf("quick_models_menu_emoji and quick_models_sweep_emoji are both %q", menu)
	}
	reserved := map[string]bool{menu: true, sweep: true, c.DeleteEmoji(): true}
	for _, e := range reservedQuickEmojis {
		reserved[e] = true
	}
	if ack := c.GetAckEmoji(); ack != "" {
		reserved[ack] = true
	}
	seen := map[string]bool{}
	for i, q := range c.QuickModels {
		switch {
		case strings.TrimSpace(q.Emoji) == "" || strings.ContainsAny(q.Emoji, ": \t"):
			return fmt.Errorf("quick_models[%d]: emoji %q must be a bare Zulip emoji name, e.g. \"fish\"", i, q.Emoji)
		case strings.TrimSpace(q.Model) == "":
			return fmt.Errorf("quick_models[%d] (:%s:): model is empty", i, q.Emoji)
		case strings.Count(q.Model, "*") > 1:
			return fmt.Errorf("quick_models[%d] (:%s:): model %q has more than one '*'", i, q.Emoji, q.Model)
		case reserved[q.Emoji]:
			return fmt.Errorf("quick_models[%d]: :%s: is reserved for a relay control", i, q.Emoji)
		case seen[q.Emoji]:
			return fmt.Errorf("quick_models[%d]: duplicate emoji :%s:", i, q.Emoji)
		}
		seen[q.Emoji] = true
	}
	return nil
}

// GetRepostOnClose reports whether a finished streamed turn is
// re-posted as new messages so the push notification carries the real
// answer. Unset means true.
func (c *Config) GetRepostOnClose() bool {
	return c.RepostOnClose == nil || *c.RepostOnClose
}

// GetReactions reports whether emoji reactions are delivered to the
// agent. Unset means true.
func (c *Config) GetReactions() bool {
	return c.Reactions == nil || *c.Reactions
}

// CatchupMaxAge returns how far back the offline catch-up reaches. 0
// means the catch-up is off.
func (c *Config) CatchupMaxAge() time.Duration {
	if c.CatchupMaxAgeSeconds == nil {
		return DefaultCatchupMaxAge
	}
	return time.Duration(*c.CatchupMaxAgeSeconds) * time.Second
}

// GetArchiveChannel returns the archive destination channel name: the
// default when unset, or the configured value — including "" for
// "archiving is disabled".
func (c *Config) GetArchiveChannel() string {
	if c.ArchiveChannel == nil {
		return DefaultArchiveChannel
	}
	return strings.TrimSpace(*c.ArchiveChannel)
}

// GetPublicURL returns the realm root that humans open: PublicURL
// when set, else Site.
func (c *Config) GetPublicURL() string {
	if u := strings.TrimSpace(c.PublicURL); u != "" {
		return u
	}
	return c.Site
}

// GetSiteAliases returns SiteAliases plus PublicURL when set: a link
// copied from the public name is ours too.
func (c *Config) GetSiteAliases() []string {
	out := append([]string(nil), c.SiteAliases...)
	if u := strings.TrimSpace(c.PublicURL); u != "" {
		out = append(out, u)
	}
	return out
}

// GetInboundAttachments reports whether the relay downloads the files
// a human attaches to a message. Unset means true.
func (c *Config) GetInboundAttachments() bool {
	return c.InboundAttachments == nil || *c.InboundAttachments
}

// GetMaxInlineImagePixels reports the long-edge ceiling for an inlined
// image. Unset means imagefit.DefaultMaxEdge; an explicit 0 means
// downscaling is off.
func (c *Config) GetMaxInlineImagePixels() int {
	if c.MaxInlineImagePixels == nil {
		return imagefit.DefaultMaxEdge
	}
	return *c.MaxInlineImagePixels
}

// ResolveArchiveChannel maps the configured archive channel onto a
// Zulip channel, using the same name-or-id rules as ResolveChannels.
//
// It returns ok=false when archiving is disabled or the channel is not
// visible to the bot. A channel that is not visible is recorded (see
// Degraded). That is NOT an error: a missing archive channel
// disables one convenience control, and refusing to start the relay
// over it would be wildly out of proportion. The caller logs why.
// archiveOff is the effect of a missing archive channel.
const archiveOff = "topic archiving is OFF: :wastebasket: and !archive move nothing, and no lifecycle rule can act"

// degradeArchive records a missing archive channel. Only one the
// operator NAMED is a problem: the built-in default is a convenience,
// and a realm without it has simply not opted in.
func (c *Config) degradeArchive(want string) {
	if c.ArchiveChannel != nil {
		c.degrade("archive_channel", want, archiveOff)
	}
}

func (c *Config) ResolveArchiveChannel(available []zulipproto.Stream) (zulipproto.Stream, bool) {
	want := c.GetArchiveChannel()
	if want == "" {
		return zulipproto.Stream{}, false
	}
	if id, err := strconv.ParseInt(want, 10, 64); err == nil {
		for _, s := range available {
			if s.StreamID == id {
				return s, true
			}
		}
		c.degradeArchive(want)
		return zulipproto.Stream{}, false
	}
	for _, s := range available {
		if s.Name == want {
			return s, true
		}
	}
	c.degradeArchive(want)
	return zulipproto.Stream{}, false
}

// validateViews checks routes, views and notify without a server.
func (c *Config) validateViews() error {
	for i, r := range c.Routes {
		if strings.TrimSpace(r.From) == "" || strings.TrimSpace(r.To) == "" {
			return fmt.Errorf("routes[%d]: from and to must both be set", i)
		}
	}
	for i, v := range c.Views {
		if _, _, err := splitAt(v.At); err != nil {
			return fmt.Errorf("views[%d]: %w", i, err)
		}
		if len(v.Sources) == 0 {
			return fmt.Errorf("views[%d]: sources is empty", i)
		}
		if _, err := v.Stale(); err != nil {
			return fmt.Errorf("views[%d]: %w", i, err)
		}
		if v.Collapse != nil {
			if len(v.Collapse.States) == 0 || v.Collapse.Show < 0 {
				return fmt.Errorf("views[%d].collapse: states must be set and show must not be negative", i)
			}
			for _, st := range v.Collapse.States {
				if !slices.Contains(ViewStates, st) {
					return fmt.Errorf("views[%d].collapse: %q is not one of %s", i, st, strings.Join(ViewStates, ", "))
				}
			}
		}
		for g, grp := range v.Groups {
			if strings.TrimSpace(grp.Title) == "" || len(grp.States) == 0 {
				return fmt.Errorf("views[%d].groups[%d]: title and states must both be set", i, g)
			}
			for _, st := range grp.States {
				if !slices.Contains(ViewStates, st) {
					return fmt.Errorf("views[%d].groups[%d]: %q is not one of %s", i, g, st, strings.Join(ViewStates, ", "))
				}
			}
		}
	}
	for i, n := range c.Notify {
		if _, _, err := splitAt(n.At); err != nil {
			return fmt.Errorf("notify[%d]: %w", i, err)
		}
		if len(n.OnEnter) == 0 {
			return fmt.Errorf("notify[%d]: on_enter is empty", i)
		}
		for _, st := range n.OnEnter {
			if !slices.Contains(NotifyStates, st) {
				return fmt.Errorf("notify[%d]: %q is not one of %s", i, st, strings.Join(NotifyStates, ", "))
			}
		}
	}
	return c.validateLifecycle()
}

// splitAt splits "channel/topic" at the first "/".
func splitAt(at string) (string, string, error) {
	ch, topic, ok := strings.Cut(at, "/")
	ch, topic = strings.TrimSpace(ch), strings.TrimSpace(topic)
	if !ok || ch == "" || topic == "" {
		return "", "", fmt.Errorf("at %q must be \"channel/topic\"", at)
	}
	return ch, topic, nil
}

// Stale returns StaleAfter as a duration; 0 when unset.
func (v View) Stale() (time.Duration, error) {
	if v.StaleAfter == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v.StaleAfter)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("stale_after %q is not a positive duration such as \"72h\"", v.StaleAfter)
	}
	return d, nil
}

// GetGroups returns the view's groups, or DefaultViewGroups.
func (v View) GetGroups() []ViewGroup {
	if len(v.Groups) == 0 {
		return DefaultViewGroups
	}
	return v.Groups
}

// ResolvedRoute is a Route with channel ids.
type ResolvedRoute struct {
	From, To int64
	LinkBack bool
}

// ResolvedView is a View with channel ids.
type ResolvedView struct {
	// Key names the view's record in the journal: its At.
	Key        string
	StreamID   int64
	Topic      string
	Sources    []int64
	Groups     []ViewGroup
	StaleAfter time.Duration
	// Collapse are the states whose groups fold; CollapseShow is how
	// many topics a folded group lists.
	Collapse     []string
	CollapseShow int
}

// ResolvedNotify is a Notify with channel ids. Sources nil = all.
type ResolvedNotify struct {
	Key      string
	StreamID int64
	Topic    string
	Sources  []int64
	OnEnter  []string
}

// ResolveRoutes maps the routes onto channel ids. A route that names a
// missing channel, or a second route from one channel, is turned off
// and recorded (see Degraded).
func (c *Config) ResolveRoutes(available []zulipproto.Stream) []ResolvedRoute {
	var out []ResolvedRoute
	seen := map[int64]bool{}
	for i, r := range c.Routes {
		key := fmt.Sprintf("routes[%d]", i)
		effect := fmt.Sprintf("%s is OFF: a new topic in #%s is NOT moved to #%s. It stays in #%s, and if the relay serves #%s (it is in \"channels\", or \"channels\" is [%q]), its turns run THERE",
			key, r.From, r.To, r.From, r.From, ChannelSentinel)
		from, okFrom := c.lookup(key+".from", r.From, effect, available)
		to, okTo := c.lookup(key+".to", r.To, effect, available)
		if !okFrom || !okTo {
			continue
		}
		if seen[from] {
			c.degraded = append(c.degraded, Degraded{
				Field: key + ".from", Want: strings.TrimSpace(r.From),
				Why:    fmt.Sprintf("channel %q already has a route", r.From),
				Effect: key + " is OFF: the earlier route from this channel is used",
				Fix:    "keep one route per channel",
			})
			continue
		}
		seen[from] = true
		out = append(out, ResolvedRoute{From: from, To: to, LinkBack: r.LinkBack})
	}
	return out
}

// ResolveViews maps the views and the notify entries onto channel ids.
// Validate has already checked their shape. An entry that names a
// missing channel is turned off and recorded (see Degraded).
func (c *Config) ResolveViews(available []zulipproto.Stream) ([]ResolvedView, []ResolvedNotify) {
	var views []ResolvedView
	for i, v := range c.Views {
		key := fmt.Sprintf("views[%d]", i)
		effect := fmt.Sprintf("%s is OFF: the board at %s is NOT updated", key, v.At)
		id, topic, okAt := c.lookupAt(key+".at", v.At, effect, available)
		src, okSrc := c.lookupList(key+".sources", v.Sources, effect, available)
		if !okAt || !okSrc {
			continue
		}
		stale, _ := v.Stale()
		rv := ResolvedView{Key: "view:" + v.At, StreamID: id, Topic: topic, Sources: src, Groups: v.GetGroups(), StaleAfter: stale}
		if v.Collapse != nil {
			rv.Collapse, rv.CollapseShow = v.Collapse.States, v.Collapse.Show
			if rv.CollapseShow == 0 {
				rv.CollapseShow = DefaultCollapseShow
			}
		}
		views = append(views, rv)
	}
	var notes []ResolvedNotify
	for i, n := range c.Notify {
		key := fmt.Sprintf("notify[%d]", i)
		effect := fmt.Sprintf("%s is OFF: no notice is posted at %s", key, n.At)
		id, topic, okAt := c.lookupAt(key+".at", n.At, effect, available)
		src, okSrc := c.lookupList(key+".sources", n.Sources, effect, available)
		if !okAt || !okSrc {
			continue
		}
		notes = append(notes, ResolvedNotify{Key: fmt.Sprintf("notify:%s:%s", n.At, strings.Join(n.OnEnter, ",")), StreamID: id, Topic: topic, Sources: src, OnEnter: n.OnEnter})
	}
	return views, notes
}

// GetAgentCmd returns the configured agent argv or the default.
func (c *Config) GetAgentCmd() []string {
	if len(c.AgentCmd) == 0 {
		return []string{"fir", "--mode", "acp"}
	}
	return c.AgentCmd
}

// ResolveChannels maps the configured channel names/ids onto Zulip
// channel ids using the realm's channel list. Numeric entries are
// taken as ids directly; everything else is matched against channel
// names, case-sensitively, because Zulip channel names are.
//
// The ChannelSentinel entry is not a channel and is skipped here; see
// FollowsSubscriptions.
//
// An empty Channels list is an error rather than "everything": a relay
// that answers in every channel of a realm by default is a footgun.
// The sentinel exists so that "everything" is something an operator
// asks for explicitly, never something a missing key produces. The one
// exception is a DM-only relay ("dms": true with no channels), which
// serves no channel at all.
//
// An entry that names a missing channel is skipped and recorded (see
// Degraded). Whether anything is left to serve is the caller's call.
func (c *Config) ResolveChannels(available []zulipproto.Stream) (map[int64]string, error) {
	if len(c.Channels) == 0 {
		if c.DMs {
			// A DM-only relay is a legitimate deployment: DMs are not
			// gated by the channel allowlist, so an empty one is not
			// the footgun it would otherwise be.
			return map[int64]string{}, nil
		}
		return nil, fmt.Errorf("no channels configured — set \"channels\" to the channel names or ids the relay should serve, or to [%q] to serve every channel the bot is subscribed to, or set \"dms\": true to serve direct messages only", ChannelSentinel)
	}
	wants := make([]string, 0, len(c.Channels))
	for _, w := range c.Channels {
		if strings.TrimSpace(w) != ChannelSentinel {
			wants = append(wants, w)
		}
	}
	return c.resolveNamed("channels", wants, "the relay does NOT serve this channel", available), nil
}

// ResolveAmbient maps the configured ambient_channels names/ids onto
// Zulip channel ids, using the same rules as ResolveChannels. Unlike
// ResolveChannels an empty list is fine — it simply yields an empty
// set, meaning "no ambient channels, mention-gate everywhere".
func (c *Config) ResolveAmbient(available []zulipproto.Stream) map[int64]string {
	return c.resolveNamed("ambient_channels", c.AmbientChannels, "this channel is NOT ambient: a message there needs an @-mention", available)
}

// ResolveAutotopic maps the configured autotopic_channels names/ids
// onto Zulip channel ids. An empty list yields an empty set, meaning
// "general chat is an ordinary topic everywhere".
func (c *Config) ResolveAutotopic(available []zulipproto.Stream) map[int64]string {
	return c.resolveNamed("autotopic_channels", c.AutotopicChannels, "this channel is NOT autotopic: its general chat is an ordinary topic", available)
}

// resolveNamed resolves a secondary channel list — one that modifies
// behaviour in channels the relay already serves — onto stream ids.
// key names the config field, so the operator is told which list is
// wrong. A missing channel is skipped and recorded (see Degraded).
func (c *Config) resolveNamed(key string, wants []string, effect string, available []zulipproto.Stream) map[int64]string {
	out := make(map[int64]string, len(wants))
	names := make(map[int64]string, len(available))
	for _, s := range available {
		names[s.StreamID] = s.Name
	}
	for _, want := range wants {
		if id, ok := c.lookup(key, want, effect, available); ok {
			out[id] = names[id]
		}
	}
	return out
}

// FollowsSubscriptions reports whether the channels list carries the
// ChannelSentinel, i.e. whether the served set tracks the bot's own
// subscriptions at runtime.
func (c *Config) FollowsSubscriptions() bool {
	for _, ch := range c.Channels {
		if strings.TrimSpace(ch) == ChannelSentinel {
			return true
		}
	}
	return false
}

// AllowedUsers returns the allowlist as a set, or nil when empty
// (meaning "anyone").
// UpdateOwners returns UpdateOwnerIDs as decimal strings, the
// requester form acp-kit/update matches against.
func (c *Config) UpdateOwners() []string {
	out := make([]string, 0, len(c.UpdateOwnerIDs))
	for _, id := range c.UpdateOwnerIDs {
		out = append(out, strconv.FormatInt(id, 10))
	}
	return out
}

// IsFleetManaged reports whether converge owns this host's versions.
func (c *Config) IsFleetManaged() bool {
	return c.FleetManaged || c.FleetLockFile != "" || c.UpdateConvergeCmd != ""
}

func (c *Config) AllowedUsers() map[int64]struct{} {
	if len(c.AllowedUserIDs) == 0 {
		return nil
	}
	m := make(map[int64]struct{}, len(c.AllowedUserIDs))
	for _, id := range c.AllowedUserIDs {
		m[id] = struct{}{}
	}
	return m
}

// AgentClientConfig assembles the acp-kit client config for the child
// agent.
//
// The bot API key is declared as a secret so client.Start scrubs it
// from the child's environment: the agent is driven by text from
// people who are not the operator, and anything it can read it can
// use to impersonate the relay.
//
// The graceful-reload cursor and the loopback MCP token registry
// (reload.AgentEnvNames) are scrubbed for the same reason. Both are
// present only in a process that was re-exec'd. A live queue id is a
// relay capability: whoever holds it and a credential can poll the
// relay's own event queue and take delivery of its messages. The token
// registry is worse — it is every live session's bearer token, so an
// agent holding it could speak for any conversation the relay serves.
func (c *Config) AgentClientConfig(stderr io.Writer) client.Config {
	return client.Config{
		Command:        c.GetAgentCmd(),
		Stderr:         stderr,
		SecretEnvNames: append([]string{"ZULIP_API_KEY", "ZULIP_EMAIL"}, reload.AgentEnvNames()...),
		Secrets:        []string{c.BotAPIKey},
		ClientMeta: map[string]any{
			statusline.ExtensionID: map[string]any{},
		},
	}
}

// DefaultConfigDir is the operator's config root.
func DefaultConfigDir() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "zulip-acp")
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".config", "zulip-acp")
	}
	return filepath.Join(os.TempDir(), "zulip-acp")
}

// DefaultConfigPath is the conventional config.json location.
func DefaultConfigPath() string { return filepath.Join(DefaultConfigDir(), "config.json") }

// DefaultStateDir is the conventional per-conversation state root.
// NotesDir is the agent's notes store. It does NOT follow state_dir:
// it is the fixed place the builtin notes skill names, so a relay with
// a custom state_dir still finds the notes its agents wrote.
func NotesDir() string { return filepath.Join(DefaultStateDir(), "notes") }

func DefaultStateDir() string {
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "zulip-acp")
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".local", "state", "zulip-acp")
	}
	return filepath.Join(os.TempDir(), "zulip-acp")
}

// Values of session_scope and cwd_mode.
const (
	SessionScopeThread     = "thread"
	SessionScopeThreadUser = "thread_user"
	CwdModeLocal           = "local"
	CwdModeAgent           = "agent"
)

// validateScope rejects an unknown session_scope or cwd_mode. Empty
// is the default and is valid.
func (c *Config) validateScope() error {
	switch c.SessionScope {
	case "", SessionScopeThread, SessionScopeThreadUser:
	default:
		return fmt.Errorf("session_scope: %q is not %q or %q", c.SessionScope, SessionScopeThread, SessionScopeThreadUser)
	}
	switch c.CwdMode {
	case "", CwdModeLocal, CwdModeAgent:
	default:
		return fmt.Errorf("cwd_mode: %q is not %q or %q", c.CwdMode, CwdModeLocal, CwdModeAgent)
	}
	return nil
}

// PerUserSessions reports whether session_scope is "thread_user".
func (c *Config) PerUserSessions() bool { return c.SessionScope == SessionScopeThreadUser }

// AgentCwd reports whether cwd_mode is "agent".
func (c *Config) AgentCwd() bool { return c.CwdMode == CwdModeAgent }
