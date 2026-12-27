package handler

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/interject"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// ijAgent plays the agent a side question goes to: a fork that answers
// out, or fails with forkErr.
type ijAgent struct {
	mu      sync.Mutex
	out     string
	forkErr error
	sink    client.SessionUpdateSink
	asked   []string
	// during runs inside the fork's prompt; onFork inside ForkSession.
	during, onFork func()
	// steer advertises _fir/session/steer; ext logs its calls.
	steer bool
	ext   []map[string]any
}

func (a *ijAgent) Caps() client.Caps {
	if !a.steer {
		return client.Caps{}
	}
	return client.Caps{Extensions: map[string]json.RawMessage{interject.SteerCap: json.RawMessage(`{}`)}}
}

func (a *ijAgent) ExtMethod(_ context.Context, _ acp.SessionId, _ string, p map[string]any) (json.RawMessage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ext = append(a.ext, p)
	return json.RawMessage(`{}`), nil
}

func (a *ijAgent) ForkSession(_ context.Context, _ string, parent acp.SessionId, _ string, sink client.SessionUpdateSink) (acp.SessionId, error) {
	if a.onFork != nil {
		a.onFork()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.forkErr != nil {
		return "", a.forkErr
	}
	a.sink = sink
	return "side-of-" + parent, nil
}

func (a *ijAgent) Prompt(ctx context.Context, _ acp.SessionId, blocks []acp.ContentBlock) (acp.StopReason, error) {
	a.mu.Lock()
	a.asked = append(a.asked, blocks[0].Text.Text)
	sink, out, during := a.sink, a.out, a.during
	a.mu.Unlock()
	if during != nil {
		during()
	}
	_ = sink.OnUpdate(ctx, chunkNotification(out, nil))
	return acp.StopReasonEndTurn, nil
}

func (a *ijAgent) CloseSession(context.Context, acp.SessionId) error { return nil }

func busyMsg(text string) zulipproto.Event {
	return zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
		SenderID: humanID, SenderName: "Kfet", Content: text,
		StreamID: 4, Topic: "busy", Type: "stream",
	}}
}

// interjectHarness starts a main turn that blocks, and returns the
// harness with the main turn in flight.
func interjectHarness(t *testing.T, ij *ijAgent) (*harness, *fakeAgent) {
	t.Helper()
	agent := newAgent("main answer")
	agent.block = make(chan struct{})
	hh := newHarness(t, agent, func(c *Config) {
		c.Interject = interject.New(ij, interject.Config{Enabled: true})
	})
	hh.h.Handle(context.Background(), busyMsg(mention("do something slow")))
	<-agent.entered
	return hh, agent
}

func (hh *harness) cancelCount() int {
	hh.s.mu.Lock()
	defer hh.s.mu.Unlock()
	return len(hh.s.cancels)
}

func (a *fakeAgent) promptList() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.prompts...)
}

func TestInterjectAnswersWithoutStoppingTheTurn(t *testing.T) {
	ij := &ijAgent{out: "It is about half done.\n1 9"}
	hh, agent := interjectHarness(t, ij)
	// Wait for the side answer while main still runs.
	ij.during = nil
	hh.h.Handle(context.Background(), busyMsg("how far along?"))
	// ops tracks the side question; main still blocks, so wait on ops.
	hh.h.ops.Wait()
	if !strings.Contains(hh.z.lastBody(), "↪ *side reply · main turn still running*\n```quote\nIt is about half done.\n```\n*(side reply · no change to the main turn)*") {
		t.Fatalf("quick reply not posted: %q", hh.z.lastBody())
	}
	if n := hh.cancelCount(); n != 0 {
		t.Fatalf("main turn cancelled %d times, want 0", n)
	}
	close(agent.block)
	hh.idle(t)

	// The next main prompt carries the side Q&A first.
	hh.deliver(t, "busy", "next")
	p := agent.promptList()
	last := p[len(p)-1]
	if !strings.Contains(last, "[while you were working") || !strings.HasSuffix(last, "next") {
		t.Fatalf("next prompt = %q", last)
	}
}

func TestInterjectFallsBackWhenForkFails(t *testing.T) {
	ij := &ijAgent{forkErr: client.ErrForkUnsupported}
	hh, agent := interjectHarness(t, ij)
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), busyMsg("actually, do this instead"))
	hh.idle(t)
	if n := hh.cancelCount(); n != 1 {
		t.Fatalf("cancels = %d, want 1", n)
	}
	p := agent.promptList()
	if !strings.HasSuffix(p[len(p)-1], "actually, do this instead") {
		t.Fatalf("fallback prompt = %q", p[len(p)-1])
	}
}

func TestInterjectInformFallbackRepromptsMain(t *testing.T) {
	ij := &ijAgent{out: "Switching.\n2 9"}
	hh, agent := interjectHarness(t, ij)
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), busyMsg("do B instead"))
	hh.idle(t)
	if n := hh.cancelCount(); n != 1 {
		t.Fatalf("cancels = %d, want 1", n)
	}
	p := agent.promptList()
	if len(p) != 2 || !strings.HasSuffix(p[1], "do B instead") {
		t.Fatalf("prompts = %q", p)
	}
}

func TestInterjectAbortStopsMainOnly(t *testing.T) {
	ij := &ijAgent{out: "3 9"}
	hh, agent := interjectHarness(t, ij)
	hh.h.Handle(context.Background(), busyMsg("stop that"))
	hh.idle(t)
	if n := hh.cancelCount(); n != 1 {
		t.Fatalf("cancels = %d, want 1", n)
	}
	if p := agent.promptList(); len(p) != 1 {
		t.Fatalf("prompts = %q, want only the main one", p)
	}
	if strings.Contains(hh.z.lastBody(), "side reply") {
		t.Fatalf("empty answer posted: %q", hh.z.lastBody())
	}
}

func TestInterjectNativeInformSteersRunningTurn(t *testing.T) {
	ij := &ijAgent{steer: true, out: "Will do.\nNOTE: user wants tests\n2 9"}
	hh, agent := interjectHarness(t, ij)
	hh.h.Handle(context.Background(), busyMsg("also add tests"))
	hh.h.ops.Wait()
	if n := hh.cancelCount(); n != 0 || len(ij.ext) != 1 || ij.ext[0]["mode"] != "steer" {
		t.Fatalf("cancels %d, ext %v", n, ij.ext)
	}
	if !strings.Contains(hh.z.lastBody(), "*(side reply · main turn continues with this info)*") {
		t.Fatalf("tag: %q", hh.z.lastBody())
	}
	close(agent.block)
	hh.idle(t)
	hh.deliver(t, "busy", "go on")
	if p := agent.promptList(); len(p) != 2 || strings.Contains(p[1], "[while you were working") {
		t.Fatalf("prompts = %q", p)
	}
}

func TestInterjectNativeNoneRecordsOnly(t *testing.T) {
	ij := &ijAgent{steer: true, out: "Half done.\n1 9"}
	hh, agent := interjectHarness(t, ij)
	hh.h.Handle(context.Background(), busyMsg("how far?"))
	hh.h.ops.Wait()
	if len(ij.ext) != 1 || ij.ext[0]["mode"] != "record" || ij.ext[0]["answer"] != "Half done." {
		t.Fatalf("ext %v", ij.ext)
	}
	close(agent.block)
	hh.idle(t)
	hh.deliver(t, "busy", "next")
	if p := agent.promptList(); strings.Contains(p[1], "[while you were working") {
		t.Fatalf("digest leaked: %q", p[1])
	}
}

func TestInterjectSkipsIdleConversation(t *testing.T) {
	ij := &ijAgent{out: "x\n1 9"}
	agent := newAgent("ok")
	hh := newHarness(t, agent, func(c *Config) {
		c.Interject = interject.New(ij, interject.Config{Enabled: true})
	})
	hh.deliver(t, "busy", mention("one"))
	hh.deliver(t, "busy", "two")
	if len(ij.asked) != 0 || len(agent.promptList()) != 2 {
		t.Fatalf("asked %q, prompts %q", ij.asked, agent.promptList())
	}
}

// A topic renamed while the side question runs: the quick reply must
// land in the NEW topic, never make a stray topic under the old name.
func TestInterjectReplyFollowsRenamedTopic(t *testing.T) {
	ij := &ijAgent{out: "Half done.\n1 9"}
	hh, agent := interjectHarness(t, ij)
	ij.during = func() {
		if _, ok, err := hh.j.Rename(4, "busy", "busy renamed"); !ok || err != nil {
			t.Errorf("Rename: %v %v", ok, err)
		}
	}
	hh.h.Handle(context.Background(), busyMsg("how far along?"))
	hh.h.ops.Wait()
	id := hh.z.lastID()
	hh.z.mu.Lock()
	topic := hh.z.topics[id]
	hh.z.mu.Unlock()
	if !strings.Contains(hh.z.body(id), "Half done.") || topic != "busy renamed" {
		t.Fatalf("quick reply %q went to topic %q", hh.z.body(id), topic)
	}
	close(agent.block)
	hh.idle(t)
}

// A conversation retired while the side question runs gets no reply:
// posting it would start a stray topic.
func TestInterjectReplyDroppedForRetiredConv(t *testing.T) {
	ij := &ijAgent{out: "Half done.\n1 9"}
	hh, agent := interjectHarness(t, ij)
	ij.during = func() {
		if _, _, _, err := hh.j.Retire(journal.Key{StreamID: 4, Topic: "busy"}); err != nil {
			t.Errorf("Retire: %v", err)
		}
	}
	hh.h.Handle(context.Background(), busyMsg("how far along?"))
	hh.h.ops.Wait()
	for _, b := range hh.z.stored() {
		if strings.Contains(b, "Half done.") {
			t.Fatalf("reply posted for a retired conversation: %q", b)
		}
	}
	if !hh.logged("conversation gone or retired") {
		t.Fatalf("drop not logged: %v", hh.logs)
	}
	close(agent.block)
	hh.idle(t)
}

// The superseding turn after a rename runs in the NEW topic too.
func TestInterjectFallbackFollowsRenamedTopic(t *testing.T) {
	ij := &ijAgent{out: "Switching.\n2 9"}
	hh, agent := interjectHarness(t, ij)
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	ij.during = func() {
		if _, ok, err := hh.j.Rename(4, "busy", "busy renamed"); !ok || err != nil {
			t.Errorf("Rename: %v %v", ok, err)
		}
	}
	hh.h.Handle(context.Background(), busyMsg("do B instead"))
	hh.idle(t)
	id := hh.z.lastID()
	hh.z.mu.Lock()
	topic := hh.z.topics[id]
	hh.z.mu.Unlock()
	if !strings.Contains(hh.z.body(id), "main answer") || topic != "busy renamed" {
		t.Fatalf("superseding answer %q went to topic %q", hh.z.body(id), topic)
	}
}

// An abort still stops the turn when the conversation was retired
// mid-fork; only the post is dropped.
func TestInterjectAbortStopsRetiredConv(t *testing.T) {
	ij := &ijAgent{out: "Stopping.\n3 9"}
	hh, agent := interjectHarness(t, ij)
	ij.during = func() {
		if _, _, _, err := hh.j.Retire(journal.Key{StreamID: 4, Topic: "busy"}); err != nil {
			t.Errorf("Retire: %v", err)
		}
	}
	hh.h.Handle(context.Background(), busyMsg("stop"))
	hh.h.ops.Wait()
	if n := hh.cancelCount(); n != 1 {
		t.Fatalf("cancels = %d, want 1", n)
	}
	for _, b := range hh.z.stored() {
		if strings.Contains(b, "Stopping.") {
			t.Fatalf("reply posted for a retired conversation: %q", b)
		}
	}
	close(agent.block)
	hh.idle(t)
}

// A failed fork on a retired conversation starts no superseding turn.
func TestInterjectFallbackSkipsRetiredConv(t *testing.T) {
	ij := &ijAgent{forkErr: errors.New("no fork")}
	hh, agent := interjectHarness(t, ij)
	ij.onFork = func() {
		if _, _, _, err := hh.j.Retire(journal.Key{StreamID: 4, Topic: "busy"}); err != nil {
			t.Errorf("Retire: %v", err)
		}
	}
	hh.h.Handle(context.Background(), busyMsg("do B instead"))
	hh.h.ops.Wait()
	close(agent.block)
	hh.idle(t)
	if p := agent.promptList(); len(p) != 1 {
		t.Fatalf("prompts = %q, want only the first", p)
	}
}

func TestSideReplyNestsFence(t *testing.T) {
	got := sideReply(interject.Reply{Text: "see\n```go\nx\n```", Action: interject.Abort})
	want := "↪ *side reply · main turn still running*\n````quote\nsee\n```go\nx\n```\n````\n*(side reply · stopping the main turn)*"
	if got != want {
		t.Fatalf("%q", got)
	}
}

// A file posted during a running turn is saved at once, and the running
// turn learns the path even when the fork says "just answer".
func TestInterjectSavesFilesAndInformsMain(t *testing.T) {
	ij := &ijAgent{steer: true, out: "Got it.\n1 9"}
	hh, agent := interjectHarness(t, ij)
	hh.h.cfg.Site = testSite
	hh.h.cfg.InboundAttachments = true
	hh.z.addUpload("/user_uploads/2/ab/book.epub", "application/epub+zip", []byte("epub"))

	hh.h.Handle(context.Background(), busyMsg("[book.epub](/user_uploads/2/ab/book.epub)"))
	hh.h.ops.Wait()

	c, _ := hh.j.Lookup(journal.Channel(4, "busy"))
	local := filepath.Join(hh.h.convDir(c.ID), InboxDir, "book.epub")
	if b, err := os.ReadFile(local); err != nil || string(b) != "epub" {
		t.Fatalf("file on disk = %q, %v", b, err)
	}
	if len(ij.asked) != 1 || !strings.Contains(ij.asked[0], local) {
		t.Fatalf("asked = %q, want the local path", ij.asked)
	}
	if len(ij.ext) != 1 || ij.ext[0]["mode"] != "steer" {
		t.Fatalf("ext = %v, want one steer", ij.ext)
	}
	if p := ij.ext[0]["prompt"].([]acp.ContentBlock)[0].Text.Text; !strings.Contains(p, local) {
		t.Fatalf("steer = %q, want the local path", p)
	}
	if n := hh.cancelCount(); n != 0 {
		t.Fatalf("cancels = %d, want 0", n)
	}
	close(agent.block)
	hh.idle(t)
}
