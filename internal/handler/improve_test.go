package handler

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kfet/zulip-acp/internal/autotopic"
	"github.com/kfet/zulip-acp/internal/channels"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/prompts"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func TestIsImproveCommand(t *testing.T) {
	for in, want := range map[string]struct {
		arg string
		ok  bool
	}{
		"!improve":                 {"", true},
		"!Improve  less picky":     {" less picky", true},
		"!improvement":             {"", false},
		"improve this":             {"", false},
		"!branch improve the docs": {"", false},
	} {
		arg, ok := isImproveCommand(in)
		if arg != want.arg || ok != want.ok {
			t.Errorf("isImproveCommand(%q) = %q, %v", in, arg, ok)
		}
	}
}

// improve feeds one :bulb: and waits for the turn it started.
func (hh *harness) improve(t *testing.T, msgID int64) {
	t.Helper()
	hh.h.Handle(context.Background(), reactionEvent(humanID, msgID, improveEmoji, zulipproto.ReactionAdd))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("improve turn did not finish: %v", err)
	}
}

// TestImproveReaction: a :bulb: is a branch at the tapped message, with
// its own title and the improve note.
func TestImproveReaction(t *testing.T) {
	hh := branchReactHarness(t)
	id := hh.plant("planning", "I do not see a PDF", 99, "Grace Hopper")

	hh.improve(t, id)

	conv, ok := hh.j.Lookup(journal.Channel(4, "Improve: planning"))
	if !ok {
		t.Fatalf("no improve topic; journal = %+v", hh.j.Convs())
	}
	if conv.Parent == nil || conv.Parent.MessageID != id {
		t.Fatalf("origin = %+v, want message %d", conv.Parent, id)
	}
	prompt := hh.lastPrompt()
	if !strings.Contains(prompt, "I do not see a PDF\n\n"+prompts.Note("improve", nil)) {
		t.Fatalf("prompt = %q", prompt)
	}
	if strings.Contains(prompt, renameHint("Improve: planning")) {
		t.Fatalf("an improve topic already has a title: %q", prompt)
	}

	// A second tap links the topic; a fork of the same message is a
	// different topic.
	after := len(hh.j.Convs())
	hh.improve(t, id)
	if got := len(hh.j.Convs()); got != after {
		t.Fatalf("a second tap opened another conversation: %d → %d", after, got)
	}
	if !strings.Contains(hh.z.lastBody(), "already been branched → #**fleet>Improve: planning**") {
		t.Fatalf("second tap said %q", hh.z.lastBody())
	}
	hh.fork(t, humanID, id)
	if _, ok := hh.j.Lookup(journal.Channel(4, "I do not see a PDF")); !ok {
		t.Fatalf("the fork did not open; journal = %+v", hh.j.Convs())
	}
}

// TestImproveReactionNeedsNoText: the title and the note do not come
// from the message, so an attachment-only message is enough.
func TestImproveReactionNeedsNoText(t *testing.T) {
	hh := branchReactHarness(t)
	hh.improve(t, hh.plant("planning", " \n ", 99, "Grace Hopper"))
	if _, ok := hh.j.Lookup(journal.Channel(4, "Improve: planning")); !ok {
		t.Fatalf("journal = %+v", hh.j.Convs())
	}
}

func TestImproveCommand(t *testing.T) {
	for in, text := range map[string]string{
		"!improve":                     "",
		"!improve you ask me too much": "you ask me too much",
	} {
		t.Run(in, func(t *testing.T) {
			hh := branchHarness(t)
			hh.branch(t, "planning", in)
			conv, ok := hh.j.Lookup(journal.Channel(4, "Improve: planning"))
			if !ok || conv.Parent == nil {
				t.Fatalf("journal = %+v", hh.j.Convs())
			}
			p := hh.lastPrompt()
			if !strings.Contains(p, "**]\n"+text+"\n\n"+prompts.Note("improve", nil)) {
				t.Fatalf("prompt = %q", p)
			}
		})
	}
}

// TestImproveInsideAnImproveTopic: the new title must differ from the
// origin's, or the branch is refused as one into itself.
func TestImproveInsideAnImproveTopic(t *testing.T) {
	hh := branchHarness(t)
	hh.branch(t, "Improve: planning", "!improve")
	if _, ok := hh.j.Lookup(journal.Channel(4, "Improve: Improve: planning")); !ok {
		t.Fatalf("journal = %+v", hh.j.Convs())
	}
}

func TestImproveCommandRefusals(t *testing.T) {
	hh := cmdHarness(t, newAgent("done"), func(c *Config) {
		c.DMs = true
		c.Channels = channels.New(channels.Config{Explicit: map[int64]string{4: "fleet"}})
	})
	hh.deliverDM(t, humanID, "!improve", humanID, botID)
	if !strings.Contains(hh.z.lastBody(), "Send it in a channel topic") {
		t.Fatalf("reply = %q", hh.z.lastBody())
	}
	// The channel left the served set after the message arrived.
	hh.h.improveCommand(context.Background(), &zulipproto.Message{ID: 1}, journal.Channel(77, "gone"), "")
	if !strings.Contains(hh.z.lastBody(), "no longer serve this channel") {
		t.Fatalf("reply = %q", hh.z.lastBody())
	}
	if len(hh.a.prompted()) != 0 {
		t.Fatal("a refused improve burned a turn")
	}
}

func TestImproveTitle(t *testing.T) {
	title := func(topic string) string {
		return improved(branchPlan{Origin: journal.Channel(4, topic)}).Title
	}
	if got := title("✔ planning"); got != "Improve: planning" {
		t.Errorf("the status prefix is left: %q", got)
	}
	if got := title(strings.Repeat("é", 60)); utf8.RuneCountInString(got) != autotopic.MaxLen {
		t.Errorf("title of %d runes: %q", utf8.RuneCountInString(got), got)
	}
}
