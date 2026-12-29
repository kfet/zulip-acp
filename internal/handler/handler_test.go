package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kfet/acp-kit/origin"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/acp-kit/client"
	"github.com/kfet/acp-kit/state"
	"github.com/kfet/zulip-acp/internal/channels"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/statusline"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

const (
	botID   = int64(9)
	botName = "fir-relay"
	humanID = int64(8)
)

// --- fakes ---------------------------------------------------------------

// fakeZulip models the surface: a message store plus an upload store.
type fakeZulip struct {
	tempMinted int // TemporaryUpload calls
	mu         sync.Mutex
	next       int64
	bodies     map[int64]string
	topics     map[int64]string
	// dms records the recipient set of every message sent as a DM,
	// keyed by message id. A channel message never appears here.
	dms         map[int64][]int64
	order       []int64
	uploads     map[string][]byte
	uploadTypes map[string]string
	sendErr     error
	// sendHook, when set, runs before every send and can fail it. It
	// exists to fail exactly ONE post — e.g. the end-of-turn re-post,
	// which happens after the placeholder has already gone up.
	sendHook func(content string) error
	editErr  error
	// liveHistory makes Messages read the stored messages, not history.
	liveHistory bool
	// editErrFor fails the edit of one message id only.
	editErrFor int64
	// editN counts every successful EditMessage. Quiet mode is a claim
	// about HOW MANY edits a turn costs, so it needs a counter, not a
	// body comparison.
	editN    int
	getErr   error
	uploadEr error
	// widgets records the widget_content each message was sent with,
	// and widgetErr makes the server refuse any message carrying one.
	widgets   map[int64]string
	widgetErr error
	// deleteErr models a realm that forbids a bot deleting its own
	// message — the fallback path when a panel is retired.
	deleteErr error
	// moves records every topic move as "<messageID>:<topic>:<mode>",
	// and moveErr models a realm that forbids the bot moving one.
	moves   []string
	moveErr error
	// moveHook, when set, runs inside MoveMessage — the one place a
	// test can observe the world as it was BEFORE the move landed.
	moveHook func()
	// reactAdd/reactDel record every reaction call, in order, as
	// "<messageID>:<emoji>".
	reactAdd []string
	reactDel []string
	reactErr error
	// topicDeletes records DeleteTopic calls as "stream:topic";
	// topicDeleteErr makes them fail.
	topicDeletes   []string
	topicDeleteErr error
	// reactDelErr fails only the REMOVAL, so the two halves of the
	// ack can be driven independently.
	reactDelErr error
	// typing records every typing op as "<op>:<streamID>:<topic>" (or
	// "<op>:dm[ids]"), typed is signalled after each one, and
	// typingErr models a server that refuses them. Quiet mode's
	// liveness lives here.
	typing    []string
	typed     chan struct{}
	typingErr error
	// posted is signalled after every Post or Edit, so tests can
	// synchronise on surface state instead of polling a clock.
	posted chan struct{} // unreacted is signalled after every RemoveReaction. A superseded
	// turn retracts its ack AFTER its inflight entry is gone, so
	// WaitIdle cannot observe that cleanup — tests wait on this.
	unreacted chan struct{}
	// messages overrides what GetMessage answers for an id, so the
	// reaction path can be handed a message the fake never "posted"
	// (a human's message, a DM, another channel's). gets records
	// every GetMessage id, which is how the flood gates are asserted.
	messages map[int64]zulipproto.Message
	gets     []int64
	// users backs UserByID, and userGets records every lookup — the
	// name cache is proved by the SECOND reaction costing no call.
	users    map[int64]zulipproto.User
	userGets []int64
	// channelTopics backs Topics, keyed by stream id, and topicsErr
	// models a server that refuses the listing. `!branch` reads it to
	// avoid colliding with a topic that already exists.
	channelTopics map[int64][]string
	topicsErr     error
	// downloads backs DownloadUpload, keyed by upload path, and
	// downloadGets records every fetch — inbound ingestion is
	// deduped and capped, and both claims are about CALLS, not about
	// what came back.
	downloads    map[string]fakeUpload
	downloadGets []string
	downloadErr  error
	tempBase     string
	// history backs Messages, and narrows records every narrow asked
	// for — the archive gesture's last-resort lookup is a claim about
	// CALLS (at most one, cached afterwards) as much as about its
	// answer. historyErr models a server that refuses the read.
	history    []zulipproto.Message
	narrows    [][]zulipproto.NarrowTerm
	historyErr error
	// oldest backs OldestMessage — the archive preflight's one read.
	// A zero value means "no message in that narrow", which is how a
	// topic that reads as empty is modelled; oldestErr models a server
	// that refuses the read. oldestNarrows records every ASK, because
	// the claim under test is that the preflight runs before anything
	// destructive, not merely that it answers.
	oldest        zulipproto.Message
	oldestErr     error
	oldestNarrows [][]zulipproto.NarrowTerm
}

// OldestMessage plays the archive preflight's read: GET /messages
// anchored at the oldest message in a narrow.
func (z *fakeZulip) OldestMessage(_ context.Context, narrow []zulipproto.NarrowTerm) (zulipproto.Message, bool, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.oldestNarrows = append(z.oldestNarrows, narrow)
	if z.oldestErr != nil {
		return zulipproto.Message{}, false, z.oldestErr
	}
	if z.oldest.ID == 0 {
		return zulipproto.Message{}, false, nil
	}
	return z.oldest, true, nil
}

// oldestNarrow returns the narrow of the n-th preflight read.
func (z *fakeZulip) oldestNarrow(n int) []zulipproto.NarrowTerm {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.oldestNarrows[n]
}

// oldestCalls returns how many preflight reads the relay made.
func (z *fakeZulip) oldestCalls() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.oldestNarrows)
}

// Messages plays GET /messages. It answers the whole canned history —
// the narrow is recorded rather than applied, because what the tests
// assert is which narrow the relay ASKED for.
func (z *fakeZulip) Messages(_ context.Context, narrow []zulipproto.NarrowTerm, limit int, _ int64) ([]zulipproto.Message, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.narrows = append(z.narrows, narrow)
	if z.historyErr != nil {
		return nil, z.historyErr
	}
	if z.liveHistory {
		// The newest limit messages the relay posted, oldest first, as
		// the server returns them. The narrow is not applied.
		var out []zulipproto.Message
		for _, id := range z.order[max(0, len(z.order)-limit):] {
			out = append(out, zulipproto.Message{ID: id})
		}
		return out, nil
	}
	return append([]zulipproto.Message(nil), z.history...), nil
}

// narrowCalls returns how many /messages reads the relay made.
func (z *fakeZulip) narrowCalls() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.narrows)
}

// narrow returns the i-th recorded narrow.
func (z *fakeZulip) narrow(i int) []zulipproto.NarrowTerm {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.narrows[i]
}

// setHistory installs what Messages answers, and failHistory makes the
// read fail.
func (z *fakeZulip) setHistory(msgs ...zulipproto.Message) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.history = msgs
}

func (z *fakeZulip) failHistory(err error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.historyErr = err
}

// fakeUpload is one stored attachment.
type fakeUpload struct {
	data  []byte
	ctype string
}

// Topics plays GET /users/me/{stream_id}/topics.
func (z *fakeZulip) Topics(_ context.Context, streamID int64) ([]string, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.topicsErr != nil {
		return nil, z.topicsErr
	}
	return append([]string(nil), z.channelTopics[streamID]...), nil
}

// addTopic makes a topic exist in a channel, for the collision paths.
func (z *fakeZulip) addTopic(streamID int64, names ...string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.channelTopics[streamID] = append(z.channelTopics[streamID], names...)
}

func newZulip() *fakeZulip {
	return &fakeZulip{
		bodies:        map[int64]string{},
		topics:        map[int64]string{},
		dms:           map[int64][]int64{},
		widgets:       map[int64]string{},
		uploads:       map[string][]byte{},
		uploadTypes:   map[string]string{},
		messages:      map[int64]zulipproto.Message{},
		users:         map[int64]zulipproto.User{humanID: {UserID: humanID, FullName: "Ada Lovelace"}},
		channelTopics: map[int64][]string{},
		downloads:     map[string]fakeUpload{},
		posted:        make(chan struct{}, 256),

		unreacted: make(chan struct{}, 256),
		typed:     make(chan struct{}, 256),
	}
}

// gate decides whether a send succeeds. Caller holds z.mu.
func (z *fakeZulip) gate(content string) error {
	if z.sendErr != nil {
		return z.sendErr
	}
	if z.sendHook != nil {
		return z.sendHook(content)
	}
	return nil
}

func (z *fakeZulip) signal() {
	select {
	case z.posted <- struct{}{}:
	default:
	}
}

func (z *fakeZulip) SendMessage(_ context.Context, _ int64, topic, content string) (int64, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if err := z.gate(content); err != nil {
		return 0, err
	}
	z.next++
	z.bodies[z.next] = content
	z.topics[z.next] = topic
	z.order = append(z.order, z.next)
	z.signal()
	return z.next, nil
}

// SendDirectMessage records the recipient set alongside the body, so
// a test can assert both that a DM went out and who it went to.
func (z *fakeZulip) SendDirectMessage(_ context.Context, userIDs []int64, content string) (int64, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	if err := z.gate(content); err != nil {
		return 0, err
	}
	z.next++
	z.bodies[z.next] = content
	z.dms[z.next] = append([]int64(nil), userIDs...)
	z.order = append(z.order, z.next)
	z.signal()
	return z.next, nil
}

// SendMessageWidget records the widget payload alongside the body. A
// server that refuses widgets is modelled with widgetErr, which is how
// the graceful-degradation path is driven.
func (z *fakeZulip) SendMessageWidget(ctx context.Context, streamID int64, topic, content, widget string) (int64, error) {
	if err := z.widgetGate(widget); err != nil {
		return 0, err
	}
	id, err := z.SendMessage(ctx, streamID, topic, content)
	z.recordWidget(id, err, widget)
	return id, err
}

func (z *fakeZulip) SendDirectMessageWidget(ctx context.Context, userIDs []int64, content, widget string) (int64, error) {
	if err := z.widgetGate(widget); err != nil {
		return 0, err
	}
	id, err := z.SendDirectMessage(ctx, userIDs, content)
	z.recordWidget(id, err, widget)
	return id, err
}

func (z *fakeZulip) widgetGate(widget string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if widget != "" && z.widgetErr != nil {
		return z.widgetErr
	}
	return nil
}

func (z *fakeZulip) recordWidget(id int64, err error, widget string) {
	if err != nil {
		return
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	z.widgets[id] = widget
}

// widget returns the widget_content sent with a message, "" if none.
func (z *fakeZulip) widget(id int64) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.widgets[id]
}

// EditMessage mirrors the server on the one rule that shapes the
// `!opts` design: a message carrying a widget REFUSES every content
// edit ("Widgets cannot be edited.", measured on Zulip 12.2). Without
// this the fake would happily accept an edit the real server rejects,
// and the tests would prove nothing.
func (z *fakeZulip) EditMessage(_ context.Context, id int64, content string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.editErr != nil {
		return z.editErr
	}
	if id != 0 && id == z.editErrFor {
		return errors.New("edit limit")
	}
	if z.widgets[id] != "" {
		return &zulipproto.APIError{Status: 400, Msg: "Widgets cannot be edited.", Code: "BAD_REQUEST"}
	}
	if _, ok := z.bodies[id]; !ok {
		return fmt.Errorf("no such message %d", id)
	}
	z.bodies[id] = content
	z.editN++
	z.signal()
	return nil
}

// DeleteMessage removes a message the way Zulip does when the realm
// allows it. deleteErr models a realm that does not (or a message past
// message_content_delete_limit_seconds).
func (z *fakeZulip) MoveMessage(_ context.Context, id int64, topic, mode string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.moveHook != nil {
		z.moveHook()
	}
	if z.moveErr != nil {
		return z.moveErr
	}
	z.moves = append(z.moves, fmt.Sprintf("%d:%s:%s", id, topic, mode))
	// A move is what GetMessage reports afterwards, exactly as on the
	// server: the rename path reads the anchor back to check it is
	// still in the topic it is renaming.
	if m, ok := z.messages[id]; ok {
		m.Topic = topic
		z.messages[id] = m
	}
	if _, ok := z.topics[id]; ok {
		z.topics[id] = topic
	}
	return nil
}

// moved returns the recorded topic moves, in order.
func (z *fakeZulip) moved() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return append([]string(nil), z.moves...)
}

// MoveMessageToChannel models the cross-channel move the archive
// control makes. Recorded in the same list as a topic move, with the
// destination channel in place of the topic, so a test can assert the
// ORDER of a move against everything else the relay did.
func (z *fakeZulip) MoveMessageToChannel(_ context.Context, id, streamID int64, topic, mode string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.moveHook != nil {
		z.moveHook()
	}
	if z.moveErr != nil {
		return z.moveErr
	}
	z.moves = append(z.moves, fmt.Sprintf("%d:->%d:%s:%s", id, streamID, topic, mode))
	if m, ok := z.messages[id]; ok {
		m.StreamID = streamID
		z.messages[id] = m
	}
	return nil
}

func (z *fakeZulip) DeleteTopic(_ context.Context, streamID int64, topic string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.topicDeleteErr != nil {
		return z.topicDeleteErr
	}
	z.topicDeletes = append(z.topicDeletes, fmt.Sprintf("%d:%s", streamID, topic))
	return nil
}

// deletedTopics returns the recorded topic deletions, in order.
func (z *fakeZulip) deletedTopics() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.Clone(z.topicDeletes)
}

func (z *fakeZulip) DeleteMessage(_ context.Context, id int64) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.deleteErr != nil {
		return z.deleteErr
	}
	if _, ok := z.bodies[id]; !ok {
		return &zulipproto.APIError{Status: 404, Msg: "Invalid message(s)", Code: "BAD_REQUEST"}
	}
	delete(z.bodies, id)
	delete(z.widgets, id)
	z.order = slices.DeleteFunc(z.order, func(x int64) bool { return x == id })
	return nil
}

func (z *fakeZulip) GetMessage(_ context.Context, id int64) (zulipproto.Message, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.gets = append(z.gets, id)
	if z.getErr != nil {
		return zulipproto.Message{}, z.getErr
	}
	if m, ok := z.messages[id]; ok {
		return m, nil
	}
	body, ok := z.bodies[id]
	if !ok {
		return zulipproto.Message{}, fmt.Errorf("no such message %d", id)
	}
	m := zulipproto.Message{ID: id, Content: body, SenderID: botID}
	if topic, ok := z.topics[id]; ok {
		m.StreamID, m.Topic = 4, topic
	}
	return m, nil
}

// UserByID plays GET /users/{id}. users holds the realm; anyone absent
// is "No such user", exactly as Zulip answers.
func (z *fakeZulip) UserByID(_ context.Context, id int64) (zulipproto.User, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.userGets = append(z.userGets, id)
	if u, ok := z.users[id]; ok {
		return u, nil
	}
	return zulipproto.User{}, &zulipproto.APIError{Status: 400, Msg: "No such user", Code: "BAD_REQUEST"}
}

func (z *fakeZulip) Upload(_ context.Context, filename, contentType string, r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	z.mu.Lock()
	defer z.mu.Unlock()
	if z.uploadEr != nil {
		return "", z.uploadEr
	}
	z.uploads[filename] = b
	z.uploadTypes[filename] = contentType
	return "/user_uploads/2/ab/" + filename, nil
}

// DownloadUpload plays the authenticated attachment endpoint. downloads
// is the store, keyed by upload path; a path that is not in it is a
// 404, exactly as the server answers for an attachment that has been
// deleted. downloadErr overrides everything, for the degraded path.
func (z *fakeZulip) DownloadUpload(ctx context.Context, path string, max int64) ([]byte, string, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.downloadGets = append(z.downloadGets, path)
	// The real client rides the caller's context, and "a superseded
	// turn stops downloading" is a claim about exactly that.
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if z.downloadErr != nil {
		return nil, "", z.downloadErr
	}
	f, ok := z.downloads[path]
	if !ok {
		return nil, "", &zulipproto.APIError{Status: 404, Msg: "Not Found"}
	}
	// The cap is the server-side behaviour that matters: the real
	// client reads at most max+1 bytes and refuses, returning nothing.
	if max > 0 && int64(len(f.data)) > max {
		return nil, "", fmt.Errorf("%w: %s", zulipproto.ErrUploadTooLarge, path)
	}
	return append([]byte(nil), f.data...), f.ctype, nil
}

// DownloadUploadTo is DownloadUpload with no cap.
func (z *fakeZulip) DownloadUploadTo(ctx context.Context, path string, w io.Writer) error {
	b, _, err := z.DownloadUpload(ctx, path, 0)
	if err == nil {
		_, err = w.Write(b)
	}
	return err
}

// TemporaryUpload plays the temporary-URL endpoint over the same
// store as DownloadUpload. tempBase is the realm root it answers under.
func (z *fakeZulip) TemporaryUpload(_ context.Context, path string) (string, int64, string, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.tempMinted++
	if z.downloadErr != nil {
		return "", 0, "", z.downloadErr
	}
	f, ok := z.downloads[path]
	if !ok {
		return "", 0, "", &zulipproto.APIError{Status: 404, Msg: "Not Found"}
	}
	base := z.tempBase
	if base == "" {
		base = "https://zulip.example"
	}
	return base + "/user_uploads/temporary/tok/" + strings.TrimPrefix(path, "/user_uploads/"), int64(len(f.data)), f.ctype, nil
}

// tempLinks is how many temporary URLs the relay asked for.
func (z *fakeZulip) tempLinks() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.tempMinted
}

// addUpload makes an attachment exist at an upload path.
func (z *fakeZulip) addUpload(path, ctype string, data []byte) {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.downloads[path] = fakeUpload{data: data, ctype: ctype}
}

// downloaded returns every upload path the relay fetched, in order.
func (z *fakeZulip) downloaded() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.Clone(z.downloadGets)
}

func (z *fakeZulip) AddReaction(_ context.Context, id int64, emoji string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.reactAdd = append(z.reactAdd, fmt.Sprintf("%d:%s", id, emoji))
	return z.reactErr
}

func (z *fakeZulip) RemoveReaction(_ context.Context, id int64, emoji string) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	z.reactDel = append(z.reactDel, fmt.Sprintf("%d:%s", id, emoji))
	select {
	case z.unreacted <- struct{}{}:
	default:
	}
	if z.reactDelErr != nil {
		return z.reactDelErr
	}
	return z.reactErr
}

// SetTyping records the typing indicator ops the relay raises. Quiet
// mode's whole liveness claim is about these, and about the fact that
// they are not messages.
func (z *fakeZulip) SetTyping(_ context.Context, op string, streamID int64, topic string, userIDs []int64) error {
	z.mu.Lock()
	defer z.mu.Unlock()
	target := fmt.Sprintf("%d:%s", streamID, topic)
	if len(userIDs) > 0 {
		target = fmt.Sprintf("dm%v", userIDs)
	}
	z.typing = append(z.typing, op+":"+target)
	select {
	case z.typed <- struct{}{}:
	default:
	}
	return z.typingErr
}

// typingOps returns the recorded typing ops, in order.
func (z *fakeZulip) typingOps() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return slices.Clone(z.typing)
}

func (z *fakeZulip) reactions() (added, removed []string) {
	z.mu.Lock()
	defer z.mu.Unlock()
	return append([]string(nil), z.reactAdd...), append([]string(nil), z.reactDel...)
}

// nextID is the last message id the fake handed out, i.e. how many
// messages were CREATED — which is what a push notification counts,
// unlike stored(), which cannot see a message that was deleted again.
func (z *fakeZulip) nextID() int64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.next
}

func (z *fakeZulip) stored() []string {
	z.mu.Lock()
	defer z.mu.Unlock()
	out := make([]string, 0, len(z.order))
	for _, id := range z.order {
		out = append(out, z.bodies[id])
	}
	return out
}

func (z *fakeZulip) body(id int64) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.bodies[id]
}

// edits reports how many message edits the relay has issued.
func (z *fakeZulip) edits() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.editN
}

// lastID and lastBody address the NEWEST surviving message.
//
// Tests must use them rather than a hard-coded id wherever they look at
// a finished turn: the relay re-posts a finished streamed chain as new
// messages and deletes the originals (see Handler.repostForNotify), so
// the id an answer streamed into is not the id it ends up in.
func (z *fakeZulip) lastID() int64 {
	z.mu.Lock()
	defer z.mu.Unlock()
	if len(z.order) == 0 {
		return 0
	}
	return z.order[len(z.order)-1]
}

func (z *fakeZulip) lastBody() string { return z.body(z.lastID()) }

func (z *fakeZulip) count() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return len(z.order)
}

// fakeAgent plays the ACP agent: it replays a scripted reply through
// whatever sink the session manager installed.
type fakeAgent struct {
	mu sync.Mutex
	// titleCap advertises sessionCapabilities.title; titles holds each
	// session's title, setTitles logs SetTitle calls, titleErr fails them.
	titleCap  bool
	titles    map[acp.SessionId]string
	setTitles []string
	titleErr  error
	// unwind, when set, holds a cancelled blocked prompt open until it
	// is closed — the agent still unwinding after session/cancel.
	unwind chan struct{}
	// inflight and maxInflight count concurrent Prompt calls.
	inflight, maxInflight int
	sink                  client.SessionUpdateSink
	chunks                []string
	thoughts              []string
	meta                  map[string]any
	stop                  acp.StopReason
	err                   error
	model                 string
	models                []client.ModelInfo
	agentCmds             []client.CommandInfo
	authMethods           []client.AuthMethod
	authResult            client.AuthResult
	authErr               error
	setModel              []string
	setErr                error
	prompts               []string
	// origins is the origin _meta each Prompt's context carried.
	origins []origin.Origin
	// imageCap is agentCapabilities.promptCapabilities.image, and
	// promptBlocks records the FULL block list of every prompt —
	// prompts above keeps only the text, which is exactly what an
	// attachment test cannot assert on.
	imageCap     bool
	promptBlocks [][]acp.ContentBlock
	// block, when non-nil, holds Prompt until closed — used to test
	// cancellation of an in-flight turn.
	block chan struct{}
	// hold, when non-nil, keeps Prompt running AFTER the chunks have
	// been emitted, so the coalescing watchdog gets a chance to
	// publish mid-turn.
	hold chan struct{}
	// entered is signalled when Prompt starts.
	entered chan struct{}
	// streamed is signalled once every chunk has been handed to the
	// sink, i.e. at the point where a streaming relay would already
	// have text pending. A quiet-mode test needs that instant to
	// assert "nothing has been published yet" without a sleep.
	streamed chan struct{}
	// during, when non-nil, runs inside Prompt — i.e. while the turn
	// is in flight. It stands in for an MCP tool call, which is the
	// only way the real agent reaches back into the relay mid-turn.
	during func()
	// deadlines records the deadline of the context each Prompt ran
	// under. It is how "this turn got a full bound, not the remainder
	// of one" is asserted without a sleep.
	deadlines []time.Time
	// info and stats back AgentInfo and SessionStats.
	info  client.AgentInfo
	stats map[acp.SessionId]client.SessionStats
	// perModel backs CurrentModel; SetModel writes it, as acp-kit does.
	perModel map[acp.SessionId]string
	// forks records every ForkSession call; forkErr fails them.
	forks   []forkCall
	forkErr error
	// forkAtErr fails only the forks with a non-empty at.
	forkAtErr error
	// noResume hides the list/resume caps a fork depends on; listed
	// and listErr back ListSessions.
	noResume bool
	listed   []client.SessionInfo
	listErr  error
	// leaf is the leaf id PromptTurn reports.
	leaf string
	// configSet records every SetConfigOption call as
	// "sid:id=value"; configErr fails them.
	configSet []string
	configErr error
	// updates are sent to the sink before the chunks: tool calls, for
	// the MCP Apps tests. exts backs Caps().Extensions; extCalls records
	// every ExtMethod call and extErr fails them.
	updates  []acp.SessionUpdate
	exts     map[string]json.RawMessage
	extCalls []string
	extErr   error
}

func (a *fakeAgent) SetConfigOption(_ context.Context, sid acp.SessionId, id, value string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.configErr != nil {
		return a.configErr
	}
	a.configSet = append(a.configSet, string(sid)+":"+id+"="+value)
	return nil
}

func (a *fakeAgent) configs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.configSet)
}

func (a *fakeAgent) PromptTurn(ctx context.Context, sid acp.SessionId, blocks []acp.ContentBlock) (client.TurnResult, error) {
	stop, err := a.Prompt(ctx, sid, blocks)
	a.mu.Lock()
	defer a.mu.Unlock()
	return client.TurnResult{Stop: stop, LeafID: a.leaf}, err
}

func (a *fakeAgent) ListSessions(context.Context, string) ([]client.SessionInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.listed, a.listErr
}

// forkCall is one recorded ForkSession call.
type forkCall struct {
	Cwd    string
	Parent acp.SessionId
	At     string
}

func (a *fakeAgent) ForkSession(_ context.Context, cwd string, parent acp.SessionId, at string, _ client.SessionUpdateSink) (acp.SessionId, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forks = append(a.forks, forkCall{Cwd: cwd, Parent: parent, At: at})
	if a.forkAtErr != nil && at != "" {
		return "", a.forkAtErr
	}
	if a.forkErr != nil {
		return "", a.forkErr
	}
	return "fork-of-" + parent, nil
}

func (a *fakeAgent) forked() []forkCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]forkCall(nil), a.forks...)
}

func newAgent(chunks ...string) *fakeAgent {
	return &fakeAgent{chunks: chunks, stop: acp.StopReasonEndTurn,
		entered: make(chan struct{}, 8), streamed: make(chan struct{}, 8)}
}

func (a *fakeAgent) Models() ([]client.ModelInfo, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.models, a.model
}

// SetModel records every model selection as "<sessionID>=<modelID>".
func (a *fakeAgent) SetModel(_ context.Context, sid acp.SessionId, modelID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.setErr != nil {
		return a.setErr
	}
	a.setModel = append(a.setModel, string(sid)+"="+modelID)
	if a.perModel == nil {
		a.perModel = map[acp.SessionId]string{}
	}
	a.perModel[sid] = modelID
	return nil
}

func (a *fakeAgent) CurrentModel(sid acp.SessionId) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	m, ok := a.perModel[sid]
	return m, ok
}

// AuthMethods and Authenticate satisfy the broker's Authenticator.
func (a *fakeAgent) AuthMethods() []client.AuthMethod {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.authMethods
}

func (a *fakeAgent) Authenticate(_ context.Context, _, _, _ string, _ bool) (client.AuthResult, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.authResult, a.authErr
}

// AvailableCommands is the agent's advertised catalog, which gates the
// passthrough allowlist.
func (a *fakeAgent) AvailableCommands() []client.CommandInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.agentCmds
}

// Caps is the agent's advertised capability set. imageCap is what
// inbound attachment ingestion consults before putting an image in
// front of the model.
func (a *fakeAgent) Caps() client.Caps {
	a.mu.Lock()
	defer a.mu.Unlock()
	return client.Caps{Image: a.imageCap, ListSessions: !a.noResume, ResumeSession: !a.noResume, Extensions: a.exts, SessionTitle: a.titleCap}
}

func (a *fakeAgent) SetTitle(_ context.Context, sid acp.SessionId, title string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.setTitles = append(a.setTitles, string(sid)+"="+title)
	if a.titleErr != nil {
		return "", a.titleErr
	}
	if a.titles == nil {
		a.titles = map[acp.SessionId]string{}
	}
	a.titles[sid] = title
	return title, nil
}

func (a *fakeAgent) SessionTitle(sid acp.SessionId) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, ok := a.titles[sid]
	return t, ok
}

func (a *fakeAgent) titleCalls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.setTitles...)
}

// AgentInfo and SessionStats play what the agent reported over ACP.
func (a *fakeAgent) AgentInfo() client.AgentInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.info
}

func (a *fakeAgent) SessionStats(sid acp.SessionId) (client.SessionStats, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	st, ok := a.stats[sid]
	return st, ok
}

func (a *fakeAgent) selections() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.setModel)
}

// prompted returns every prompt the agent has been handed, safely.
func (a *fakeAgent) prompted() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.prompts)
}

// promptedBlocks returns the full block list of every prompt.
func (a *fakeAgent) promptedBlocks() [][]acp.ContentBlock {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.promptBlocks)
}

func (a *fakeAgent) Prompt(ctx context.Context, _ acp.SessionId, blocks []acp.ContentBlock) (acp.StopReason, error) {
	a.mu.Lock()
	a.inflight++
	a.maxInflight = max(a.maxInflight, a.inflight)
	defer func() {
		a.mu.Lock()
		a.inflight--
		a.mu.Unlock()
	}()
	a.prompts = append(a.prompts, blocks[0].Text.Text)
	o, _ := origin.From(ctx)
	a.origins = append(a.origins, o)
	a.promptBlocks = append(a.promptBlocks, slices.Clone(blocks))
	if d, ok := ctx.Deadline(); ok {
		a.deadlines = append(a.deadlines, d)
	}
	sink, chunks, thoughts, meta := a.sink, a.chunks, a.thoughts, a.meta
	block, hold, stop, err, unwind := a.block, a.hold, a.stop, a.err, a.unwind
	streamed := a.streamed
	during := a.during
	updates := a.updates
	a.mu.Unlock()
	if during != nil {
		during()
	}
	for _, u := range updates {
		_ = sink.OnUpdate(ctx, acp.SessionNotification{Update: u})
	}
	select {
	case a.entered <- struct{}{}:
	default:
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			if unwind != nil {
				<-unwind
			}
			return "", ctx.Err()
		}
	}
	for _, th := range thoughts {
		_ = sink.OnUpdate(ctx, thoughtNotification(th, meta))
	}
	for _, c := range chunks {
		if err := sink.OnUpdate(ctx, chunkNotification(c, meta)); err != nil {
			return "", err
		}
	}
	select {
	case streamed <- struct{}{}:
	default:
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return stop, err
}

func chunkNotification(text string, meta map[string]any) acp.SessionNotification {
	return acp.SessionNotification{
		Meta: testMeta(meta),
		Update: acp.SessionUpdate{
			AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.TextBlock(text)},
		},
	}
}

func thoughtNotification(text string, meta map[string]any) acp.SessionNotification {
	return acp.SessionNotification{
		Meta: testMeta(meta),
		Update: acp.SessionUpdate{
			AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{Content: acp.TextBlock(text)},
		},
	}
}

// fakeSessions plays acp-kit's state.Manager.
type fakeSessions struct {
	mu       sync.Mutex
	agent    *fakeAgent
	dir      string
	sessions map[string]*state.Session
	created  map[string]int
	err      error
	pending  string
	cancels  []string
	lastUsed time.Time
	adopted  map[string]acp.SessionId
	adoptErr error
}

func newSessions(t *testing.T, a *fakeAgent) *fakeSessions {
	t.Helper()
	return &fakeSessions{agent: a, dir: t.TempDir(), sessions: map[string]*state.Session{}, created: map[string]int{}}
}

func (s *fakeSessions) GetOrCreate(_ context.Context, key string, sink client.SessionUpdateSink) (*state.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	s.agent.mu.Lock()
	s.agent.sink = sink
	s.agent.mu.Unlock()
	if sess, ok := s.sessions[key]; ok {
		return sess, nil
	}
	cwd := filepath.Join(s.dir, key)
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		return nil, err
	}
	// A re-created session gets a NEW session id, exactly as acp-kit
	// does after idle GC reaps one. The first creation keeps the plain
	// form so tests can name it.
	sid := "sid-" + key
	if n := s.created[key]; n > 0 {
		sid = fmt.Sprintf("%s#%d", sid, n)
	}
	s.created[key]++
	sess := &state.Session{Key: key, SessionID: acp.SessionId(sid), Cwd: cwd}
	s.sessions[key] = sess
	return sess, nil
}

func (s *fakeSessions) Touch(*state.Session) {}

// Live reports the fake's session for key; lastUsed is s.lastUsed.
func (s *fakeSessions) Live(key string) (acp.SessionId, time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[key]
	if !ok {
		return "", time.Time{}, false
	}
	return sess.SessionID, s.lastUsed, true
}

func (s *fakeSessions) StateDir() string { return s.dir }

func (s *fakeSessions) SavedSession(key string) acp.SessionId {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adopted[key]
}

func (s *fakeSessions) AdoptSession(key string, sid acp.SessionId) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.adoptErr != nil {
		return s.adoptErr
	}
	if s.adopted == nil {
		s.adopted = map[string]acp.SessionId{}
	}
	s.adopted[key] = sid
	return nil
}

func (s *fakeSessions) Cancel(_ context.Context, key string) {
	s.mu.Lock()
	s.cancels = append(s.cancels, key)
	s.mu.Unlock()
}

func (s *fakeSessions) TakePendingSystemPrompt(*state.Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending
	s.pending = ""
	return p
}

// --- harness -------------------------------------------------------------

type harness struct {
	h     *Handler
	z     *fakeZulip
	a     *fakeAgent
	s     *fakeSessions
	j     *journal.Journal
	jdir  string
	logs  []string
	logMu sync.Mutex
	// timer is the reaction debounce, fired by hand: a coalescing
	// window proved by sleeping would be exactly the flaky test
	// AGENTS.md forbids. batches carries the size of each coalesced
	// burst at the instant its turn is claimed.
	timer   chan time.Time
	batches chan int
	// atimer is the archive-confirmation expiry, fired by hand like
	// timer. It is a SEPARATE channel because both waits go through
	// Config.After: sharing one would let a reaction flush consume the
	// archive's expiry, or the other way round, and the test would
	// hang on whichever lost.
	atimer chan time.Time
	// expired carries the conv-id of each armed archive confirmation
	// that lapsed. Set by archiveHarness; nil elsewhere.
	expired chan string
}

// breakJournal makes every subsequent journal write fail, by removing
// write permission from the directory holding it. Used to drive the
// persistence-failure branches without reaching into the package.
func (hh *harness) breakJournal(t *testing.T) {
	t.Helper()
	if err := os.Chmod(hh.jdir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(hh.jdir, 0o700) })
}

func newHarness(t *testing.T, agent *fakeAgent, tune func(*Config)) *harness {
	t.Helper()
	z := newZulip()
	sess := newSessions(t, agent)
	jdir := t.TempDir()
	j, err := journal.Open(filepath.Join(jdir, "journal.json"))
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	hh := &harness{z: z, a: agent, s: sess, j: j, jdir: jdir,
		timer: make(chan time.Time), atimer: make(chan time.Time), batches: make(chan int, 16)}
	cfg := Config{
		Client:         z,
		Agent:          agent,
		Sessions:       sess,
		Journal:        j,
		BotUserID:      botID,
		BotFullName:    botName,
		Channels:       channels.New(channels.Config{Explicit: map[int64]string{4: "fleet"}}),
		EditInterval:   time.Millisecond,
		SilentSentinel: "<<SILENT>>",
		RepostOnClose:  true,
		After: func(d time.Duration) <-chan time.Time {
			if d == archiveConfirmTTL {
				return hh.atimer
			}
			return hh.timer
		},
		// The echo of the relay's own message never comes in the
		// harness, so the echo wait ends at once by default.
		EchoAfter: func(time.Duration) <-chan time.Time {
			c := make(chan time.Time)
			close(c)
			return c
		},
		OnReactionBatch: func(_ string, n int) {
			select {
			case hh.batches <- n:
			default:
			}
		},
		Logf: func(format string, args ...any) {
			hh.logMu.Lock()
			hh.logs = append(hh.logs, fmt.Sprintf(format, args...))
			hh.logMu.Unlock()
		},
	}
	if tune != nil {
		tune(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	hh.h = h
	return hh
}

// deliver feeds a channel message and waits for the turn to finish.
func (hh *harness) deliver(t *testing.T, topic, content string) {
	t.Helper()
	hh.deliverAs(t, humanID, topic, content)
}

// turnWait bounds how long deliver waits for a turn. It is a hang
// guard, not a measurement: a passing turn returns at once, and a turn
// that decodes and downscales an image under -race on a loaded 2-core
// host can take far longer than 10s. A shorter bound failed those tests
// at random.
const turnWait = 2 * time.Minute

func (hh *harness) deliverAs(t *testing.T, sender int64, topic, content string) {
	t.Helper()
	hh.h.Handle(context.Background(), channelEvent(sender, topic, content))
	ctx, cancel := context.WithTimeout(context.Background(), turnWait)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("turn did not finish: %v", err)
	}
}

// loggedCount counts the log lines containing sub. Used where "logged
// exactly once" is the property under test.
func (hh *harness) loggedCount(sub string) int {
	hh.logMu.Lock()
	defer hh.logMu.Unlock()
	n := 0
	for _, l := range hh.logs {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

func (hh *harness) logged(sub string) bool {
	hh.logMu.Lock()
	defer hh.logMu.Unlock()
	for _, l := range hh.logs {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

func mention(rest string) string { return "@**" + botName + "** " + rest }

// --- construction --------------------------------------------------------

func TestNewValidation(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("want error on missing dependencies")
	}
	z := newZulip()
	a := newAgent()
	s := newSessions(t, a)
	j, err := journal.Open(filepath.Join(t.TempDir(), "j.json"))
	if err != nil {
		t.Fatalf("journal: %v", err)
	}
	if _, err := New(Config{Client: z, Agent: a, Sessions: s, Journal: j}); err == nil {
		t.Fatal("want error on missing channel allowlist")
	}
	set := channels.New(channels.Config{Explicit: map[int64]string{4: "fleet"}})
	h, err := New(Config{Client: z, Agent: a, Sessions: s, Journal: j, Channels: set})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if h.cfg.NoProgressTimeout != 2*time.Minute || h.cfg.ZulipCallTimeout != 2*time.Minute ||
		h.cfg.TurnCeiling != 0 || h.cfg.EditInterval != 300*time.Millisecond {
		t.Fatalf("defaults not applied: %+v", h.cfg)
	}
	h.cfg.Logf("smoke %d", 1) // default no-op logger must be callable
	if h.sealMarker() != rollover.DefaultSealMarker {
		t.Fatalf("seal marker = %q", h.sealMarker())
	}
	h2, err := New(Config{Client: z, Agent: a, Sessions: s, Journal: j, Channels: set, SealMarker: "~fin~"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if h2.sealMarker() != "~fin~" {
		t.Fatalf("seal marker = %q", h2.sealMarker())
	}
}

// --- gating --------------------------------------------------------------

func TestSelfAuthoredMessageIsRefused(t *testing.T) {
	hh := newHarness(t, newAgent("should never run"), nil)
	// The relay's own message, WITH a mention of itself and in an
	// allowed channel: the self-guard runs first and unconditionally.
	hh.deliverAs(t, botID, "loop", mention("do it again"))
	if hh.z.count() != 0 {
		t.Fatal("relay answered its own message — self-loop")
	}
	if len(hh.j.Convs()) != 0 {
		t.Fatal("self-authored message created a conversation")
	}
}

func TestGatingDrops(t *testing.T) {
	cases := []struct {
		name string
		ev   zulipproto.Message
	}{
		{"direct message", zulipproto.Message{SenderID: humanID, Type: "private", Content: mention("hi"), StreamID: 4, Topic: "t"}},
		{"other channel", zulipproto.Message{SenderID: humanID, Type: "stream", Content: mention("hi"), StreamID: 99, Topic: "t"}},
		{"empty text", zulipproto.Message{SenderID: humanID, Type: "stream", Content: "   ", StreamID: 4, Topic: "t"}},
		{"no mention, unknown topic", zulipproto.Message{SenderID: humanID, Type: "stream", Content: "just chatting", StreamID: 4, Topic: "t"}},
	}
	for _, c := range cases {
		hh := newHarness(t, newAgent("nope"), nil)
		m := c.ev
		hh.h.Handle(context.Background(), zulipproto.Event{Type: zulipproto.EventMessage, Message: &m})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := hh.h.WaitIdle(ctx); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		cancel()
		if hh.z.count() != 0 {
			t.Fatalf("%s: relay answered anyway", c.name)
		}
	}
	// A nil message payload and an unknown event type are both no-ops.
	hh := newHarness(t, newAgent("nope"), nil)
	hh.h.Handle(context.Background(), zulipproto.Event{Type: zulipproto.EventMessage})
	hh.h.Handle(context.Background(), zulipproto.Event{Type: "reaction"})
	if hh.z.count() != 0 {
		t.Fatal("relay answered a malformed event")
	}
}

func TestUserAllowlist(t *testing.T) {
	hh := newHarness(t, newAgent("hello"), func(c *Config) {
		c.AllowedUsers = map[int64]struct{}{42: {}}
	})
	hh.deliverAs(t, humanID, "t", mention("hi"))
	if hh.z.count() != 0 {
		t.Fatal("relay answered a user outside the allowlist")
	}
	if !hh.logged("not allowed") {
		t.Fatal("expected an allowlist log")
	}
	hh.deliverAs(t, 42, "t", mention("hi"))
	if hh.z.count() != 1 {
		t.Fatal("allowlisted user was not answered")
	}
}

func TestMentionVariants(t *testing.T) {
	for _, form := range []string{
		"@**fir-relay**",
		"@**fir-relay|9**",
		"@_**fir-relay**_",
		"@_**fir-relay|9**_",
	} {
		hh := newHarness(t, newAgent("ok"), nil)
		hh.deliver(t, "t-"+form, form+" ping")
		if hh.z.count() != 1 {
			t.Fatalf("mention form %q was not recognised", form)
		}
		// The addressing syntax is stripped; the sender is NOT named
		// (it travels as origin _meta).
		if got := hh.a.prompts[0]; got != "ping" {
			t.Fatalf("prompt = %q", got)
		}
	}
	// A message that is ONLY a mention still reaches the agent rather
	// than becoming an empty prompt.
	hh := newHarness(t, newAgent("ok"), nil)
	hh.deliver(t, "bare", "@**fir-relay**")
	if got := hh.a.prompts[0]; got != "@**fir-relay**" {
		t.Fatalf("bare mention prompt = %q", got)
	}
	// With no bot name configured nothing can be a mention.
	hh2 := newHarness(t, newAgent("ok"), func(c *Config) { c.BotFullName = "" })
	hh2.deliver(t, "t", "@**fir-relay** hi")
	if hh2.z.count() != 0 {
		t.Fatal("mention matched with no bot name configured")
	}
}

// --- the happy path ------------------------------------------------------

func TestAddressedTurnStreamsAndAnswers(t *testing.T) {
	agent := newAgent("Hello, ", "world.")
	agent.model = "anthropic/claude-sonnet-4"
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "session: greet", mention("say hello"))

	if hh.z.count() != 1 {
		t.Fatalf("expected exactly one message, got %d", hh.z.count())
	}
	body := hh.z.lastBody()
	// The answer body comes first; the status line signs it at the very
	// end, in italics after a blank line.
	if body != "Hello, world.\n\n*🏛️ sonnet-4*" {
		t.Fatalf("body = %q", body)
	}
	// A conversation was recorded, and its tail was cleared when the
	// turn completed.
	convs := hh.j.Convs()
	if len(convs) != 1 || convs[0].Topic != "session: greet" || convs[0].StreamID != 4 {
		t.Fatalf("journal = %+v", convs)
	}
	if len(hh.j.OpenTails()) != 0 {
		t.Fatal("tail not cleared after a completed turn")
	}
}

// TestStatusFooterSurvivesTheRepost pins the Zulip-specific hazard.
//
// This surface does not stream: it posts a "Thinking…" placeholder and
// EDITS it, and then — with repost_on_close — deletes the whole chain
// and re-posts it as new messages so the push notification carries the
// answer. The footer therefore has to be part of the message BODY
// before the final flush: appended after Close it would never be
// written, and appended by the repost path it would be doubled.
func TestStatusFooterSurvivesTheRepost(t *testing.T) {
	agent := newAgent("Hello, ", "world.")
	agent.model = "anthropic/claude-opus-4-5-20251001"
	agent.meta = map[string]any{
		statusline.ExtensionID: map[string]any{"mood": "steady", "plan": "2/5"},
	}
	hh := newHarness(t, agent, nil) // RepostOnClose is on by default here
	hh.deliver(t, "t", mention("hi"))

	const footer = "\n\n*🏛️ opus-4.5 • steady • 2/5*"
	// Exactly once across everything the surface ever saw — the
	// re-posted copy carries it, the retracted original is gone.
	if n := strings.Count(strings.Join(hh.z.stored(), "\x00"), footer); n != 1 {
		t.Fatalf("footer count = %d, want 1, in %q", n, hh.z.stored())
	}
	if got := hh.z.lastBody(); got != "Hello, world."+footer {
		t.Fatalf("re-posted body = %q", got)
	}
	// The placeholder it was edited over left nothing behind.
	if strings.Contains(hh.z.lastBody(), "Thinking") {
		t.Fatalf("placeholder survived into the answer: %q", hh.z.lastBody())
	}
}

// TestStatusFooterNamesEachSessionsModel: one agent serves every
// conversation, so Models' current is whichever session was opened
// last. The footer must name the model of the session serving the
// turn, and fall back to Models' current only when that is unknown.
func TestStatusFooterNamesEachSessionsModel(t *testing.T) {
	agent := newAgent("ok")
	agent.model = "anthropic/claude-opus-5"
	hh := newHarness(t, agent, nil)

	hh.deliver(t, "a", mention("hi"))
	if got := hh.z.lastBody(); !strings.HasSuffix(got, "*🏛️ opus-5*") {
		t.Fatalf("unknown session model must fall back to Models: %q", got)
	}
	hh.deliver(t, "b", mention("hi"))
	var sa, sb acp.SessionId
	for _, c := range hh.j.Convs() {
		switch c.Topic {
		case "a":
			sa = "sid-" + acp.SessionId(c.ID)
		case "b":
			sb = "sid-" + acp.SessionId(c.ID)
		}
	}
	agent.mu.Lock()
	agent.perModel = map[acp.SessionId]string{sa: "anthropic/claude-opus-5-5", sb: "anthropic/claude-opus-5"}
	agent.mu.Unlock()

	hh.deliver(t, "a", mention("again"))
	if got := hh.z.lastBody(); !strings.HasSuffix(got, "*🏛️ opus-5.5*") {
		t.Fatalf("conversation a footer = %q", got)
	}
	hh.deliver(t, "b", mention("again"))
	if got := hh.z.lastBody(); !strings.HasSuffix(got, "*🏛️ opus-5*") {
		t.Fatalf("conversation b footer = %q", got)
	}
}

// TestStatusFooterNotOnErrorTurns: a failed turn is reported, not
// signed. failTurn closes the splitter on its own path, which is what
// keeps the footer off it.
func TestStatusFooterNotOnErrorTurns(t *testing.T) {
	agent := newAgent("partial")
	agent.model = "anthropic/claude-opus-4-5-20251001"
	agent.err = errors.New("model exploded")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "model exploded") {
		t.Fatalf("error not reported: %q", all)
	}
	if strings.Contains(all, "opus-4.5") {
		t.Fatalf("error turn must not carry a status footer: %q", all)
	}
}

// TestStatusFooterFollowsTheStoppedNote keeps the footer LAST: the
// outbox links and the "(stopped: …)" note are part of the answer, so
// the signature goes below them.
func TestStatusFooterFollowsTheStoppedNote(t *testing.T) {
	agent := newAgent("truncated")
	agent.model = "openai/gpt-5-codex"
	agent.stop = acp.StopReasonMaxTokens
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	if got := hh.z.lastBody(); got != "truncated\n\n*(stopped: max_tokens)*\n\n*🌐 gpt-5-codex*" {
		t.Fatalf("body = %q", got)
	}
}

func TestFollowUpReusesTheSameSession(t *testing.T) {
	agent := newAgent("first")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "session: memory", mention("remember ZEBRA"))
	convID := hh.j.Convs()[0].ID

	// A follow-up with no mention: the topic is engaged, so it is
	// answered, and it must land on the SAME session key.
	agent.mu.Lock()
	agent.chunks = []string{"ZEBRA"}
	agent.mu.Unlock()
	hh.deliver(t, "session: memory", "what was the codeword?")

	if got := len(hh.s.sessions); got != 1 {
		t.Fatalf("%d sessions created, want 1", got)
	}
	if _, ok := hh.s.sessions[convID]; !ok {
		t.Fatalf("session key is not the conv-id: %v", hh.s.sessions)
	}
	if len(hh.j.Convs()) != 1 {
		t.Fatalf("journal grew: %+v", hh.j.Convs())
	}
}

func TestNewTopicIsANewSession(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.deliver(t, "session: one", mention("hi"))
	hh.deliver(t, "session: two", mention("hi"))
	if len(hh.s.sessions) != 2 {
		t.Fatalf("%d sessions, want 2 independent ones", len(hh.s.sessions))
	}
	convs := hh.j.Convs()
	if len(convs) != 2 || convs[0].ID == convs[1].ID {
		t.Fatalf("conversations = %+v", convs)
	}
}

// TestSameTopicInTwoChannelsAreTwoSessions pins that the conv-key is
// (stream_id, topic), never topic alone.
func TestSameTopicInTwoChannelsAreTwoSessions(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), func(c *Config) {
		c.Channels = channels.New(channels.Config{Explicit: map[int64]string{4: "fleet", 5: "ops"}})
	})
	for _, stream := range []int64{4, 5} {
		hh.h.Handle(context.Background(), zulipproto.Event{
			Type: zulipproto.EventMessage,
			Message: &zulipproto.Message{
				SenderID: humanID, SenderName: "Kfet", Content: mention("hi"),
				StreamID: stream, Topic: "standup", Type: "stream",
			},
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := hh.h.WaitIdle(ctx); err != nil {
			t.Fatalf("WaitIdle: %v", err)
		}
		cancel()
	}
	if len(hh.s.sessions) != 2 {
		t.Fatalf("%d sessions, want 2", len(hh.s.sessions))
	}
}

// TestFollowedChannelSetGatesAtRuntime is the end of the "*" story
// inside the handler: the allowlist is consulted per event, so a
// channel the bot is subscribed to mid-run starts being served, and an
// unsubscribe stops it — with no restart and no config edit.
func TestFollowedChannelSetGatesAtRuntime(t *testing.T) {
	set := channels.New(channels.Config{Follow: true})
	hh := newHarness(t, newAgent("ok"), func(c *Config) { c.Channels = set })
	const sandbox = int64(2)

	send := func() {
		t.Helper()
		hh.h.Handle(context.Background(), zulipproto.Event{
			Type: zulipproto.EventMessage,
			Message: &zulipproto.Message{
				SenderID: humanID, SenderName: "Kfet", Content: mention("hi"),
				StreamID: sandbox, Topic: "runtime", Type: "stream",
			},
		})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := hh.h.WaitIdle(ctx); err != nil {
			t.Fatalf("WaitIdle: %v", err)
		}
	}

	// Not subscribed yet: silence.
	send()
	if n := hh.z.count(); n != 0 {
		t.Fatalf("answered in an unserved channel (%d messages)", n)
	}

	sub := zulipproto.Event{
		Type: zulipproto.EventSubscription, Op: "add",
		Subscriptions: []zulipproto.Stream{{StreamID: sandbox, Name: "sandbox"}},
	}
	set.Apply(sub)
	send()
	if hh.z.count() == 0 {
		t.Fatal("no answer after the bot was subscribed at runtime")
	}
	if !hh.logged("in #sandbox") {
		t.Fatal("channel name missing from the new-conversation log")
	}

	// Unsubscribe: the topic is engaged, but the channel is gone, so
	// even a follow-up must be dropped.
	sub.Op = "remove"
	set.Apply(sub)
	before := hh.z.count()
	send()
	if hh.z.count() != before {
		t.Fatal("answered after the bot was unsubscribed")
	}
}

// TestAmbientChannelEngagesWithoutMention: in an ambient channel the
// opening message of a fresh topic summons the relay with no
// @-mention, exactly like a DM. The control case (same message, a
// non-ambient channel) stays silent.
func TestAmbientChannelEngagesWithoutMention(t *testing.T) {
	// Ambient: channel 4 engages on a bare message.
	amb := newHarness(t, newAgent("ok"), func(c *Config) {
		c.Channels = channels.New(channels.Config{
			Explicit: map[int64]string{4: "chan-a"},
			Ambient:  map[int64]string{4: "chan-a"},
		})
	})
	amb.deliver(t, "fresh topic", "hey") // no mention, never-seen topic
	if amb.z.count() == 0 {
		t.Fatal("ambient channel stayed silent on a bare opening message")
	}

	// Control: default harness (channel 4 not ambient) drops the same
	// bare opening message.
	ctrl := newHarness(t, newAgent("ok"), nil)
	ctrl.h.Handle(context.Background(), channelEvent(humanID, "fresh topic", "hey"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ctrl.h.WaitIdle(ctx)
	if ctrl.z.count() != 0 {
		t.Fatal("non-ambient channel answered a bare message with no mention")
	}
}

func TestSystemPromptIsInlinedOnce(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.s.pending = "SYSTEM RULES"
	hh.deliver(t, "t", mention("hi"))
	if got := hh.a.prompts[0]; !strings.HasPrefix(got, "SYSTEM RULES\n\n") {
		t.Fatalf("prompt = %q", got)
	}
	hh.deliver(t, "t", "follow up")
	if got := hh.a.prompts[1]; strings.Contains(got, "SYSTEM RULES") {
		t.Fatalf("system prompt re-inlined: %q", got)
	}
}

// --- ambient / abstain ---------------------------------------------------

func TestAmbientAbstainPostsNothing(t *testing.T) {
	agent := newAgent("hello")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	posted := hh.z.count()

	agent.mu.Lock()
	agent.chunks = []string{"<<SILENT>>"}
	agent.mu.Unlock()
	hh.deliver(t, "t", "some chatter not aimed at the bot")

	if hh.z.count() != posted {
		t.Fatalf("abstained turn posted a message: %v", hh.z.stored())
	}
	if !hh.logged("abstained") {
		t.Fatal("expected an abstain log")
	}
	// The prompt still reached the agent, so it stays caught up.
	if len(agent.prompts) != 2 {
		t.Fatalf("prompts = %v", agent.prompts)
	}
}

func TestAmbientAnswerIsPostedInOneMessage(t *testing.T) {
	agent := newAgent("first")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))

	agent.mu.Lock()
	agent.chunks = []string{"a real ", "answer"}
	agent.thoughts = []string{"pondering"}
	agent.mu.Unlock()
	hh.deliver(t, "t", "and what about X?")

	if hh.z.count() != 2 {
		t.Fatalf("expected a second message, got %d", hh.z.count())
	}
	body := hh.z.lastBody()
	if !strings.Contains(body, "a real answer") {
		t.Fatalf("body = %q", body)
	}
	// Thoughts are force-hidden on the abstain path: one that reached
	// the surface before the verdict could not be retracted.
	if strings.Contains(body, "pondering") {
		t.Fatalf("thought leaked past the abstain verdict: %q", body)
	}
	// The placeholder that went up mid-turn is the SAME message the
	// answer landed in — it is edited, never appended to.
	if strings.Contains(body, "Thinking") {
		t.Fatalf("placeholder survived into the answer: %q", body)
	}
}

// TestAmbientWithoutSentinelStreams: with no sentinel configured there
// is no abstain verdict to wait for, so ambient turns stream like
// addressed ones.
func TestAmbientWithoutSentinelStreams(t *testing.T) {
	agent := newAgent("streamed")
	hh := newHarness(t, agent, func(c *Config) { c.SilentSentinel = "" })
	hh.deliver(t, "t", mention("hi"))
	hh.deliver(t, "t", "follow up")
	if hh.z.count() != 2 {
		t.Fatalf("messages = %d", hh.z.count())
	}
}

// --- rollover through the handler ---------------------------------------

func TestLongAnswerRollsOverWithNoTextLost(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&sb, "line %03d of a very long answer\n", i)
	}
	full := sb.String()
	agent := newAgent(full)
	hh := newHarness(t, agent, func(c *Config) { c.Budget = 500 })
	hh.deliver(t, "long", mention("write a lot"))

	if hh.z.count() < 3 {
		t.Fatalf("expected 3+ messages, got %d", hh.z.count())
	}
	// Reconstruct: strip the decorations and assert nothing was lost.
	var got strings.Builder
	bodies := hh.z.stored()
	for i, b := range bodies {
		b = strings.TrimSuffix(b, rollover.DefaultSealMarker)
		if i > 0 {
			b = strings.TrimPrefix(b, rollover.DefaultContMarker)
		}
		got.WriteString(b)
	}
	if !strings.Contains(got.String(), full) {
		t.Fatalf("text was lost in rollover: reconstructed %d chars, agent wrote %d",
			len(got.String()), len(full))
	}
	// Every message respects the budget, in code points.
	for i, b := range bodies {
		if n := len([]rune(b)); n > 500 {
			t.Fatalf("message %d is %d code points", i, n)
		}
	}
}

// --- errors --------------------------------------------------------------

func TestSplitterConfigError(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), func(c *Config) {
		c.Budget = 50 // too small for the markers
	})
	hh.deliver(t, "t", mention("hi"))
	if hh.z.count() != 0 {
		t.Fatal("a broken splitter must not post")
	}
	if !hh.logged("splitter") {
		t.Fatal("expected a splitter error log")
	}
}

func TestSessionCreationErrorIsReported(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.s.err = errors.New("agent is dead")
	hh.deliver(t, "t", mention("hi"))
	// The placeholder is resolved into an error rather than left
	// hanging forever.
	if got := hh.z.body(1); !strings.Contains(got, "agent is dead") {
		t.Fatalf("body = %q", got)
	}
	if len(hh.j.OpenTails()) != 0 {
		t.Fatal("tail not cleared after a failed turn")
	}
}

func TestPromptErrorIsReported(t *testing.T) {
	agent := newAgent("partial")
	agent.err = errors.New("model exploded")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	if got := hh.z.body(1); !strings.Contains(got, "model exploded") {
		t.Fatalf("body = %q", got)
	}
	if !hh.logged("failed") {
		t.Fatal("expected a turn-failure log")
	}
}

func TestAbstainPromptErrorIsReported(t *testing.T) {
	agent := newAgent("first")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	agent.mu.Lock()
	agent.err = errors.New("ambient boom")
	agent.mu.Unlock()
	hh.deliver(t, "t", "follow up")
	if !strings.Contains(strings.Join(hh.z.stored(), "\n"), "ambient boom") {
		t.Fatalf("stored = %v", hh.z.stored())
	}
}

func TestPlaceholderPostFailureIsNonFatal(t *testing.T) {
	hh := newHarness(t, newAgent("answer"), nil)
	hh.z.mu.Lock()
	hh.z.sendErr = errors.New("zulip down")
	hh.z.mu.Unlock()
	hh.deliver(t, "t", mention("hi"))
	if !hh.logged("placeholder post failed") {
		t.Fatal("expected a placeholder log")
	}
}

func TestStopReasonIsSurfaced(t *testing.T) {
	agent := newAgent("partial answer")
	agent.stop = acp.StopReasonMaxTokens
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))
	if got := hh.z.lastBody(); !strings.Contains(got, "stopped: max_tokens") {
		t.Fatalf("body = %q", got)
	}
}

func TestTailTrackingErrorsAreLogged(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.deliver(t, "t", mention("hi"))
	// A journal that no longer knows the conversation makes both tail
	// writes fail; neither may escalate.
	hh.h.trackTail("nosuchconv", mustSplitter(t, hh.z))
	hh.h.clearTail("nosuchconv")
	if !hh.logged("recording tail") || !hh.logged("clearing tail") {
		t.Fatalf("expected tail logs, got %v", hh.logs)
	}
}

func mustSplitter(t *testing.T, z *fakeZulip) *rollover.Splitter {
	t.Helper()
	s, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	if err := s.Start(context.Background(), "placeholder"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return s
}

// --- cancellation --------------------------------------------------------

// TestFollowUpCancelsTheRunningTurn: a new message in the same topic
// supersedes whatever is still generating there.
func TestFollowUpCancelsTheRunningTurn(t *testing.T) {
	agent := newAgent("late answer")
	agent.block = make(chan struct{})
	hh := newHarness(t, agent, nil)

	msg := func(text string) zulipproto.Event {
		return zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: text,
			StreamID: 4, Topic: "busy", Type: "stream",
		}}
	}
	hh.h.Handle(context.Background(), msg(mention("do something slow")))
	<-agent.entered // the first turn is genuinely in flight

	// The second message cancels it. Unblock so the cancelled Prompt
	// can observe its context and return.
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), msg("actually, do this instead"))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	hh.s.mu.Lock()
	cancels := len(hh.s.cancels)
	hh.s.mu.Unlock()
	if cancels != 1 {
		t.Fatalf("session cancel issued %d times, want 1", cancels)
	}
}

func TestWaitIdleRespectsContext(t *testing.T) {
	agent := newAgent("slow")
	agent.block = make(chan struct{})
	hh := newHarness(t, agent, nil)
	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("wait"),
			StreamID: 4, Topic: "t", Type: "stream",
		},
	})
	<-agent.entered
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hh.h.WaitIdle(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitIdle = %v", err)
	}
	close(agent.block)
	done, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dcancel()
	_ = hh.h.WaitIdle(done)
}

// --- topic rename --------------------------------------------------------

func TestTopicRenameKeepsTheSession(t *testing.T) {
	agent := newAgent("ok")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "untitled", mention("start"))
	convID := hh.j.Convs()[0].ID

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventUpdateMessage, StreamID: 4,
		OrigTopic: "untitled", Topic: "session: the real task",
	})
	if !hh.logged("session " + convID + " follows it") {
		t.Fatalf("rename not logged: %v", hh.logs)
	}
	// The next message in the RENAMED topic continues the same session.
	hh.deliver(t, "session: the real task", "carry on")
	if len(hh.s.sessions) != 1 {
		t.Fatalf("rename orphaned the session: %v", hh.s.sessions)
	}
	if _, ok := hh.s.sessions[convID]; !ok {
		t.Fatal("conv-id changed across a rename")
	}
}

func TestRenameEventsThatDoNothing(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.deliver(t, "topic", mention("hi"))
	events := []zulipproto.Event{
		{Type: zulipproto.EventUpdateMessage, StreamID: 4, OrigTopic: "", Topic: "x"},
		{Type: zulipproto.EventUpdateMessage, StreamID: 4, OrigTopic: "x", Topic: ""},
		{Type: zulipproto.EventUpdateMessage, StreamID: 4, OrigTopic: "x", Topic: "x"},
		{Type: zulipproto.EventUpdateMessage, StreamID: 99, OrigTopic: "topic", Topic: "y"},
		{Type: zulipproto.EventUpdateMessage, StreamID: 4, OrigTopic: "unknown", Topic: "y"},
	}
	for _, ev := range events {
		hh.h.Handle(context.Background(), ev)
	}
	if c, ok := hh.j.Lookup(journal.Channel(4, "topic")); !ok || c.Topic != "topic" {
		t.Fatalf("a no-op rename disturbed the journal: %+v", hh.j.Convs())
	}
}

func TestRenameJournalErrorIsLogged(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.deliver(t, "topic", mention("hi"))
	// Break the journal's backing store so the rename cannot persist.
	hh.breakJournal(t)
	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventUpdateMessage, StreamID: 4,
		OrigTopic: "topic", Topic: "renamed",
	})
	if !hh.logged("topic move") {
		t.Fatalf("expected a rename-failure log, got %v", hh.logs)
	}
}

func TestConversationAllocationErrorIsLogged(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	hh.breakJournal(t)
	hh.deliver(t, "brand new", mention("hi"))
	if hh.z.count() != 0 {
		t.Fatal("posted despite failing to allocate a conversation")
	}
	if !hh.logged("allocate conversation") {
		t.Fatalf("logs = %v", hh.logs)
	}
}

// --- restart -------------------------------------------------------------

func TestMarkInterrupted(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	ctx := context.Background()

	// Three conversations: one with a live tail, one whose tail was
	// already sealed, one whose message has vanished.
	live, err := hh.j.Ensure(journal.Channel(4, "live"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	sealed, err := hh.j.Ensure(journal.Channel(4, "sealed"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	gone, err := hh.j.Ensure(journal.Channel(4, "gone"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	liveID, _ := hh.z.SendMessage(ctx, 4, "live", "half an answer")
	sealedID, _ := hh.z.SendMessage(ctx, 4, "sealed", "a full answer"+rollover.DefaultSealMarker)
	for _, p := range []struct {
		id  string
		msg int64
	}{{live.ID, liveID}, {sealed.ID, sealedID}, {gone.ID, 9999}} {
		if err := hh.j.SetTail(p.id, p.msg); err != nil {
			t.Fatalf("SetTail: %v", err)
		}
	}

	hh.h.MarkInterrupted(ctx)

	if got := hh.z.body(liveID); !strings.HasSuffix(got, InterruptedMarker) {
		t.Fatalf("live tail not marked: %q", got)
	}
	if got := hh.z.body(sealedID); strings.Contains(got, InterruptedMarker) {
		t.Fatalf("a sealed message was edited: %q", got)
	}
	if len(hh.j.OpenTails()) != 0 {
		t.Fatalf("tails not cleared: %+v", hh.j.OpenTails())
	}
	if !hh.logged("reading interrupted message") {
		t.Fatal("expected a log for the vanished message")
	}

	// Running it twice must not stack markers.
	if err := hh.j.SetTail(live.ID, liveID); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	hh.h.MarkInterrupted(ctx)
	if n := strings.Count(hh.z.body(liveID), strings.TrimSpace(InterruptedMarker)); n != 1 {
		t.Fatalf("marker applied %d times", n)
	}
}

func TestMarkInterruptedEditFailureIsLogged(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	ctx := context.Background()
	c, err := hh.j.Ensure(journal.Channel(4, "live"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	id, _ := hh.z.SendMessage(ctx, 4, "live", "half an answer")
	if err := hh.j.SetTail(c.ID, id); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	hh.z.mu.Lock()
	hh.z.editErr = errors.New("edit window closed")
	hh.z.mu.Unlock()
	hh.h.MarkInterrupted(ctx)
	if !hh.logged("marking message") {
		t.Fatalf("logs = %v", hh.logs)
	}
}

// --- outbox --------------------------------------------------------------

func TestOutboxUploads(t *testing.T) {
	agent := newAgent("here you go")
	hh := newHarness(t, agent, nil)
	// Populate the outbox from inside the turn, which is when a real
	// agent would write it.
	agent.mu.Lock()
	orig := agent.chunks
	agent.mu.Unlock()
	_ = orig

	// First turn creates the session (and therefore the cwd).
	hh.deliver(t, "files", mention("prepare a file"))
	cwd := hh.s.sessions[hh.j.Convs()[0].ID].Cwd
	outbox := filepath.Join(cwd, OutboxDir)
	if err := os.MkdirAll(outbox, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	payload := []byte("log line one\nlog line two\n")
	for _, name := range []string{"report.log", "patch.diff"} {
		if err := os.WriteFile(filepath.Join(outbox, name), payload, 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	// A dotfile and a subdirectory are both skipped.
	if err := os.WriteFile(filepath.Join(outbox, ".hidden"), payload, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(outbox, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	hh.deliver(t, "files", "and send it over")

	body := hh.z.lastBody()
	if !strings.Contains(body, "**Attachments:**") ||
		!strings.Contains(body, "[report.log](/user_uploads/2/ab/report.log)") ||
		!strings.Contains(body, "[patch.diff](/user_uploads/2/ab/patch.diff)") {
		t.Fatalf("attachment links missing: %q", body)
	}
	hh.z.mu.Lock()
	if string(hh.z.uploads["report.log"]) != string(payload) {
		t.Fatal("uploaded bytes differ from the file")
	}
	if _, leaked := hh.z.uploads[".hidden"]; leaked {
		t.Fatal("dotfile was uploaded")
	}
	// Each upload declares a type Zulip will render inline, rather than
	// multipart's application/octet-stream, which forces a download.
	for _, name := range []string{"report.log", "patch.diff"} {
		if got := hh.z.uploadTypes[name]; got != "text/plain; charset=utf-8" {
			t.Fatalf("%s uploaded as %q", name, got)
		}
	}
	hh.z.mu.Unlock()

	// Uploaded files move aside so a follow-up does not re-upload them.
	if _, err := os.Stat(filepath.Join(outbox, sentDir, "report.log")); err != nil {
		t.Fatalf("file not moved to .sent: %v", err)
	}
	hh.deliver(t, "files", "anything else?")
	if strings.Contains(hh.z.body(3), "Attachments") {
		t.Fatalf("re-uploaded on a later turn: %q", hh.z.body(3))
	}
}

func TestOutboxErrors(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	ctx := context.Background()

	// A missing outbox is the normal case and is silent.
	if got := hh.h.uploadOutbox(ctx, journal.Key{}, t.TempDir()); got != "" {
		t.Fatalf("missing outbox produced %q", got)
	}
	if hh.logged("reading outbox") {
		t.Fatal("a missing outbox must not be logged")
	}

	// An unreadable outbox is logged, not fatal.
	cwd := t.TempDir()
	blocker := filepath.Join(cwd, OutboxDir)
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := hh.h.uploadOutbox(ctx, journal.Key{}, cwd); got != "" {
		t.Fatalf("broken outbox produced %q", got)
	}
	if !hh.logged("reading outbox") {
		t.Fatal("expected an outbox log")
	}

	// A failing upload skips that file and keeps going.
	cwd2 := t.TempDir()
	ob := filepath.Join(cwd2, OutboxDir)
	if err := os.MkdirAll(ob, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ob, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	hh.z.mu.Lock()
	hh.z.uploadEr = errors.New("upload rejected")
	hh.z.mu.Unlock()
	if got := hh.h.uploadOutbox(ctx, journal.Key{}, cwd2); got != "" {
		t.Fatalf("failed upload produced %q", got)
	}
	if !hh.logged("uploading a.txt") {
		t.Fatalf("logs = %v", hh.logs)
	}

	// An unreadable file is skipped too.
	hh.z.mu.Lock()
	hh.z.uploadEr = nil
	hh.z.mu.Unlock()
	if err := os.Chmod(filepath.Join(ob, "a.txt"), 0o000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(ob, "a.txt"), 0o600) })
	if got := hh.h.uploadOutbox(ctx, journal.Key{}, cwd2); got != "" {
		t.Fatalf("unreadable file produced %q", got)
	}
}

func TestOutboxRenameFailure(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	cwd := t.TempDir()
	ob := filepath.Join(cwd, OutboxDir)
	if err := os.MkdirAll(filepath.Join(ob, sentDir), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ob, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// A directory at the destination makes the rename fail.
	if err := os.MkdirAll(filepath.Join(ob, sentDir, "a.txt", "child"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if got := hh.h.uploadOutbox(context.Background(), journal.Key{}, cwd); got != "" {
		t.Fatalf("rename failure produced %q", got)
	}
	if !hh.logged("uploading a.txt") {
		t.Fatalf("logs = %v", hh.logs)
	}
}

func TestOutboxMkdirFailure(t *testing.T) {
	hh := newHarness(t, newAgent("ok"), nil)
	cwd := t.TempDir()
	ob := filepath.Join(cwd, OutboxDir)
	if err := os.MkdirAll(ob, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ob, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	// A regular file where .sent should be makes MkdirAll fail.
	if err := os.WriteFile(filepath.Join(ob, sentDir), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if got := hh.h.uploadOutbox(context.Background(), journal.Key{}, cwd); got != "" {
		t.Fatalf("mkdir failure produced %q", got)
	}
}

// --- background loops ----------------------------------------------------

func TestWatchdogLoop(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick := make(chan time.Time)
	afterCalled := make(chan struct{}, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchdogLoop(ctx, split, tick, func() { afterCalled <- struct{}{} })
	}()

	// A tick with nothing pending must issue no call at all.
	tick <- time.Time{}
	if z.count() != 0 {
		t.Fatal("an idle tick published something")
	}
	// A tick with pending text publishes it and runs the callback.
	split.Append("streamed text")
	tick <- time.Time{}
	<-afterCalled
	if z.body(1) != "streamed text" {
		t.Fatalf("body = %q", z.body(1))
	}
	cancel()
	// The loop is parked in select; unblock it so it can see ctx.
	select {
	case tick <- time.Time{}:
	case <-done:
	}
	<-done
}

func TestWatchdogStopsOnFlushError(t *testing.T) {
	z := newZulip()
	z.sendErr = errors.New("zulip down")
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	split.Append("text")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); watchdogLoop(ctx, split, tick, func() {}) }()
	tick <- time.Time{}
	<-done // the loop exits by itself rather than hammering a dead server
}

// TestWatchdogTickerWrapper covers the thin ticker wrapper around the
// testable loop.
func TestWatchdogTickerWrapper(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	split.Append("via the real ticker")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	published := make(chan struct{})
	go watchdog(ctx, split, time.Millisecond, func() { close(published) })
	<-published
}

func TestSpinnerAnimatesThenDisarms(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	if err := split.Start(context.Background(), statusline.Thinking(statusline.Status{})); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-z.posted
	sink := newStreamingSink(split, false)
	sink.SetModelInfo("🤖", "opus-4.5")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick := make(chan time.Time)
	done := make(chan struct{})
	go func() { defer close(done); spinnerLoop(ctx, split, sink, tick) }()
	tick <- time.Time{}
	<-z.posted // an animated frame landed
	if got := z.body(1); !strings.Contains(got, "Thinking.") {
		t.Fatalf("frame = %q", got)
	}
	// The live frame names the model, as one segment.
	if got := z.body(1); !strings.Contains(got, "🤖 opus-4.5") {
		t.Fatalf("frame missing model identity: %q", got)
	}
	// The first real text closes the placeholder window, and the
	// spinner disarms itself without being cancelled.
	split.Append("the answer")
	tick <- time.Time{}
	<-done
}

// TestSpinnerTickerWrapper covers the thin ticker wrapper.
func TestSpinnerTickerWrapper(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	if err := split.Start(context.Background(), "placeholder"); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-z.posted
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go spinner(ctx, split, newStreamingSink(split, false), time.Millisecond)
	<-z.posted
}

// TestStartSpinnerDisabled pins the "0 means do not animate" contract:
// no goroutine is started at all. The proof is the ticker — a spinner
// goroutine would build one from a zero period, which panics and
// takes the test binary with it. The edit count is a smoke check.
func TestStartSpinnerDisabled(t *testing.T) {
	agent := newAgent()
	hh := newHarness(t, agent, func(c *Config) { c.SpinnerInterval = ptrTo(time.Duration(0)) })
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: hh.z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	if err := split.Start(context.Background(), statusline.Thinking(statusline.Status{})); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-hh.z.posted
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hh.h.startSpinner(ctx, split, newStreamingSink(split, false))
	if n := hh.z.edits(); n != 0 {
		t.Fatalf("a disabled spinner edited %d times", n)
	}
}

// TestStartSpinnerCustomInterval proves the configured period is the
// one actually used — the hardcoded 900ms const is gone.
func TestStartSpinnerCustomInterval(t *testing.T) {
	agent := newAgent()
	hh := newHarness(t, agent, func(c *Config) { c.SpinnerInterval = ptrTo(time.Millisecond) })
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: hh.z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	if err := split.Start(context.Background(), statusline.Thinking(statusline.Status{})); err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-hh.z.posted
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hh.h.startSpinner(ctx, split, newStreamingSink(split, false))
	<-hh.z.posted // an animated frame landed, on the configured period
}

// TestSpinnerIntervalDefaults pins how the unset period is resolved:
// 900ms while streaming, OFF in quiet mode — a placeholder animating
// for a whole turn with nothing streaming under it is the worst case,
// not a compromise. An explicit value always wins.
func TestSpinnerIntervalDefaults(t *testing.T) {
	for _, tc := range []struct {
		name string
		tune func(*Config)
		want time.Duration
	}{
		{name: "streaming default", tune: func(*Config) {}, want: defaultSpinnerInterval},
		{name: "quiet default", tune: func(c *Config) { c.BatchEdits = true }, want: 0},
		{name: "explicit wins in quiet mode", tune: func(c *Config) {
			c.BatchEdits = true
			c.SpinnerInterval = ptrTo(50 * time.Millisecond)
		}, want: 50 * time.Millisecond},
		{name: "explicit zero while streaming", tune: func(c *Config) {
			c.SpinnerInterval = ptrTo(time.Duration(0))
		}, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hh := newHarness(t, newAgent(), tc.tune)
			if got := *hh.h.cfg.SpinnerInterval; got != tc.want {
				t.Fatalf("SpinnerInterval = %v, want %v", got, tc.want)
			}
		})
	}
}

// ptrTo is the test-side twin of cmd/zulip-acp's ptr helper.
func ptrTo[T any](v T) *T { return &v }

func TestSpinnerStopsOnContextCancel(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		spinnerLoop(ctx, split, newStreamingSink(split, false), make(chan time.Time))
	}()
	cancel()
	<-done
}

// --- sink ----------------------------------------------------------------

func TestSinkRendering(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	sink := newStreamingSink(split, false)
	ctx := context.Background()

	// Status _meta arrives first and is cached for the final footer.
	if err := sink.OnUpdate(ctx, acp.SessionNotification{
		Meta: testMeta(map[string]any{statusline.ExtensionID: map[string]any{"mood": "steady", "plan": "1/3"}}),
	}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if got := sink.Status(); got.Mood != "steady" || got.Plan != "1/3" {
		t.Fatalf("status = %+v", got)
	}
	if err := sink.OnUpdate(ctx, thoughtNotification("thinking\nabout\nit", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if err := sink.OnUpdate(ctx, chunkNotification("body text", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	got := split.Transcript()
	// The body is NOT decorated on the way in: no header, ever.
	if strings.HasPrefix(got, ">") || strings.Contains(got, "steady") {
		t.Fatalf("status must not be prepended to the body: %q", got)
	}
	// A multi-line thought becomes one italic line.
	if !strings.Contains(got, "*thinking about it*\n") {
		t.Fatalf("thought = %q", got)
	}
	if !strings.HasSuffix(got, "body text") {
		t.Fatalf("body = %q", got)
	}
	// Updates that produce nothing visible append nothing.
	before := split.Transcript()
	if err := sink.OnUpdate(ctx, acp.SessionNotification{
		Update: acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
			Content: acp.ContentBlock{},
		}},
	}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if err := sink.OnUpdate(ctx, acp.SessionNotification{}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if split.Transcript() != before {
		t.Fatal("an empty update appended text")
	}
}

func TestSinkHidesThinking(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	sink := newStreamingSink(split, true)
	if err := sink.OnUpdate(context.Background(), thoughtNotification("secret", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if split.Transcript() != "" {
		t.Fatalf("thought leaked: %q", split.Transcript())
	}
	// An empty thought renders nothing even when thoughts are shown.
	sink2 := newStreamingSink(split, false)
	if err := sink2.OnUpdate(context.Background(), thoughtNotification("", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if split.Transcript() != "" {
		t.Fatalf("empty thought produced %q", split.Transcript())
	}
}

// TestSinkCoalescesThoughtDeltas is the GLM-style regression: a model
// that streams word-sized reasoning deltas must produce ONE italic
// line per logical thought, never one per delta.
func TestSinkCoalescesThoughtDeltas(t *testing.T) {
	long := strings.Repeat("ab ", 90) // 270 runes, no newline, no stop
	cases := []struct {
		name     string
		thoughts []string
		messages []string // appended after the thoughts, in order
		want     string
	}{{
		name:     "word sized deltas make one line",
		thoughts: []string{"The", " question", " is", " about", " MCP."},
		want:     "*The question is about MCP.*\n",
	}, {
		name:     "a blank line ends a thought",
		thoughts: []string{"first ", "thought\n\nsecond ", "thought\n"},
		want:     "*first thought*\n*second thought*\n",
	}, {
		name:     "thought to message transition flushes",
		thoughts: []string{"weigh", "ing it"},
		messages: []string{"the ", "answer"},
		want:     "*weighing it*\nthe answer",
	}, {
		name:     "blank thought lines are dropped",
		thoughts: []string{"\n\n  \n\n", "real\n"},
		want:     "*real*\n",
	}, {
		name:     "size cap cuts at the last sentence end",
		thoughts: []string{"one. two. ", strings.Repeat("x", 300)},
		want: "*one. two.*\n" +
			"*" + strings.Repeat("x", 199) + "*\n" +
			"*" + strings.Repeat("x", 101) + "*\n",
	}, {
		name:     "size cap cuts a run with no sentence end",
		thoughts: []string{long},
		want: "*" + strings.TrimSpace(long[:200]) + "*\n" +
			"*" + strings.TrimSpace(long[200:]) + "*\n",
	}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			z := newZulip()
			split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
			if err != nil {
				t.Fatalf("rollover.New: %v", err)
			}
			sink := newStreamingSink(split, false)
			for _, th := range tc.thoughts {
				if err := sink.OnUpdate(context.Background(), thoughtNotification(th, nil)); err != nil {
					t.Fatalf("OnUpdate: %v", err)
				}
			}
			for _, m := range tc.messages {
				if err := sink.OnUpdate(context.Background(), chunkNotification(m, nil)); err != nil {
					t.Fatalf("OnUpdate: %v", err)
				}
			}
			if len(tc.messages) == 0 {
				sink.flushThought()
			}
			if got := split.Transcript(); got != tc.want {
				t.Fatalf("transcript = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSinkMetaTickDoesNotSplitAThought pins that a status-line _meta
// notification, which carries no content, is not a transition: it must
// not cut the thought in progress into two italic lines.
func TestSinkMetaTickDoesNotSplitAThought(t *testing.T) {
	split, sink := newFooterSink(t)
	ctx := context.Background()
	if err := sink.OnUpdate(ctx, thoughtNotification("half a ", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if err := sink.OnUpdate(ctx, acp.SessionNotification{
		Meta: testMeta(map[string]any{statusline.ExtensionID: map[string]any{"mood": "steady"}}),
	}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if err := sink.OnUpdate(ctx, thoughtNotification("thought", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	sink.flushThought()
	if got := split.Transcript(); got != "*half a thought*\n" {
		t.Fatalf("transcript = %q", got)
	}
}

// --- status footer -------------------------------------------------------

// newFooterSink builds a sink over a fresh splitter for the footer
// tests, which are all about what the TRANSCRIPT ends up carrying.
func newFooterSink(t *testing.T) (*rollover.Splitter, *streamingSink) {
	t.Helper()
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	return split, newStreamingSink(split, false)
}

// TestSinkFooterAppendedOnceAtTheEnd pins the shape: the status line is
// the LAST thing in the answer, in italics, after a blank line — and it
// is appended exactly once.
func TestSinkFooterAppendedOnceAtTheEnd(t *testing.T) {
	split, sink := newFooterSink(t)
	sink.SetModelInfo("🏛️", "opus-4.5")
	if err := sink.OnUpdate(context.Background(), chunkNotification("the answer", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	sink.maybeAppendFooter()
	sink.maybeAppendFooter() // a second call must be a no-op
	if got := split.Transcript(); got != "the answer\n\n*🏛️ opus-4.5*" {
		t.Fatalf("transcript = %q", got)
	}
}

// TestSinkFooterUsesLatestSnapshot is the whole point of moving the
// line to the bottom: mood and plan that arrive AFTER the first chunk
// still make it into the rendered line.
func TestSinkFooterUsesLatestSnapshot(t *testing.T) {
	split, sink := newFooterSink(t)
	ctx := context.Background()
	sink.SetModelInfo("🏛️", "opus-4.5")
	if err := sink.OnUpdate(ctx, chunkNotification("the answer", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	// The agent publishes its status only once it is under way.
	if err := sink.OnUpdate(ctx, acp.SessionNotification{
		Meta: testMeta(map[string]any{statusline.ExtensionID: map[string]any{"mood": "steady", "plan": "2/5"}}),
	}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	sink.maybeAppendFooter()
	if got := split.Transcript(); got != "the answer\n\n*🏛️ opus-4.5 • steady • 2/5*" {
		t.Fatalf("footer must carry the LATEST status: %q", got)
	}
}

// TestSinkFooterOmittedWhenEmpty: with no model info and no agent
// _meta there is nothing to sign, so not even the blank line is added.
func TestSinkFooterOmittedWhenEmpty(t *testing.T) {
	split, sink := newFooterSink(t)
	if err := sink.OnUpdate(context.Background(), chunkNotification("plain", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	sink.maybeAppendFooter()
	if got := split.Transcript(); got != "plain" {
		t.Fatalf("an empty status must add nothing: %q", got)
	}
}

// TestSinkFooterOmittedWithoutContent: a turn that produced no
// user-visible output has nothing to sign. Signing it would also defeat
// Close's EmptyBody substitution, which only fires on a blank
// transcript — the placeholder would be resolved to a lone status line.
func TestSinkFooterOmittedWithoutContent(t *testing.T) {
	split, sink := newFooterSink(t)
	sink.SetModelInfo("🏛️", "opus-4.5")
	sink.maybeAppendFooter()
	if got := split.Transcript(); got != "" {
		t.Fatalf("contentless turn must not be signed: %q", got)
	}
	if err := split.Close(context.Background(), ""); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := split.Transcript(); got != rollover.DefaultEmptyBody {
		t.Fatalf("EmptyBody substitution lost: %q", got)
	}
}

// TestSinkFooterSignsUnflushedContent covers the coalescing hazard: the
// sink performs no I/O, so on a fast turn the whole answer can still be
// sitting unposted in the splitter when the turn ends. An answer that
// is about to be written is an answer, and it gets its footer.
func TestSinkFooterSignsUnflushedContent(t *testing.T) {
	split, sink := newFooterSink(t)
	sink.SetModelInfo("🏛️", "opus-4.5")
	if err := sink.OnUpdate(context.Background(), chunkNotification("never flushed", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if len(split.IDs()) != 0 {
		t.Fatal("precondition: nothing should have been posted yet")
	}
	sink.maybeAppendFooter()
	if got := split.Transcript(); !strings.HasSuffix(got, "\n\n*🏛️ opus-4.5*") {
		t.Fatalf("unflushed answer went unsigned: %q", got)
	}
}

// TestSinkFooterIsNotEatenByThePlaceholder is the other half of the
// surface hazard. Zulip has no stream: the first message is a
// "Thinking…" placeholder that the spinner EDITS in place. The footer
// must not be overwritten by a late spinner frame — and it is not,
// because UpdatePlaceholder self-disarms as soon as any text exists.
func TestSinkFooterIsNotEatenByThePlaceholder(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	ctx := context.Background()
	if err := split.Start(ctx, statusline.Thinking(statusline.Status{})); err != nil {
		t.Fatalf("Start: %v", err)
	}
	sink := newStreamingSink(split, false)
	sink.SetModelInfo("🏛️", "opus-4.5")
	if err := sink.OnUpdate(ctx, chunkNotification("the answer", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	sink.maybeAppendFooter()
	// A spinner frame racing the end of the turn writes nothing.
	if alive, err := split.UpdatePlaceholder(ctx, statusline.Spinner(sink.Status(), "...", sink.Notice())); alive || err != nil {
		t.Fatalf("UpdatePlaceholder alive=%v err=%v — a frame could still land on the answer", alive, err)
	}
	if err := split.Close(ctx, ""); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := z.lastBody(); got != "the answer\n\n*🏛️ opus-4.5*" {
		t.Fatalf("published body = %q", got)
	}
}

func TestOneLineCapsRunes(t *testing.T) {
	long := strings.Repeat("漢", 300)
	got := oneLine(long)
	if r := []rune(got); len(r) != 201 || r[200] != '…' {
		t.Fatalf("oneLine produced %d runes", len(r))
	}
	if !strings.HasPrefix(got, "漢") {
		t.Fatal("multibyte prefix mangled")
	}
}

// --- poster --------------------------------------------------------------

func TestTopicPoster(t *testing.T) {
	z := newZulip()
	p := &convPoster{client: z, key: journal.Channel(4, "a topic")}
	ctx := context.Background()
	id, err := p.Post(ctx, "hello")
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	if z.topics[id] != "a topic" {
		t.Fatalf("topic = %q", z.topics[id])
	}
	if err := p.Edit(ctx, id, "goodbye"); err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if z.body(id) != "goodbye" {
		t.Fatalf("body = %q", z.body(id))
	}
}

// TestFailTurnCannotReportIsLogged: when the agent fails AND Zulip is
// also down, the relay logs and gives up rather than spinning.
func TestFailTurnCannotReportIsLogged(t *testing.T) {
	agent := newAgent("partial")
	agent.err = errors.New("model exploded")
	hh := newHarness(t, agent, nil)
	hh.z.mu.Lock()
	hh.z.sendErr = errors.New("zulip down")
	hh.z.mu.Unlock()
	hh.deliver(t, "t", mention("hi"))
	if !hh.logged("reporting error into") {
		t.Fatalf("logs = %v", hh.logs)
	}
}

// TestWatchdogPublishesMidTurn pins the streaming property end to end:
// the answer reaches Zulip while the agent is still working, and the
// journal learns which message the relay owns before the turn ends.
// That tail record is what makes crash recovery possible at all.
func TestWatchdogPublishesMidTurn(t *testing.T) {
	agent := newAgent("streamed mid-turn")
	agent.hold = make(chan struct{})
	hh := newHarness(t, agent, nil)

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stream to me"),
			StreamID: 4, Topic: "streaming", Type: "stream",
		},
	})
	// Wait until the streamed text is actually stored on the surface,
	// while the agent's turn is still open.
	deadline := time.After(10 * time.Second)
	for {
		if strings.Contains(hh.z.body(1), "streamed mid-turn") {
			break
		}
		select {
		case <-hh.z.posted:
		case <-deadline:
			t.Fatalf("nothing streamed mid-turn; body = %q", hh.z.body(1))
		}
	}
	tails := hh.j.OpenTails()
	if len(tails) != 1 || tails[0].TailID != 1 {
		t.Fatalf("tail not recorded mid-turn: %+v", tails)
	}
	close(agent.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if len(hh.j.OpenTails()) != 0 {
		t.Fatal("tail not cleared after the turn")
	}
}

// TestBatchEditsPublishOnlyAtClose is the mirror of
// TestWatchdogPublishesMidTurn: with streaming edits suppressed the
// answer must NOT reach Zulip while the agent is still working, and
// the whole turn must cost exactly ONE created message and ZERO edits.
//
// Zero, not one: quiet mode posts no "Thinking…" placeholder, so there
// is no message to edit the answer into — the single post at Close IS
// the answer. That is the entire point, because Zulip pushes on
// message creation and never on an edit.
func TestBatchEditsPublishOnlyAtClose(t *testing.T) {
	agent := newAgent("batched answer")
	agent.hold = make(chan struct{})
	hh := newHarness(t, agent, func(c *Config) {
		c.BatchEdits = true
		c.RepostOnClose = false
	})

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stay quiet"),
			StreamID: 4, Topic: "quiet", Type: "stream",
		},
	})
	// Every chunk has been handed to the sink; a streaming relay would
	// have published by now.
	<-agent.streamed
	if got := hh.z.stored(); len(got) != 0 {
		t.Fatalf("posted mid-turn in quiet mode: %q", got)
	}
	if n := hh.z.edits(); n != 0 {
		t.Fatalf("edits mid-turn = %d, want 0", n)
	}
	close(agent.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if got := hh.z.body(1); !strings.Contains(got, "batched answer") {
		t.Fatalf("answer not published at close: %q", got)
	}
	if n := hh.z.edits(); n != 0 {
		t.Fatalf("edits for the whole turn = %d, want 0 — the one post carries the answer", n)
	}
	if got := hh.z.stored(); len(got) != 1 {
		t.Fatalf("messages created = %d, want exactly 1: %q", len(got), got)
	}
}

// TestQuietModeUsesTypingIndicator pins quiet mode's replacement for
// the placeholder: the typing indicator, which is not a message and
// therefore costs no push notification. It must be raised for the
// topic and lowered again when the turn ends.
func TestQuietModeUsesTypingIndicator(t *testing.T) {
	agent := newAgent("quiet answer")
	hh := newHarness(t, agent, func(c *Config) { c.BatchEdits = true })

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stay quiet"),
			StreamID: 4, Topic: "quiet", Type: "stream",
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	// The stop runs on the typing goroutine, after the turn is no
	// longer inflight, so WaitIdle cannot observe it — wait for the
	// second op.
	for range 2 {
		select {
		case <-hh.z.typed:
		case <-ctx.Done():
			t.Fatalf("typing ops = %q, want start then stop", hh.z.typingOps())
		}
	}
	got := hh.z.typingOps()
	if len(got) < 2 || got[0] != "start:4:quiet" || got[len(got)-1] != "stop:4:quiet" {
		t.Fatalf("typing ops = %q, want start:4:quiet … stop:4:quiet", got)
	}
}

// TestStreamingModeRaisesNoTyping is the other half: streaming mode is
// unchanged, placeholder included, and must not send typing at all.
func TestStreamingModeRaisesNoTyping(t *testing.T) {
	agent := newAgent("streamed answer")
	hh := newHarness(t, agent, nil)

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stream it"),
			StreamID: 4, Topic: "loud", Type: "stream",
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if got := hh.z.typingOps(); len(got) != 0 {
		t.Fatalf("streaming mode sent typing ops %q", got)
	}
}

// TestQuietModeSkipsRepost pins the interaction between quiet mode and
// repost_on_close: with no placeholder to seed the chain, the message
// created at Close already carries the real answer, so rollover's
// `seeded` gate must make the repost a no-op. One created message, one
// push, and nothing deleted.
func TestQuietModeSkipsRepost(t *testing.T) {
	agent := newAgent("quiet answer")
	hh := newHarness(t, agent, func(c *Config) {
		c.BatchEdits = true
		c.RepostOnClose = true
	})

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stay quiet"),
			StreamID: 4, Topic: "quiet", Type: "stream",
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	got := hh.z.stored()
	if len(got) != 1 || !strings.Contains(got[0], "quiet answer") {
		t.Fatalf("messages = %q, want exactly one carrying the answer", got)
	}
	if n := hh.z.nextID(); n != 1 {
		t.Fatalf("%d messages were CREATED over the turn, want 1 — the repost must be a no-op in quiet mode", n)
	}
}

// TestQuietModeRemembersItsOwnMessage: quiet mode posts nothing until
// Close, so the turn's only trackTail is the one after it. Without it
// the relay forgets the id of the answer it just posted, and a
// reaction on it — or the archive gesture — costs a history lookup.
// Repost is off here precisely because reposting would have tracked it
// anyway, hiding the gap.
func TestQuietModeRemembersItsOwnMessage(t *testing.T) {
	agent := newAgent("quiet answer")
	hh := newHarness(t, agent, func(c *Config) {
		c.BatchEdits = true
		c.RepostOnClose = false
	})

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stay quiet"),
			StreamID: 4, Topic: "quiet", Type: "stream",
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	conv, ok := hh.j.Lookup(journal.Channel(4, "quiet"))
	if !ok {
		t.Fatal("no conversation recorded")
	}
	if got := hh.h.cachedOwn(conv.ID); got != 1 {
		t.Fatalf("cachedOwn = %d, want 1 — the answer's id was forgotten", got)
	}
}

// TestSystemBotAndOtherBotsAreRefused pins the second half of the
// self-loop guard. Zulip posts topic moves and welcome messages as
// cross-realm system bots; those land in an engaged topic and would
// otherwise burn a full agent turn on "This topic was moved here
// from …". Cross-realm bots do not appear in GET /users, so the realm
// string is the only signal that catches them.
func TestSystemBotAndOtherBotsAreRefused(t *testing.T) {
	cases := []struct {
		name string
		msg  zulipproto.Message
	}{
		{"system bot", zulipproto.Message{
			SenderID: 6, SenderName: "Notification Bot", Type: "stream",
			SenderRealm: zulipproto.SystemBotRealm, Client: "Internal",
			Content:  "This topic was moved here from #**fleet>old**.",
			StreamID: 4, Topic: "engaged",
		}},
		{"another realm bot", zulipproto.Message{
			SenderID: 77, SenderName: "Other Relay", Type: "stream",
			Content: mention("hello from a peer relay"), StreamID: 4, Topic: "engaged",
		}},
	}
	for _, c := range cases {
		hh := newHarness(t, newAgent("ok"), func(cfg *Config) {
			cfg.BotSenderIDs = map[int64]struct{}{77: {}}
		})
		// Engage the topic first, so only the sender check can stop it.
		hh.deliver(t, "engaged", mention("hi"))
		posted := hh.z.count()

		m := c.msg
		hh.h.Handle(context.Background(), zulipproto.Event{Type: zulipproto.EventMessage, Message: &m})
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := hh.h.WaitIdle(ctx); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		cancel()
		if hh.z.count() != posted {
			t.Fatalf("%s: relay reacted to a bot message", c.name)
		}
		if len(hh.a.prompts) != 1 {
			t.Fatalf("%s: a bot message reached the agent: %v", c.name, hh.a.prompts)
		}
	}
}

// TestRescueUploadsOutputWhenPostingFails is the "never drop output"
// backstop. Zulip can refuse a body that is legal by length but too
// expensive to render (HTTP 400 "Unable to render message"), and the
// realm can close its edit window. Neither may cost the agent's work.
func TestRescueUploadsOutputWhenPostingFails(t *testing.T) {
	agent := newAgent("an answer worth keeping")
	hh := newHarness(t, agent, nil)
	// The placeholder posts fine; every later write fails.
	hh.z.mu.Lock()
	hh.z.editErr = errors.New("Unable to render message")
	hh.z.mu.Unlock()
	hh.deliver(t, "doomed", mention("hi"))

	hh.z.mu.Lock()
	rescued, ok := hh.z.uploads["answer.md"]
	hh.z.mu.Unlock()
	if !ok {
		t.Fatalf("output was dropped; uploads = %v", hh.z.uploads)
	}
	if !strings.Contains(string(rescued), "an answer worth keeping") {
		t.Fatalf("rescued the wrong thing: %q", rescued)
	}
	if !hh.logged("rescued") {
		t.Fatalf("logs = %v", hh.logs)
	}
	// And the topic learns where the answer went.
	if !strings.Contains(strings.Join(hh.z.stored(), "\n"), "[answer.md](/user_uploads/2/ab/answer.md)") {
		t.Fatalf("no notice posted: %v", hh.z.stored())
	}
}

func TestRescueFailuresAreLogged(t *testing.T) {
	// Nothing to rescue: silent.
	hh := newHarness(t, newAgent("x"), nil)
	post := &convPoster{client: hh.z, key: journal.Channel(4, "t")}
	hh.h.rescue(context.Background(), post, "   ", errors.New("cause"))
	hh.z.mu.Lock()
	n := len(hh.z.uploads)
	hh.z.mu.Unlock()
	if n != 0 {
		t.Fatal("an empty transcript was uploaded")
	}

	// The upload itself fails: logged, never escalated.
	hh.z.mu.Lock()
	hh.z.uploadEr = errors.New("upload refused")
	hh.z.mu.Unlock()
	hh.h.rescue(context.Background(), post, "real output", errors.New("cause"))
	if !hh.logged("could not rescue") {
		t.Fatalf("logs = %v", hh.logs)
	}

	// The upload works but the announcement does not.
	hh2 := newHarness(t, newAgent("x"), nil)
	hh2.z.mu.Lock()
	hh2.z.sendErr = errors.New("zulip down")
	hh2.z.mu.Unlock()
	hh2.h.rescue(context.Background(), &convPoster{client: hh2.z, key: journal.Channel(4, "t")},
		"real output", errors.New("cause"))
	if !hh2.logged("could not announce it") {
		t.Fatalf("logs = %v", hh2.logs)
	}
}

// TestSupersededTurnReadsAsSuperseded: cancelling a running turn is
// something the relay did on purpose, so it must not surface as
// "error: context canceled" — noise pointing at nothing the user can
// act on.
func TestSupersededTurnReadsAsSuperseded(t *testing.T) {
	agent := newAgent("half an answer")
	agent.block = make(chan struct{})
	hh := newHarness(t, agent, nil)
	msg := func(text string) zulipproto.Event {
		return zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: text,
			StreamID: 4, Topic: "busy", Type: "stream",
		}}
	}
	hh.h.Handle(context.Background(), msg(mention("something slow")))
	<-agent.entered
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), msg("actually, this instead"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "superseded by your next message") {
		t.Fatalf("stored = %q", all)
	}
	if strings.Contains(all, "context canceled") {
		t.Fatalf("raw cancellation leaked to the surface: %q", all)
	}
}

// TestSteerWaitsForCancelledTurn is the regression test for a mid-turn
// message that was never answered: the follow-up's prompt must not reach
// the agent while it still unwinds the turn the follow-up cancelled. fir
// queued such a prompt behind the aborted run and answered it with an
// empty turn, which the relay posted as "(no output)".
func TestSteerWaitsForCancelledTurn(t *testing.T) {
	agent := newAgent("the real answer")
	agent.block = make(chan struct{})
	agent.unwind = make(chan struct{})
	hh := newHarness(t, agent, nil)
	msg := func(text string) zulipproto.Event {
		return zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: text,
			StreamID: 4, Topic: "busy", Type: "stream",
		}}
	}
	hh.h.Handle(context.Background(), msg(mention("run a long tool")))
	<-agent.entered
	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), msg("steer: do this instead"))
	// A relay that does not wait prompts again at once, while the first
	// prompt still unwinds; one that waits never does. The bound only
	// ends the hold for a relay that waits.
	select {
	case <-agent.entered:
	case <-time.After(200 * time.Millisecond):
	}
	close(agent.unwind)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	agent.mu.Lock()
	peak, prompts := agent.maxInflight, len(agent.prompts)
	agent.mu.Unlock()
	if peak != 1 || prompts != 2 {
		t.Fatalf("peak concurrent prompts = %d, prompts = %d; want 1 and 2", peak, prompts)
	}
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "the real answer") || strings.Contains(all, "no output") {
		t.Fatalf("stored = %q", all)
	}
}

// TestAgentDeathReadsAsRestart: a turn cut short by the agent child dying
// tells the reader to resend (acp-kit respawns the agent), and the next
// turn on the same topic goes through.
func TestAgentDeathReadsAsRestart(t *testing.T) {
	agent := newAgent("reply")
	agent.err = fmt.Errorf("%w (signal: killed)", client.ErrAgentDied)
	hh := newHarness(t, agent, nil)
	msg := func(text string) zulipproto.Event {
		return zulipproto.Event{Type: zulipproto.EventMessage, Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: text,
			StreamID: 4, Topic: "crash", Type: "stream",
		}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hh.h.Handle(context.Background(), msg(mention("first")))
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	all := strings.Join(hh.z.stored(), "\n")
	if !strings.Contains(all, "is being restarted") || strings.Contains(all, "signal: killed") {
		t.Fatalf("stored = %q", all)
	}
	agent.mu.Lock()
	agent.err = nil
	agent.mu.Unlock()
	hh.h.Handle(context.Background(), msg(mention("second")))
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if all := strings.Join(hh.z.stored(), "\n"); !strings.Contains(all, "reply") {
		t.Fatalf("second turn: %q", all)
	}
}

// --- sentinel watch ------------------------------------------------------

// chunkSplits returns the same text as: one chunk, one rune per chunk,
// and split in the middle. A prefix scanner that is right for one
// splitting and wrong for another is not a scanner.
func chunkSplits(s string) [][]string {
	one := []string{s}
	if s == "" {
		one = nil
	}
	var runes []string
	for _, r := range s {
		runes = append(runes, string(r))
	}
	half := []string{s}
	if n := len([]rune(s)); n > 1 {
		r := []rune(s)
		half = []string{string(r[:n/2]), string(r[n/2:])}
	}
	return [][]string{one, runes, half}
}

func TestSentinelWatch(t *testing.T) {
	const sentinel = "<<SILENT>>"
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"exact sentinel never fires", sentinel, false},
		{"sentinel with surrounding whitespace never fires", "\n\n  " + sentinel + "\n", false},
		{"empty stream never fires", "", false},
		{"whitespace only never fires", "   \n\t", false},
		{"a normal answer fires", "here is the answer", true},
		{"sentinel prefix that diverges fires", "<<SILENTLY ignoring that>>", true},
		{"sentinel plus trailing text fires", sentinel + " actually, wait", true},
		{"leading whitespace then an answer fires", "\n\n  hello", true},
	}
	for _, c := range cases {
		for i, chunks := range chunkSplits(c.text) {
			t.Run(fmt.Sprintf("%s/%d", c.name, i), func(t *testing.T) {
				var fired int
				down := &capturingSink{}
				w := &sentinelWatch{next: down, sentinel: sentinel, onCommit: func() { fired++ }}
				for _, ch := range chunks {
					if err := w.OnUpdate(context.Background(), chunkNotification(ch, nil)); err != nil {
						t.Fatalf("OnUpdate: %v", err)
					}
				}
				// Non-message updates are delegated and never observed.
				if err := w.OnUpdate(context.Background(), thoughtNotification("thinking", nil)); err != nil {
					t.Fatalf("OnUpdate: %v", err)
				}
				want := 0
				if c.want {
					want = 1
				}
				if fired != want {
					t.Fatalf("onCommit fired %d times, want %d", fired, want)
				}
				if got := len(down.got); got != len(chunks)+1 {
					t.Fatalf("delegated %d updates, want %d", got, len(chunks)+1)
				}
			})
		}
	}
}

// TestSentinelWatchWithoutCallback covers the nil-onCommit guard: the
// watch must be usable as a pure pass-through.
func TestSentinelWatchWithoutCallback(t *testing.T) {
	down := &capturingSink{}
	w := &sentinelWatch{next: down, sentinel: "<<SILENT>>"}
	if err := w.OnUpdate(context.Background(), chunkNotification("an answer", nil)); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	// A chunk with no text block at all is delegated but not observed.
	if err := w.OnUpdate(context.Background(), acp.SessionNotification{
		Update: acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{}},
	}); err != nil {
		t.Fatalf("OnUpdate: %v", err)
	}
	if len(down.got) != 2 {
		t.Fatalf("delegated %d updates, want 2", len(down.got))
	}
}

// capturingSink records what a sink wrapper delegated downstream.
type capturingSink struct {
	mu  sync.Mutex
	got []acp.SessionNotification
}

func (c *capturingSink) OnUpdate(_ context.Context, n acp.SessionNotification) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, n)
	return nil
}

// TestAmbientPlaceholderGoesUpBeforeTheTurnEnds is the whole point of
// sentinelWatch: the user must see something while the agent is still
// working, not only when it finishes.
func TestAmbientPlaceholderGoesUpBeforeTheTurnEnds(t *testing.T) {
	agent := newAgent("first")
	// The placeholder and the tail record are two steps, and the Zulip
	// surface only witnesses the first — so wait for the step that
	// finishes both rather than racing it.
	placed := make(chan struct{}, 4)
	hh := newHarness(t, agent, func(c *Config) {
		c.OnEarlyPlaceholder = func(string) {
			select {
			case placed <- struct{}{}:
			default:
			}
		}
	})
	hh.deliver(t, "t", mention("hi"))

	agent.mu.Lock()
	agent.chunks = []string{"working on it"}
	agent.hold = make(chan struct{})
	agent.mu.Unlock()

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			ID: 2, SenderID: humanID, SenderName: "Kfet", Content: "and what about X?",
			StreamID: 4, Topic: "t", Type: "stream",
		},
	})
	select {
	case <-placed:
	case <-time.After(10 * time.Second):
		t.Fatal("no placeholder posted while the ambient turn was still running")
	}
	if hh.z.count() < 2 {
		t.Fatalf("the early placeholder was not posted: %d messages", hh.z.count())
	}
	if body := hh.z.lastBody(); !strings.Contains(body, "Thinking") {
		t.Fatalf("placeholder body = %q", body)
	}
	if tails := hh.j.OpenTails(); len(tails) != 1 || tails[0].TailID != hh.z.lastID() {
		t.Fatalf("tail not recorded for the early placeholder: %+v", tails)
	}

	close(agent.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if body := hh.z.lastBody(); !strings.Contains(body, "working on it") {
		t.Fatalf("answer not delivered: %q", body)
	}
	// Two messages survive — one per turn. The placeholder was edited
	// in place all the way to the end and then swapped for a fresh
	// copy of itself; it never grew a sibling.
	if hh.z.count() != 2 {
		t.Fatalf("answer landed in an extra message: %v", hh.z.stored())
	}
}

// TestAmbientPlaceholderFailureIsNonFatal drives the early-placeholder
// error branch: the post fails, the turn still answers.
func TestAmbientPlaceholderFailureIsNonFatal(t *testing.T) {
	agent := newAgent("first")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "t", mention("hi"))

	hh.z.mu.Lock()
	hh.z.sendErr = errors.New("zulip down")
	hh.z.mu.Unlock()
	agent.mu.Lock()
	agent.chunks = []string{"an answer"}
	agent.mu.Unlock()
	hh.deliver(t, "t", "follow up")

	if !hh.logged("placeholder post failed") {
		t.Fatalf("expected the placeholder failure to be logged: %v", hh.logs)
	}
}

// --- acknowledgement reaction -------------------------------------------

func TestAckReaction(t *testing.T) {
	cases := []struct {
		name  string
		tune  func(*Config)
		setup func(*harness, *fakeAgent)
		// second is the ambient follow-up text; the first turn is
		// always an @-mention.
		second   string
		wantAdd  []string
		wantDel  []string
		wantLogs []string
	}{
		{
			name:    "addressed turn",
			tune:    func(c *Config) { c.AckEmoji = "eyes" },
			second:  "",
			wantAdd: []string{"1:eyes"},
			wantDel: []string{"1:eyes"},
		},
		{
			name: "ambient abstain still retracts",
			tune: func(c *Config) { c.AckEmoji = "eyes" },
			setup: func(_ *harness, a *fakeAgent) {
				a.mu.Lock()
				a.chunks = []string{"<<SILENT>>"}
				a.mu.Unlock()
			},
			second:  "chatter",
			wantAdd: []string{"1:eyes", "1:eyes"},
			wantDel: []string{"1:eyes", "1:eyes"},
		},
		{
			name: "agent error still retracts",
			tune: func(c *Config) { c.AckEmoji = "eyes" },
			setup: func(_ *harness, a *fakeAgent) {
				a.mu.Lock()
				a.err = errors.New("agent exploded")
				a.mu.Unlock()
			},
			second:  "follow up",
			wantAdd: []string{"1:eyes", "1:eyes"},
			wantDel: []string{"1:eyes", "1:eyes"},
		},
		{
			// An ack that could not be placed is not retracted: Zulip
			// refuses a duplicate with 400, and the reaction that is
			// already there belongs to somebody else's live turn.
			name: "an ack that failed to land is never removed",
			tune: func(c *Config) { c.AckEmoji = "eyes" },
			setup: func(hh *harness, _ *fakeAgent) {
				hh.z.mu.Lock()
				hh.z.reactErr = errors.New("no such emoji")
				hh.z.mu.Unlock()
			},
			wantAdd:  []string{"1:eyes"},
			wantLogs: []string{"adding :eyes:"},
		},
		{
			name: "a failed retraction is non-fatal",
			tune: func(c *Config) { c.AckEmoji = "eyes" },
			setup: func(hh *harness, _ *fakeAgent) {
				hh.z.mu.Lock()
				hh.z.reactDelErr = errors.New("nothing to remove")
				hh.z.mu.Unlock()
			},
			wantAdd:  []string{"1:eyes"},
			wantDel:  []string{"1:eyes"},
			wantLogs: []string{"removing :eyes:"},
		},
		{
			name: "empty emoji disables the feature",
			tune: func(c *Config) { c.AckEmoji = "" },
		},
		{
			name:    "custom emoji is honoured",
			tune:    func(c *Config) { c.AckEmoji = "hourglass" },
			wantAdd: []string{"1:hourglass"},
			wantDel: []string{"1:hourglass"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agent := newAgent("an answer")
			hh := newHarness(t, agent, c.tune)
			if c.setup != nil {
				c.setup(hh, agent)
			}
			hh.deliver(t, "t", mention("hi"))
			if c.second != "" {
				hh.deliver(t, "t", c.second)
			}
			add, del := hh.z.reactions()
			if !slices.Equal(add, c.wantAdd) {
				t.Fatalf("added = %v, want %v", add, c.wantAdd)
			}
			if !slices.Equal(del, c.wantDel) {
				t.Fatalf("removed = %v, want %v", del, c.wantDel)
			}
			for _, want := range c.wantLogs {
				if !hh.logged(want) {
					t.Fatalf("missing log %q in %v", want, hh.logs)
				}
			}
		})
	}
}

// TestAckReactionSurvivesCancellation pins the WithoutCancel: a turn
// superseded by a follow-up must still take its reaction back off.
func TestAckReactionSurvivesCancellation(t *testing.T) {
	agent := newAgent("slow answer")
	agent.block = make(chan struct{})
	hh := newHarness(t, agent, func(c *Config) { c.AckEmoji = "eyes" })

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			ID: 7, SenderID: humanID, SenderName: "Kfet", Content: mention("slow please"),
			StreamID: 4, Topic: "t", Type: "stream",
		},
	})
	<-agent.entered

	agent.mu.Lock()
	agent.block = nil
	agent.mu.Unlock()
	hh.deliver(t, "t", mention("never mind"))

	// The superseded turn is deleted from h.inflight the instant it is
	// cancelled, so WaitIdle above says nothing about its deferred
	// retraction. Wait for both removals to actually reach the server.
	for i := 0; i < 2; i++ {
		select {
		case <-hh.z.unreacted:
		case <-time.After(10 * time.Second):
			add, del := hh.z.reactions()
			t.Fatalf("reactions: added %v, removed %v — a cancelled turn left its ack behind", add, del)
		}
	}

	add, del := hh.z.reactions()
	if len(add) != 2 || len(del) != 2 {
		t.Fatalf("reactions: added %v, removed %v — a cancelled turn left its ack behind", add, del)
	}
}

// TestReactionEventsAreIgnored pins the loop guard: the relay's own
// ack reaction produces a `reaction` event, and re-ingesting it would
// start a turn per turn, forever.
func TestReactionEventsAreIgnored(t *testing.T) {
	agent := newAgent("must not run")
	hh := newHarness(t, agent, func(c *Config) { c.AckEmoji = "eyes" })
	// Engage the topic first, so ambient gating cannot be what saves us.
	hh.deliver(t, "t", mention("hi"))
	before := hh.z.count()

	for _, ev := range []zulipproto.Event{
		{Type: "reaction", MessageID: 1, StreamID: 4, Topic: "t"},
		{Type: "reaction", MessageID: 1, StreamID: 4, Topic: "t", Message: &zulipproto.Message{
			ID: 1, SenderID: humanID, SenderName: "Kfet", Content: "hi", StreamID: 4, Topic: "t", Type: "stream",
		}},
	} {
		hh.h.Handle(context.Background(), ev)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if hh.z.count() != before {
		t.Fatalf("a reaction event started a turn: %v", hh.z.stored())
	}
}

// --- end-of-turn repost --------------------------------------------------

// TestFinishedTurnIsRepostedSoTheNotificationCarriesTheAnswer is the
// whole point: Zulip notifies on message CREATION only, so the eager
// "Thinking..." placeholder is what every phone would show. The
// finished answer therefore goes up as a NEW message and the
// placeholder-seeded original is deleted.
func TestFinishedTurnIsRepostedSoTheNotificationCarriesTheAnswer(t *testing.T) {
	hh := newHarness(t, newAgent("Hello, ", "world."), nil)
	hh.deliver(t, "t", mention("say hello"))

	if hh.z.count() != 1 {
		t.Fatalf("expected exactly one surviving message: %v", hh.z.stored())
	}
	if body := hh.z.body(1); body != "" {
		t.Fatalf("the streamed original was not deleted: %q", body)
	}
	final := hh.z.lastID()
	if final == 1 {
		t.Fatal("the answer is still in the message the placeholder created")
	}
	if body := hh.z.lastBody(); !strings.HasSuffix(body, "Hello, world.") {
		t.Fatalf("re-posted body = %q", body)
	}
	// The tail was re-pointed at the new id before being cleared, so a
	// crash inside that window annotates a message that still exists.
	if tails := hh.j.OpenTails(); len(tails) != 0 {
		t.Fatalf("tail not cleared: %+v", tails)
	}
}

// TestRepostCanBeTurnedOff: with repost_on_close false the relay
// behaves exactly as it did before — one message, edited in place.
func TestRepostCanBeTurnedOff(t *testing.T) {
	hh := newHarness(t, newAgent("answer"), func(c *Config) { c.RepostOnClose = false })
	hh.deliver(t, "t", mention("hi"))
	if hh.z.count() != 1 || hh.z.lastID() != 1 {
		t.Fatalf("message was re-posted anyway: %v", hh.z.stored())
	}
	if !strings.Contains(hh.z.body(1), "answer") {
		t.Fatalf("body = %q", hh.z.body(1))
	}
}

// TestARefusedDeleteDisablesRepostingForTheProcess is the circuit
// breaker. A realm that forbids the bot deleting its own messages
// would otherwise get a doubled copy of EVERY turn, forever — worse
// than the notification bug being fixed. The first refusal disables
// reposting, logs once, and the relay degrades to editing in place.
func TestARefusedDeleteDisablesRepostingForTheProcess(t *testing.T) {
	agent := newAgent("first answer")
	hh := newHarness(t, agent, nil)
	hh.z.mu.Lock()
	hh.z.deleteErr = errors.New("delete_own_message_policy")
	hh.z.mu.Unlock()

	hh.deliver(t, "t", mention("hi"))
	// This one turn is duplicated: the copy went up before the delete
	// was refused, which is the price of never losing content.
	if hh.z.count() != 2 {
		t.Fatalf("expected the original plus its copy: %v", hh.z.stored())
	}
	if hh.loggedCount("DISABLING end-of-turn repost") != 1 {
		t.Fatalf("breaker not logged exactly once: %v", hh.logs)
	}

	agent.mu.Lock()
	agent.chunks = []string{"second answer"}
	agent.mu.Unlock()
	before := hh.z.count()
	hh.deliver(t, "t2", mention("again"))
	if hh.z.count() != before+1 {
		t.Fatalf("a later turn was still re-posted: %v", hh.z.stored())
	}
	if !strings.Contains(hh.z.lastBody(), "second answer") {
		t.Fatalf("second turn body = %q", hh.z.lastBody())
	}
	if hh.loggedCount("DISABLING end-of-turn repost") != 1 {
		t.Fatalf("breaker logged more than once: %v", hh.logs)
	}
}

// TestAFailedRepostLeavesTheAnswerInPlace: the re-post itself fails.
// The answer must stay exactly where it was streamed — the failure is
// logged and nothing else happens. It does NOT trip the breaker, which
// is about deletion only.
func TestAFailedRepostLeavesTheAnswerInPlace(t *testing.T) {
	hh := newHarness(t, newAgent("precious output"), nil)
	hh.z.mu.Lock()
	// The placeholder is post #1; the end-of-turn re-post is post #2.
	n := 0
	hh.z.sendHook = func(string) error {
		n++
		if n >= 2 {
			return errors.New("zulip down")
		}
		return nil
	}
	hh.z.mu.Unlock()

	hh.deliver(t, "t", mention("hi"))
	if hh.z.count() != 1 || hh.z.lastID() != 1 {
		t.Fatalf("surface = %v", hh.z.stored())
	}
	if !strings.Contains(hh.z.body(1), "precious output") {
		t.Fatalf("answer lost: %q", hh.z.body(1))
	}
	if !hh.logged("re-posting the answer") {
		t.Fatalf("failure not logged: %v", hh.logs)
	}
	if hh.logged("DISABLING end-of-turn repost") {
		t.Fatal("a failed post must not trip the delete breaker")
	}
}

// lastDeadline is the deadline of the most recent turn's context.
func (a *fakeAgent) lastDeadline(t *testing.T) time.Time {
	t.Helper()
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.deadlines) == 0 {
		t.Fatal("no turn recorded a deadline")
	}
	return a.deadlines[len(a.deadlines)-1]
}

// TestLiveMarkerWhileStreamingThenFooter pins the in-progress
// indicator end to end: while the agent is still working the tail
// message ends in the live marker, and when the turn finishes the
// marker is gone and the status footer has taken its place. The last
// line of the message is therefore always a statement about the turn —
// "still going" or "signed off" — which is what lets a reader on a
// phone tell a live answer from one that stopped mid-sentence.
func TestLiveMarkerWhileStreamingThenFooter(t *testing.T) {
	agent := newAgent("half an ans")
	agent.model = "anthropic/claude-sonnet-4"
	agent.hold = make(chan struct{})
	hh := newHarness(t, agent, nil)

	hh.h.Handle(context.Background(), zulipproto.Event{
		Type: zulipproto.EventMessage,
		Message: &zulipproto.Message{
			SenderID: humanID, SenderName: "Kfet", Content: mention("stream to me"),
			StreamID: 4, Topic: "streaming", Type: "stream",
		},
	})
	deadline := time.After(10 * time.Second)
	for {
		if strings.Contains(hh.z.body(1), "half an ans") {
			break
		}
		select {
		case <-hh.z.posted:
		case <-deadline:
			t.Fatalf("nothing streamed mid-turn; body = %q", hh.z.body(1))
		}
	}
	if got, want := hh.z.body(1), "half an ans"+statusline.Live(); got != want {
		t.Fatalf("mid-turn body = %q, want %q", got, want)
	}

	close(agent.hold)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("WaitIdle: %v", err)
	}
	if got, want := hh.z.lastBody(), "half an ans\n\n*🏛️ sonnet-4*"; got != want {
		t.Fatalf("final body = %q, want %q", got, want)
	}
	// And no copy anywhere still carries the marker — the repost
	// copies the last WRITTEN body, so a marker left in it would be
	// permanent.
	if strings.Contains(strings.Join(hh.z.stored(), "\x00"), statusline.Live()) {
		t.Fatalf("live marker survived the turn: %q", hh.z.stored())
	}
}

// --- submessage events ---------------------------------------------------

// submessageEvent is the shape measured on the live server (Zulip
// 12.2): a poll vote, naming its option by index into a message the
// event does not carry.
func submessageEvent(subID, msgID, sender int64, msgType, content string) zulipproto.Event {
	return zulipproto.Event{
		Type: zulipproto.EventSubmessage, SubmessageID: subID, MessageID: msgID,
		SenderID: sender, MsgType: msgType, Content: content,
	}
}

// TestSubmessageIsObservedAndNothingElse: the relay subscribes to
// widget interactions so a real deployment can show whether anyone
// votes in the agent's polls. It must reach no agent, post nothing and
// start no turn — see BACKLOG.md for the design this is evidence for.
func TestSubmessageIsObservedAndNothingElse(t *testing.T) {
	hh := newHarness(t, newAgent("hello"), func(c *Config) { c.Reactions = true })
	hh.deliver(t, "t", mention("hi"))
	ours := hh.z.lastID()
	hh.z.reset()
	before := hh.promptCount()

	hh.h.Handle(context.Background(), submessageEvent(22, ours, humanID, "widget",
		`{"type":"vote","key":"9,1","vote":1}`))

	if !hh.logged(fmt.Sprintf("widget submessage 22 on message %d", ours)) {
		t.Fatal("the vote was not observable in the log")
	}
	if !hh.logged(`"type":"vote"`) {
		t.Fatal("the log does not carry the payload")
	}
	if got := hh.promptCount(); got != before {
		t.Fatalf("a widget vote reached the agent: %q", hh.lastPrompt())
	}
	if got := hh.z.count(); got != 0 {
		t.Fatalf("a widget vote posted %d message(s)", got)
	}
}

// TestSubmessageOnAStrangersMessageIsDropped is the flood gate. A
// submessage event has the same id-only shape that makes reaction
// events expensive, and the /register narrow does not filter it
// either, so the relay sees the whole realm's widget traffic. Logging
// all of it would be the reaction flood re-routed into the journal.
func TestSubmessageOnAStrangersMessageIsDropped(t *testing.T) {
	hh := newHarness(t, newAgent("hello"), nil)
	hh.deliver(t, "t", mention("hi"))

	hh.h.Handle(context.Background(), submessageEvent(24, 999999, humanID, "widget", "{}"))

	if hh.logged("submessage 24") {
		t.Fatal("a vote on a message the relay knows nothing about was logged")
	}
}

// TestSubmessageWithoutATypeIsIgnored: msg_type is what says which
// widget was touched, and a submessage event without one describes
// nothing this relay could ever report.
func TestSubmessageWithoutATypeIsIgnored(t *testing.T) {
	hh := newHarness(t, newAgent("hello"), nil)
	hh.deliver(t, "t", mention("hi"))
	hh.h.Handle(context.Background(), submessageEvent(23, hh.z.lastID(), humanID, "", "{}"))
	if hh.logged("submessage 23") {
		t.Fatal("a typeless submessage was reported")
	}
}
