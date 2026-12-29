// Package sealing makes a Zulip channel SEALED: the server stores and
// routes only ciphertext for it.
//
// The wire format is the one of zlite-relay (library
// github.com/kfet/zulip-seal): content is a "zb2." envelope, the topic
// is a "t." token, and a zlite-edge in front of the server opens both
// for the user's clients. The relay is one more writer on the channel,
// the same as a zlite-bridge.
//
// Every writer has its own sender key. Before its first message in a
// channel the relay posts the key bundle (the sender key, wrapped to
// every recipient device) in the keys topic of the channel. Messages in
// a keys topic are bundles: Client reads them and hides them.
//
// Client wraps the Zulip client at the one place where topic and
// content are both known. Every other package sees plaintext and does
// not know that a channel is sealed. The rules are fail-closed:
//
//   - Content that does not open is dropped: an event is discarded, a
//     fetched message is left out, GetMessage returns ErrUnsealed.
//   - Nothing that would put plaintext on the server goes out: a widget,
//     a topic move of somebody else's message (or of a topic that holds
//     one), a move into or out of a sealed channel. Uploads are
//     refused by the handler (see Handler.uploadAllowed), because an
//     upload does not name a channel.
package sealing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/envelope"
	"github.com/kfet/zulip-seal/topiccache"
)

var (
	// ErrUnsealed means a message in a sealed channel did not open:
	// wrong key, unknown epoch, plaintext, or tampering.
	ErrUnsealed = errors.New("sealing: message in a sealed channel does not open")
	// ErrStrict means strict mode refused a call that would reach an
	// unsealed target: a DM, an unsealed channel, or an upload.
	ErrStrict = errors.New("sealing: strict mode: refused, the target is not sealed")
	// ErrRefused means the operation would put plaintext on the
	// server, or cannot be done without the sender's key binding.
	ErrRefused = errors.New("sealing: not possible in a sealed channel")
)

// Budget is the largest message, in code points, that the relay posts in
// a sealed channel. An envelope carries at most envelope.MaxPlaintext
// bytes of JSON {"t":topic,"c":content}; JSON escaping makes one code
// point at most 6 bytes (Go escapes <, > and & as \u003c), and a topic
// is at most zulipproto.MaxTopicLength code points. So every message
// within Budget fits in one envelope.
const Budget = (envelope.MaxPlaintext - len(`{"t":"","c":""}`) - 6*zulipproto.MaxTopicLength) / 6

// Inner is the Zulip surface the wrapper calls. *zulipproto.Client
// satisfies it.
type Inner interface {
	SendMessage(ctx context.Context, streamID int64, topic, content string) (int64, error)
	SendMessageWidget(ctx context.Context, streamID int64, topic, content, widget string) (int64, error)
	EditMessage(ctx context.Context, id int64, content string) error
	MoveAndEdit(ctx context.Context, id int64, topic, content string) error
	MoveMessage(ctx context.Context, id int64, topic, propagateMode string) error
	MoveMessageToChannel(ctx context.Context, id, streamID int64, topic, propagateMode string) error
	DeleteTopic(ctx context.Context, streamID int64, topic string) error
	GetMessage(ctx context.Context, id int64) (zulipproto.Message, error)
	Messages(ctx context.Context, narrow []zulipproto.NarrowTerm, limit int, beforeID int64) ([]zulipproto.Message, error)
	OldestMessage(ctx context.Context, narrow []zulipproto.NarrowTerm) (zulipproto.Message, bool, error)
	MessagesAfter(ctx context.Context, narrow []zulipproto.NarrowTerm, afterID int64, limit int) ([]zulipproto.Message, bool, error)
	Topics(ctx context.Context, streamID int64) ([]string, error)
	SetTyping(ctx context.Context, op string, streamID int64, topic string, userIDs []int64) error

	// The rest passes through unchanged: a DM is never sealed, and a
	// reaction or an upload names no topic and carries no text.
	SendDirectMessage(ctx context.Context, userIDs []int64, content string) (int64, error)
	SendDirectMessageWidget(ctx context.Context, userIDs []int64, content, widget string) (int64, error)
	DeleteMessage(ctx context.Context, id int64) error
	UserByID(ctx context.Context, id int64) (zulipproto.User, error)
	Upload(ctx context.Context, filename, contentType string, r io.Reader) (string, error)
	DownloadUpload(ctx context.Context, uploadPath string, max int64) ([]byte, string, error)
	DownloadUploadTo(ctx context.Context, uploadPath string, w io.Writer) error
	TemporaryUpload(ctx context.Context, uploadPath string) (url string, size int64, contentType string, err error)
	AddReaction(ctx context.Context, messageID int64, emoji string) error
	RemoveReaction(ctx context.Context, messageID int64, emoji string) error
}

// Channel is one sealed channel.
type Channel struct {
	StreamID int64
	// Ring is the relay's keyring. It must hold a descriptor of
	// StreamID. One ring can serve every channel.
	Ring *envelope.Ring
	// Topics maps tokens to names. CachePath is where it is saved
	// (sealed); empty keeps it in memory only.
	Topics    *topiccache.Cache
	CachePath string
	// Declassify, when set, lets an owner's reaction copy one message
	// out of the channel in plaintext. See declassify.go.
	Declassify *Declassify
}

// Config configures a Client.
type Config struct {
	Inner Inner
	// Self is the bot's user id: the sender id that the envelopes of
	// its own messages bind.
	Self     int64
	Channels []Channel
	// Strict refuses every call that would put anything on the server
	// outside a sealed channel: a send, edit, move, reaction or typing
	// notice to an unsealed channel or a DM, a topic delete there, and
	// every upload. Declassify is the only exception.
	Strict bool
	// Logf receives operational messages. It never receives content or
	// topic names.
	Logf func(format string, args ...any)
}

// meta is what the wrapper knows about one message.
type meta struct {
	sealed   bool
	streamID int64
	topic    string
	content  string
	sender   int64
}

// keysPage and keysPages bound one read of a keys topic: a topic of
// more bundles than that is not read to its start. Tests change them.
var (
	keysPage  = 1000
	keysPages = 10
)

// metaCap bounds the message memory. Streaming edits hit the newest
// messages; an older one costs one GetMessage.
const metaCap = 1024

// Client is a sealed view of a Zulip client. It is safe for concurrent
// use.
type Client struct {
	Inner
	self   int64
	strict bool
	chans  map[int64]*Channel
	logf   func(format string, args ...any)

	mu    sync.Mutex
	msgs  map[int64]meta
	order []int64
	// keysRead is the newest keys-topic message id read, per channel
	// and epoch. A later read asks only for newer messages.
	keysRead map[[2]int64]int64
	// keysFail is when the last keys-topic read failed, per channel and
	// epoch. No new read starts within keysBackoff of it.
	keysFail map[[2]int64]time.Time

	// post serialises the post of a key bundle, so that two turns do not
	// post the same bundle twice.
	post sync.Mutex
}

// New returns a Client. It fails when a channel has no keyring or
// appears twice.
func New(cfg Config) (*Client, error) {
	if cfg.Inner == nil {
		return nil, errors.New("sealing: no client")
	}
	c := &Client{Inner: cfg.Inner, self: cfg.Self, strict: cfg.Strict, chans: map[int64]*Channel{}, logf: cfg.Logf, msgs: map[int64]meta{}, keysRead: map[[2]int64]int64{}, keysFail: map[[2]int64]time.Time{}}
	if c.logf == nil {
		c.logf = func(string, ...any) {}
	}
	for i := range cfg.Channels {
		ch := cfg.Channels[i]
		if ch.Ring == nil {
			return nil, fmt.Errorf("sealing: channel %d: no key", ch.StreamID)
		}
		if _, ok := ch.Ring.Current(ch.StreamID); !ok {
			return nil, fmt.Errorf("sealing: channel %d: no stream descriptor", ch.StreamID)
		}
		if _, dup := c.chans[ch.StreamID]; dup {
			return nil, fmt.Errorf("sealing: channel %d appears twice", ch.StreamID)
		}
		if d := ch.Declassify; d != nil && (d.StreamID == 0 || d.Topic == "" || d.Emoji == "" || len(d.Owners) == 0) {
			return nil, fmt.Errorf("sealing: channel %d: declassify needs a channel, a topic, an emoji and owners", ch.StreamID)
		}
		if ch.Topics == nil {
			ch.Topics = topiccache.New()
		}
		c.chans[ch.StreamID] = &ch
	}
	for id, ch := range c.chans {
		if d := ch.Declassify; d != nil && c.Sealed(d.StreamID) {
			return nil, fmt.Errorf("sealing: channel %d: declassify target %d is sealed", id, d.StreamID)
		}
	}
	return c, nil
}

// gate refuses in strict mode. It logs what was refused and the ids
// involved, never content.
func (c *Client) gate(what string, id int64) error {
	if !c.strict {
		return nil
	}
	c.logf("sealing: STRICT refused %s (id %d): target is not sealed", what, id)
	return ErrStrict
}

// Sealed reports whether streamID is a sealed channel.
func (c *Client) Sealed(streamID int64) bool {
	_, ok := c.chans[streamID]
	return ok
}

func (c *Client) remember(id int64, m meta) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.msgs[id]; !ok {
		c.order = append(c.order, id)
		if len(c.order) > metaCap {
			delete(c.msgs, c.order[0])
			c.order = c.order[1:]
		}
	}
	c.msgs[id] = m
}

func (c *Client) recall(id int64) (meta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.msgs[id]
	return m, ok
}

// lookup returns what is known of message id, from memory or from the
// server. sealed is false for a message outside any sealed channel. The
// wrapper remembers every message it sends, so the streaming edits of
// the relay cost no extra request.
func (c *Client) lookup(ctx context.Context, id int64) (m meta, sealed bool, err error) {
	if m, ok := c.recall(id); ok {
		return m, m.sealed, nil
	}
	if _, err := c.GetMessage(ctx, id); err != nil {
		return meta{}, false, err
	}
	m, _ = c.recall(id)
	return m, m.sealed, nil
}

// bundle posts the relay's pending key bundle of the channel, once per
// sender key. A message sealed before its bundle is posted cannot be
// opened by anybody else.
func (c *Client) bundle(ctx context.Context, ch *Channel) error {
	c.post.Lock()
	defer c.post.Unlock()
	token, content, ok, err := ch.Ring.Pending(ch.StreamID)
	if err != nil || !ok {
		return err
	}
	if _, err := c.Inner.SendMessage(ctx, ch.StreamID, token, content); err != nil {
		return fmt.Errorf("sealing: post key bundle: %w", err)
	}
	ch.Ring.Confirm(ch.StreamID)
	return nil
}

// seal seals a message of the bot for (streamID, topic). It posts the
// key bundle first when needed.
func (c *Client) seal(ctx context.Context, ch *Channel, topic, content string) (token, body string, err error) {
	if err := c.bundle(ctx, ch); err != nil {
		return "", "", err
	}
	token, body, err = ch.Ring.Seal(envelope.Context{StreamID: ch.StreamID, SenderID: c.self}, envelope.Payload{Topic: topic, Content: content})
	if err != nil {
		return "", "", fmt.Errorf("sealing: %w", err)
	}
	c.learn(ch, token, topic)
	return token, body, nil
}

// learn records token -> name and saves the cache when it changed.
func (c *Client) learn(ch *Channel, token, name string) {
	ch.Topics.Put(token, name)
	if ch.CachePath == "" {
		return
	}
	if err := ch.Topics.Save(ch.CachePath, ch.Ring); err != nil {
		c.logf("sealing: save topic cache of channel %d: %v", ch.StreamID, err)
	}
}

// token is the current-epoch token of name.
func (c *Client) token(ch *Channel, name string) string {
	e, _ := ch.Ring.Current(ch.StreamID)
	t, _ := ch.Ring.Token(ch.StreamID, e, name)
	c.learn(ch, t, name)
	return t
}

// readBundles reads the keys topic of (channel, epoch) and adds every
// bundle in it. The first read goes back from the newest message; a
// later one reads only the messages after the last one read, so a page
// of messages that do not open costs one request each, not a full read.
func (c *Client) readBundles(ctx context.Context, ch *Channel, e uint32) {
	// Open returns NeedBundleError only for a loaded epoch, so the
	// token is always there.
	token, _ := ch.Ring.KeysToken(ch.StreamID, e)
	narrow := []zulipproto.NarrowTerm{{Operator: "channel", Operand: ch.StreamID}, {Operator: "topic", Operand: token}}
	at := [2]int64{ch.StreamID, int64(e)}
	c.mu.Lock()
	last, read := c.keysRead[at]
	failed, ok := c.keysFail[at]
	c.mu.Unlock()
	if ok && now().Sub(failed) < keysBackoff {
		return
	}
	newest := last
	add := func(msgs []zulipproto.Message) {
		for _, m := range msgs {
			c.addBundle(ch, m)
			newest = max(newest, m.ID)
		}
	}
	// A failed read records nothing: the next read starts over from the
	// same place, so no bundle is skipped. The page limit is a bound, not
	// a failure.
	ok = c.readKeyPages(ctx, ch, narrow, read, last, add)
	c.mu.Lock()
	if ok {
		c.keysRead[at] = max(c.keysRead[at], newest)
		delete(c.keysFail, at)
	} else {
		c.keysFail[at] = now()
	}
	c.mu.Unlock()
}

// keysBackoff is the time after a failed keys-topic read before the next
// read of the same keys topic, so that a slow or failing server does not
// get one read for each message that does not open.
var keysBackoff = 30 * time.Second

// now is the clock of the keys back-off, replaced in tests.
var now = time.Now

// readKeyPages reads up to keysPages pages of a keys topic, backward
// from last or (read) forward after last, and gives each page to add.
// It reports false when a read failed.
func (c *Client) readKeyPages(ctx context.Context, ch *Channel, narrow []zulipproto.NarrowTerm, read bool, last int64, add func([]zulipproto.Message)) bool {
	for range keysPages {
		var msgs []zulipproto.Message
		var done bool
		var err error
		if read {
			msgs, done, err = c.Inner.MessagesAfter(ctx, narrow, last, keysPage)
		} else {
			msgs, err = c.Inner.Messages(ctx, narrow, keysPage, last)
			done = len(msgs) < keysPage
		}
		if err != nil {
			c.logf("sealing: read keys topic of channel %d: %v", ch.StreamID, err)
			return false
		}
		add(msgs)
		if done {
			return true
		}
		if read {
			last = msgs[len(msgs)-1].ID
		} else {
			last = msgs[0].ID
		}
	}
	return true
}

// addBundle adds the key bundle in m. A bad bundle is logged and left.
func (c *Client) addBundle(ch *Channel, m zulipproto.Message) {
	if err := ch.Ring.AddBundle(ch.StreamID, m.Content); err != nil {
		c.logf("sealing: key bundle %d in channel %d: %v", m.ID, ch.StreamID, err)
	}
}

// open opens m in place. It reports false when m is in a sealed channel
// and does not open, and for a key bundle, which it adds and hides.
// When the sender key is not known, it reads the keys topic and tries
// once more.
func (c *Client) open(ctx context.Context, m *zulipproto.Message) bool {
	ch, ok := c.chans[m.StreamID]
	if m.Type != zulipproto.MessageTypeStream || !ok {
		c.remember(m.ID, meta{streamID: m.StreamID, sender: m.SenderID})
		return true
	}
	if ch.Ring.IsKeysToken(m.StreamID, m.Topic) {
		c.addBundle(ch, *m)
		return false
	}
	ec := envelope.Context{StreamID: m.StreamID, SenderID: m.SenderID}
	p, err := ch.Ring.Open(ec, m.Topic, m.Content)
	var need *envelope.NeedBundleError
	if errors.As(err, &need) {
		c.readBundles(ctx, ch, need.Epoch)
		p, err = ch.Ring.Open(ec, m.Topic, m.Content)
	}
	if err != nil {
		c.logf("sealing: message %d in channel %d does not open (%v); dropped", m.ID, m.StreamID, err)
		return false
	}
	c.learn(ch, m.Topic, p.Topic)
	m.Topic = p.Topic
	m.Content = p.Content
	if p.Sender != "" {
		// A message mirrored by a zlite bridge names its author inside
		// the envelope; the sender of record is the bridge bot.
		m.SenderName = p.Sender
	}
	c.remember(m.ID, meta{sealed: true, streamID: m.StreamID, topic: p.Topic, content: p.Content, sender: m.SenderID})
	return true
}

// attribute puts a mirrored author's name in front of text, the way the
// zlite bridge does.
func attribute(name, text string) string {
	if name == "" {
		return text
	}
	return "**" + name + ":** " + text
}

// SendMessage seals content and topic in a sealed channel.
func (c *Client) SendMessage(ctx context.Context, streamID int64, topic, content string) (int64, error) {
	return c.SendMessageWidget(ctx, streamID, topic, content, "")
}

// SendMessageWidget refuses a widget in a sealed channel: its text
// would reach the server in plaintext.
func (c *Client) SendMessageWidget(ctx context.Context, streamID int64, topic, content, widget string) (int64, error) {
	ch, ok := c.chans[streamID]
	if !ok {
		if err := c.gate("send to channel", streamID); err != nil {
			return 0, err
		}
		id, err := c.Inner.SendMessageWidget(ctx, streamID, topic, content, widget)
		if err == nil {
			c.remember(id, meta{streamID: streamID, sender: c.self})
		}
		return id, err
	}
	if widget != "" {
		return 0, fmt.Errorf("%w: widget", ErrRefused)
	}
	// The splitter keeps answers within Budget; a longer one-shot post
	// (a command reply) goes out as several messages. The first id is
	// returned.
	var first int64
	for _, part := range parts(content) {
		token, body, err := c.seal(ctx, ch, topic, part)
		if err != nil {
			return 0, err
		}
		id, err := c.Inner.SendMessage(ctx, streamID, token, body)
		if err != nil {
			return 0, err
		}
		c.remember(id, meta{sealed: true, streamID: streamID, topic: topic, content: part, sender: c.self})
		if first == 0 {
			first = id
		}
	}
	return first, nil
}

// parts cuts s into pieces of at most Budget code points, after a line
// end where it can.
func parts(s string) []string {
	var out []string
	for utf8.RuneCountInString(s) > Budget {
		cut := 0
		for range Budget {
			_, n := utf8.DecodeRuneInString(s[cut:])
			cut += n
		}
		if nl := strings.LastIndexByte(s[:cut], '\n'); nl > cut/2 {
			cut = nl + 1
		}
		out = append(out, s[:cut])
		s = s[cut:]
	}
	return append(out, s)
}

// SendDirectMessage passes through; the wrapper remembers the id, so a
// later edit costs no lookup.
func (c *Client) SendDirectMessage(ctx context.Context, userIDs []int64, content string) (int64, error) {
	return c.SendDirectMessageWidget(ctx, userIDs, content, "")
}

// SendDirectMessageWidget is SendDirectMessage with a widget.
func (c *Client) SendDirectMessageWidget(ctx context.Context, userIDs []int64, content, widget string) (int64, error) {
	if err := c.gate("direct message", 0); err != nil {
		return 0, err
	}
	id, err := c.Inner.SendDirectMessageWidget(ctx, userIDs, content, widget)
	if err == nil {
		c.remember(id, meta{sender: c.self})
	}
	return id, err
}

// EditMessage seals the new content for the message's topic.
func (c *Client) EditMessage(ctx context.Context, id int64, content string) error {
	m, sealed, err := c.lookup(ctx, id)
	if err != nil {
		return err
	}
	if !sealed {
		if err := c.gate("edit of message", id); err != nil {
			return err
		}
		return c.Inner.EditMessage(ctx, id, content)
	}
	if m.sender != c.self {
		return fmt.Errorf("%w: edit of another sender's message", ErrRefused)
	}
	_, body, err := c.seal(ctx, c.chans[m.streamID], m.topic, content)
	if err != nil {
		return err
	}
	if err := c.Inner.EditMessage(ctx, id, body); err != nil {
		return err
	}
	m.content = content
	c.remember(id, m)
	return nil
}

// MoveMessage moves bot messages in a sealed channel and seals the
// content of each one again for the new topic. The envelope binds the
// topic token, and only the sender can change a body, so a message of
// another sender can never be moved: it would no longer open.
//
// change_one moves message id. change_all and change_later move the
// messages of its topic (in every epoch) one by one, each with
// change_one and a new seal. They are refused before anything moves
// when the topic holds a message of another sender, a message that does
// not open, or more than moveCap messages.
func (c *Client) MoveMessage(ctx context.Context, id int64, topic, propagateMode string) error {
	m, sealed, err := c.lookup(ctx, id)
	if err != nil {
		return err
	}
	if !sealed {
		if err := c.gate("topic move of message", id); err != nil {
			return err
		}
		return c.Inner.MoveMessage(ctx, id, topic, propagateMode)
	}
	if m.sender != c.self {
		return fmt.Errorf("%w: topic move of another sender's message", ErrRefused)
	}
	ch := c.chans[m.streamID]
	switch propagateMode {
	case "change_one":
		return c.reseal(ctx, ch, id, m, topic)
	case "change_all", "change_later":
	default:
		return fmt.Errorf("%w: topic move mode %q", ErrRefused, propagateMode)
	}
	ids, err := c.ownTopic(ctx, ch, m.topic)
	if err != nil {
		return err
	}
	for _, mid := range ids {
		if propagateMode == "change_later" && mid < id {
			continue
		}
		mm, _ := c.recall(mid)
		if err := c.reseal(ctx, ch, mid, mm, topic); err != nil {
			return err
		}
	}
	return nil
}

// moveCap is the most messages that one sealed topic move moves: each
// one is a request of its own. Tests change it.
var moveCap = 200

// ownTopic returns the ids of the messages in topic, in every epoch,
// oldest first. It fails when one is not the bot's own, does not open,
// or there are more than moveCap. It remembers every message it returns.
func (c *Client) ownTopic(ctx context.Context, ch *Channel, topic string) ([]int64, error) {
	var ids []int64
	for _, e := range ch.Ring.Epochs(ch.StreamID) {
		t, _ := ch.Ring.Token(ch.StreamID, e, topic)
		narrow := []zulipproto.NarrowTerm{{Operator: "channel", Operand: ch.StreamID}, {Operator: "topic", Operand: t}}
		raw, err := c.Inner.Messages(ctx, narrow, moveCap+1, 0)
		if err != nil {
			return nil, err
		}
		for _, m := range raw {
			if m.SenderID != c.self {
				return nil, fmt.Errorf("%w: topic move of another sender's message", ErrRefused)
			}
			if !c.open(ctx, &m) || m.Topic != topic {
				return nil, fmt.Errorf("%w: topic move of a message that does not open", ErrRefused)
			}
			ids = append(ids, m.ID)
		}
		if len(ids) > moveCap {
			return nil, fmt.Errorf("%w: topic move of more than %d messages", ErrRefused, moveCap)
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// reseal moves bot message id (known as m) to topic with change_one and
// its content sealed again for that topic, in the current epoch.
func (c *Client) reseal(ctx context.Context, ch *Channel, id int64, m meta, topic string) error {
	token, body, err := c.seal(ctx, ch, topic, m.content)
	if err != nil {
		return err
	}
	if err := c.Inner.MoveAndEdit(ctx, id, token, body); err != nil {
		return err
	}
	m.topic = topic
	c.remember(id, m)
	return nil
}

// MoveMessageToChannel refuses a move into or out of a sealed channel.
func (c *Client) MoveMessageToChannel(ctx context.Context, id, streamID int64, topic, propagateMode string) error {
	if c.Sealed(streamID) {
		return fmt.Errorf("%w: move into a sealed channel", ErrRefused)
	}
	if _, sealed, err := c.lookup(ctx, id); err != nil || sealed {
		if err != nil {
			return err
		}
		return fmt.Errorf("%w: move out of a sealed channel", ErrRefused)
	}
	if err := c.gate("channel move of message", id); err != nil {
		return err
	}
	return c.Inner.MoveMessageToChannel(ctx, id, streamID, topic, propagateMode)
}

// TopicDeleter deletes a whole topic. The delete bot of the archive
// control is one.
type TopicDeleter interface {
	DeleteTopic(ctx context.Context, streamID int64, topic string) error
}

// DeleteTopic deletes the topic under its token of every epoch.
func (c *Client) DeleteTopic(ctx context.Context, streamID int64, topic string) error {
	return c.deleteTopic(ctx, c.Inner, streamID, topic)
}

func (c *Client) deleteTopic(ctx context.Context, d TopicDeleter, streamID int64, topic string) error {
	ch, ok := c.chans[streamID]
	if !ok {
		if err := c.gate("topic delete in channel", streamID); err != nil {
			return err
		}
		return d.DeleteTopic(ctx, streamID, topic)
	}
	for _, e := range ch.Ring.Epochs(streamID) {
		t, _ := ch.Ring.Token(streamID, e, topic)
		if err := d.DeleteTopic(ctx, streamID, t); err != nil {
			return err
		}
	}
	return nil
}

// Deleter wraps another client's DeleteTopic (the delete bot), so that
// it too names a sealed topic by its tokens. A nil d stays nil.
func (c *Client) Deleter(d TopicDeleter) TopicDeleter {
	if d == nil {
		return nil
	}
	return deleter{c: c, d: d}
}

type deleter struct {
	c *Client
	d TopicDeleter
}

// DeleteMessage deletes one message with the wrapped client, when it
// can. A delete carries no text.
func (x deleter) DeleteMessage(ctx context.Context, id int64) error {
	d, ok := x.d.(interface {
		DeleteMessage(ctx context.Context, id int64) error
	})
	if !ok {
		return errors.New("sealing: the deleter cannot delete a message")
	}
	return d.DeleteMessage(ctx, id)
}

func (x deleter) DeleteTopic(ctx context.Context, streamID int64, topic string) error {
	return x.c.deleteTopic(ctx, x.d, streamID, topic)
}

// GetMessage opens the message; one that does not open is ErrUnsealed.
func (c *Client) GetMessage(ctx context.Context, id int64) (zulipproto.Message, error) {
	m, err := c.Inner.GetMessage(ctx, id)
	if err != nil {
		return m, err
	}
	if !c.open(ctx, &m) {
		return zulipproto.Message{}, ErrUnsealed
	}
	return m, nil
}

// narrow replaces the topic operand of a sealed channel with its token.
// A narrow by topic finds only the current epoch.
func (c *Client) narrow(terms []zulipproto.NarrowTerm) []zulipproto.NarrowTerm {
	var ch *Channel
	for _, t := range terms {
		if id, ok := t.Operand.(int64); ok && (t.Operator == "channel" || t.Operator == "stream") {
			ch = c.chans[id]
		}
	}
	if ch == nil {
		return terms
	}
	out := make([]zulipproto.NarrowTerm, len(terms))
	for i, t := range terms {
		if name, ok := t.Operand.(string); ok && t.Operator == "topic" {
			t.Operand = c.token(ch, name)
		}
		out[i] = t
	}
	return out
}

// keep opens msgs in place and leaves out those that do not open.
func (c *Client) keep(ctx context.Context, msgs []zulipproto.Message) []zulipproto.Message {
	out := msgs[:0]
	for _, m := range msgs {
		if c.open(ctx, &m) {
			out = append(out, m)
		}
	}
	return out
}

// Messages opens every message; those that do not open are left out.
// A page whose every message is left out is not returned empty while
// older messages remain: a pager would read it as the end. The next page
// back is read instead.
func (c *Client) Messages(ctx context.Context, narrow []zulipproto.NarrowTerm, limit int, beforeID int64) ([]zulipproto.Message, error) {
	narrow = c.narrow(narrow)
	for {
		raw, err := c.Inner.Messages(ctx, narrow, limit, beforeID)
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 {
			return raw, nil
		}
		oldest := raw[0].ID
		if kept := c.keep(ctx, raw); len(kept) > 0 {
			return kept, nil
		}
		beforeID = oldest
	}
}

// MessagesAfter is Messages for the forward pager.
func (c *Client) MessagesAfter(ctx context.Context, narrow []zulipproto.NarrowTerm, afterID int64, limit int) ([]zulipproto.Message, bool, error) {
	narrow = c.narrow(narrow)
	for {
		raw, newest, err := c.Inner.MessagesAfter(ctx, narrow, afterID, limit)
		if err != nil {
			return nil, false, err
		}
		if len(raw) == 0 {
			return raw, newest, nil
		}
		last := raw[len(raw)-1].ID
		if kept := c.keep(ctx, raw); len(kept) > 0 || newest {
			return kept, newest, nil
		}
		afterID = last
	}
}

// OldestMessage returns ErrUnsealed when the oldest message does not
// open.
func (c *Client) OldestMessage(ctx context.Context, narrow []zulipproto.NarrowTerm) (zulipproto.Message, bool, error) {
	m, ok, err := c.Inner.OldestMessage(ctx, c.narrow(narrow))
	if err != nil || !ok {
		return m, ok, err
	}
	if !c.open(ctx, &m) {
		return zulipproto.Message{}, false, ErrUnsealed
	}
	return m, true, nil
}

// Topics maps the tokens of a sealed channel to names. A token that the
// cache does not know is left out.
func (c *Client) Topics(ctx context.Context, streamID int64) ([]string, error) {
	names, err := c.Inner.Topics(ctx, streamID)
	ch, ok := c.chans[streamID]
	if err != nil || !ok {
		return names, err
	}
	out := names[:0]
	for _, t := range names {
		if n, ok := ch.Topics.Name(t); ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// SetTyping sends the token in place of a sealed topic name.
func (c *Client) SetTyping(ctx context.Context, op string, streamID int64, topic string, userIDs []int64) error {
	ch, ok := c.chans[streamID]
	if !ok {
		if err := c.gate("typing notice in channel", streamID); err != nil {
			return err
		}
		return c.Inner.SetTyping(ctx, op, streamID, topic, userIDs)
	}
	return c.Inner.SetTyping(ctx, op, streamID, c.token(ch, topic), userIDs)
}

// Upload is refused in strict mode: a file is never sealed.
func (c *Client) Upload(ctx context.Context, filename, contentType string, r io.Reader) (string, error) {
	if err := c.gate("upload", 0); err != nil {
		return "", err
	}
	return c.Inner.Upload(ctx, filename, contentType, r)
}

// AddReaction is refused in strict mode on a message outside a sealed
// channel.
func (c *Client) AddReaction(ctx context.Context, messageID int64, emoji string) error {
	if err := c.gateMessage(ctx, "reaction on message", messageID); err != nil {
		return err
	}
	return c.Inner.AddReaction(ctx, messageID, emoji)
}

// RemoveReaction is AddReaction's twin.
func (c *Client) RemoveReaction(ctx context.Context, messageID int64, emoji string) error {
	if err := c.gateMessage(ctx, "reaction on message", messageID); err != nil {
		return err
	}
	return c.Inner.RemoveReaction(ctx, messageID, emoji)
}

// gateMessage is gate for a call on an existing message: it passes when
// the message is in a sealed channel.
func (c *Client) gateMessage(ctx context.Context, what string, id int64) error {
	if !c.strict {
		return nil
	}
	if _, sealed, err := c.lookup(ctx, id); err != nil || !sealed {
		return c.gate(what, id)
	}
	return nil
}

// OpenEvent opens the content and topics of a message or
// update_message event in a sealed channel. It reports false when the
// event must be dropped: its content does not open, or a topic token
// has no known name.
func (c *Client) OpenEvent(ctx context.Context, ev zulipproto.Event) (zulipproto.Event, bool) {
	switch ev.Type {
	case zulipproto.EventMessage:
		if ev.Message == nil {
			return ev, true
		}
		m := *ev.Message
		if !c.open(ctx, &m) {
			return ev, false
		}
		ev.Message = &m
		return ev, true
	case zulipproto.EventUpdateMessage:
		ch, ok := c.chans[ev.StreamID]
		if !ok {
			if c.Sealed(ev.NewStreamID) {
				c.logf("sealing: message %d moved into sealed channel %d; dropped", ev.MessageID, ev.NewStreamID)
				return ev, false
			}
			return ev, true
		}
		if ev.NewStreamID != 0 && ev.NewStreamID != ev.StreamID {
			c.logf("sealing: message %d moved out of sealed channel %d; dropped", ev.MessageID, ev.StreamID)
			return ev, false
		}
		if ev.OrigTopic != "" {
			name, ok := ch.Topics.Name(ev.OrigTopic)
			if !ok {
				c.logf("sealing: move of message %d from an unknown topic token; dropped", ev.MessageID)
				return ev, false
			}
			ev.OrigTopic = name
		}
		if ev.Topic == "" && ev.Content == "" {
			return ev, true
		}
		m, err := c.GetMessage(ctx, ev.MessageID)
		if err != nil {
			c.logf("sealing: update of message %d: %v; dropped", ev.MessageID, err)
			return ev, false
		}
		if ev.Topic != "" {
			ev.Topic = m.Topic
		}
		if ev.Content != "" {
			ev.Content = m.Content
		}
		return ev, true
	}
	return ev, true
}
