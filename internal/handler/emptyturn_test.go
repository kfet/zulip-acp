package handler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func runEmptyTurn(t *testing.T, agent *fakeAgent) (*harness, []string) {
	t.Helper()
	hh := newHarness(t, agent, nil)
	hh.h.Handle(context.Background(), zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
		SenderID: humanID, SenderName: "Kfet", Content: mention("look it up"),
		StreamID: 4, Topic: "empty", Type: "stream",
	}})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	return hh, append([]string(nil), agent.prompts...)
}

// A turn that ends with no text is prompted once more, and the second
// answer is what the topic gets.
func TestEmptyTurnPromptsOnceMore(t *testing.T) {
	agent := newAgent()
	agent.during = func() {
		agent.mu.Lock()
		agent.chunks = []string{"the real answer"}
		agent.mu.Unlock()
	}
	hh, prompts := runEmptyTurn(t, agent)
	if len(prompts) != 2 || prompts[1] != emptyTurnNote(false) {
		t.Fatalf("prompts = %q", prompts)
	}
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "the real answer") || strings.Contains(all, "no output") {
		t.Fatalf("stored = %q", all)
	}
}

// Only once: a second empty turn posts "(no output)" as before.
func TestEmptyTurnPromptsOnlyOnce(t *testing.T) {
	hh, prompts := runEmptyTurn(t, newAgent())
	if len(prompts) != 2 {
		t.Fatalf("prompts = %q", prompts)
	}
	if all := strings.Join(hh.z.stored(), "\n"); !strings.Contains(all, "no output") {
		t.Fatalf("stored = %q", all)
	}
}

// A turn with text is never prompted again.
func TestNonEmptyTurnNotPromptedAgain(t *testing.T) {
	_, prompts := runEmptyTurn(t, newAgent("answer"))
	if len(prompts) != 1 {
		t.Fatalf("prompts = %q", prompts)
	}
}

func TestEmptyTurnExemptions(t *testing.T) {
	h := &Handler{}
	sink := newStreamingSink(nil, false)
	dir := t.TempDir()
	if !h.emptyTurn("tok", acp.StopReasonEndTurn, sink, dir) {
		t.Fatal("plain empty turn not detected")
	}
	if h.emptyTurn("tok", acp.StopReasonCancelled, sink, dir) {
		t.Fatal("cancelled turn treated as empty")
	}
	h.outOfBand.Store("tok", true)
	if h.emptyTurn("tok", acp.StopReasonEndTurn, sink, dir) {
		t.Fatal("turn that posted treated as empty")
	}
	if err := os.MkdirAll(filepath.Join(dir, OutboxDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, OutboxDir, ".hidden"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !h.emptyTurn("other", acp.StopReasonEndTurn, sink, dir) {
		t.Fatal("a dotfile in the outbox counted as an answer")
	}
	if err := os.WriteFile(filepath.Join(dir, OutboxDir, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if h.emptyTurn("other", acp.StopReasonEndTurn, sink, dir) {
		t.Fatal("turn with an outbox file treated as empty")
	}
}

// TestProgressNoteOnlyTurnPromptsOnceMore is the regression: a turn
// that wrote a progress note, then called tools and stopped, posted
// only the note. The relay saw text and did not prompt again.
func TestProgressNoteOnlyTurnPromptsOnceMore(t *testing.T) {
	agent := newAgent()
	agent.updates = []acp.SessionUpdate{
		acp.UpdateAgentMessageText("Checking the code."),
		acp.StartToolCall("t1", "topic_state"),
	}
	agent.during = func() {
		agent.mu.Lock()
		agent.updates = nil
		agent.chunks = []string{"the real answer"}
		agent.mu.Unlock()
	}
	hh, prompts := runEmptyTurn(t, agent)
	if len(prompts) != 2 || prompts[1] != emptyTurnNote(true) {
		t.Fatalf("prompts = %q", prompts)
	}
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "Checking the code.") || !strings.Contains(all, "the real answer") {
		t.Fatalf("stored = %q", all)
	}
}

// Text after the last tool call is an answer: no second prompt.
func TestAnswerAfterToolNotPromptedAgain(t *testing.T) {
	agent := newAgent("the answer")
	agent.updates = []acp.SessionUpdate{acp.StartToolCall("t1", "read")}
	if _, prompts := runEmptyTurn(t, agent); len(prompts) != 1 {
		t.Fatalf("prompts = %q", prompts)
	}
}

// A reaction turn may stay silent, sentinel or not.
func TestEmptyReactionTurnNotPromptedAgain(t *testing.T) {
	hh, own := reactHarness(t, func(c *Config) { c.SilentSentinel = "" })
	hh.a.mu.Lock()
	hh.a.chunks = nil
	n := len(hh.a.prompts)
	hh.a.mu.Unlock()
	hh.react(t, reactionEvent(humanID, own, "tada", zulipproto.ReactionAdd))
	hh.a.mu.Lock()
	defer hh.a.mu.Unlock()
	if got := len(hh.a.prompts) - n; got != 1 {
		t.Fatalf("%d prompts for one reaction turn: %q", got, hh.a.prompts[n:])
	}
}

// A scheduled turn may stay silent, sentinel or not.
func TestEmptyScheduledTurnNotPromptedAgain(t *testing.T) {
	lh := newLoopHarness(t, newAgent("hi"), func(c *Config) { c.SilentSentinel = "" })
	lh.engage(t, "sch")
	lh.a.mu.Lock()
	lh.a.chunks = nil
	n := len(lh.a.prompts)
	lh.a.mu.Unlock()
	lh.fire(t, "sch", "s1", "check the build")
	lh.a.mu.Lock()
	defer lh.a.mu.Unlock()
	if got := len(lh.a.prompts) - n; got != 1 {
		t.Fatalf("%d prompts for one scheduled turn: %q", got, lh.a.prompts[n:])
	}
}

// A late tool status update does not blank the answer before it; a new
// tool call does.
func TestEndedOnTool(t *testing.T) {
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: newZulip(), key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	sink := newStreamingSink(split, false)
	if !sink.endedOnTool() {
		t.Fatal("a turn with no text did not end on a tool")
	}
	sink.lastSeg.WriteString("answer")
	upd := acp.SessionNotification{Update: acp.UpdateToolCall("t1", acp.WithUpdateStatus(acp.ToolCallStatusCompleted))}
	_ = sink.OnUpdate(context.Background(), upd)
	if sink.endedOnTool() {
		t.Fatal("a status update blanked the answer")
	}
	_ = sink.OnUpdate(context.Background(), acp.SessionNotification{Update: acp.StartToolCall("t2", "topic_state")})
	if !sink.endedOnTool() {
		t.Fatal("a new tool call did not end the answer segment")
	}
}
