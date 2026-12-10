package handler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kfet/acp-kit/command"
	"github.com/kfet/acp-kit/mcphost"
	"github.com/kfet/zulip-acp/internal/channels"
	"github.com/kfet/zulip-acp/internal/fileshare"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/sealing"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func sealedFour(c *Config) { c.Sealed = func(id int64) bool { return id == 4 } }

func TestSealedBudget(t *testing.T) {
	lh := newLoopHarness(t, newAgent("ok"), sealedFour)
	h := lh.h
	sealedKey, plainKey := journal.Channel(4, "t"), journal.Channel(5, "t")
	h.cfg.Budget = 0
	if h.budget(sealedKey) != min(rollover.DefaultBudget, sealing.Budget) || h.budget(plainKey) != 0 {
		t.Fatal("default budget")
	}
	h.cfg.Budget = 500
	if h.budget(sealedKey) != 500 || h.budget(journal.DM([]int64{1, 2})) != 500 {
		t.Fatal("small budget")
	}
	h.cfg.Sealed = nil
	h.cfg.Budget = 9000
	if h.budget(sealedKey) != 9000 {
		t.Fatal("no sealing")
	}
}

func TestSealedRefusesUploads(t *testing.T) {
	lh := newLoopHarness(t, newAgent("ok"), sealedFour)
	tok := chanToken("t") // channel 4: sealed
	if _, err := lh.h.PostFileTo(tok, command.OutFile{Name: "a", Data: []byte("x")}); !errors.Is(err, errSealedUpload) {
		t.Fatal(err)
	}
	if err := lh.h.uploadAllowedToken("bad"); err == nil {
		t.Fatal("bad token")
	}
	spec := mcphost.UploadSpec{Name: "a", Size: 1}
	if _, err := NewZliteUploads(func() *Handler { return lh.h }, &fakeTargets{}, time.Second).UploadTargetFor(tok, spec); !errors.Is(err, errSealedUpload) {
		t.Fatal(err)
	}
	fs, err := fileshare.New(fileshare.Config{PublicURL: "https://relay.example", Store: func(context.Context, string, string, []byte) (string, error) { return "", nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewUploads(func() *Handler { return lh.h }, fs).UploadTargetFor(tok, spec); !errors.Is(err, errSealedUpload) {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	// An empty or missing outbox: no notice.
	if got := lh.h.uploadOutbox(context.Background(), journal.Channel(4, "t"), cwd); got != "" {
		t.Fatal(got)
	}
	os.MkdirAll(filepath.Join(cwd, OutboxDir, "sub"), 0o755)
	os.WriteFile(filepath.Join(cwd, OutboxDir, ".hidden"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(cwd, OutboxDir, "f"), []byte("x"), 0o644)
	// A file: a notice with the count only, and the file stays.
	if got := lh.h.uploadOutbox(context.Background(), journal.Channel(4, "t"), cwd); !strings.Contains(got, "1 file(s)") || strings.Contains(got, "f)") {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(cwd, OutboxDir, "f")); err != nil {
		t.Fatal("file moved", err)
	}
	if len(lh.z.uploads) != 0 {
		t.Fatal("uploaded")
	}
}

func TestSealedRescueDoesNotUpload(t *testing.T) {
	hh := newHarness(t, newAgent("x"), sealedFour)
	post := &convPoster{client: hh.z, key: journal.Channel(4, "t")}
	hh.h.rescue(context.Background(), post, "secret output", errors.New("cause"))
	hh.z.mu.Lock()
	n := len(hh.z.uploads)
	hh.z.mu.Unlock()
	if n != 0 || !hh.logged("sealed channel") {
		t.Fatalf("uploads=%d logs=%v", n, hh.logs)
	}
}

func twoChannels(c *Config) {
	sealedFour(c)
	c.Channels = channels.New(channels.Config{Explicit: map[int64]string{4: "work", 5: "home"}})
}

func TestSealedBranchStaysInChannel(t *testing.T) {
	hh := newHarness(t, newAgent("x"), twoChannels)
	if _, _, err := hh.h.branchDestination(journal.Channel(4, "t"), "home"); !errors.Is(err, errSealedBranch) {
		t.Fatal(err)
	}
	if id, _, err := hh.h.branchDestination(journal.Channel(4, "t"), "work"); err != nil || id != 4 {
		t.Fatal(err)
	}
	if id, _, err := hh.h.branchDestination(journal.Channel(5, "t"), "work"); err != nil || id != 4 {
		t.Fatal(err)
	}
}

func TestSealedInboxStaysInChannel(t *testing.T) {
	hh := newHarness(t, newAgent("x"), twoChannels)
	for _, k := range []journal.Key{journal.Channel(4, "secret plan"), journal.Channel(5, "open topic")} {
		if _, err := hh.j.Ensure(k); err != nil {
			t.Fatal(err)
		}
	}
	home := hh.h.renderInbox(0, journal.Channel(5, "x"))
	if strings.Contains(home, "secret plan") || !strings.Contains(home, "open topic") {
		t.Fatal(home)
	}
	if work := hh.h.renderInbox(0, journal.Channel(4, "x")); !strings.Contains(work, "secret plan") {
		t.Fatal(work)
	}
}

func TestSealedPanelHasNoWidgetOrPoll(t *testing.T) {
	hh := newHarness(t, newAgent("x"), sealedFour)
	post := &convPoster{client: hh.z, key: journal.Channel(4, "t")}
	if _, err := hh.h.postPanel(context.Background(), post, "panel", `{"w":1}`); err != nil {
		t.Fatal(err)
	}
	hh.z.mu.Lock()
	widgets := len(hh.z.widgets)
	hh.z.mu.Unlock()
	if widgets != 0 {
		t.Fatal("widget posted")
	}
	if id := hh.h.postModelPoll(context.Background(), post, post.key, true, "m", "", []zulipproto.ZFormChoice{{}}); id != 0 {
		t.Fatal("poll posted")
	}
}

func TestSealedTopicsShownOnlyInTheirChannel(t *testing.T) {
	hh := newHarness(t, newAgent("x"), twoChannels)
	sealedConv := journal.Conv{Key: journal.Channel(4, "secret")}
	plainConv := journal.Conv{Key: journal.Channel(5, "open")}
	if hh.h.shownIn(sealedConv, nil, 5) || !hh.h.shownIn(sealedConv, nil, 4) || !hh.h.shownIn(plainConv, nil, 4) {
		t.Fatal("shownIn")
	}
}

func TestSealedNoStatusMark(t *testing.T) {
	lh := newLoopHarness(t, newAgent("ok"), func(c *Config) { sealedFour(c); c.TopicStatus = StatusResolve })
	if lh.h.statusApplies(journal.Conv{Key: journal.Channel(4, "t")}) {
		t.Fatal("status mark in a sealed channel")
	}
	if !lh.h.statusApplies(journal.Conv{Key: journal.Channel(5, "t")}) {
		t.Fatal("no status mark in a plain channel")
	}
}

func TestSealedQuietByDefault(t *testing.T) {
	lh := newLoopHarness(t, newAgent("ok"), sealedFour)
	h := lh.h
	sealedKey, plainKey := journal.Channel(4, "t"), journal.Channel(5, "t")
	if h.batch(sealedKey) || h.batch(plainKey) {
		t.Fatal("QuietSealed off: streaming everywhere")
	}
	h.cfg.QuietSealed = true
	if !h.batch(sealedKey) || h.batch(plainKey) || h.batch(journal.DM([]int64{1, 2})) {
		t.Fatal("QuietSealed: quiet only in the sealed channel")
	}
	h.cfg.QuietSealed, h.cfg.BatchEdits = false, true
	if !h.batch(plainKey) || !h.batch(sealedKey) {
		t.Fatal("BatchEdits: quiet everywhere")
	}
}
