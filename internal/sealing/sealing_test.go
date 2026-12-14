package sealing

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/device"
	"github.com/kfet/zulip-seal/envelope"
	"github.com/kfet/zulip-seal/topiccache"
)

const (
	self   = int64(10)
	human  = int64(20)
	sealed = int64(7)
	plain  = int64(8)
)

var errBoom = errors.New("boom")

// fake is a server: it stores what the wrapper sends, as the server
// would see it.
type fake struct {
	Inner   // nil: a call to a method not overridden here panics
	msgs    map[int64]zulipproto.Message
	next    int64
	err     error // returned by every call when set
	sendErr error // returned by sends only
	moveErr error // returned by MoveAndEdit only
	delErr  error // returned by DeleteMessage only
	deleted []int64
	// failTopic makes Messages fail for a narrow to this topic.
	failTopic string
	calls     []string
	typed     string
	topic     []string
	moved     []string
	sent      []zulipproto.Message
}

func newFake() *fake { return &fake{msgs: map[int64]zulipproto.Message{}, next: 100} }

func (f *fake) SendMessage(ctx context.Context, sid int64, topic, content string) (int64, error) {
	return f.SendMessageWidget(ctx, sid, topic, content, "")
}

func (f *fake) SendMessageWidget(_ context.Context, sid int64, topic, content, _ string) (int64, error) {
	f.calls = append(f.calls, "send")
	if f.err != nil {
		return 0, f.err
	}
	if f.sendErr != nil {
		return 0, f.sendErr
	}
	f.next++
	m := zulipproto.Message{ID: f.next, SenderID: self, StreamID: sid, Topic: topic, Content: content, Type: zulipproto.MessageTypeStream}
	f.msgs[f.next] = m
	f.sent = append(f.sent, m)
	return f.next, nil
}

func (f *fake) SendDirectMessageWidget(context.Context, []int64, string, string) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, SenderID: self, Type: zulipproto.MessageTypePrivate}
	return f.next, nil
}

func (f *fake) EditMessage(_ context.Context, id int64, content string) error {
	f.calls = append(f.calls, "edit")
	if f.err != nil {
		return f.err
	}
	m := f.msgs[id]
	m.Content = content
	f.msgs[id] = m
	return nil
}

func (f *fake) MoveAndEdit(_ context.Context, id int64, topic, content string) error {
	f.calls = append(f.calls, "moveedit")
	if f.err != nil {
		return f.err
	}
	if f.moveErr != nil {
		return f.moveErr
	}
	m := f.msgs[id]
	m.Topic, m.Content = topic, content
	f.msgs[id] = m
	return nil
}

func (f *fake) MoveMessage(context.Context, int64, string, string) error {
	f.calls = append(f.calls, "move")
	return f.err
}

func (f *fake) MoveMessageToChannel(context.Context, int64, int64, string, string) error {
	f.calls = append(f.calls, "movech")
	return f.err
}

func (f *fake) DeleteTopic(_ context.Context, _ int64, topic string) error {
	f.calls = append(f.calls, "deltopic")
	f.moved = append(f.moved, topic)
	return f.err
}

func (f *fake) GetMessage(_ context.Context, id int64) (zulipproto.Message, error) {
	if f.err != nil {
		return zulipproto.Message{}, f.err
	}
	m, ok := f.msgs[id]
	if !ok {
		return m, errors.New("missing")
	}
	return m, nil
}

func (f *fake) list() []zulipproto.Message {
	var out []zulipproto.Message
	for id := int64(0); id <= f.next; id++ {
		if m, ok := f.msgs[id]; ok {
			out = append(out, m)
		}
	}
	return out
}

func (f *fake) Messages(_ context.Context, narrow []zulipproto.NarrowTerm, limit int, beforeID int64) ([]zulipproto.Message, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.fails(narrow) {
		return nil, errBoom
	}
	var out []zulipproto.Message
	for _, m := range f.list() {
		if matches(m, narrow) && (beforeID == 0 || m.ID < beforeID) {
			out = append(out, m)
		}
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func matches(m zulipproto.Message, narrow []zulipproto.NarrowTerm) bool {
	for _, t := range narrow {
		if t.Operator == "topic" && t.Operand != m.Topic {
			return false
		}
		if t.Operator == "channel" && t.Operand != m.StreamID {
			return false
		}
	}
	return true
}

// fails reports whether a read of narrow must fail (failTopic).
func (f *fake) fails(narrow []zulipproto.NarrowTerm) bool {
	for _, t := range narrow {
		if t.Operator == "topic" && f.failTopic != "" && t.Operand == f.failTopic {
			return true
		}
	}
	return false
}

func (f *fake) MessagesAfter(_ context.Context, narrow []zulipproto.NarrowTerm, after int64, n int) ([]zulipproto.Message, bool, error) {
	if f.err != nil {
		return nil, false, f.err
	}
	if f.fails(narrow) {
		return nil, false, errBoom
	}
	var out []zulipproto.Message
	for _, m := range f.list() {
		if matches(m, narrow) && m.ID > after {
			out = append(out, m)
		}
	}
	if len(out) > n {
		return out[:n], false, nil
	}
	return out, true, nil
}

func (f *fake) OldestMessage(ctx context.Context, narrow []zulipproto.NarrowTerm) (zulipproto.Message, bool, error) {
	msgs, err := f.Messages(ctx, narrow, 0, 0)
	if err != nil || len(msgs) == 0 {
		return zulipproto.Message{}, false, err
	}
	return msgs[0], true, nil
}

func (f *fake) Topics(context.Context, int64) ([]string, error) { return f.topic, f.err }

func (f *fake) SetTyping(_ context.Context, _ string, _ int64, topic string, _ []int64) error {
	f.typed = topic
	return nil
}

// world is a set of parties that share stream descriptors: the relay
// and an edge. Different worlds do not share keys.
type world struct {
	relay, edge device.Device
	descs       map[[2]int64][]byte // (stream, epoch) -> descriptor
}

var (
	worlds  = map[byte]*world{}
	ringsOf = map[*envelope.Ring]byte{}
	edges   = map[*envelope.Ring]*envelope.Ring{}
)

func newDevice(t *testing.T) device.Device {
	t.Helper()
	var b bytes.Buffer
	if err := device.GenerateFile(&b, nil); err != nil {
		t.Fatal(err)
	}
	d, err := device.OpenFile(b.Bytes(), device.HeapAlloc)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func getWorld(t *testing.T, b byte) *world {
	t.Helper()
	w, ok := worlds[b]
	if !ok {
		w = &world{relay: newDevice(t), edge: newDevice(t), descs: map[[2]int64][]byte{}}
		worlds[b] = w
	}
	return w
}

func (w *world) desc(t *testing.T, stream int64, e uint32) []byte {
	t.Helper()
	k := [2]int64{stream, int64(e)}
	if d, ok := w.descs[k]; ok {
		return d
	}
	d, err := envelope.NewDescriptor(stream, e, []device.Public{w.relay.Public(), w.edge.Public()})
	if err != nil {
		t.Fatal(err)
	}
	w.descs[k] = d
	return d
}

func load(t *testing.T, w *world, dev device.Device, epochs ...uint32) *envelope.Ring {
	t.Helper()
	r := envelope.NewRing(dev, nil)
	for _, e := range epochs {
		for _, sid := range []int64{sealed, 1} {
			if err := r.AddDescriptor(w.desc(t, sid, e)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return r
}

// ring is a new relay ring of world b, epoch 1.
func ring(t *testing.T, b byte) *envelope.Ring { return ringEpochs(t, b, 1) }

func ringEpochs(t *testing.T, b byte, epochs ...uint32) *envelope.Ring {
	t.Helper()
	r := load(t, getWorld(t, b), getWorld(t, b).relay, epochs...)
	ringsOf[r] = b
	return r
}

// edge is the edge ring that goes with relay ring k.
func edge(t *testing.T, k *envelope.Ring) *envelope.Ring {
	t.Helper()
	e, ok := edges[k]
	if !ok {
		w := getWorld(t, ringsOf[k])
		e = load(t, w, w.edge, k.Epochs(sealed)...)
		edges[k] = e
	}
	return e
}

// edgeOpen opens a relay message as the edge does: it reads the keys
// topic on the fake server first.
func edgeOpen(t *testing.T, f *fake, k *envelope.Ring, m zulipproto.Message) (envelope.Payload, error) {
	t.Helper()
	e := edge(t, k)
	for _, b := range f.list() {
		if e.IsKeysToken(sealed, b.Topic) {
			if err := e.AddBundle(sealed, b.Content); err != nil {
				t.Fatal(err)
			}
		}
	}
	return e.Open(envelope.Context{StreamID: sealed, SenderID: m.SenderID}, m.Topic, m.Content)
}

// bodies is what the relay sent, without key bundles.
func bodies(f *fake) []zulipproto.Message {
	var out []zulipproto.Message
	for _, m := range f.sent {
		if !envelope.IsBundle(m.Content) {
			out = append(out, m)
		}
	}
	return out
}

type logs struct{ lines []string }

func (l *logs) logf(format string, args ...any) { l.lines = append(l.lines, format) }

func setup(t *testing.T, mod func(*Channel)) (*Client, *fake, *Channel, *logs) {
	t.Helper()
	f := newFake()
	ch := Channel{StreamID: sealed, Ring: ring(t, 1)}
	if mod != nil {
		mod(&ch)
	}
	l := &logs{}
	c, err := New(Config{Inner: f, Self: self, Channels: []Channel{ch}, Logf: l.logf})
	if err != nil {
		t.Fatal(err)
	}
	return c, f, c.chans[sealed], l
}

// humanSays puts a message on the fake server the way a zlite-edge
// seals a home user's send, after its key bundle.
func humanSays(t *testing.T, f *fake, k *envelope.Ring, topic, text, sender string) int64 {
	t.Helper()
	e := edge(t, k)
	if tok, b, ok, err := e.Pending(sealed); err != nil {
		t.Fatal(err)
	} else if ok {
		f.next++
		f.msgs[f.next] = zulipproto.Message{ID: f.next, SenderID: human, StreamID: sealed, Topic: tok, Content: b, Type: zulipproto.MessageTypeStream}
		e.Confirm(sealed)
	}
	tok, body, err := e.Seal(envelope.Context{StreamID: sealed, SenderID: human}, envelope.Payload{Topic: topic, Content: text, Sender: sender})
	if err != nil {
		t.Fatal(err)
	}
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, SenderID: human, SenderName: "Ann", StreamID: sealed, Topic: tok, Content: body, Type: zulipproto.MessageTypeStream}
	return f.next
}

var ctx = context.Background()

func TestNewErrors(t *testing.T) {
	k := ring(t, 1)
	cases := []Config{
		{},
		{Inner: newFake(), Channels: []Channel{{StreamID: 1}}},
		{Inner: newFake(), Channels: []Channel{{StreamID: 1, Ring: k}, {StreamID: 1, Ring: k}}},
		{Inner: newFake(), Channels: []Channel{{StreamID: 1, Ring: k, Declassify: &Declassify{}}}},
		{Inner: newFake(), Channels: []Channel{{StreamID: 1, Ring: k, Declassify: &Declassify{StreamID: 1, Topic: "x", Emoji: "e", Owners: []int64{1}}}}},
	}
	for i, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
	c, err := New(Config{Inner: newFake()})
	if err != nil || c.Sealed(1) {
		t.Fatal(err)
	}
	c.logf("no-op logger")
}

func TestBudgetFitsWorstCase(t *testing.T) {
	k := ring(t, 1)
	topic := strings.Repeat("<", zulipproto.MaxTopicLength)
	if _, _, err := k.Seal(envelope.Context{StreamID: 1}, envelope.Payload{Topic: topic, Content: strings.Repeat("<", Budget)}); err != nil {
		t.Fatalf("Budget %d does not fit: %v", Budget, err)
	}
	if Budget < 1000 {
		t.Fatalf("Budget %d is too small", Budget)
	}
}

func TestSendEditMoveRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "topics")
	c, f, ch, _ := setup(t, func(ch *Channel) { ch.CachePath = cache })

	id, err := c.SendMessage(ctx, sealed, "design", "hello")
	if err != nil {
		t.Fatal(err)
	}
	raw := f.msgs[id]
	if !envelope.IsToken(raw.Topic) || !strings.HasPrefix(raw.Content, "zb2.1.") || strings.Contains(raw.Content, "hello") {
		t.Fatalf("server sees plaintext: %+v", raw)
	}
	// The edge (another holder of the key) opens it with the bot as sender.
	p, err := edgeOpen(t, f, ch.Ring, raw)
	if err != nil || p.Topic != "design" || p.Content != "hello" || p.Sender != "" {
		t.Fatalf("edge view: %v %+v", err, p)
	}
	if err := c.EditMessage(ctx, id, "hello again"); err != nil {
		t.Fatal(err)
	}
	if err := c.MoveMessage(ctx, id, "renamed", "change_one"); err != nil {
		t.Fatal(err)
	}
	m, err := c.GetMessage(ctx, id)
	if err != nil || m.Topic != "renamed" || m.Content != "hello again" {
		t.Fatalf("%v %+v", err, m)
	}
	// The topic cache is saved sealed and reloads.
	b, _ := os.ReadFile(cache)
	if strings.Contains(string(b), "design") {
		t.Fatal("cache holds plaintext")
	}
	tc, err := topiccache.Load(cache, ch.Ring)
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := tc.Name(f.msgs[id].Topic); !ok || n != "renamed" {
		t.Fatal("cache lost a name")
	}
	// A cache path that cannot be written is logged, not fatal.
	ch.CachePath = filepath.Join(dir, "none", "x")
	if _, err := c.SendMessage(ctx, sealed, "other", "x"); err != nil {
		t.Fatal(err)
	}
}

func TestSendRefusedAndErrors(t *testing.T) {
	c, f, _, _ := setup(t, nil)
	if _, err := c.SendMessageWidget(ctx, sealed, "t", "x", `{"w":1}`); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	if _, err := c.SendMessage(ctx, sealed, strings.Repeat("<", envelope.MaxPlaintext), "x"); err == nil {
		t.Fatal("too big")
	}
	f.err = errBoom
	if _, err := c.SendMessage(ctx, sealed, "t", "x"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if _, err := c.SendMessage(ctx, plain, "t", "x"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if _, err := c.SendDirectMessage(ctx, []int64{1}, "x"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if len(bodies(f)) != 0 {
		t.Fatal("refused send reached the server")
	}
}

func TestPlainPassThrough(t *testing.T) {
	c, f, _, _ := setup(t, nil)
	id, err := c.SendMessageWidget(ctx, plain, "t", "x", "w")
	if err != nil || f.msgs[id].Content != "x" || f.msgs[id].Topic != "t" {
		t.Fatal(err)
	}
	if err := c.EditMessage(ctx, id, "y"); err != nil || f.msgs[id].Content != "y" {
		t.Fatal(err)
	}
	dm, err := c.SendDirectMessage(ctx, []int64{1}, "x")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.EditMessage(ctx, dm, "z"); err != nil {
		t.Fatal(err)
	}
	if err := c.MoveMessage(ctx, id, "u", "change_all"); err != nil {
		t.Fatal(err)
	}
	if err := c.MoveMessageToChannel(ctx, id, plain+1, "", "change_all"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteTopic(ctx, plain, "t"); err != nil || f.moved[0] != "t" {
		t.Fatal(err)
	}
	if err := c.SetTyping(ctx, "start", plain, "t", nil); err != nil || f.typed != "t" {
		t.Fatal(err)
	}
	f.topic = []string{"a"}
	if got, err := c.Topics(ctx, plain); err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	// An edit of a message the wrapper has not seen costs one GET.
	f.msgs[500] = zulipproto.Message{ID: 500, StreamID: plain, Type: zulipproto.MessageTypeStream}
	if err := c.EditMessage(ctx, 500, "q"); err != nil {
		t.Fatal(err)
	}
	if err := c.EditMessage(ctx, 501, "q"); err == nil {
		t.Fatal("missing message")
	}
}

func TestRefusedMoves(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	mine, _ := c.SendMessage(ctx, sealed, "t", "x")
	theirs := humanSays(t, f, ch.Ring, "t", "hi", "")
	for _, err := range []error{
		c.MoveMessage(ctx, mine, "u", "change_all"),
		c.MoveMessage(ctx, theirs, "u", "change_one"),
		c.EditMessage(ctx, theirs, "x"),
		c.MoveMessageToChannel(ctx, mine, plain, "", "change_all"),
		c.MoveMessageToChannel(ctx, 1, sealed, "", "change_one"),
	} {
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("err = %v", err)
		}
	}
	if err := c.MoveMessageToChannel(ctx, 999, plain, "", "change_one"); err == nil {
		t.Fatal("missing")
	}
	if err := c.MoveMessage(ctx, 999, "u", "change_one"); err == nil {
		t.Fatal("missing")
	}
	f.err = errBoom
	if err := c.EditMessage(ctx, mine, "y"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if err := c.MoveMessage(ctx, mine, "u", "change_one"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	f.err = nil
	big := strings.Repeat("x", envelope.MaxPlaintext)
	if err := c.EditMessage(ctx, mine, big); err == nil {
		t.Fatal("too big")
	}
	c.remember(mine, meta{sealed: true, streamID: sealed, topic: "t", content: big, sender: self})
	if err := c.MoveMessage(ctx, mine, "u", "change_one"); err == nil {
		t.Fatal("too big")
	}
	for _, call := range f.calls {
		if call == "move" || call == "movech" {
			t.Fatalf("a refused move reached the server: %v", f.calls)
		}
	}
}

func TestReadsOpenAndDrop(t *testing.T) {
	c, f, ch, l := setup(t, nil)
	good := humanSays(t, f, ch.Ring, "design", "hi", "Bob")
	humanSays(t, f, ring(t, 9), "design", "wrong key", "")
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: sealed, Topic: "plain", Content: "unsealed text", Type: zulipproto.MessageTypeStream}
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: plain, Topic: "p", Content: "plain", Type: zulipproto.MessageTypeStream}

	msgs, err := c.Messages(ctx, zulipproto.TopicNarrow(sealed, "design"), 10, 0)
	if err != nil || len(msgs) != 1 || msgs[0].ID != good || msgs[0].Content != "hi" || msgs[0].Topic != "design" || msgs[0].SenderName != "Bob" {
		t.Fatalf("%v %+v", err, msgs)
	}
	all, _, err := c.MessagesAfter(ctx, nil, 0, 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %+v", err, all)
	}
	if len(l.lines) == 0 {
		t.Fatal("drop not logged")
	}
	if m, ok, err := c.OldestMessage(ctx, zulipproto.TopicNarrow(sealed, "design")); err != nil || !ok || m.ID != good {
		t.Fatal(err)
	}
	if _, ok, err := c.OldestMessage(ctx, zulipproto.TopicNarrow(sealed, "none")); err != nil || ok {
		t.Fatal(err)
	}
	saved := f.msgs[good]
	delete(f.msgs, good)
	if _, _, err := c.OldestMessage(ctx, []zulipproto.NarrowTerm{{Operator: "channel", Operand: sealed}}); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
	f.msgs[good] = saved
	if _, err := c.GetMessage(ctx, good+1); !errors.Is(err, ErrUnsealed) {
		t.Fatal(err)
	}
	f.err = errBoom
	if _, err := c.Messages(ctx, nil, 1, 0); err == nil {
		t.Fatal("err")
	}
	if _, _, err := c.MessagesAfter(ctx, nil, 0, 1); err == nil {
		t.Fatal("err")
	}
	if _, err := c.GetMessage(ctx, good); err == nil {
		t.Fatal("err")
	}
}

func TestTopicsTypingDelete(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	ch.Ring = ringEpochs(t, 1, 1, 2)
	tok := c.token(ch, "known")
	f.topic = []string{tok, "t.unknownunknownunknown"}
	got, err := c.Topics(ctx, sealed)
	if err != nil || len(got) != 1 || got[0] != "known" {
		t.Fatalf("%v %v", err, got)
	}
	if err := c.SetTyping(ctx, "start", sealed, "known", nil); err != nil || f.typed != tok {
		t.Fatal(err)
	}
	if err := c.DeleteTopic(ctx, sealed, "known"); err != nil || len(f.moved) != 2 || f.moved[0] == "known" {
		t.Fatalf("%v %v", err, f.moved)
	}
	f.err = errBoom
	if err := c.DeleteTopic(ctx, sealed, "known"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	if _, err := c.Topics(ctx, sealed); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	// A narrow with a non-numeric channel operand is left alone.
	n := []zulipproto.NarrowTerm{{Operator: "channel", Operand: "name"}, {Operator: "topic", Operand: "x"}}
	if out := c.narrow(n); out[1].Operand != "x" {
		t.Fatal("rewrote")
	}
	n = []zulipproto.NarrowTerm{{Operator: "stream", Operand: sealed}, {Operator: "topic", Operand: "x"}, {Operator: "sender", Operand: int64(1)}}
	if out := c.narrow(n); out[1].Operand == "x" || out[2].Operand != int64(1) {
		t.Fatal("not rewritten")
	}
}

func TestMemoryIsBounded(t *testing.T) {
	c, _, _, _ := setup(t, nil)
	for i := range metaCap + 5 {
		c.remember(int64(i), meta{})
	}
	c.remember(int64(metaCap+4), meta{})
	if len(c.msgs) != metaCap || len(c.order) != metaCap {
		t.Fatal(len(c.msgs))
	}
	if _, ok := c.recall(0); ok {
		t.Fatal("oldest kept")
	}
}

func TestOpenEvent(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	good := humanSays(t, f, ch.Ring, "design", "hi", "")
	gm := f.msgs[good]
	bad := gm
	bad.Content = "plain"

	if ev, ok := c.OpenEvent(ctx, zulipproto.Event{Type: zulipproto.EventMessage, Message: &gm}); !ok || ev.Message.Content != "hi" || gm.Content == "hi" {
		t.Fatal("message event")
	}
	if _, ok := c.OpenEvent(ctx, zulipproto.Event{Type: zulipproto.EventMessage, Message: &bad}); ok {
		t.Fatal("unsealed kept")
	}
	for _, ev := range []zulipproto.Event{
		{Type: zulipproto.EventMessage},
		{Type: zulipproto.EventReaction},
		{Type: zulipproto.EventUpdateMessage, StreamID: plain, Content: "x"},
		{Type: zulipproto.EventUpdateMessage, StreamID: sealed, MessageID: good},
	} {
		if _, ok := c.OpenEvent(ctx, ev); !ok {
			t.Fatalf("dropped %+v", ev)
		}
	}
	tok := gm.Topic
	ev, ok := c.OpenEvent(ctx, zulipproto.Event{Type: zulipproto.EventUpdateMessage, StreamID: sealed, MessageID: good, Topic: tok, OrigTopic: tok, Content: gm.Content})
	if !ok || ev.Topic != "design" || ev.OrigTopic != "design" || ev.Content != "hi" {
		t.Fatalf("%+v", ev)
	}
	for _, ev := range []zulipproto.Event{
		{Type: zulipproto.EventUpdateMessage, StreamID: plain, NewStreamID: sealed},
		{Type: zulipproto.EventUpdateMessage, StreamID: sealed, NewStreamID: plain},
		{Type: zulipproto.EventUpdateMessage, StreamID: sealed, OrigTopic: "t.unknownunknownunknown"},
		{Type: zulipproto.EventUpdateMessage, StreamID: sealed, MessageID: 999, Content: "x"},
	} {
		if _, ok := c.OpenEvent(ctx, ev); ok {
			t.Fatalf("kept %+v", ev)
		}
	}
	if _, ok := c.OpenEvent(ctx, zulipproto.Event{Type: zulipproto.EventUpdateMessage, StreamID: sealed, NewStreamID: sealed}); !ok {
		t.Fatal("same-channel new_stream_id")
	}
}

func TestDeleter(t *testing.T) {
	c, f, _, _ := setup(t, nil)
	if c.Deleter(nil) != nil {
		t.Fatal("nil")
	}
	other := newFake()
	d := c.Deleter(other)
	if err := d.DeleteTopic(ctx, sealed, "x"); err != nil || len(other.moved) != 1 || !envelope.IsToken(other.moved[0]) || len(f.moved) != 0 {
		t.Fatalf("%v %v", err, other.moved)
	}
	if err := d.DeleteTopic(ctx, plain, "x"); err != nil || other.moved[1] != "x" {
		t.Fatal(err)
	}
}

// TestPagesSkipDroppedMessages: a page whose every message is dropped
// must not read as "no more messages" to a pager.
func TestPagesSkipDroppedMessages(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	first := humanSays(t, f, ch.Ring, "d", "first", "")
	for range 3 {
		f.next++
		f.msgs[f.next] = zulipproto.Message{ID: f.next, StreamID: sealed, Topic: "x", Content: "unsealed", Type: zulipproto.MessageTypeStream}
	}
	last := humanSays(t, f, ch.Ring, "d", "last", "")

	got, newest, err := c.MessagesAfter(ctx, nil, 0, 2)
	if err != nil || newest || len(got) != 1 || got[0].ID != first {
		t.Fatalf("%v %v %+v", err, newest, got)
	}
	got, newest, err = c.MessagesAfter(ctx, nil, first, 2)
	if err != nil || len(got) != 1 || got[0].ID != last || !newest {
		t.Fatalf("after first: %v %v %+v", err, newest, got)
	}
	got, err = c.Messages(ctx, nil, 2, last)
	if err != nil || len(got) != 1 || got[0].ID != first {
		t.Fatalf("before last: %v %+v", err, got)
	}
	if got, newest, err := c.MessagesAfter(ctx, nil, last, 2); err != nil || len(got) != 0 || !newest {
		t.Fatalf("after last: %v %+v", err, got)
	}
	if got, err := c.Messages(ctx, nil, 2, first); err != nil || len(got) != 0 {
		t.Fatalf("before first: %v %+v", err, got)
	}
	f.err = errBoom
	if _, err := c.Messages(ctx, nil, 2, last); err == nil {
		t.Fatal("err")
	}
}

func TestLongPostIsSplit(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	line := strings.Repeat("é", Budget*2/3) + "\n"
	text := line + line + strings.Repeat("x", Budget+5)
	id, err := c.SendMessage(ctx, sealed, "t", text)
	sent := bodies(f)
	if err != nil || len(sent) != 4 || id != sent[0].ID {
		t.Fatalf("%v %d", err, len(sent))
	}
	var got string
	for _, m := range sent {
		p, err := ch.Ring.Open(envelope.Context{StreamID: sealed, SenderID: self}, m.Topic, m.Content)
		if err != nil {
			t.Fatal(err)
		}
		got += p.Content
	}
	if got != text {
		t.Fatal("lost text")
	}
	if p := parts(line); len(p) != 1 {
		t.Fatal(len(p))
	}
}

func (f *fake) DeleteMessage(_ context.Context, id int64) error {
	f.deleted = append(f.deleted, id)
	return f.delErr
}

// TestSealedTopicMove: a move of a whole topic of bot messages moves
// each one with change_one and a new seal; the server never sees the
// name, and the edge opens every message under the new topic.
func TestSealedTopicMove(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	a, _ := c.SendMessage(ctx, sealed, "old", "one")
	b, _ := c.SendMessage(ctx, sealed, "old", "plaintext-marker-two")
	other, _ := c.SendMessage(ctx, sealed, "else", "three")
	d, _ := c.SendMessage(ctx, sealed, "old", "four")
	if err := c.MoveMessage(ctx, b, "new", "change_later"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]string{a: "old", b: "new", d: "new", other: "else"} {
		p, err := edgeOpen(t, f, ch.Ring, f.msgs[id])
		if err != nil || p.Topic != want {
			t.Fatalf("message %d: %v %q, want %q", id, err, p.Topic, want)
		}
	}
	if err := c.MoveMessage(ctx, d, "newest", "change_all"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{b, d} {
		m, err := c.GetMessage(ctx, id)
		if err != nil || m.Topic != "newest" {
			t.Fatalf("%v %+v", err, m)
		}
	}
	if m, _ := c.GetMessage(ctx, a); m.Topic != "old" {
		t.Fatalf("change_all moved another topic: %+v", m)
	}
	if n, ok := ch.Topics.Name(f.msgs[d].Topic); !ok || n != "newest" {
		t.Fatal("token cache did not learn the new name")
	}
	e, _ := ch.Ring.Current(sealed)
	if tok, _ := ch.Ring.Token(sealed, e, "newest"); f.msgs[d].Topic != tok {
		t.Fatal("token is not of the current epoch")
	}
	for _, m := range f.list() {
		if m.Topic == "new" || m.Topic == "newest" || strings.Contains(m.Content, "plaintext-marker") {
			t.Fatalf("plaintext on the server: %+v", m)
		}
	}
}

func TestSealedTopicMoveRefused(t *testing.T) {
	c, f, ch, _ := setup(t, nil)
	mine, _ := c.SendMessage(ctx, sealed, "t", "x")
	if err := c.MoveMessage(ctx, mine, "u", "change_some"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	// A message from the bot's id that does not open.
	f.next++
	f.msgs[f.next] = zulipproto.Message{ID: f.next, SenderID: self, StreamID: sealed, Topic: f.msgs[mine].Topic, Content: "zb2.junk", Type: zulipproto.MessageTypeStream}
	if err := c.MoveMessage(ctx, mine, "u", "change_all"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	delete(f.msgs, f.next)
	humanSays(t, f, ch.Ring, "t", "hi", "")
	if err := c.MoveMessage(ctx, mine, "u", "change_all"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	one, _ := c.SendMessage(ctx, sealed, "v", "a")
	c.SendMessage(ctx, sealed, "v", "b")
	defer func(n int) { moveCap = n }(moveCap)
	moveCap = 1
	if err := c.MoveMessage(ctx, one, "w", "change_all"); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
	moveCap = 10
	f.failTopic = f.msgs[one].Topic
	if err := c.MoveMessage(ctx, one, "w", "change_all"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	f.failTopic = ""
	f.moveErr = errBoom
	if err := c.MoveMessage(ctx, one, "w", "change_all"); !errors.Is(err, errBoom) {
		t.Fatal(err)
	}
	for _, call := range f.calls {
		if call == "move" {
			t.Fatalf("a plain move reached the server: %v", f.calls)
		}
	}
}

func TestDeleterMessage(t *testing.T) {
	c, _, _, _ := setup(t, nil)
	other := newFake()
	d := c.Deleter(other).(interface {
		DeleteMessage(context.Context, int64) error
	})
	if err := d.DeleteMessage(ctx, 5); err != nil || len(other.deleted) != 1 {
		t.Fatal(err)
	}
	type topicOnly struct{ TopicDeleter }
	d = c.Deleter(topicOnly{other}).(interface {
		DeleteMessage(context.Context, int64) error
	})
	if err := d.DeleteMessage(ctx, 5); err == nil {
		t.Fatal("want error")
	}
}
