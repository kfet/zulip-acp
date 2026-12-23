package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	kit "github.com/kfet/acp-kit/sysprompt"
	"github.com/kfet/acp-kit/update"
	"github.com/kfet/zulip-acp/internal/catchup"
	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/handler"
	"github.com/kfet/zulip-acp/internal/skills"
	"github.com/kfet/zulip-acp/internal/sysprompt"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func swap[T any](p *T, v T) func() {
	old := *p
	*p = v
	return func() { *p = old }
}

func TestBuildSkillsCatalog(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", t.TempDir()) // contain the legacy-location sweep
	builtin, err := skills.LoadBuiltin(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// No host skills dir -> builtin bundle only.
	cat := buildSkillsCatalog(builtin, filepath.Join(dir, "skills"))
	if !strings.Contains(cat, "<available_skills>") {
		t.Fatalf("missing block: %s", cat)
	}
	if !strings.Contains(cat, "<name>board</name>") {
		t.Fatalf("builtin board skill missing: %s", cat)
	}
	if !strings.Contains(cat, "notes") {
		t.Fatalf("builtin notes skill missing: %s", cat)
	}
	// The moved update skill only ships if its frontmatter kept
	// `builtin: true`.
	if !strings.Contains(cat, "update") {
		t.Fatalf("builtin update skill missing: %s", cat)
	}
	if !strings.Contains(cat, "promise") {
		t.Fatalf("builtin promise skill missing: %s", cat)
	}

	// A host skill is merged in.
	writeSkill(t, dir, "extra", "host one")
	cat = buildSkillsCatalog(builtin, filepath.Join(dir, "skills"))
	if !strings.Contains(cat, "host one") {
		t.Fatalf("host skill missing: %s", cat)
	}
}

// A host skill named after a builtin replaces it: that is the documented
// way to disable a builtin.
func TestBuildSkillsCatalog_HostOverridesBuiltin(t *testing.T) {
	dir := t.TempDir()
	builtin := []skills.Skill{{Name: "notes", Description: "builtin one", Path: "/b/SKILL.md"}}
	writeSkill(t, dir, "notes", "host wins")

	cat := buildSkillsCatalog(builtin, filepath.Join(dir, "skills"))
	if strings.Contains(cat, "builtin one") {
		t.Fatalf("builtin not overridden: %s", cat)
	}
	if !strings.Contains(cat, "host wins") {
		t.Fatalf("host override missing: %s", cat)
	}
}

func TestBuildSkillsCatalog_HostLoaderError(t *testing.T) {
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) {
		return nil, errors.New("host-fail")
	})()
	// Host dir unreadable and no builtins -> empty catalog, no panic.
	if got := buildSkillsCatalog(nil, t.TempDir()); got != "" {
		t.Fatalf("expected empty catalog, got %q", got)
	}
}

func TestSystemPromptProvider_BuiltinLoaderError(t *testing.T) {
	defer swap(&loadBuiltinSkills, func(string) ([]skills.Skill, error) {
		return nil, errors.New("builtin-fail")
	})()
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) { return nil, nil })()

	// Builtin extraction failing must not cost us the operator prompt.
	got := systemPromptProvider("", &config.Config{SystemPrompt: "operator-extra", StateDir: t.TempDir()})()
	if !strings.Contains(got, "operator-extra") {
		t.Fatalf("operator prompt dropped on builtin failure: %s", got)
	}
	if strings.Contains(got, "<available_skills>") {
		t.Fatalf("catalog emitted despite failed load: %s", got)
	}
}

// The embedded bundle cannot change at runtime, and LoadBuiltin writes
// under the state dir non-atomically, so it must run once per process —
// not once per session.
func TestSystemPromptProvider_LoadsBuiltinsOnce(t *testing.T) {
	calls := 0
	defer swap(&loadBuiltinSkills, func(string) ([]skills.Skill, error) {
		calls++
		return []skills.Skill{{Name: "b", Description: "builtin", Path: "/b"}}, nil
	})()

	provider := systemPromptProvider(filepath.Join(t.TempDir(), "config.json"), &config.Config{StateDir: t.TempDir()})
	provider()
	provider()
	if calls != 1 {
		t.Fatalf("LoadBuiltin called %d times, want 1", calls)
	}
}

// A skill dropped in after startup must appear without a relay restart:
// that is the whole reason the prompt is a provider and not a string.
func TestSystemPromptProviderSeesHostSkillsAddedAfterStartup(t *testing.T) {
	dir := t.TempDir()
	provider := systemPromptProvider(filepath.Join(dir, "config.json"),
		&config.Config{SystemPrompt: "operator-extra", StateDir: t.TempDir()})

	if got := provider(); strings.Contains(got, "host later") {
		t.Fatalf("host skill appeared before it existed: %s", got)
	}

	writeSkill(t, dir, "later", "host later")
	got := provider()
	if !strings.Contains(got, "host later") {
		t.Fatalf("host skill added after startup not picked up: %s", got)
	}
	if !strings.Contains(got, "operator-extra") {
		t.Fatalf("operator system_prompt dropped: %s", got)
	}
}

// disable_system_prompt must suppress everything and never read the
// skill dirs at all.
func TestSystemPromptProvider_Disabled(t *testing.T) {
	defer swap(&loadBuiltinSkills, func(string) ([]skills.Skill, error) {
		t.Fatal("LoadBuiltin called while disabled")
		return nil, nil
	})()
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) {
		t.Fatal("LoadDir called while disabled")
		return nil, nil
	})()

	provider := systemPromptProvider("", &config.Config{
		SystemPrompt:        "operator-extra",
		DisableSystemPrompt: true,
	})
	if got := provider(); got != "" {
		t.Fatalf("disable_system_prompt should suppress everything, got %q", got)
	}
}

func writeSkill(t *testing.T, cfgDir, name, desc string) {
	t.Helper()
	d := filepath.Join(cfgDir, "skills", name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("---\nname: " + name + "\ndescription: " + desc + "\n---\n")
	if err := os.WriteFile(filepath.Join(d, "SKILL.md"), body, 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeMoveProbe answers the realm questions resolveArchive asks.
type fakeMoveProbe struct {
	allowed bool
	limit   time.Duration
	err     error
	asked   int64
}

func (p *fakeMoveProbe) ChannelMovePolicy(_ context.Context, user zulipproto.User) (zulipproto.MovePolicy, error) {
	p.asked = user.UserID
	return zulipproto.MovePolicy{Allowed: p.allowed, Limit: p.limit}, p.err
}

// fakeServed is the served-channel allowlist.
type fakeServed map[int64]string

func (s fakeServed) Name(id int64) (string, bool) { n, ok := s[id]; return n, ok }

// TestResolveArchive: the control is enabled ONLY when the destination
// exists, is outside the served set, and realm policy lets the bot move
// messages between channels. Every other answer is off — a destructive
// gesture must not be offered where it cannot work.
func TestResolveArchive(t *testing.T) {
	streams := []zulipproto.Stream{
		{StreamID: 4, Name: "fleet"},
		{StreamID: 12, Name: "archive"},
	}
	served := fakeServed{4: "fleet"}
	off, servedName := "", "fleet"
	cases := []struct {
		name      string
		cfg       *config.Config
		probe     *fakeMoveProbe
		served    fakeServed
		wantID    int64
		wantLimit time.Duration
	}{
		{name: "on", cfg: &config.Config{}, probe: &fakeMoveProbe{allowed: true}, served: served, wantID: 12},
		{name: "on, but time-limited", cfg: &config.Config{}, probe: &fakeMoveProbe{allowed: true, limit: 7 * 24 * time.Hour}, served: served, wantID: 12, wantLimit: 7 * 24 * time.Hour},
		{name: "disabled in config", cfg: &config.Config{ArchiveChannel: &off}, probe: &fakeMoveProbe{allowed: true}, served: served},
		{name: "no such channel", cfg: &config.Config{}, probe: &fakeMoveProbe{allowed: true}, served: served},
		{name: "the destination is served", cfg: &config.Config{ArchiveChannel: &servedName}, probe: &fakeMoveProbe{allowed: true}, served: served},
		{name: "realm policy says no", cfg: &config.Config{}, probe: &fakeMoveProbe{}, served: served},
		{name: "strict mode, default archive", cfg: &config.Config{Seal: &config.SealPolicy{Required: true}}, probe: &fakeMoveProbe{allowed: true}, served: served},
		{name: "cannot tell", cfg: &config.Config{}, probe: &fakeMoveProbe{err: errors.New("too old")}, served: served},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			avail := streams
			if tc.name == "no such channel" {
				avail = streams[:1]
			}
			id, name, limit := resolveArchive(context.Background(), tc.cfg, tc.probe, avail, tc.served, zulipproto.User{UserID: 9})
			if limit != tc.wantLimit {
				t.Fatalf("limit = %s, want %s", limit, tc.wantLimit)
			}
			if id != tc.wantID {
				t.Fatalf("id = %d, want %d", id, tc.wantID)
			}
			if (name != "") != (tc.wantID != 0) {
				t.Fatalf("name = %q with id %d", name, id)
			}
			if tc.wantID != 0 && tc.probe.asked != 9 {
				t.Fatalf("the permission check asked about user %d", tc.probe.asked)
			}
		})
	}
}

// fakeTypingProbe answers the one realm question
// resolveTypingInterval asks.
type fakeTypingProbe struct {
	expiry time.Duration
	err    error
	asked  int
}

func (p *fakeTypingProbe) TypingStartedExpiry(context.Context) (time.Duration, error) {
	p.asked++
	return p.expiry, p.err
}

// TestResolveTypingInterval: the cadence follows the realm, and a probe that fails degrades to the stock cadence rather
// than losing liveness.
func TestResolveTypingInterval(t *testing.T) {
	cases := []struct {
		name  string
		probe *fakeTypingProbe
		want  time.Duration
		asked int
	}{
		{name: "quiet", probe: &fakeTypingProbe{expiry: 30 * time.Second}, want: 20 * time.Second, asked: 1},
		{name: "probe failed", probe: &fakeTypingProbe{err: errors.New("nope")}, want: 10 * time.Second, asked: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveTypingInterval(context.Background(), tc.probe)
			if got != tc.want {
				t.Fatalf("interval = %s, want %s", got, tc.want)
			}
			if tc.probe.asked != tc.asked {
				t.Fatalf("probed %d times, want %d", tc.probe.asked, tc.asked)
			}
		})
	}
}

// The watchdog note must reach the agent, rendered from the configured
// window — not from a copy of the default living in this repo.
func TestSystemPromptProvider_CarriesLivenessNote(t *testing.T) {
	defer swap(&loadBuiltinSkills, func(string) ([]skills.Skill, error) { return nil, nil })()
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) { return nil, nil })()

	t.Setenv("XDG_STATE_HOME", t.TempDir()) // no notes: no notes block
	got := systemPromptProvider("", &config.Config{
		StateDir:                 t.TempDir(),
		NoProgressTimeoutSeconds: 300,
	})()
	want := kit.LivenessNote(5 * time.Minute)
	if !strings.HasSuffix(got, "\n\n"+want) {
		t.Fatalf("liveness note missing or misjoined:\n%s", got)
	}
	if strings.Contains(sysprompt.Resolve("", false, "", "", false, "", "", false), "Turn watchdog") {
		t.Fatal("the Zulip block must not carry the watchdog text itself")
	}
}

func TestChildPID(t *testing.T) {
	root := t.TempDir()
	mk := func(p string) { os.MkdirAll(filepath.Join(root, p), 0o755) }
	mk("10/task/10")
	mk("10/task/11")
	os.WriteFile(filepath.Join(root, "10/task/10/children"), []byte("20 21"), 0o644)
	os.WriteFile(filepath.Join(root, "10/task/11/children"), []byte("22\n"), 0o644)
	for pid, exe := range map[string]string{"20": "/bin/other", "22": "/opt/fir (deleted)"} {
		mk(pid)
		os.Symlink(exe, filepath.Join(root, pid, "exe"))
	}
	if got := childPID(root, 10, "/opt/fir"); got != 22 {
		t.Fatal(got)
	}
	if childPID(root, 10, "/nope") != 0 || childPID(root, 10, "") != 0 {
		t.Fatal("want 0")
	}
}

func TestResolveBin(t *testing.T) {
	if resolveBin("definitely-not-a-binary-xyz") != "" {
		t.Fatal("want empty")
	}
	if p := resolveBin("sh"); !filepath.IsAbs(p) {
		t.Fatal(p)
	}
}

func TestConvergeWrap(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	found := func(string) string { return "/usr/bin/systemd-run" }
	missing := func(string) string { return "" }
	if w := convergeWrap(env(""), found); w != nil {
		t.Fatal("not under systemd:", w)
	}
	if w := convergeWrap(env("abc"), missing); w != nil {
		t.Fatal("no systemd-run:", w)
	}
	if w := convergeWrap(env("abc"), found); strings.Join(w, " ") != "/usr/bin/systemd-run --user --scope --quiet --collect" {
		t.Fatal(w)
	}
}

func TestNewUpdater(t *testing.T) {
	cfg := &config.Config{StateDir: t.TempDir()}
	if newUpdater(cfg, "1", "", nil, nil, nil, nil) != nil {
		t.Fatal("no owners must disable")
	}
	cfg.UpdateOwnerIDs = []int64{7}
	idle := func(context.Context) error { return errors.New("busy") }
	fir := filepath.Join(t.TempDir(), "fir")
	os.WriteFile(fir, []byte("#!/bin/sh\necho fir 1.0\n"), 0o755)
	u := newUpdater(cfg, "1", fir, func() string { return "" }, func() []string { return nil }, idle, nil)
	if u == nil || newUpdater(cfg, "1", "", nil, nil, nil, nil) == nil {
		t.Fatal("want updater")
	}
	// --force exercises CancelAll/WaitIdle; --check exercises AgentPID.
	cfg.UpdateOwnerIDs = []int64{7}
	if r := u.Handle(context.Background(), update.Request{Requester: "7", Text: "!update --check"}); !strings.Contains(r.Text, "zulip-acp") {
		t.Fatal(r.Text)
	}
	if r := u.Handle(context.Background(), update.Request{Requester: "7", Text: "!update fir --force"}); !strings.Contains(r.Text, "NOT reloading") {
		t.Fatal("empty")
	}
}

func TestAgentBinFor(t *testing.T) {
	if agentBinFor(nil) != "" || agentBinFor([]string{"ssh", "host", "fir"}) != "" {
		t.Fatal("non-fir must be empty")
	}
	agentBinFor([]string{"fir", "--mode", "acp"}) // resolves if installed; must not panic
}

func TestMarkOrNil(t *testing.T) {
	if markOrNil(nil) != nil {
		t.Fatal("nil store must give a nil Mark")
	}
	s, err := catchup.Open(filepath.Join(t.TempDir(), "m"))
	if err != nil {
		t.Fatal(err)
	}
	if markOrNil(s) == nil {
		t.Fatal("store lost")
	}
}

func TestFirCmdFor(t *testing.T) {
	if got := firCmdFor("", []string{"claude"}); got != nil {
		t.Fatalf("got %q", got)
	}
	got := firCmdFor("/bin/fir", []string{"fir", "--mode", "acp", "--agent-dir", "/a", "--agent-dir=/b", "--agent-dir"})
	want := []string{"/bin/fir", "--agent-dir", "/a", "--agent-dir=/b"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

type fakeDeleteBot struct {
	meErr error
}

func (b fakeDeleteBot) Me(context.Context) (zulipproto.User, error) {
	return zulipproto.User{UserID: 9, Email: "del-bot@example.com"}, b.meErr
}

func (fakeDeleteBot) DeleteTopic(context.Context, int64, string) error { return nil }

func TestResolveDeleter(t *testing.T) {
	ctx := context.Background()
	keyFile := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(keyFile, []byte("k\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	block := &config.Delete{BotEmail: "del-bot@example.com", KeyFile: keyFile}
	swap := func(b deleteBot, err error) {
		old := newDeleteBot
		t.Cleanup(func() { newDeleteBot = old })
		newDeleteBot = func(_, _, key string) (deleteBot, error) {
			if key != "k" {
				t.Fatalf("key = %q", key)
			}
			return b, err
		}
	}

	t.Run("no block, member", func(t *testing.T) {
		d, ready, err := resolveDeleter(ctx, &config.Config{}, zulipproto.User{Role: zulipproto.RoleMember})
		if d != nil || ready || err != nil {
			t.Fatalf("%v %v %v", d, ready, err)
		}
	})
	t.Run("no block, admin", func(t *testing.T) {
		_, ready, _ := resolveDeleter(ctx, &config.Config{}, zulipproto.User{Role: zulipproto.RoleAdministrator})
		if !ready {
			t.Fatal("an admin bot is not delete-ready")
		}
	})
	t.Run("block ok", func(t *testing.T) {
		swap(fakeDeleteBot{}, nil)
		d, ready, err := resolveDeleter(ctx, &config.Config{Delete: block}, zulipproto.User{})
		if d == nil || !ready || err != nil {
			t.Fatalf("%v %v %v", d, ready, err)
		}
	})
	t.Run("bad key file", func(t *testing.T) {
		bad := &config.Delete{BotEmail: "x@example.com", KeyFile: filepath.Join(t.TempDir(), "none")}
		if _, _, err := resolveDeleter(ctx, &config.Config{Delete: bad}, zulipproto.User{}); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("client error", func(t *testing.T) {
		swap(nil, errors.New("boom"))
		if _, _, err := resolveDeleter(ctx, &config.Config{Delete: block}, zulipproto.User{}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("auth error", func(t *testing.T) {
		swap(fakeDeleteBot{meErr: errors.New("401")}, nil)
		if _, _, err := resolveDeleter(ctx, &config.Config{Delete: block}, zulipproto.User{}); err == nil || !strings.Contains(err.Error(), "authenticate") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestNewDeleteBot(t *testing.T) {
	if _, err := newDeleteBot("https://zulip.example.com", "d@example.com", "k"); err != nil {
		t.Fatal(err)
	}
}

func TestCwdFor(t *testing.T) {
	if cwdFor(&config.Config{}) != nil {
		t.Fatal("cwd_mode local must keep the default layout")
	}
	f := cwdFor(&config.Config{CwdMode: config.CwdModeAgent})
	if got, err := f("/state", "c1-u8"); err != nil || got != handler.AgentCwd("c1-u8") {
		t.Fatalf("got %q, %v", got, err)
	}
}

// The widgets skill and the widgets note reach the agent only when the
// realm has widgets on, and the note links the realm root.
func TestSystemPromptProvider_WidgetsGate(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) { return nil, nil })()
	for _, on := range []bool{false, true} {
		got := systemPromptProvider("", &config.Config{
			StateDir: t.TempDir(),
			Site:     "https://chat.example.com",
			Widgets:  on,
		})()
		if s := strings.Contains(got, "<name>widgets</name>"); s != on {
			t.Errorf("widgets=%v: skill listed = %v", on, s)
		}
		if s := strings.Contains(got, "(https://chat.example.com/)"); s != on {
			t.Errorf("widgets=%v: note present = %v", on, s)
		}
		if !strings.Contains(got, "<name>notes</name>") {
			t.Errorf("widgets=%v: notes skill dropped", on)
		}
	}
}

// The widget link must point at the realm humans open, not the
// internal name the relay dials.
func TestSystemPromptProviderWidgetsUsesPublicURL(t *testing.T) {
	got := systemPromptProvider("", &config.Config{Site: "https://internal.example",
		PublicURL: "https://zulip.example.com/", Widgets: true, StateDir: t.TempDir()})()
	if !strings.Contains(got, "zulip.example.com") || strings.Contains(got, "internal.example") {
		t.Fatalf("widget link not public_url: %s", got)
	}
}

func TestStatusModeOf(t *testing.T) {
	for in, want := range map[config.TopicStatusMode]handler.StatusMode{
		config.TopicStatusOff:     handler.StatusOff,
		config.TopicStatusResolve: handler.StatusResolve,
		config.TopicStatusEmoji:   handler.StatusEmoji,
	} {
		if got := statusModeOf(in); got != want {
			t.Errorf("statusModeOf(%q) = %v, want %v", in, got, want)
		}
	}
}

// A note written while the relay runs must reach the NEXT session: the
// index is rebuilt on every call, never cached at startup.
func TestSystemPromptProvider_NotesIndexIsLive(t *testing.T) {
	defer swap(&loadBuiltinSkills, func(string) ([]skills.Skill, error) { return nil, nil })()
	defer swap(&loadDirSkills, func(string) ([]skills.Skill, error) { return nil, nil })()
	xdg := t.TempDir()
	t.Setenv("XDG_STATE_HOME", xdg)
	// Regression (v0.74/v0.75): a custom state_dir must not move
	// the store away from where the notes skill says it is.
	p := systemPromptProvider("", &config.Config{StateDir: t.TempDir()})
	if strings.Contains(p(), "Notes —") {
		t.Fatal("notes block with no notes")
	}
	notes := filepath.Join(xdg, "zulip-acp", "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "build.md"), []byte("# Where to build"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := p(); !strings.Contains(got, "- build.md — Where to build") || !strings.Contains(got, notes) {
		t.Fatalf("note not indexed from %s:\n%s", notes, got)
	}
}

func TestResolveRoutes(t *testing.T) {
	streams := []zulipproto.Stream{{StreamID: 4, Name: "a"}, {StreamID: 5, Name: "b"}, {StreamID: 6, Name: "c"}}
	cfg := &config.Config{Routes: []config.Route{
		{From: "a", To: "a", LinkBack: true}, // autotopic
		{From: "b", To: "a", LinkBack: true}, // cross
		{From: "c", To: "b"},                 // b is the from of a route: kept
	}}
	streams = append(streams, zulipproto.Stream{StreamID: 7, Name: "d"}, zulipproto.Stream{StreamID: 8, Name: "e"})
	cfg.Routes = append(cfg.Routes, config.Route{From: "e", To: "d"}) // d is not served: dropped
	run := func(cfg *config.Config, probe *fakeMoveProbe) (map[int64]handler.Route, map[int64]string, map[int64]string) {
		explicit, auto := map[int64]string{4: "a"}, map[int64]string{}
		r := resolveRoutes(context.Background(), cfg, probe, streams, explicit, auto, zulipproto.User{UserID: 9})
		return r, explicit, auto
	}
	r, explicit, auto := run(cfg, &fakeMoveProbe{allowed: true})
	if len(r) != 2 || r[5] != (handler.Route{To: 4, LinkBack: true}) || r[6] != (handler.Route{To: 5}) {
		t.Fatalf("routes = %v", r)
	}
	if auto[4] != "a" || explicit[5] != "b" || explicit[4] != "a" || explicit[6] != "c" || len(explicit) != 3 {
		t.Fatalf("explicit %v auto %v", explicit, auto)
	}

	// Follow mode serves every channel, so the route to b stays.
	follow := &config.Config{Channels: []string{config.ChannelSentinel}, Routes: []config.Route{{From: "c", To: "d"}}}
	if r, _, _ := run(follow, &fakeMoveProbe{allowed: true}); len(r) != 1 {
		t.Fatalf("follow routes = %v", r)
	}

	// No permission, or no answer: the cross routes are off.
	for _, p := range []*fakeMoveProbe{{}, {err: errors.New("old")}} {
		if r, explicit, _ := run(cfg, p); r != nil || len(explicit) != 1 {
			t.Fatalf("routes = %v explicit %v", r, explicit)
		}
	}

	// Only autotopic routes: no probe.
	only := &config.Config{Routes: []config.Route{{From: "a", To: "a"}}}
	p := &fakeMoveProbe{}
	if r, _, _ := run(only, p); r != nil || p.asked != 0 {
		t.Fatalf("routes = %v asked %d", r, p.asked)
	}

	// A missing channel turns off that route only, and is recorded.
	gone := &config.Config{Routes: []config.Route{{From: "x", To: "a"}, {From: "b", To: "b"}}}
	if r, explicit, auto := run(gone, p); r != nil || auto[5] != "b" || len(explicit) != 2 || len(gone.Degraded()) != 1 {
		t.Fatalf("routes = %v explicit %v auto %v degraded %v", r, explicit, auto, gone.Degraded())
	}
}

func TestResolveViews(t *testing.T) {
	streams := []zulipproto.Stream{{StreamID: 4, Name: "a"}, {StreamID: 5, Name: "b"}}
	cfg := &config.Config{
		Views:  []config.View{{At: "a/board", Sources: []string{"b"}}, {At: "b/board", Sources: []string{"a"}}},
		Notify: []config.Notify{{At: "a/n", OnEnter: []string{"needs_you"}}},
	}
	v, n := resolveViews(cfg, streams, fakeServed{5: "b"})
	if len(v) != 2 || len(n) != 1 {
		t.Fatalf("views %v notify %v", v, n)
	}
	bad := &config.Config{Views: []config.View{{At: "x/board", Sources: []string{"b"}}, {At: "a/board"}}}
	if v, _ := resolveViews(bad, streams, fakeServed{}); len(v) != 1 || len(bad.Degraded()) != 1 {
		t.Fatalf("views %v degraded %v", v, bad.Degraded())
	}
}

func TestResolveLifecycle(t *testing.T) {
	streams := []zulipproto.Stream{{StreamID: 4, Name: "a"}}
	rule := config.Lifecycle{When: config.LifecycleWhen{States: []string{"done"}, Idle: "1h"}, Action: "archive"}
	cfg := &config.Config{Lifecycle: []config.Lifecycle{rule}}
	for _, tc := range []struct {
		archive int64
		limit   time.Duration
	}{{0, 0}, {9, time.Hour}, {9, 0}} {
		if r := resolveLifecycle(cfg, streams, tc.archive, tc.limit); len(r) != 1 {
			t.Fatalf("rules %v", r)
		}
	}
	if r := resolveLifecycle(&config.Config{}, streams, 9, 0); r != nil {
		t.Fatalf("no rules: %v", r)
	}
	rule.Sources = []string{"x"}
	bad := &config.Config{Lifecycle: []config.Lifecycle{rule}}
	if r := resolveLifecycle(bad, streams, 9, 0); r != nil || len(bad.Degraded()) != 1 {
		t.Fatalf("rules %v degraded %v", r, bad.Degraded())
	}
}

// TestSystemPromptProvider_File pins system_prompt_file: a readable
// file replaces the built-in block, and a bad one falls back to it.
func TestSystemPromptProvider_File(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "prompt.md")
	if err := os.WriteFile(p, []byte("OPERATOR BLOCK"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := systemPromptProvider("", &config.Config{SystemPromptFile: p, StateDir: t.TempDir()})()
	if !strings.HasPrefix(got, "OPERATOR BLOCK") || strings.Contains(got, "Zulip channel topic") {
		t.Fatalf("override not used:\n%s", got)
	}
	got = systemPromptProvider("", &config.Config{SystemPromptFile: filepath.Join(dir, "missing.md"), StateDir: t.TempDir()})()
	if !strings.Contains(got, "Zulip channel topic") {
		t.Fatalf("no fallback to the built-in block:\n%s", got)
	}
}

func TestPromptFile(t *testing.T) {
	for _, tc := range []struct{ cfg, p, want string }{
		{"/etc/z/config.json", "", ""},
		{"/etc/z/config.json", "/abs/p.md", "/abs/p.md"},
		{"/etc/z/config.json", "p.md", "/etc/z/p.md"},
		{"", "p.md", filepath.Join(config.DefaultConfigDir(), "p.md")},
	} {
		if got := promptFile(tc.cfg, tc.p); got != tc.want {
			t.Errorf("promptFile(%q, %q) = %q, want %q", tc.cfg, tc.p, got, tc.want)
		}
	}
}

func TestSelfUpdateArgsSwapOnlySelf(t *testing.T) {
	if got := strings.Join(selfUpdateArgs("/bin/z"), " "); got != "update -binary /bin/z" {
		t.Fatal(got)
	}
}

func TestSealedFilesNote(t *testing.T) {
	if sealedFilesNote(&config.Config{}) != "" {
		t.Fatal("note without strict mode")
	}
	if !strings.Contains(sealedFilesNote(&config.Config{Seal: &config.SealPolicy{Required: true}}), "./outbox/") {
		t.Fatal("no note in strict mode")
	}
}

func TestArchivePublic(t *testing.T) {
	streams := []zulipproto.Stream{{StreamID: 1, Name: "pub"}, {StreamID: 2, Name: "priv", InviteOnly: true}}
	if !archivePublic(streams, 1) || archivePublic(streams, 2) || archivePublic(streams, 3) {
		t.Fatal("archivePublic: want true for a public channel only")
	}
}

type fakeSubscriber struct {
	err  error
	name string
}

func (f *fakeSubscriber) Subscribe(_ context.Context, name string) error {
	f.name = name
	return f.err
}

func TestSubscribeArchive(t *testing.T) {
	streams := []zulipproto.Stream{{StreamID: 1, Name: "pub"}, {StreamID: 2, Name: "priv", InviteOnly: true}}
	ok := &fakeSubscriber{}
	if subscribeArchive(context.Background(), ok, streams, 1, "pub") || ok.name != "pub" {
		t.Fatalf("subscribed: want no all_public_streams, got name %q", ok.name)
	}
	bad := &fakeSubscriber{err: errors.New("denied")}
	if !subscribeArchive(context.Background(), bad, streams, 1, "pub") {
		t.Fatal("public fallback: want all_public_streams")
	}
	if subscribeArchive(context.Background(), bad, streams, 2, "priv") {
		t.Fatal("private fallback: want no all_public_streams")
	}
}
