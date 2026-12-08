package sealing

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
)

const (
	owner  = int64(1)
	target = int64(99)
)

func react(id, user int64, emoji string) zulipproto.Event {
	return zulipproto.Event{Type: zulipproto.EventReaction, Op: zulipproto.ReactionAdd, MessageID: id, UserID: user, EmojiName: emoji}
}

func declassSetup(t *testing.T, path string) (*Client, *fake, *Channel, *logs) {
	return setup(t, func(ch *Channel) {
		ch.Declassify = &Declassify{StreamID: target, Topic: "out", Emoji: "outbox_tray", Owners: []int64{owner}, DonePath: path}
	})
}

func TestDeclassify(t *testing.T) {
	path := filepath.Join(t.TempDir(), "done")
	c, f, ch, l := declassSetup(t, path)
	id := humanSays(t, f, ch.Ring, "design", "the plan", "")
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: plain, Content: "p", Type: zulipproto.MessageTypeStream}
	plainID := f.next

	for _, ev := range []zulipproto.Event{
		{Type: zulipproto.EventMessage},
		{Type: zulipproto.EventReaction, Op: zulipproto.ReactionRemove, MessageID: id, UserID: owner, EmojiName: "outbox_tray"},
		react(id, human, "outbox_tray"), // not an owner
		react(id, owner, "thumbs_up"),   // wrong emoji
		react(999, owner, "outbox_tray"),
		react(plainID, owner, "outbox_tray"),
	} {
		if c.Declassify(ctx, ev) {
			t.Fatalf("declassified on %+v", ev)
		}
	}
	if len(f.sent) != 0 {
		t.Fatal("posted")
	}
	if !c.Declassify(ctx, react(id, owner, "outbox_tray")) {
		t.Fatal("not declassified")
	}
	if len(f.sent) != 1 || f.sent[0].StreamID != target || f.sent[0].Topic != "out" || f.sent[0].Content != "**Ann:** the plan" {
		t.Fatalf("%+v", f.sent)
	}
	if !strings.Contains(strings.Join(l.lines, "\n"), "DECLASSIFIED") {
		t.Fatal("not logged")
	}
	if c.Declassify(ctx, react(id, owner, "outbox_tray")) || len(f.sent) != 1 {
		t.Fatal("second copy")
	}
	b, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(b), "zs1.") {
		t.Fatalf("done set not sealed: %q", b)
	}
	// A restart reads the done set back.
	c2, f2, _, _ := setup(t, func(x *Channel) {
		x.Ring = ch.Ring
		x.Declassify = &Declassify{StreamID: target, Topic: "out", Emoji: "outbox_tray", Owners: []int64{owner}, DonePath: path}
	})
	f2.msgs, f2.next = f.msgs, f.next
	if c2.Declassify(ctx, react(id, owner, "outbox_tray")) {
		t.Fatal("copy after restart")
	}
}

func TestDeclassifyFailures(t *testing.T) {
	dir := t.TempDir()
	// Unreadable done set (a directory) and a corrupt one refuse.
	for _, body := range []string{"", "zs1.garbage", "notsealed"} {
		path := filepath.Join(dir, "done")
		os.RemoveAll(path)
		if body == "" {
			os.Mkdir(path, 0o700)
		} else {
			os.WriteFile(path, []byte(body), 0o600)
		}
		c, f, ch, _ := declassSetup(t, path)
		id := humanSays(t, f, ch.Ring, "d", "x", "")
		if c.Declassify(ctx, react(id, owner, "outbox_tray")) {
			t.Fatalf("declassified with done set %q", body)
		}
	}
	// A sealed done set that is not JSON refuses.
	path := filepath.Join(dir, "json")
	c, f, ch, _ := declassSetup(t, path)
	os.WriteFile(path, []byte(ch.Ring.SealState(doneLabel, []byte("{"))), 0o600)
	id := humanSays(t, f, ch.Ring, "d", "x", "")
	if c.Declassify(ctx, react(id, owner, "outbox_tray")) {
		t.Fatal("bad json")
	}

	// The post fails: no copy recorded.
	c, f, ch, _ = declassSetup(t, "")
	id = humanSays(t, f, ch.Ring, "d", "x", "")
	f.sendErr = errBoom
	if c.Declassify(ctx, react(id, owner, "outbox_tray")) {
		t.Fatal("post error")
	}
	f.sendErr = nil
	m := f.msgs[id]
	m.SenderName = ""
	f.msgs[id] = m
	if !c.Declassify(ctx, react(id, owner, "outbox_tray")) || f.sent[0].Content != "x" {
		t.Fatal("retry after post error")
	}

	// The done set cannot be saved: the copy is still made, and logged.
	path = filepath.Join(dir, "nodir", "done")
	c, f, ch, l := declassSetup(t, path)
	id = humanSays(t, f, ch.Ring, "d", "x", "")
	if !c.Declassify(ctx, react(id, owner, "outbox_tray")) {
		t.Fatal("save error")
	}
	if !strings.Contains(strings.Join(l.lines, "\n"), "save") {
		t.Fatal("save error not logged")
	}
}
