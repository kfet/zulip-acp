package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kfet/acp-kit/statusline"
	"github.com/kfet/zulip-acp/internal/imagefit"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return p
}

func TestLoad(t *testing.T) {
	p := writeConfig(t, `{
	  "site": "https://zulip.example",
	  "bot_email": "bot@zulip.example",
	  "bot_api_key": "secret",
	  "channels": ["fleet", "7"],
	  "allowed_user_ids": [8, 9],
	  "hide_thinking": true,
	  "max_message_chars": 8000,
	  "edit_interval_ms": 250,
	  "prompt_timeout_seconds": 60,
	  "no_progress_timeout_seconds": 30,
	  "session_idle_timeout_seconds": 120
	}`)
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Site != "https://zulip.example" || !c.HideThinking || c.Budget() != 8000 {
		t.Fatalf("config = %+v", c)
	}
	if c.EditInterval() != 250*time.Millisecond || c.TurnCeiling() != time.Minute ||
		c.NoProgressTimeout() != 30*time.Second || c.IdleTimeout() != 2*time.Minute {
		t.Fatalf("durations = %s %s %s %s", c.EditInterval(), c.TurnCeiling(),
			c.NoProgressTimeout(), c.IdleTimeout())
	}
	users := c.AllowedUsers()
	if len(users) != 2 {
		t.Fatalf("allowed users = %v", users)
	}
	if _, ok := users[9]; !ok {
		t.Fatal("user 9 missing from allowlist")
	}
}

func TestLoadErrors(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Fatal("want read error")
	}
	if _, err := Load(writeConfig(t, `{ not json`)); err == nil {
		t.Fatal("want parse error")
	}
	// A typo in a key must be an error, never silently ignored.
	if _, err := Load(writeConfig(t, `{"hide_thinkng": true}`)); err == nil {
		t.Fatal("want unknown-field error")
	}
	// Validation runs as part of Load.
	if _, err := Load(writeConfig(t, `{"edit_interval_ms": -1}`)); err == nil {
		t.Fatal("want validation error")
	}
}

func TestValidate(t *testing.T) {
	bad := []struct {
		name string
		cfg  Config
	}{
		{"auto_update", Config{AutoUpdate: "always"}},
		{"idle", Config{SessionIdleTimeoutSeconds: -1}},
		{"reload drain", Config{ReloadDrainSeconds: -1}},
		{"no progress", Config{NoProgressTimeoutSeconds: -1}},
		{"edit", Config{EditIntervalMs: -1}},
		{"spinner", Config{SpinnerIntervalMs: intPtr(-1)}},
		{"budget negative", Config{MaxMessageChars: -1}},
		{"budget over Zulip's limit", Config{MaxMessageChars: zulipproto.MaxMessageLength + 1}},
		{"empty channel", Config{Channels: []string{"fleet", "  "}}},
		{"empty ambient channel", Config{AmbientChannels: []string{"fleet", "  "}}},
		{"empty autotopic channel", Config{AutotopicChannels: []string{"fleet", "  "}}},
		{"route without to", Config{Routes: []Route{{From: "a"}}}},
		{"view at without topic", Config{Views: []View{{At: "a", Sources: []string{"a"}}}}},
		{"view without sources", Config{Views: []View{{At: "a/b"}}}},
		{"view bad stale_after", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, StaleAfter: "soon"}}}},
		{"view negative stale_after", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, StaleAfter: "-1h"}}}},
		{"view group without title", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, Groups: []ViewGroup{{States: []string{"done"}}}}}}},
		{"view group bad state", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, Groups: []ViewGroup{{Title: "x", States: []string{"later"}}}}}}},
		{"view collapse without states", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, Collapse: &ViewCollapse{}}}}},
		{"view collapse negative show", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, Collapse: &ViewCollapse{States: []string{"done"}, Show: -1}}}}},
		{"view collapse bad state", Config{Views: []View{{At: "a/b", Sources: []string{"a"}, Collapse: &ViewCollapse{States: []string{"later"}}}}}},
		{"lifecycle bad action", Config{Lifecycle: []Lifecycle{{When: LifecycleWhen{States: []string{"done"}, Idle: "1h"}, Action: "delete"}}}},
		{"lifecycle no states", Config{Lifecycle: []Lifecycle{{When: LifecycleWhen{Idle: "1h"}, Action: "archive"}}}},
		{"lifecycle needs_you", Config{Lifecycle: []Lifecycle{{When: LifecycleWhen{States: []string{"needs_you"}, Idle: "1h"}, Action: "archive"}}}},
		{"lifecycle bad idle", Config{Lifecycle: []Lifecycle{{When: LifecycleWhen{States: []string{"done"}, Idle: "soon"}, Action: "archive"}}}},
		{"notify at", Config{Notify: []Notify{{At: "/b", OnEnter: []string{"done"}}}}},
		{"notify without on_enter", Config{Notify: []Notify{{At: "a/b"}}}},
		{"notify bad state", Config{Notify: []Notify{{At: "a/b", OnEnter: []string{"running"}}}}},
		{"markers exceed budget", Config{MaxMessageChars: 100, SealMarker: strings.Repeat("s", 90)}},
		{"negative per-file attachment cap", Config{MaxAttachmentBytes: -1}},
		{"negative per-message attachment cap", Config{MaxAttachmentTotalBytes: -1}},
		{"message attachment budget below one file's cap", Config{MaxAttachmentBytes: 100, MaxAttachmentTotalBytes: 99}},
		{"negative inline image ceiling", Config{MaxInlineImagePixels: intPtr(-1)}},
		{"unreadable inline image ceiling", Config{MaxInlineImagePixels: intPtr(16)}},
	}
	for _, c := range bad {
		if err := c.cfg.Validate(); err == nil {
			t.Fatalf("%s: want error", c.name)
		}
	}
	if err := (&Config{}).Validate(); err != nil {
		t.Fatalf("zero config must validate: %v", err)
	}
	// The budget ceiling error must name the silent-truncation risk.
	err := (&Config{MaxMessageChars: zulipproto.MaxMessageLength + 1}).Validate()
	if !strings.Contains(err.Error(), "truncate") {
		t.Fatalf("error text = %q", err)
	}
}

// TestInboundAttachments covers the three states of
// `inbound_attachments`, which defaults ON: a Zulip message carries a
// link and never a file, so an agent asked about an attached photo can
// otherwise only say it cannot see it.
func TestInboundAttachments(t *testing.T) {
	cases := []struct {
		name string
		json string
		want bool
	}{
		{"unset defaults on", `{}`, true},
		{"explicit true", `{"inbound_attachments":true}`, true},
		{"explicit false", `{"inbound_attachments":false}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetInboundAttachments(); got != c.want {
				t.Fatalf("GetInboundAttachments() = %v, want %v", got, c.want)
			}
		})
	}
	// A message budget smaller than one file's cap is the one
	// combination that reads to an operator as random failure, so the
	// error has to name both numbers.
	err := (&Config{MaxAttachmentBytes: 100, MaxAttachmentTotalBytes: 99}).Validate()
	if err == nil || !strings.Contains(err.Error(), "max_attachment_total_bytes") {
		t.Fatalf("error text = %v", err)
	}
}

// TestMaxInlineImagePixels covers the three states of the pixel
// ceiling. It is not a byte cap by another name: a provider rejects a
// whole request carrying an image over 2000px a side, so the DEFAULT
// has to be a real number rather than "unlimited", and 0 has to remain
// a way out for an operator who knows their model does not care.
func TestMaxInlineImagePixels(t *testing.T) {
	cases := []struct {
		name string
		json string
		want int
	}{
		{"unset defaults to the recommended maximum", `{}`, imagefit.DefaultMaxEdge},
		{"explicit ceiling", `{"max_inline_image_pixels":800}`, 800},
		{"zero disables downscaling", `{"max_inline_image_pixels":0}`, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetMaxInlineImagePixels(); got != c.want {
				t.Fatalf("GetMaxInlineImagePixels() = %d, want %d", got, c.want)
			}
		})
	}
	// A positive-but-tiny ceiling reads as a typo, and the error has
	// to point at the 0 the operator probably meant.
	err := (&Config{MaxInlineImagePixels: intPtr(16)}).Validate()
	if err == nil || !strings.Contains(err.Error(), "max_inline_image_pixels") {
		t.Fatalf("error text = %v", err)
	}
}

func TestDefaults(t *testing.T) {
	c := &Config{}
	if c.Budget() != rollover.DefaultBudget {
		t.Fatalf("budget = %d", c.Budget())
	}
	if c.IdleTimeout() != DefaultIdleTimeout || c.NoProgressTimeout() != DefaultNoProgressTimeout ||
		c.EditInterval() != DefaultEditInterval || c.SpinnerInterval() != 0 ||
		(&Config{StreamEdits: boolPtr(true)}).SpinnerInterval() != DefaultSpinnerInterval {
		t.Fatal("duration defaults not applied")
	}
	// Unset means the 2h default; negative disables; the drain
	// defaults to 5m and is configurable.
	if c.TurnCeiling() != DefaultTurnCeiling || c.ReloadDrain() != 5*time.Minute {
		t.Fatalf("turn ceiling = %s, reload drain = %s", c.TurnCeiling(), c.ReloadDrain())
	}
	if (&Config{PromptTimeoutSeconds: -1}).TurnCeiling() != 0 {
		t.Fatal("negative prompt_timeout_seconds must disable the ceiling")
	}
	if (&Config{ReloadDrainSeconds: 90}).ReloadDrain() != 90*time.Second {
		t.Fatal("reload_drain_seconds not applied")
	}
	if c.GetStreamEdits() {
		t.Fatal("quiet mode must be the default")
	}
	if c.GetTopicStatus() != TopicStatusEmoji {
		t.Fatal("the emoji topic status must be the default")
	}
	if c.GetSilentSentinel() != DefaultSilentSentinel {
		t.Fatalf("sentinel = %q", c.GetSilentSentinel())
	}
	if got := c.GetAgentCmd(); len(got) != 3 || got[0] != "fir" {
		t.Fatalf("agent cmd = %v", got)
	}
	if c.AllowedUsers() != nil {
		t.Fatal("empty allowlist must be nil (meaning anyone)")
	}
	c2 := &Config{SilentSentinel: "<<QUIET>>", AgentCmd: []string{"claude"}}
	if c2.GetSilentSentinel() != "<<QUIET>>" || c2.GetAgentCmd()[0] != "claude" {
		t.Fatal("explicit values not honoured")
	}
}

func TestValidateCredentials(t *testing.T) {
	if err := ValidateCredentials("https://z", "a@b", "k"); err != nil {
		t.Fatalf("complete credentials: %v", err)
	}
	err := ValidateCredentials("", "", "")
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"ZULIP_SITE", "ZULIP_EMAIL", "ZULIP_API_KEY"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error must mention %s: %q", want, err)
		}
	}
	if err := ValidateCredentials("https://z", "", "k"); err == nil || !strings.Contains(err.Error(), "bot_email") {
		t.Fatalf("error = %v", err)
	}
}

func TestResolveChannels(t *testing.T) {
	available := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 7, Name: "general"},
		{StreamID: 9, Name: "Fleet"}, // Zulip channel names are case-sensitive
	}
	c := &Config{Channels: []string{"fleet", " 7 ", "Fleet"}}
	got, err := c.ResolveChannels(available)
	if err != nil {
		t.Fatalf("ResolveChannels: %v", err)
	}
	if len(got) != 3 || got[4] != "fleet" || got[7] != "general" || got[9] != "Fleet" {
		t.Fatalf("resolved = %v", got)
	}

	// An empty list is an error: answering in every channel of a realm
	// by default is a footgun, not a convenience.
	if _, err := (&Config{}).ResolveChannels(available); err == nil {
		t.Fatal("want error for no channels")
	}
	// A missing channel turns off that one entry, never the relay.
	bad := &Config{Channels: []string{"nope", "fleet", "404"}}
	got, err = bad.ResolveChannels(available)
	if err != nil || len(got) != 1 || got[4] != "fleet" {
		t.Fatalf("resolved = %v %v", got, err)
	}
	wantDegraded(t, bad, "channels:nope", "channels:404")
}

// wantDegraded checks the recorded entries as "field:want", in order.
func wantDegraded(t *testing.T, c *Config, want ...string) {
	t.Helper()
	var got []string
	for _, d := range c.Degraded() {
		got = append(got, d.Field+":"+d.Want)
		if !strings.Contains(d.String(), "OFF") && !strings.Contains(d.String(), "NOT") {
			t.Fatalf("effect not plain: %s", d)
		}
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("degraded = %v, want %v", got, want)
	}
}

// TestResolveAmbient covers ambient_channels resolution. It shares
// ResolveChannels' name/id rules but differs on the empty list: no
// ambient channels is a legitimate configuration (mention-gate
// everywhere), not the footgun an empty `channels` would be.
func TestResolveAmbient(t *testing.T) {
	available := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 7, Name: "general"},
		{StreamID: 9, Name: "Fleet"}, // Zulip channel names are case-sensitive
	}

	// Empty list is fine and yields an empty, non-nil set.
	got := (&Config{}).ResolveAmbient(available)
	if got == nil || len(got) != 0 {
		t.Fatalf("empty ambient list resolved = %v, want empty set", got)
	}

	c := &Config{AmbientChannels: []string{"fleet", " 7 ", "Fleet"}}
	got = c.ResolveAmbient(available)
	if len(got) != 3 || got[4] != "fleet" || got[7] != "general" || got[9] != "Fleet" {
		t.Fatalf("resolved = %v", got)
	}

	bad := &Config{AmbientChannels: []string{"nope", "fleet", "404"}}
	if got := bad.ResolveAmbient(available); len(got) != 1 || got[4] != "fleet" {
		t.Fatalf("resolved = %v", got)
	}
	wantDegraded(t, bad, "ambient_channels:nope", "ambient_channels:404")
}

// TestResolveAutotopic covers autotopic_channels resolution: same
// name/id rules as ambient_channels, and an empty list is likewise
// legitimate — general chat is then an ordinary topic everywhere.
func TestResolveAutotopic(t *testing.T) {
	available := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 7, Name: "general"},
	}

	got := (&Config{}).ResolveAutotopic(available)
	if got == nil || len(got) != 0 {
		t.Fatalf("empty autotopic list resolved = %v, want empty set", got)
	}

	got = (&Config{AutotopicChannels: []string{"fleet", " 7 "}}).ResolveAutotopic(available)
	if len(got) != 2 || got[4] != "fleet" || got[7] != "general" {
		t.Fatalf("resolved = %v", got)
	}

	// The operator must be told WHICH list is wrong.
	bad := &Config{AutotopicChannels: []string{"nope", "404", "general"}}
	if got := bad.ResolveAutotopic(available); len(got) != 1 || got[7] != "general" {
		t.Fatalf("resolved = %v", got)
	}
	wantDegraded(t, bad, "autotopic_channels:nope", "autotopic_channels:404")
}

// TestChannelSentinel covers the "*" sentinel: alone, mixed with
// explicit entries, and the guard it must NOT weaken.
func TestChannelSentinel(t *testing.T) {
	available := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 7, Name: "general"},
	}

	alone := &Config{Channels: []string{ChannelSentinel}}
	if err := alone.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if !alone.FollowsSubscriptions() {
		t.Fatal("sentinel not recognised")
	}
	got, err := alone.ResolveChannels(available)
	if err != nil {
		t.Fatalf("ResolveChannels: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("sentinel resolved to channels: %v", got)
	}

	mixed := &Config{Channels: []string{"fleet", " * ", "7"}}
	if !mixed.FollowsSubscriptions() {
		t.Fatal("sentinel not recognised when mixed")
	}
	got, err = mixed.ResolveChannels(available)
	if err != nil {
		t.Fatalf("ResolveChannels: %v", err)
	}
	if len(got) != 2 || got[4] != "fleet" || got[7] != "general" {
		t.Fatalf("resolved = %v", got)
	}

	if (&Config{Channels: []string{"fleet"}}).FollowsSubscriptions() {
		t.Fatal("explicit config must not follow subscriptions")
	}
	// The empty list stays fatal even now that "everything" is
	// expressible: it must be asked for, never defaulted into.
	if _, err := (&Config{}).ResolveChannels(available); err == nil {
		t.Fatal("want error for no channels")
	}
}

func TestAgentClientConfig(t *testing.T) {
	c := &Config{BotAPIKey: "super-secret", AgentCmd: []string{"fir", "--mode", "acp"}}
	var stderr bytes.Buffer
	got := c.AgentClientConfig(&stderr)
	if len(got.Command) != 3 || got.Stderr != &stderr {
		t.Fatalf("client config = %+v", got)
	}
	// The relay's own credential must be scrubbed from the child: the
	// agent is driven by text from people who are not the operator.
	if len(got.Secrets) != 1 || got.Secrets[0] != "super-secret" {
		t.Fatalf("secrets = %v", got.Secrets)
	}
	var sawKey bool
	for _, n := range got.SecretEnvNames {
		if n == "ZULIP_API_KEY" {
			sawKey = true
		}
	}
	if !sawKey {
		t.Fatalf("secret env names = %v", got.SecretEnvNames)
	}
	if _, ok := got.ClientMeta[statusline.ExtensionID]; !ok {
		t.Fatalf("status-line extension not advertised: %v", got.ClientMeta)
	}
	if got.NoRespawn {
		t.Fatal("agent supervision must stay on: a dead child would wedge every later turn")
	}
}

func TestNoopPosterIsInert(t *testing.T) {
	// Validate constructs a splitter to check the markers fit; the
	// poster it hands over must never do anything.
	var p noopPoster
	if id, err := p.Post(t.Context(), "x"); id != 0 || err != nil {
		t.Fatalf("Post = %d, %v", id, err)
	}
	if err := p.Edit(t.Context(), 1, "x"); err != nil {
		t.Fatalf("Edit = %v", err)
	}
}

func TestPathDefaults(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg/config")
	t.Setenv("XDG_STATE_HOME", "/xdg/state")
	if got := DefaultConfigDir(); got != filepath.Join("/xdg/config", "zulip-acp") {
		t.Fatalf("config dir = %q", got)
	}
	if got := DefaultConfigPath(); got != filepath.Join("/xdg/config", "zulip-acp", "config.json") {
		t.Fatalf("config path = %q", got)
	}
	if got := DefaultStateDir(); got != filepath.Join("/xdg/state", "zulip-acp") {
		t.Fatalf("state dir = %q", got)
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/home/tester")
	if got := DefaultConfigDir(); got != filepath.Join("/home/tester", ".config", "zulip-acp") {
		t.Fatalf("config dir = %q", got)
	}
	if got := DefaultStateDir(); got != filepath.Join("/home/tester", ".local", "state", "zulip-acp") {
		t.Fatalf("state dir = %q", got)
	}

	// No HOME either: fall back to the temp dir.
	t.Setenv("HOME", "")
	if got := DefaultConfigDir(); got != filepath.Join(os.TempDir(), "zulip-acp") {
		t.Fatalf("config dir = %q", got)
	}
	if got := DefaultStateDir(); got != filepath.Join(os.TempDir(), "zulip-acp") {
		t.Fatalf("state dir = %q", got)
	}
}

func intPtr(v int) *int { return &v }

func boolPtr(v bool) *bool { return &v }

// TestQuietMode pins the two flicker knobs, and above all the
// combination: quiet mode with an unset spinner must NOT animate, or
// the placeholder spins for the whole turn — strictly worse than
// streaming.
func TestQuietMode(t *testing.T) {
	cases := []struct {
		name   string
		json   string
		stream bool
		spin   time.Duration
	}{
		{"unset is quiet", `{}`, false, 0},
		{"explicit stream_edits true", `{"stream_edits":true}`, true, DefaultSpinnerInterval},
		{"quiet turns the spinner off", `{"stream_edits":false}`, false, 0},
		{"quiet honours an explicit spinner", `{"stream_edits":false,"spinner_interval_ms":2000}`, false, 2 * time.Second},
		{"explicit zero disables the spinner", `{"stream_edits":true,"spinner_interval_ms":0}`, true, 0},
		{"explicit spinner period", `{"spinner_interval_ms":1500}`, false, 1500 * time.Millisecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, c.json))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetStreamEdits(); got != c.stream {
				t.Fatalf("GetStreamEdits() = %v, want %v", got, c.stream)
			}
			if got := cfg.SpinnerInterval(); got != c.spin {
				t.Fatalf("SpinnerInterval() = %v, want %v", got, c.spin)
			}
		})
	}
	// The struct-side twin: a Config built in code behaves the same.
	c := &Config{StreamEdits: boolPtr(false)}
	if c.GetStreamEdits() || c.SpinnerInterval() != 0 {
		t.Fatalf("quiet Config = %v / %v", c.GetStreamEdits(), c.SpinnerInterval())
	}
	// A negative period is rejected, like every other interval.
	if err := (&Config{SpinnerIntervalMs: intPtr(-1)}).Validate(); err == nil {
		t.Fatal("want error for a negative spinner_interval_ms")
	}
}

// TestRepostOnClose pins the default-true knob: unset means on, and
// an explicit false is honoured — the escape hatch for a realm where
// the bot may not delete its own messages.
func TestRepostOnClose(t *testing.T) {
	cases := []struct {
		name string
		json string
		want bool
	}{
		{"unset defaults on", `{}`, true},
		{"explicit true", `{"repost_on_close":true}`, true},
		{"explicit false", `{"repost_on_close":false}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetRepostOnClose(); got != c.want {
				t.Fatalf("GetRepostOnClose() = %v, want %v", got, c.want)
			}
		})
	}
}

// TestAckEmoji pins the three-state field: unset means the default,
// an explicit value is honoured, and an explicit "" disables the
// acknowledgement entirely.
func TestAckEmoji(t *testing.T) {
	cases := []struct {
		name string
		json string
		want string
	}{
		{"unset defaults", `{}`, DefaultAckEmoji},
		{"explicit value", `{"ack_emoji":"hourglass"}`, "hourglass"},
		{"explicit empty disables", `{"ack_emoji":""}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetAckEmoji(); got != c.want {
				t.Fatalf("GetAckEmoji() = %q, want %q", got, c.want)
			}
		})
	}
}

// TestAckEmojiIsValidated rejects the shape an operator will actually
// type: Zulip's UI shows `:eyes:`, but the API field is a bare
// emoji_name. Colons would fail on EVERY turn with nothing but a log
// line, so the config refuses to start instead.
func TestAckEmojiIsValidated(t *testing.T) {
	for _, bad := range []string{`":eyes:"`, `"eyes:"`, `"white check mark"`} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"ack_emoji":`+bad+`}`), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		if _, err := Load(path); err == nil {
			t.Fatalf("ack_emoji %s was accepted", bad)
		}
	}
}

// TestDMsOptIn: DMs are off unless asked for, and a DM-only relay is a
// legitimate deployment with no channels at all.
func TestDMsOptIn(t *testing.T) {
	c, err := Load(writeConfig(t, `{"site":"https://z","bot_email":"b@x","bot_api_key":"k","dms":true}`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !c.DMs {
		t.Fatal("dms:true did not load")
	}
	if (&Config{}).DMs {
		t.Fatal("dms must default to off")
	}
	got, err := c.ResolveChannels([]zulipproto.Stream{{StreamID: 4, Name: "fleet"}})
	if err != nil {
		t.Fatalf("a DM-only relay must resolve to an empty channel set: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("channels = %v", got)
	}
	// Without DMs an empty channels list is still an error.
	if _, err := (&Config{}).ResolveChannels(nil); err == nil {
		t.Fatal("want error with neither channels nor dms")
	}
}

// TestScheduleLimitsValidation: the schedule bounds are safety limits,
// so a nonsensical value must fail at load rather than at the first
// schedule.
func TestScheduleLimitsValidation(t *testing.T) {
	for name, c := range map[string]Config{
		"per conv": {MaxSchedulesPerConv: -1},
		"total":    {MaxSchedulesTotal: -1},
		"fires":    {ScheduleMaxFires: -1},
		"until":    {ScheduleDefaultUntil: "soon"},
		"until<0":  {ScheduleDefaultUntil: "-1h"},
		"until>7d": {ScheduleDefaultUntil: "200h"},
		"interval": {MinScheduleIntervalSeconds: -1},
		"silent":   {ScheduleSilentLimit: -1},
		"rearms":   {ScheduleMaxRearms: -2},
		"backoff":  {ScheduleMaxBackoff: "soon"},
		"backoff0": {ScheduleMaxBackoff: "-1h"},
	} {
		if err := c.Validate(); err == nil {
			t.Fatalf("%s: want a validation error", name)
		}
	}
	ok := Config{MaxSchedulesPerConv: 5, MaxSchedulesTotal: 50, ScheduleMaxFires: 4, ScheduleDefaultUntil: "6h", MinScheduleIntervalSeconds: 120,
		ScheduleSilentLimit: 3, ScheduleMaxRearms: -1, ScheduleMaxBackoff: "2h"}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid limits rejected: %v", err)
	}
	if got := ok.MaxScheduleBackoff(); got != 2*time.Hour {
		t.Fatalf("MaxScheduleBackoff = %v", got)
	}
	if got := (&Config{ScheduleMaxBackoff: "off"}).MaxScheduleBackoff(); got >= 0 {
		t.Fatalf("off = %v", got)
	}
	if got := ok.ScheduleUntil(); got != 6*time.Hour {
		t.Fatalf("ScheduleUntil = %v", got)
	}
	if got := (&Config{}).ScheduleUntil(); got != 0 {
		t.Fatalf("unset ScheduleUntil = %v", got)
	}
	if got := ok.MinScheduleInterval(); got != 2*time.Minute {
		t.Fatalf("MinScheduleInterval = %v", got)
	}
	// Unset means "let acp-kit/schedule apply its own defaults".
	if got := (&Config{}).MinScheduleInterval(); got != 0 {
		t.Fatalf("unset MinScheduleInterval = %v, want 0", got)
	}
}

// TestRelayMCPIsOffByDefault: the loopback widens what a
// prompt-injected agent can do, so it must be an explicit decision.
func TestRelayMCPIsOffByDefault(t *testing.T) {
	if (&Config{}).RelayMCP {
		t.Fatal("relay_mcp must default to false")
	}
	c, err := Load(writeConfig(t, `{"relay_mcp": true, "max_schedule_depth": 2}`))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	// The obsolete key still loads (main logs that it is ignored).
	if !c.RelayMCP || c.MaxScheduleDepth != 2 {
		t.Fatalf("config = %+v", c)
	}
}

// TestReactions pins the default: reactions reach the agent unless the
// operator turns them off. They only ever fire inside a conversation
// the relay is already engaged in, for a user the allowlist already
// permits, so ON is the honest default for a feature that adds no new
// way in — and "reactions": false is the escape hatch for an operator
// who does not want a stray :+1: to cost a turn.
func TestReactions(t *testing.T) {
	cases := []struct {
		name string
		json string
		want bool
	}{
		{"unset defaults on", `{}`, true},
		{"explicit true", `{"reactions":true}`, true},
		{"explicit false", `{"reactions":false}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.GetReactions(); got != c.want {
				t.Fatalf("GetReactions() = %v, want %v", got, c.want)
			}
		})
	}
}

// TestWidgets pins the default: widgets are off unless the operator
// says the realm runs the zulip-lite widgets patch.
func TestWidgets(t *testing.T) {
	for _, c := range []struct {
		json string
		want bool
	}{{`{}`, false}, {`{"widgets":true}`, true}, {`{"widgets":false}`, false}} {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("Load(%s): %v", c.json, err)
		}
		if cfg.Widgets != c.want {
			t.Fatalf("%s: Widgets = %v, want %v", c.json, cfg.Widgets, c.want)
		}
	}
}

// TestArchiveChannel covers the three states of `archive_channel`:
// unset (the documented default), explicitly disabled, and named.
func TestArchiveChannel(t *testing.T) {
	available := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 12, Name: "archive"},
	}
	off, named := "", "  fleet  "
	cases := []struct {
		name    string
		cfg     *Config
		want    string
		wantID  int64
		resolve bool
	}{
		{name: "unset means the default", cfg: &Config{}, want: DefaultArchiveChannel, wantID: 12, resolve: true},
		{name: "explicitly off", cfg: &Config{ArchiveChannel: &off}},
		{name: "named, trimmed", cfg: &Config{ArchiveChannel: &named}, want: "fleet", wantID: 4, resolve: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.cfg.GetArchiveChannel(); got != tc.want {
				t.Fatalf("GetArchiveChannel = %q, want %q", got, tc.want)
			}
			s, ok := tc.cfg.ResolveArchiveChannel(available)
			if ok != tc.resolve {
				t.Fatalf("resolved = %v, want %v", ok, tc.resolve)
			}
			if ok && s.StreamID != tc.wantID {
				t.Fatalf("stream = %+v, want id %d", s, tc.wantID)
			}
		})
	}

	// By numeric id, and the two ways resolution comes back empty.
	byID, missingID, missingName := "12", "77", "nope"
	if s, ok := (&Config{ArchiveChannel: &byID}).ResolveArchiveChannel(available); !ok || s.StreamID != 12 {
		t.Fatalf("by id: %+v ok=%v", s, ok)
	}
	if _, ok := (&Config{ArchiveChannel: &missingID}).ResolveArchiveChannel(available); ok {
		t.Fatal("an id nobody has must not resolve")
	}
	mc, mn := &Config{ArchiveChannel: &missingID}, &Config{ArchiveChannel: &missingName}
	mc.ResolveArchiveChannel(available)
	wantDegraded(t, mc, "archive_channel:77")
	if _, ok := mn.ResolveArchiveChannel(available); ok {
		t.Fatal("a name nobody has must not resolve")
	}
	wantDegraded(t, mn, "archive_channel:nope")
	// The built-in default is not a problem when the realm lacks it.
	def := &Config{}
	def.ResolveArchiveChannel(nil)
	wantDegraded(t, def)
}

func TestUpdateOwnersAndFleet(t *testing.T) {
	c := &Config{UpdateOwnerIDs: []int64{7, 42}}
	if got := c.UpdateOwners(); len(got) != 2 || got[0] != "7" || got[1] != "42" {
		t.Fatal(got)
	}
	if c.IsFleetManaged() {
		t.Fatal("not fleet")
	}
	c.FleetLockFile = "/x/dist.lock"
	if !c.IsFleetManaged() {
		t.Fatal("lock file implies fleet")
	}
	if !(&Config{FleetManaged: true}).IsFleetManaged() {
		t.Fatal("fleet")
	}
	if !(&Config{UpdateConvergeCmd: "converge"}).IsFleetManaged() {
		t.Fatal("converge command implies fleet")
	}
}

// TestCatchupMaxAge covers the states of `catchup_max_age_seconds`:
// unset is the default, 0 turns the catch-up off, and a negative value
// is refused.
func TestCatchupMaxAge(t *testing.T) {
	cases := []struct {
		name string
		json string
		want time.Duration
	}{
		{"unset defaults to 24h", `{}`, DefaultCatchupMaxAge},
		{"explicit zero is off", `{"catchup_max_age_seconds":0}`, 0},
		{"explicit value", `{"catchup_max_age_seconds":60}`, time.Minute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(c.json), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got := cfg.CatchupMaxAge(); got != c.want {
				t.Fatalf("CatchupMaxAge() = %v, want %v", got, c.want)
			}
		})
	}
	neg := -1
	if err := (&Config{CatchupMaxAgeSeconds: &neg}).Validate(); err == nil || !strings.Contains(err.Error(), "catchup_max_age_seconds") {
		t.Fatalf("Validate() = %v, want catchup_max_age_seconds error", err)
	}
}

func TestQuickModelsValidation(t *testing.T) {
	q := func(e, m string) QuickModel { return QuickModel{Emoji: e, Model: m} }
	ok := Config{DefaultModel: "a/b-*", QuickModels: []QuickModel{q("brain", "a/b-*"), q("fish", "s/u")}}
	twoStars := Config{DefaultModel: "a/*-*"}
	if err := twoStars.validateQuickModels(); err == nil || !strings.Contains(err.Error(), "default_model") {
		t.Fatalf("two stars accepted: %v", err)
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid shortlist rejected: %v", err)
	}
	if ok.GetQuickModelsMenuEmoji() != "gear" || ok.GetQuickModelsSweepEmoji() != "www" {
		t.Fatal("defaults")
	}
	custom := Config{QuickModelsMenuEmoji: "tools", QuickModelsSweepEmoji: "globe"}
	if custom.GetQuickModelsMenuEmoji() != "tools" || custom.GetQuickModelsSweepEmoji() != "globe" {
		t.Fatal("overrides")
	}
	six := make([]QuickModel, 6)
	for i := range six {
		six[i] = q(string(rune('a'+i)), "m")
	}
	bad := map[string]Config{
		"too many":      {QuickModels: six},
		"two stars":     {QuickModels: []QuickModel{q("brain", "a/*-*")}},
		"same emojis":   {QuickModelsMenuEmoji: "x", QuickModelsSweepEmoji: "x"},
		"empty emoji":   {QuickModels: []QuickModel{q("", "m")}},
		"colons":        {QuickModels: []QuickModel{q(":fish:", "m")}},
		"empty model":   {QuickModels: []QuickModel{q("fish", " ")}},
		"reserved":      {QuickModels: []QuickModel{q("fork_and_knife", "m")}},
		"menu emoji":    {QuickModelsMenuEmoji: "tools", QuickModels: []QuickModel{q("tools", "m")}},
		"ack emoji":     {QuickModels: []QuickModel{q("eyes", "m")}},
		"duplicate":     {QuickModels: []QuickModel{q("fish", "m"), q("fish", "n")}},
		"reserved gear": {QuickModelsMenuEmoji: "tools", QuickModels: []QuickModel{q("gear", "m")}},
	}
	for name, c := range bad {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	noAck := ""
	c := Config{AckEmoji: &noAck, QuickModels: []QuickModel{q("eyes", "m")}}
	if err := c.Validate(); err != nil {
		t.Fatalf("eyes is free when the ack is off: %v", err)
	}
}

func TestMCPApps(t *testing.T) {
	c := &Config{}
	if c.MCPAppsEnabled() || c.MCPAppsListen() != DefaultMCPAppsListen || c.MCPAppsTTL() != 24*time.Hour {
		t.Fatal("defaults")
	}
	c.MCPApps = &MCPApps{}
	if c.MCPAppsEnabled() || c.Validate() != nil {
		t.Fatal("empty object must be off and valid")
	}
	c.MCPApps = &MCPApps{PublicURL: "https://apps.example.com", Listen: "[::1]:9000", TTLHours: 2}
	if !c.MCPAppsEnabled() || c.MCPAppsListen() != "[::1]:9000" || c.MCPAppsTTL() != 2*time.Hour || c.Validate() != nil {
		t.Fatal("set values")
	}
	c.MCPApps.Listen = "localhost:9000"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []MCPApps{{Listen: "0.0.0.0:9000"}, {Listen: "example.com:9000"}, {Listen: "nope"}, {TTLHours: -1}} {
		c.MCPApps = &bad
		if c.Validate() == nil {
			t.Errorf("%+v: want error", bad)
		}
	}
}

func TestFiles(t *testing.T) {
	c := &Config{}
	if c.FilesEnabled() || c.FilesListen() != DefaultFilesListen || c.FilesMaxBytes() != DefaultFilesMaxMB<<20 {
		t.Fatal("defaults")
	}
	c.Files = &Files{}
	if c.FilesEnabled() || c.Validate() != nil {
		t.Fatal("empty object must be off and valid")
	}
	c.Files = &Files{PublicURL: "https://up.example.com"}
	if c.FilesMaxBytes() != DefaultFilesMaxMB<<20 {
		t.Fatal("default max")
	}
	c.Files = &Files{PublicURL: "https://up.example.com", Listen: "127.0.0.1:9001", MaxMB: 3}
	if !c.FilesEnabled() || c.FilesListen() != "127.0.0.1:9001" || c.FilesMaxBytes() != 3<<20 || c.Validate() != nil {
		t.Fatal("set values")
	}
	for _, bad := range []Files{{PublicURL: "http://up.example.com"}, {Listen: "0.0.0.0:1"}, {MaxMB: -1}} {
		c.Files = &bad
		if c.Validate() == nil {
			t.Errorf("%+v: want error", bad)
		}
	}
}

func TestReactSettle(t *testing.T) {
	if d := (&Config{}).ReactSettle(); d != DefaultReactSettle {
		t.Fatalf("unset = %v", d)
	}
	if d := (&Config{ReactSettleMs: intPtr(0)}).ReactSettle(); d != 0 {
		t.Fatalf("0 = %v", d)
	}
	if d := (&Config{ReactSettleMs: intPtr(50)}).ReactSettle(); d != 50*time.Millisecond {
		t.Fatalf("50 = %v", d)
	}
	if err := (&Config{ReactSettleMs: intPtr(-1)}).Validate(); err == nil {
		t.Fatal("negative accepted")
	}
}

func TestGetPublicURL(t *testing.T) {
	c := &Config{Site: "https://internal.example"}
	if got := c.GetPublicURL(); got != "https://internal.example" {
		t.Fatalf("default: %q", got)
	}
	c.PublicURL = " https://zulip.example.com/ "
	if got := c.GetPublicURL(); got != "https://zulip.example.com/" {
		t.Fatalf("set: %q", got)
	}
}

func TestGetSiteAliasesAddsPublicURL(t *testing.T) {
	c := &Config{SiteAliases: []string{"a.example.com"}}
	if got := c.GetSiteAliases(); len(got) != 1 {
		t.Fatalf("unset: %v", got)
	}
	c.PublicURL = "https://zulip.example.com/"
	got := c.GetSiteAliases()
	if len(got) != 2 || got[1] != "https://zulip.example.com/" || len(c.SiteAliases) != 1 {
		t.Fatalf("set: %v", got)
	}
}

func TestNotesDirIgnoresStateDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/x")
	if got := NotesDir(); got != "/x/zulip-acp/notes" {
		t.Fatal(got)
	}
}

func TestViewsConfigValid(t *testing.T) {
	c := Config{
		Routes: []Route{{From: "a", To: "b", LinkBack: true}},
		Views:  []View{{At: "a/board/x", Sources: []string{"b"}, StaleAfter: "72h", Groups: []ViewGroup{{Title: "R", States: []string{"running", "open"}}}}},
		Notify: []Notify{{At: "a/n", OnEnter: []string{"needs_you"}}},
	}
	if err := c.validateViews(); err != nil {
		t.Fatal(err)
	}
	if d, _ := c.Views[0].Stale(); d != 72*time.Hour {
		t.Fatalf("stale = %v", d)
	}
	if d, err := (View{}).Stale(); d != 0 || err != nil {
		t.Fatalf("unset stale = %v %v", d, err)
	}
	if g := (View{}).GetGroups(); len(g) != len(DefaultViewGroups) {
		t.Fatalf("default groups = %v", g)
	}
	if g := c.Views[0].GetGroups(); len(g) != 1 {
		t.Fatalf("groups = %v", g)
	}
}

func TestCollapseLifecycleResolve(t *testing.T) {
	avail := []zulipproto.Stream{{StreamID: 4, Name: "a"}, {StreamID: 5, Name: "b"}}
	c := Config{
		Views: []View{
			{At: "a/x", Sources: []string{"b"}, Collapse: &ViewCollapse{States: []string{"done", "fyi"}}},
			{At: "a/y", Sources: []string{"b"}, Collapse: &ViewCollapse{States: []string{"done"}, Show: 2}},
		},
		Lifecycle: []Lifecycle{
			{When: LifecycleWhen{States: []string{"done", "open"}, Idle: "168h"}, Action: "archive", PrefixSource: true, Sources: []string{"b"}},
			{When: LifecycleWhen{States: []string{"fyi"}, Idle: "1h"}, Action: "archive"},
		},
	}
	if err := c.validateViews(); err != nil {
		t.Fatal(err)
	}
	v, _ := c.ResolveViews(avail)
	if len(v[0].Collapse) != 2 || v[0].CollapseShow != DefaultCollapseShow || v[1].CollapseShow != 2 {
		t.Fatalf("views = %+v", v)
	}
	l := c.ResolveLifecycle(avail)
	if len(l) != 2 || l[0].Idle != 168*time.Hour || !l[0].PrefixSource || l[0].Sources[0] != 5 || l[1].Sources != nil {
		t.Fatalf("lifecycle = %+v", l)
	}
	// A rule with a missing source is OFF — dropping only the source
	// would widen it, and an empty list would mean every channel.
	c.Lifecycle[0].Sources = []string{"nope", "b", "gone"}
	l = c.ResolveLifecycle(avail)
	if len(l) != 1 || l[0].Sources != nil {
		t.Fatalf("lifecycle = %+v", l)
	}
	wantDegraded(t, &c, "lifecycle[0].sources:nope", "lifecycle[0].sources:gone")
}

func TestResolveRoutesViews(t *testing.T) {
	avail := []zulipproto.Stream{{StreamID: 4, Name: "a"}, {StreamID: 5, Name: "b"}}
	c := Config{
		Routes: []Route{{From: "a", To: " 5 ", LinkBack: true}},
		Views:  []View{{At: "a/board/x", Sources: []string{"b", "a"}, StaleAfter: "1h"}},
		Notify: []Notify{{At: "a/n", OnEnter: []string{"needs_you", "blocked"}}, {At: "b/m", Sources: []string{"a"}, OnEnter: []string{"done"}}},
	}
	r := c.ResolveRoutes(avail)
	if len(r) != 1 || r[0] != (ResolvedRoute{From: 4, To: 5, LinkBack: true}) {
		t.Fatalf("routes = %v", r)
	}
	v, n := c.ResolveViews(avail)
	if len(v) != 1 || v[0].Key != "view:a/board/x" || v[0].StreamID != 4 || v[0].Topic != "board/x" ||
		len(v[0].Sources) != 2 || v[0].Sources[0] != 5 || v[0].StaleAfter != time.Hour || len(v[0].Groups) != len(DefaultViewGroups) {
		t.Fatalf("views = %+v", v)
	}
	if len(n) != 2 || n[0].Key != "notify:a/n:needs_you,blocked" || n[0].Sources != nil || n[1].StreamID != 5 || n[1].Sources[0] != 4 {
		t.Fatalf("notify = %+v", n)
	}

	// A second route from one channel is off; the first one wins.
	dup := Config{Routes: []Route{{From: "a", To: "b"}, {From: "4", To: "a"}}}
	if r := dup.ResolveRoutes(avail); len(r) != 1 || r[0].To != 5 {
		t.Fatalf("routes = %v", r)
	}
	wantDegraded(t, &dup, "routes[1].from:4")
	if d := dup.Degraded()[0].String(); !strings.Contains(d, "already has a route") || !strings.Contains(d, "keep one route per channel") {
		t.Fatalf("dup: %s", d)
	}
	// A missing channel turns off only the route that names it; both
	// sides are checked, so the operator sees every problem at once.
	rc := Config{Routes: []Route{{From: "x", To: "y"}, {From: "a", To: "x"}, {From: "b", To: "a"}}}
	r = rc.ResolveRoutes(avail)
	if len(r) != 1 || r[0].From != 5 {
		t.Fatalf("routes = %v", r)
	}
	wantDegraded(t, &rc, "routes[0].from:x", "routes[0].to:y", "routes[1].to:x")
	if d := rc.Degraded()[0].String(); !strings.Contains(d, "stays in #x") || !strings.Contains(d, "its turns run THERE") {
		t.Fatalf("route effect: %s", d)
	}
	vc := Config{
		Views:  []View{{At: "x/t", Sources: []string{"a"}}, {At: "a/t", Sources: []string{"x"}}, {At: "a/ok"}},
		Notify: []Notify{{At: "x/t", OnEnter: []string{"done"}}, {At: "a/t", Sources: []string{"x"}, OnEnter: []string{"done"}}, {At: "b/ok", OnEnter: []string{"done"}}},
	}
	v, n = vc.ResolveViews(avail)
	if len(v) != 1 || v[0].Topic != "ok" || len(n) != 1 || n[0].StreamID != 5 {
		t.Fatalf("views %+v notify %+v", v, n)
	}
	wantDegraded(t, &vc, "views[0].at:x", "views[1].sources:x", "notify[0].at:x", "notify[1].sources:x")
	if d := vc.Degraded()[0].String(); !strings.Contains(d, "board at x/t is NOT updated") {
		t.Fatalf("view effect: %s", d)
	}
}

// Download links that need no login are off unless the operator asks.
func TestFilesPublicDownloadLinksDefaultOff(t *testing.T) {
	for _, tc := range []struct {
		files *Files
		want  bool
	}{{nil, false}, {&Files{}, false}, {&Files{PublicDownloadLinks: true}, true}} {
		if got := (&Config{Files: tc.files}).FilesPublicDownloadLinks(); got != tc.want {
			t.Errorf("%+v: %v", tc.files, got)
		}
	}
}
