package sealing

import (
	"errors"
	"testing"
	"time"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/envelope"
)

func TestNewNeedsDescriptor(t *testing.T) {
	if _, err := New(Config{Inner: newFake(), Channels: []Channel{{StreamID: 99, Ring: ring(t, 1)}}}); err == nil {
		t.Fatal("want error: no descriptor of the channel")
	}
}

// TestBundleBeforeFirstMessage: the relay posts its key bundle in the
// keys topic once, before its first message, and not again.
func TestBundleBeforeFirstMessage(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	f.sendErr = errBoom
	if _, err := c.SendMessage(ctx, sealed, "t", "x"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if len(f.sent) != 0 {
		t.Fatal("sent without a bundle")
	}
	f.sendErr = nil
	for range 2 {
		if _, err := c.SendMessage(ctx, sealed, "t", "x"); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.sent) != 3 || !envelope.IsBundle(f.sent[0].Content) || !ch.Ring.IsKeysToken(sealed, f.sent[0].Topic) {
		t.Fatalf("want bundle then two messages: %+v", f.sent)
	}
	if p, err := edgeOpen(t, f, ch.Ring, f.sent[2]); err != nil || p.Content != "x" {
		t.Fatal(err)
	}
}

// TestKeysTopicHiddenAndRead: a keys-topic message never reaches the
// handler; an unknown sender key makes the relay read the keys topic,
// page by page, and try once more.
func TestKeysTopicHiddenAndRead(t *testing.T) {
	defer func(p, n int) { keysPage, keysPages = p, n }(keysPage, keysPages)
	keysPage = 1
	c, f, ch, l := setup(t, nil)
	id := humanSays(t, f, ch.Ring, "d", "hi", "")
	keys := f.msgs[id-1]
	// A bad bundle after the good one: logged, skipped.
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: sealed, Topic: keys.Topic, Content: "zkb2.1.AAAA", Type: zulipproto.MessageTypeStream}

	m, err := c.GetMessage(ctx, id)
	if err != nil || m.Content != "hi" {
		t.Fatalf("%v %+v", err, m)
	}
	if len(l.lines) == 0 {
		t.Fatal("bad bundle not logged")
	}
	if _, ok := c.OpenEvent(ctx, zulipproto.Event{Type: zulipproto.EventMessage, Message: &keys}); ok {
		t.Fatal("keys topic reached the handler")
	}
	if got, err := c.Messages(ctx, zulipproto.TopicNarrow(sealed, "d"), 10, 0); err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
}

// TestKeysTopicLimits: the read stops after keysPages pages, and a
// failed read leaves the message closed.
func TestKeysTopicLimits(t *testing.T) {
	defer func(p, n int) { keysPage, keysPages = p, n }(keysPage, keysPages)
	keysPage, keysPages = 1, 1
	c, f, ch, _ := setup(t, nil)
	id := humanSays(t, f, ch.Ring, "d", "hi", "")
	keys := f.msgs[id-1]
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: sealed, Topic: keys.Topic, Content: "zkb2.1.AAAA", Type: zulipproto.MessageTypeStream}
	if _, err := c.GetMessage(ctx, id); !errors.Is(err, ErrUnsealed) {
		t.Fatalf("read past the page limit: %v", err)
	}
	f.failTopic = keys.Topic
	keysPages = 10
	if _, err := c.GetMessage(ctx, id); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
}

// TestKeysTopicReadAgain: a later read asks only for newer bundles, page
// by page, and a failed one leaves the message closed.
func TestKeysTopicReadAgain(t *testing.T) {
	defer func(p int) { keysPage = p }(keysPage)
	keysPage = 1
	c, f, ch, _ := setup(t, nil)
	// The relay reads the empty keys topic for a message whose bundle is
	// not there yet.
	first := humanSays(t, f, ch.Ring, "d", "hi", "")
	keys := f.msgs[first-1]
	delete(f.msgs, first-1)
	if _, err := c.GetMessage(ctx, first); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
	// The bundle arrives, after a bad one.
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: sealed, Topic: keys.Topic, Content: "zkb2.1.AAAA", Type: zulipproto.MessageTypeStream}
	keys.ID = f.next + 1
	f.next++
	f.msgs[f.next] = keys
	f.failTopic = keys.Topic
	if _, err := c.GetMessage(ctx, first); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
	f.failTopic = ""
	pastBackoff(t)
	if m, err := c.GetMessage(ctx, first); err != nil || m.Content != "hi" {
		t.Fatalf("%v %+v", err, m)
	}
}

// TestKeysTopicFailedReadRecordsNothing: a failed first read does not
// move the cursor, so the next read still finds an older bundle.
func TestKeysTopicFailedReadRecordsNothing(t *testing.T) {
	defer func(p int) { keysPage = p }(keysPage)
	keysPage = 1
	c, f, ch, _ := setup(t, nil)
	id := humanSays(t, f, ch.Ring, "d", "hi", "")
	keys := f.msgs[id-1]
	f.failTopic = keys.Topic
	if _, err := c.GetMessage(ctx, id); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
	f.failTopic = ""
	// In the back-off: no read, so the message stays closed.
	if _, err := c.GetMessage(ctx, id); !errors.Is(err, ErrUnsealed) {
		t.Fatal("read in the back-off", err)
	}
	pastBackoff(t)
	if m, err := c.GetMessage(ctx, id); err != nil || m.Content != "hi" {
		t.Fatalf("%v %+v", err, m)
	}
}

// pastBackoff moves the clock of the keys back-off past its end.
func pastBackoff(t *testing.T) {
	t.Helper()
	old := now
	now = func() time.Time { return old().Add(keysBackoff + time.Second) }
	t.Cleanup(func() { now = old })
}
