// Package journal is the relay's durable, local cache of conversation
// identity.
//
// # Why this exists
//
// The Zulip topic is the session identity, but a topic string is
// arbitrary user text — spaces, slashes, dots, emoji — so it cannot be
// a state-directory path component, and it can be RENAMED at any time.
// Both problems are solved by one indirection: every conversation gets
// a stable, opaque conv-id at first contact, and acp-kit's state
// manager is keyed on that conv-id forever. A rename rewrites the
// alias, not the key, so the live ACP session and its working
// directory survive untouched.
//
// Doing it the other way — keying the session map on the topic and
// "migrating" on rename — looks simpler and is a trap: the state
// manager has no rekey operation, so the old entry lingers holding the
// SAME agent session id, and idle GC eventually reaps it and kills a
// live session out from under the new key.
//
// # Truth vs cache
//
// The topic is truth; this journal is a cache. On any conflict the
// topic wins: an unknown (channel, topic) is simply a new conversation.
// Losing the file costs continuity of naming, never correctness.
package journal

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Key is what a conversation is reached by. Zulip has exactly two
// conversation shapes and one type expresses both, so the journal
// never needs a parallel map:
//
//   - a channel conversation, identified by (StreamID, Topic);
//   - a direct message, identified by the SET of participating user
//     ids — sorted, deduped, and INCLUDING the bot, exactly as Zulip
//     reports it in display_recipient. A group DM is the same shape
//     with more members.
//
// UserIDs being non-empty is the discriminant: a channel conversation
// never carries one, and a DM has no channel or topic. That is why the
// on-disk shape needs no version bump — a pre-DM journal has no
// user_ids anywhere and loads as channel conversations unchanged.
type Key struct {
	// StreamID is the Zulip channel id (channel conversations only).
	StreamID int64 `json:"stream_id,omitempty"`
	// Topic is the current topic string, exactly as Zulip delivers it
	// — never normalised, never case-folded (channel conversations
	// only). It may carry ResolvedPrefix; the index ignores it.
	Topic string `json:"topic,omitempty"`
	// UserIDs is the DM recipient set: sorted, deduped, bot included.
	UserIDs []int64 `json:"user_ids,omitempty"`
}

// Channel returns the key for a channel topic.
func Channel(streamID int64, topic string) Key {
	return Key{StreamID: streamID, Topic: topic}
}

// DM returns the key for a direct-message conversation with the given
// participants. The input is copied, sorted and deduped, so the same
// set in any order — and Zulip's display_recipient order is not
// stable — always yields the same key.
func DM(userIDs []int64) Key {
	ids := make([]int64, len(userIDs))
	copy(ids, userIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) == 0 {
		// An empty set is not a conversation; callers must not build
		// one, and returning the zero Key keeps IsDM honest.
		return Key{}
	}
	return Key{UserIDs: ids}
}

// IsDM reports whether k identifies a direct message.
func (k Key) IsDM() bool { return len(k.UserIDs) > 0 }

// index is the canonical map key. The leading tag keeps the two
// shapes in disjoint namespaces for good, so no channel key can ever
// collide with a DM key.
func (k Key) index() string {
	if k.IsDM() {
		return "d\x00" + k.userList()
	}
	return "c\x00" + strconv.FormatInt(k.StreamID, 10) + "\x00" + BaseTopic(k.Topic)
}

// ResolvedPrefix is what Zulip puts in front of a topic name to mark the
// topic resolved (RESOLVED_TOPIC_PREFIX on the server). The relay
// toggles it to show whether agent work is live in the topic, when
// "topic_status" is "resolve".
const ResolvedPrefix = "✔ "

// statusPrefixes holds the extra topic-name prefixes the relay puts in
// front of a topic to show its status ("topic_status": "emoji"). Each
// one is a glyph and a space. It is written once at start-up by
// SetStatusPrefixes and read on every lookup, hence the atomic.
var statusPrefixes atomic.Pointer[[]string]

// SetStatusPrefixes makes BaseTopic strip the given glyphs, each with
// one space after it, as well as ResolvedPrefix. Empty glyphs are
// ignored. Call it once, before the journal is opened: the index is
// built on BaseTopic, and a set that changes under a loaded index
// would split one conversation into two.
func SetStatusPrefixes(glyphs ...string) {
	var ps []string
	for _, g := range glyphs {
		if g != "" {
			ps = append(ps, g+" ")
		}
	}
	statusPrefixes.Store(&ps)
}

// StatusPrefix returns glyph with the space the relay puts after it,
// or "" for no glyph.
func StatusPrefix(glyph string) string {
	if glyph == "" {
		return ""
	}
	return glyph + " "
}

// BaseTopic returns topic without its status prefixes: the resolved
// prefix and every glyph SetStatusPrefixes named. Zulip strips every
// leading resolved prefix when a topic is unresolved, so this strips
// any run of them, in any order.
//
// The index is built on the BASE topic, so "foo", "✔ foo" and "⧗ foo"
// are one conversation: a status change must never cost a topic its
// session.
func BaseTopic(topic string) string {
	var extra []string
	if p := statusPrefixes.Load(); p != nil {
		extra = *p
	}
	for {
		cut := false
		for _, pre := range append([]string{ResolvedPrefix}, extra...) {
			if rest, ok := strings.CutPrefix(topic, pre); ok {
				topic, cut = rest, true
			}
		}
		if !cut {
			return topic
		}
	}
}

// IsResolved reports whether topic carries the resolved prefix.
func IsResolved(topic string) bool { return strings.HasPrefix(topic, ResolvedPrefix) }

// userList renders the DM participant set as "4,9".
func (k Key) userList() string {
	parts := make([]string, len(k.UserIDs))
	for i, id := range k.UserIDs {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ",")
}

// Label renders a key for the operator log.
//
// Deliberately NOT called String: Conv embeds Key, so a String method
// here would be promoted and silently turn every `%v` of a Conv — which
// is what carries the conv-id — into a rendering of its key alone.
func (k Key) Label() string {
	if k.IsDM() {
		return "DM " + k.userList()
	}
	return "channel " + strconv.FormatInt(k.StreamID, 10) + " > " + strconv.Quote(k.Topic)
}

// normalise canonicalises a key loaded from disk, so a hand-edited
// journal with an unsorted or duplicated user_ids list still indexes
// the same as the set Zulip delivers.
func (k Key) normalise() Key {
	if k.IsDM() {
		return DM(k.UserIDs)
	}
	return k
}

// Parent is the conversation a BRANCHED conversation was spun off
// from, together with the exact message the branch happened at.
//
// It is the whole permission model of `history(origin: true)` in one
// struct: a session may read its declared parent conversation, clamped
// to messages at or before MessageID, and nothing else. There is
// deliberately no chain — a parent's own parent is not reachable, so
// "read my ancestors" can never quietly become "read everything".
//
// The bare message id is stored alongside the key rather than a
// `#**channel>topic@id**` link, because `!archive` (and any human) can
// move a topic to another channel and a rendered link would then rot.
// The id is unique per realm and stable forever; the key is the cache.
type Parent struct {
	// Key is the parent conversation, flattened into the enclosing
	// JSON object exactly as Conv flattens its own.
	Key
	// MessageID is the id of the `!branch` message itself: the
	// branch point. A read of the parent is clamped to messages at or
	// before it, so a branched session never sees what its origin
	// went on to say afterwards.
	MessageID int64 `json:"message_id,omitempty"`
	// By, At and Seed are the audit record of the branch: who started
	// it (a user name, or the relay's own name when an agent called the
	// `branch` tool), when (Unix seconds), and the first message it was
	// started with, cut to SeedAuditRunes. They grant nothing — the
	// permission model is Key and MessageID alone — and an entry written
	// before they existed simply has them empty.
	By   string `json:"by,omitempty"`
	At   int64  `json:"at,omitempty"`
	Seed string `json:"seed,omitempty"`
}

// SeedAuditRunes bounds Parent.Seed, so a long opening message cannot
// bloat the journal, which is rewritten whole on every commit.
const SeedAuditRunes = 500

// Conv is one conversation: its key, its stable conv-id, and the id of
// the tail message the relay currently owns.
type Conv struct {
	// ID is the stable, opaque conversation id. It is a safe single
	// path component and is used as the acp-kit state manager key.
	ID string `json:"id"`
	// Key is flattened into the enclosing JSON object, which is what
	// keeps the pre-DM on-disk shape ({"id","stream_id","topic"})
	// readable and writable unchanged.
	Key
	// User and UserName name the human a per-user session serves
	// (session_scope "thread_user"). They are set per turn by the
	// relay and are never saved: the journal maps a topic, and one
	// topic holds the sessions of many users. 0 means the topic's one
	// shared session.
	User     int64  `json:"-"`
	UserName string `json:"-"`
	// TailID is the message the relay is currently streaming into, or
	// 0 when no turn is in flight. A non-zero value surviving a
	// restart means that turn was interrupted.
	TailID int64 `json:"tail_id,omitempty"`
	// OptsID is the message id of this conversation's `!opts` control
	// message — the single self-updating options panel the relay
	// PATCHes rather than re-posting. 0 when there is none yet.
	//
	// It lives here, next to TailID, because it is the same kind of
	// fact: "which message in this conversation does the relay own".
	// Losing it costs one extra control message, never correctness —
	// the topic is truth and a stale id simply fails its edit and is
	// replaced.
	OptsID int64 `json:"opts_id,omitempty"`
	// PollID is the message id of this conversation's model POLL —
	// the second half of the `!opts` control pair. 0 when there is
	// none yet.
	//
	// A sibling of OptsID rather than a reuse of it, because the two
	// are different messages with different widgets and both are live
	// at once: the panel carries a zform, the poll carries a poll, and
	// one message can hold only one widget_content. Overloading OptsID
	// would mean a vote and a button click could not both be resolved.
	// Retirement takes the pair together, so they are always set and
	// cleared as one.
	PollID int64 `json:"poll_id,omitempty"`
	// PollReplies is what the options on PollID MEAN: the `!command`
	// each option stands for, by index, exactly as the poll was
	// posted. A vote dispatches the string verbatim — no reassembly,
	// no verb prepended, no id extracted.
	//
	// It is verbatim because the reply is the canonical form of a
	// choice: it is the string a human could have typed, the string a
	// zform button carries, and the string dispatch parses. Storing a
	// narrower fact (a bare model id, say) and rebuilding the command
	// at vote time makes the poll's meaning depend on the rebuilder,
	// so a second kind of poll would need a second rebuilder and a
	// discriminator to choose between them. There is none: there is
	// one table of commands.
	//
	// THE RULE, and it is the whole safety argument: a persisted reply
	// is only ever RELAY-AUTHORED. Model ids from the agent's own
	// model list, provider ids from AuthMethods() — never text taken
	// from the message that triggered the poll, not even after
	// validation, and never text from the agent's prose. A persisted
	// reply is an arbitrary command replayed later by whoever taps an
	// option; the ONLY reason that is safe is that no user text ever
	// reaches it. A poll whose options were built from a user's filter
	// string, or from anything else a prompt could influence, would be
	// a stored command-injection with a tap for a trigger. (`!model
	// <filter>` narrows its options WITH user text and still obeys
	// this: the filter selects which relay-authored ids appear; it is
	// never itself written into a reply.)
	//
	// It is persisted rather than recomputed, and that is a
	// correctness requirement, not a cache. The option order depends
	// on the conversation's effective model (current is pinned first),
	// on the agent's model list, and — under a filter — on a query
	// string nothing else records, none of which survives a graceful
	// reload. A relay that re-derived this after an exec would resolve
	// a vote to a DIFFERENT command than the one written on the
	// option, silently.
	//
	// Storing it is safe because a widget message is SEALED: a poll
	// cannot be edited (400 "Widgets cannot be edited."), so the
	// options on the server can never drift from what was written here
	// when the pair was posted. Bounded by optsModelCap short strings
	// per conversation.
	//
	// The JSON key CHANGED with the field (`poll_models` →
	// `poll_replies`) and deliberately was not reused. The old key held
	// bare model ids; read as replies they carry no sigil and so
	// dispatch to nothing. Ignoring them instead makes a poll that was
	// live across the upgrade merely inert — a vote is logged and
	// dropped, and the next `!opts` or model change repaints the pair —
	// rather than resolving against a table written under the other
	// meaning.
	PollReplies []string `json:"poll_replies,omitempty"`
	// LastOwnID is the newest message the RELAY ITSELF has posted in
	// this conversation, or 0 when it has posted none.
	//
	// It is deliberately NOT the tail: TailID means "a turn was in
	// flight here", and it is CLEARED when the turn ends, so it cannot
	// answer "which message is mine" for a finished conversation. The
	// react-to-archive gesture is defined on the relay's last message,
	// and an in-memory-only answer made the gesture stop working on
	// every existing topic at every restart and every reload.
	//
	// Monotonic: Zulip message ids increase, and the two writers — a
	// turn's tail and an out-of-band post — are not ordered with
	// respect to each other, so the newest wins (see SetLastOwn).
	// Cleared, never inherited, when a conversation is retired: a
	// conversation that is over owns no message any more.
	LastOwnID int64 `json:"last_own_id,omitempty"`
	// Parent, when set, is the conversation this one was BRANCHED
	// from — see Parent. It is what `history(origin: true)` reads,
	// and the only cross-conversation read the relay permits.
	//
	// It belongs to the PLACE rather than to the session: the topic
	// was branched from somewhere, and that stays true across `!new`,
	// so Retire carries it to the fresh conversation exactly as it
	// carries the `!opts` panel. Absent in a pre-branch journal, so no
	// version bump is needed.
	Parent *Parent `json:"parent,omitempty"`
	// Turns maps the conversation's recent turns to the agent's leaf
	// entry at the end of each, oldest first, at most MaxTurns. A
	// branch from a message forks the origin session at the leaf of
	// the turn that contains the message (see TurnLeaf).
	//
	// An abstained turn counts against MaxTurns too: its prompt is in
	// the session.
	//
	// It belongs to the SESSION, not to the place: a leaf id names an
	// entry in one agent session, so `!new` does not carry it to the
	// fresh conversation. A failed resume replaces the session but
	// keeps the conversation; forkBranch then retries at the session
	// leaf. Absent in an older journal, so no version
	// bump is needed.
	Turns []Turn `json:"turns,omitempty"`
	// State is what the user must do with the topic, or nil when
	// nobody has recorded it yet. See topicstate.go. It belongs to the
	// PLACE: `!new` carries it to the fresh conversation.
	State *TopicState `json:"state,omitempty"`
	// LastActivity is when a human or the relay last wrote in the
	// topic, in Unix milliseconds, or 0 when unknown. Carried by `!new`.
	LastActivity int64 `json:"last_activity_at,omitempty"`
	// ActivitySince counts the turns that started since State was last
	// recorded. Carried by `!new`.
	ActivitySince int `json:"activity_since_state,omitempty"`
	// Retired marks a conversation the user replaced with `!new`. It
	// keeps its id — and therefore its state/convs/<id>/ directory,
	// which is never deleted — but it no longer answers to its key,
	// so nothing can reach it again.
	//
	// It stays in the file rather than being dropped for two reasons:
	// it is the record of which state dirs are dead, and a turn still
	// unwinding on the retired conversation resolves its own id
	// through SetTail without hitting "unknown conversation". Absent
	// in a pre-!new journal, so no version bump is needed.
	Retired bool `json:"retired,omitempty"`
	// Archived is where the archive control moved the topic, or nil.
	// Key keeps the place it came from, so the pair is what `!restore`
	// needs to move it back. Set only on a retired conversation. A
	// restore sets the zero Place: the topic is in no archive, and the
	// conversation is no fallback candidate either. Absent in an older
	// journal: see Journal.Archived for that case.
	Archived *Place `json:"archived,omitempty"`
	// Created is when the relay minted the conversation, in Unix
	// milliseconds, or 0 for one minted before the field existed. It is
	// what decides between two sidecars that claim one key when the
	// journal is rebuilt (see adoptSidecars).
	Created int64 `json:"created,omitempty"`
}

// Place is one channel topic.
type Place struct {
	StreamID int64  `json:"stream_id"`
	Topic    string `json:"topic"`
}

// nowMillis is the clock for Conv.Created; tests replace it.
var nowMillis = func() int64 { return time.Now().UnixMilli() }

// Turn is one finished turn: the Zulip messages that bound it and the
// agent's leaf entry id at its end.
type Turn struct {
	// PromptID is the message that started the turn. It is 0 for a
	// turn that no single message started (a batched reaction, a fired
	// schedule).
	PromptID int64 `json:"prompt_id,omitempty"`
	// ReplyID is the first message of the turn's answer, or 0 when the
	// turn posted nothing (the agent abstained).
	ReplyID int64 `json:"reply_id,omitempty"`
	// Leaf is the agent's id for the last entry of the turn, valid as
	// the session/fork `_meta.at`.
	Leaf string `json:"leaf"`
}

// start is the first message of the turn.
func (t Turn) start() int64 {
	if t.PromptID != 0 {
		return t.PromptID
	}
	return t.ReplyID
}

// MaxTurns bounds Conv.Turns, because the journal is rewritten whole
// on every commit. A branch from a message older than the oldest kept
// turn forks at the session's leaf instead.
const MaxTurns = 64

// file is the on-disk shape. Stored as a list so the file stays
// readable and diffable by an operator.
type file struct {
	Version int    `json:"version"`
	Convs   []Conv `json:"convs"`
	// Alarms maps a schedule id to the relay message that carries its
	// :alarm_clock: reaction. See SetAlarm. Absent in a pre-alarm
	// journal, so no version bump is needed.
	Alarms map[string]int64 `json:"alarms,omitempty"`
	// Heartbeats maps a schedule id to its heartbeat message. See
	// SetHeartbeat. Absent in an older journal; no version bump.
	Heartbeats map[string]Heartbeat `json:"heartbeats,omitempty"`
	// Views maps a view or notify key to what the relay posted for
	// it. See SetView. Absent in an older journal; no version bump.
	Views map[string]ViewRecord `json:"views,omitempty"`
}

// ViewRecord is what the relay posted for one view or notify entry.
type ViewRecord struct {
	// MsgID is the view message. A notify entry has none.
	MsgID int64 `json:"msg_id,omitempty"`
	// Edits counts the edits of MsgID. publishView posts a new view
	// message once it reaches viewMaxEdits.
	Edits int `json:"edits,omitempty"`
	// HistBytes sums the text of every edit of MsgID: about the size
	// of the edit history Zulip stores in the message row, which it
	// rewrites on each edit. publishView posts a new view message once
	// it reaches viewMaxHistBytes.
	HistBytes int `json:"hist_bytes,omitempty"`
	// Notices maps a conv-id to its notice message.
	Notices map[string]int64 `json:"notices,omitempty"`
}

// Heartbeat is the small message a scheduled turn that had nothing to
// say keeps up to date, instead of posting a new message each time.
type Heartbeat struct {
	// MsgID is the heartbeat message.
	MsgID int64 `json:"msg_id"`
	// Count is how many checks the message reports.
	Count int `json:"count"`
	// Hash is set when MsgID is a scheduled ANSWER, not a heartbeat
	// line: the normalised hash of that answer. A later fire with the
	// same hash edits the message instead of posting a new one.
	Hash string `json:"hash,omitempty"`
}

const currentVersion = 1

// Journal is the persisted alias map. Safe for concurrent use.
type Journal struct {
	path string

	mu    sync.Mutex
	byID  map[string]*Conv
	byKey map[string]*Conv
	// alarms is file.Alarms: schedule id → the message id that
	// carries the schedule's reaction.
	alarms map[string]int64
	// heartbeats is file.Heartbeats.
	heartbeats map[string]Heartbeat
	// views is file.Views.
	views map[string]ViewRecord
}

// Open loads the journal at path, creating an empty one if the file
// does not exist. A corrupt file is an error, not a silent reset: the
// operator should see it.
func Open(path string) (*Journal, error) {
	j := &Journal{path: path, byID: map[string]*Conv{}, byKey: map[string]*Conv{}, alarms: map[string]int64{}, heartbeats: map[string]Heartbeat{}, views: map[string]ViewRecord{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("journal: adopted %d conversations", j.adoptSidecars())
		return j, nil
	}
	if err != nil {
		return nil, fmt.Errorf("journal: read %s: %w", path, err)
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("journal: parse %s: %w", path, err)
	}
	for i := range f.Convs {
		c := f.Convs[i]
		c.Key = c.Key.normalise()
		// A parent with no branch point is not a parent: it names a
		// conversation with nothing to clamp a read to. Branch refuses
		// to write one, so this can only come from a hand-edited file
		// — and dropping it here is what keeps every reader free of
		// the question.
		if c.Parent != nil && c.Parent.MessageID != 0 {
			p := *c.Parent
			p.Key = p.Key.normalise()
			c.Parent = &p
		} else {
			c.Parent = nil
		}
		j.dedupe(&c)
		j.index(&c)
	}
	for id, msg := range f.Alarms {
		j.alarms[id] = msg
	}
	for id, hb := range f.Heartbeats {
		j.heartbeats[id] = hb
	}
	for id, b := range f.Views {
		j.views[id] = b
	}
	log.Printf("journal: adopted %d conversations", j.adoptSidecars())
	return j, nil
}

// dedupe resolves a key clash at load time. A journal written before
// the index ignored the resolved prefix can hold "foo" and "✔ foo" as
// two live conversations, which now share one key. The one the relay
// answered in last (the higher LastOwnID — message ids only grow) keeps
// the key; the other is retired, exactly as `!new` retires one, so its
// files stay on disk and its id still resolves.
func (j *Journal) dedupe(c *Conv) {
	if c.Retired {
		return
	}
	prev, clash := j.byKey[c.Key.index()]
	if !clash {
		return
	}
	if c.LastOwnID > prev.LastOwnID {
		prev.Retired = true
		return
	}
	c.Retired = true
}

// index installs c in both maps. Caller holds mu (or is Open, which
// has no concurrent users yet). A retired conversation is addressable
// by id only: its key belongs to whatever replaced it.
func (j *Journal) index(c *Conv) {
	j.byID[c.ID] = c
	if !c.Retired {
		j.byKey[c.Key.index()] = c
	}
}

// Lookup returns the conversation for k, if known.
func (j *Journal) Lookup(k Key) (Conv, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byKey[k.index()]
	if !ok {
		return Conv{}, false
	}
	return *c, true
}

// Current returns k with the topic string the journal holds for it,
// or k itself when the journal does not know it.
//
// A key parsed back from a token carries the BASE topic (see
// BaseTopic). Anything that POSTS with such a key must post to the
// topic as it is now — "✔ foo" when the topic is resolved — or Zulip
// starts a second topic named "foo".
func (j *Journal) Current(k Key) Key {
	if c, ok := j.Lookup(k); ok {
		return c.Key
	}
	return k
}

// CurrentByID returns the key the journal holds now for conversation
// convID. ok is false when the conversation is unknown or retired.
//
// Work that outlives the message which started it (a quick reply, a
// notice) must post by conv-id, not by key: a topic renamed meanwhile
// leaves the old key unknown, and Current would hand it back, so Zulip
// would start a stray topic under the old name.
func (j *Journal) CurrentByID(convID string) (Key, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok || c.Retired {
		return Key{}, false
	}
	return c.Key, true
}

// LookupID returns the conversation with the given conv-id, if known.
//
// This is the reverse of the usual direction and exists for exactly one
// caller: the self-hosted MCP server keys its sessions by conv-id (the
// state manager's key, which is the working directory's name), while
// the command broker is addressed by KEY token. A loopback tool call
// arrives with the former and must be answered in terms of the latter.
// A retired conversation is still resolvable by id — the tool call
// came from a session that was created before the retirement, and
// saying "no such conversation" would be a lie about where the call
// came from.
func (j *Journal) LookupID(convID string) (Conv, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return Conv{}, false
	}
	return *c, true
}

// Ensure returns the conversation for k, allocating a fresh conv-id
// and persisting it if this is the first time the relay has seen the
// key.
func (j *Journal) Ensure(k Key) (Conv, error) {
	j.mu.Lock()
	if c, ok := j.byKey[k.index()]; ok {
		out := *c
		j.mu.Unlock()
		return out, nil
	}
	c := &Conv{ID: j.newID(), Key: k, Created: nowMillis()}
	j.index(c)
	out := *c
	err := j.commit(func() {
		delete(j.byID, c.ID)
		delete(j.byKey, k.index())
	})
	if err == nil {
		j.syncSidecars(nil, c)
	}
	j.mu.Unlock()
	if err != nil {
		return Conv{}, err
	}
	return out, nil
}

// Rename migrates the conversation at (streamID, oldTopic) to
// newTopic, keeping its conv-id — and therefore its live ACP session
// and working directory — intact.
//
// Channel conversations only: a DM has no topic, so there is nothing
// here for one to match. Its key is in a disjoint namespace, which is
// what makes that structural rather than a convention.
//
// Returns ok=false when the old topic is unknown (nothing to migrate)
// or when the new topic already has its own conversation, in which
// case the existing one wins and the moved conversation is retired. The topic
// is truth: two conv-ids must never share a key.
func (j *Journal) Rename(streamID int64, oldTopic, newTopic string) (Conv, bool, error) {
	return j.Move(streamID, oldTopic, streamID, newTopic)
}

// Move is Rename generalised to a change of CHANNEL as well as topic,
// which is what Zulip delivers when a topic is moved to another
// channel: one update_message event carrying the old channel, the new
// channel and both topics.
//
// It is the same migration in every other respect — the conv-id, its
// ACP session and its working directory follow the conversation — and
// the same two refusals apply: an unknown source is nothing to move,
// and a destination that already has a conversation keeps it, because
// two conv-ids must never answer to one key.
//
// Whether a moved-to channel is one the relay SERVES is not a question
// for the journal; the caller decides that before calling (see
// handler.handleUpdate, which retires rather than follows a
// conversation out of the served set).
func (j *Journal) Move(oldStreamID int64, oldTopic string, newStreamID int64, newTopic string) (Conv, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	oldK, newK := Channel(oldStreamID, oldTopic), Channel(newStreamID, newTopic)
	oldKey, newKey := oldK.index(), newK.index()
	c, ok := j.byKey[oldKey]
	if oldKey == newKey {
		// Same conversation, and at most a resolve or an unresolve:
		// the key stays, only the topic string it is posted to moves.
		if !ok || c.Topic == newTopic {
			return Conv{}, false, nil
		}
		prev := c.Topic
		c.Topic = newTopic
		out := *c
		return out, true, j.commitSync(func() { c.Topic = prev }, c)
	}
	if !ok {
		return Conv{}, false, nil
	}
	delete(j.byKey, oldKey)
	if existing, clash := j.byKey[newKey]; clash {
		// The destination already has a conversation. Keep it, and
		// retire the migrated one rather than leaving two conv-ids
		// answering to the same key. Retired, not dropped: its sidecar
		// stays on disk, and a dropped entry would come back live from
		// it on the next start.
		c.Retired = true
		// The dropped conversation's children go to the one that keeps
		// the key, or a later topic of the old name would inherit them.
		moved := j.repointChildren(oldKey, newK)
		out := *existing
		return out, false, j.commitSync(func() {
			for _, ch := range moved {
				ch.Parent.Key = oldK
			}
			c.Retired = false
			j.byKey[oldKey] = c
		}, append(moved, c)...)
	}
	c.StreamID, c.Topic = newStreamID, newTopic
	j.byKey[newKey] = c
	// The children follow their parent. Children reads the parent
	// pointer by key, so a pointer left at the old key would orphan
	// every branch of a renamed topic — and hand them to a LATER topic
	// of the old name.
	moved := j.repointChildren(oldKey, newK)
	out := *c
	return out, true, j.commitSync(func() {
		for _, ch := range moved {
			ch.Parent.Key = oldK
		}
		delete(j.byKey, newKey)
		c.StreamID, c.Topic = oldStreamID, oldTopic
		j.byKey[oldKey] = c
	}, append(moved, c)...)
}

// repointChildren moves every parent pointer at oldIdx to k and
// returns the conversations it changed. Caller holds mu.
func (j *Journal) repointChildren(oldIdx string, k Key) []*Conv {
	var moved []*Conv
	for _, ch := range j.byID {
		if ch.Parent != nil && ch.Parent.Key.index() == oldIdx {
			ch.Parent.Key = k
			moved = append(moved, ch)
		}
	}
	return moved
}

// Children returns the live conversations BRANCHED directly out of k:
// those whose parent pointer names k. Retired ones are left out — they
// no longer answer to a topic. Ordered by conv-id.
//
// It is one hop by construction, exactly as the parent pointer is: a
// child's own children are not returned.
func (j *Journal) Children(k Key) []Conv {
	idx := k.normalise().index()
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Conv
	for _, c := range j.byID {
		if !c.Retired && c.Parent != nil && c.Parent.Key.index() == idx {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Same reports whether k and o name the same conversation, ignoring
// the resolved prefix and the order of DM participants.
func (k Key) Same(o Key) bool { return k.normalise().index() == o.normalise().index() }

// Retire replaces the conversation at k with a brand-new one, which is
// what `!new` does. The old conversation keeps its id and its
// state/convs/<id>/ directory — nothing on disk is deleted — it simply
// stops answering to k, and a fresh conv-id takes its place.
//
// This is the only way to start over in a direct message, where the
// key is the participant set and therefore fixed forever. In a channel
// a new topic would do, but `!new` works there too.
//
// The retired conversation's tail is cleared as part of the same
// atomic write: the next turn must never stream into the message the
// retired conversation was mid-way through. Its `!opts` control
// message id moves to the fresh conversation instead of being
// cleared — see below.
//
// Returns existed=false, and allocates nothing, when k is unknown —
// there is no conversation to retire, and inventing one would create
// state the user never asked for.
func (j *Journal) Retire(k Key) (prev, fresh Conv, existed bool, err error) {
	return j.retire(k, true)
}

// RetireGone retires the conversation at k because its topic LEFT the
// place k names: an archive, a delete, or a move to a channel the relay
// does not serve. Unlike Retire it mints no replacement. A replacement
// would inherit the topic state and stay listed in every view of the
// source channel, for a topic that is no longer there. A later message
// at k gets a fresh conversation from Ensure, as any new topic does.
func (j *Journal) RetireGone(k Key) (prev Conv, existed bool, err error) {
	prev, _, existed, err = j.retire(k, false)
	return prev, existed, err
}

// retire is Retire, and RetireGone when mint is false.
func (j *Journal) retire(k Key, mint bool) (prev, fresh Conv, existed bool, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	idx := k.index()
	old, ok := j.byKey[idx]
	if !ok {
		return Conv{}, Conv{}, false, nil
	}
	prevTail := old.TailID
	prevOpts := old.OptsID
	prevPoll := old.PollID
	prevPollReplies := old.PollReplies
	prevOwn := old.LastOwnID
	old.Retired = true
	old.TailID = 0
	// The last-own-message record dies with the conversation, and is
	// NOT inherited by the replacement. It is the anchor the archive
	// gesture is defined on, and a retired conversation must not be
	// reachable through one — neither as itself nor through whatever
	// took its place.
	old.LastOwnID = 0
	// The `!opts` panel belongs to the PLACE, not to the session: it
	// is still sitting in the same topic after `!new`, so the fresh
	// conversation inherits it and keeps updating that one message
	// instead of leaving a stale panel behind and posting a second.
	old.OptsID = 0
	old.PollID = 0
	old.PollReplies = nil
	delete(j.byKey, idx)
	// The parent pointer belongs to the place too: the topic was
	// branched from somewhere, and `!new` does not un-branch it. The
	// retired conversation keeps its own copy — it is the record of
	// where that session's context came from.
	// So do the topic state and its activity facts: `!new` resets the
	// session, not what the user must do with the topic.
	undo := func() {
		old.Retired, old.TailID, old.OptsID, old.LastOwnID = false, prevTail, prevOpts, prevOwn
		old.PollID, old.PollReplies = prevPoll, prevPollReplies
		j.byKey[idx] = old
	}
	if !mint {
		return *old, Conv{}, true, j.commitSync(undo, old)
	}
	c := &Conv{ID: j.newID(), Key: k, OptsID: prevOpts, PollID: prevPoll, PollReplies: prevPollReplies, Parent: old.Parent, Created: nowMillis(),
		State: old.State, LastActivity: old.LastActivity, ActivitySince: old.ActivitySince}
	j.index(c)
	prev, fresh = *old, *c
	return prev, fresh, true, j.commitSync(func() {
		delete(j.byID, c.ID)
		undo()
	}, old, c)
}

// SetTail records the message id the relay is streaming into for a
// conversation. Pass 0 to clear it when the turn completes.
func (j *Journal) SetTail(convID string, msgID int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return fmt.Errorf("journal: unknown conversation %q", convID)
	}
	if c.TailID == msgID {
		return nil
	}
	prev := c.TailID
	c.TailID = msgID
	return j.commit(func() { c.TailID = prev })
}

// SetOpts records a conversation's `!opts` control pair: the panel
// (zform), the model poll, and what the poll's options mean — the
// verbatim `!command` behind each option. Pass 0 / nil to forget them.
//
// ONE setter for all three, deliberately. They are posted together and
// retired together, and a separate setter each would allow a commit to
// land for the panel and fail for the poll — leaving a live poll no
// vote could ever resolve, or worse, a poll whose recorded meaning
// belongs to the poll before it. The pair is one fact about the
// conversation, so it is one write.
//
// Separate from SetTail on purpose: the two are owned by different
// lifecycles — the tail belongs to one turn, the control pair outlives
// every turn in the conversation — and folding them into one setter
// would make a streaming turn able to clobber the panel's id.
func (j *Journal) SetOpts(convID string, optsID, pollID int64, pollReplies []string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return fmt.Errorf("journal: unknown conversation %q", convID)
	}
	if c.OptsID == optsID && c.PollID == pollID && slices.Equal(c.PollReplies, pollReplies) {
		return nil
	}
	prevOpts, prevPoll, prevReplies := c.OptsID, c.PollID, c.PollReplies
	c.OptsID, c.PollID, c.PollReplies = optsID, pollID, slices.Clone(pollReplies)
	return j.commit(func() { c.OptsID, c.PollID, c.PollReplies = prevOpts, prevPoll, prevReplies })
}

// SetLastOwn records the newest message the relay itself has posted in
// a conversation. Pass 0 to forget it.
//
// The write is MONOTONIC: an id at or below the one already recorded
// is dropped rather than stored, because the two callers — a turn's
// tail and an out-of-band post such as an `!opts` panel or an archive
// warning — are not ordered with respect to each other, and the record
// means "newest". Clearing is the one way the value goes backwards,
// and it is explicit.
//
// Separate from SetTail for the reason spelled out on Conv.LastOwnID:
// a tail is one turn's streaming target and is cleared when the turn
// ends; this outlives every turn in the conversation.
func (j *Journal) SetLastOwn(convID string, msgID int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return fmt.Errorf("journal: unknown conversation %q", convID)
	}
	if msgID == 0 && c.LastOwnID == 0 {
		return nil
	}
	if msgID != 0 && msgID <= c.LastOwnID {
		return nil
	}
	prev := c.LastOwnID
	c.LastOwnID = msgID
	return j.commit(func() { c.LastOwnID = prev })
}

// SetArchived records where the topic of a conversation was archived
// to. The zero Place marks it restored.
func (j *Journal) SetArchived(convID string, p *Place) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return fmt.Errorf("journal: unknown conversation %q", convID)
	}
	prev := c.Archived
	c.Archived = p
	return j.commit(func() { c.Archived = prev })
}

// Archived finds the retired conversation whose topic is now at
// (streamID, topic) in the archive channel. Its Key is the place the
// topic came from.
//
// A conversation archived before Conv.Archived existed has no record.
// For it, Archived falls back to the retired conversations of the same
// topic name in other channels, and answers only when all of them
// came from ONE channel; legacy is then true. Two candidate channels
// are a guess, and a restore must not guess.
func (j *Journal) Archived(streamID int64, topic string) (c Conv, legacy, ok bool) {
	same := func(a, b string) bool { return strings.EqualFold(BaseTopic(a), BaseTopic(b)) }
	newer := func(a, b *Conv) bool {
		return b == nil || a.Created > b.Created || (a.Created == b.Created && a.ID > b.ID)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	var exact, old *Conv
	streams := map[int64]bool{}
	for _, x := range j.byID {
		if !x.Retired || x.Key.IsDM() {
			continue
		}
		if x.Archived != nil {
			if x.Archived.StreamID == streamID && same(x.Archived.Topic, topic) && newer(x, exact) {
				exact = x
			}
			continue
		}
		if x.Key.StreamID != streamID && same(x.Key.Topic, topic) {
			streams[x.Key.StreamID] = true
			if newer(x, old) {
				old = x
			}
		}
	}
	switch {
	case exact != nil:
		return *exact, false, true
	case len(streams) == 1:
		return *old, true, true
	}
	return Conv{}, false, false
}

// MaxLeafBytes bounds Turn.Leaf. The id comes from the agent, and the
// journal is rewritten whole on every commit.
const MaxLeafBytes = 256

// RecordTurn appends a finished turn to a conversation's Turns. A turn
// with no leaf, with no message id, or with a leaf longer than
// MaxLeafBytes is ignored: nothing could look it up, or it is not an id.
func (j *Journal) RecordTurn(convID string, t Turn) error {
	if t.Leaf == "" || len(t.Leaf) > MaxLeafBytes || t.start() == 0 {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return fmt.Errorf("journal: unknown conversation %q", convID)
	}
	prev := c.Turns
	next := append(slices.Clone(prev), t)
	if len(next) > MaxTurns {
		next = next[len(next)-MaxTurns:]
	}
	c.Turns = next
	return j.commit(func() { c.Turns = prev })
}

// TurnLeaf returns the leaf of the turn in conversation convID that
// contains message msgID: the newest turn that started at or before
// msgID. So a message posted after a turn and before the next one maps
// to that turn. It returns "" when no kept turn started at or before
// msgID.
func (j *Journal) TurnLeaf(convID string, msgID int64) string {
	j.mu.Lock()
	defer j.mu.Unlock()
	c, ok := j.byID[convID]
	if !ok {
		return ""
	}
	leaf, best := "", int64(0)
	for _, t := range c.Turns {
		if s := t.start(); s > 0 && s <= msgID && s >= best {
			leaf, best = t.Leaf, s
		}
	}
	return leaf
}

// SetAlarm records that msgID carries the :alarm_clock: reaction for
// the schedule schedID.
//
// It is keyed by the schedule, not by the conversation, because the
// two lifecycles differ: a schedule belongs to the PLACE (its token),
// and survives `!new`, which retires the conversation. It is persisted
// because a graceful reload is routine, and a reaction that no restart
// can ever clear is a false claim that something is still armed.
func (j *Journal) SetAlarm(schedID string, msgID int64) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	prev, had := j.alarms[schedID]
	j.alarms[schedID] = msgID
	return j.commit(func() {
		if had {
			j.alarms[schedID] = prev
		} else {
			delete(j.alarms, schedID)
		}
	})
}

// TakeAlarm forgets the reaction record of schedID and returns the
// message that carried it. shared is true when another schedule still
// points at the same message: the caller must then keep the reaction,
// because one turn can arm several schedules. ok is false when there is
// no record.
func (j *Journal) TakeAlarm(schedID string) (msgID int64, shared, ok bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	msgID, ok = j.alarms[schedID]
	if !ok {
		return 0, false, false
	}
	delete(j.alarms, schedID)
	for _, m := range j.alarms {
		if m == msgID {
			shared = true
			break
		}
	}
	// A failed write only means the record returns on the next start,
	// where the next take clears it again; the reaction is removed
	// either way. That is why the error is not surfaced.
	_ = j.commit(func() {})
	return msgID, shared, true
}

// Heartbeat returns the heartbeat record of the schedule schedID.
func (j *Journal) Heartbeat(schedID string) (Heartbeat, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	hb, ok := j.heartbeats[schedID]
	return hb, ok
}

// SetHeartbeat records the heartbeat message of the schedule schedID.
// It is persisted so a restart edits the same message and does not post
// a new one.
func (j *Journal) SetHeartbeat(schedID string, hb Heartbeat) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	prev, had := j.heartbeats[schedID]
	j.heartbeats[schedID] = hb
	return j.commit(func() {
		if had {
			j.heartbeats[schedID] = prev
		} else {
			delete(j.heartbeats, schedID)
		}
	})
}

// View returns the record of the view or notify entry key.
func (j *Journal) View(key string) ViewRecord {
	j.mu.Lock()
	defer j.mu.Unlock()
	b := j.views[key]
	b.Notices = maps.Clone(b.Notices)
	return b
}

// SetView records what the relay posted for the view or notify entry
// key, so a restart edits the same message and deletes the same
// notices.
func (j *Journal) SetView(key string, b ViewRecord) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	prev, had := j.views[key]
	b.Notices = maps.Clone(b.Notices)
	j.views[key] = b
	return j.commit(func() {
		if had {
			j.views[key] = prev
		} else {
			delete(j.views, key)
		}
	})
}

// DropHeartbeat forgets the heartbeat record of schedID. A failed write
// only means the record returns on the next start, where nothing reads
// it; that is why the error is not surfaced.
func (j *Journal) DropHeartbeat(schedID string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, ok := j.heartbeats[schedID]; !ok {
		return
	}
	delete(j.heartbeats, schedID)
	_ = j.save()
}

// Branch allocates the conversation for a freshly branched topic,
// recording where it came from in the SAME atomic write that mints it.
//
// It is deliberately not Ensure followed by a setter. Two writes leave
// a window in which a branched conversation exists with no origin —
// and the second write can fail on its own, which would mean shipping
// a "your branch lost its origin" degraded path that nothing can
// reach deterministically. One write has one outcome.
//
// It refuses rather than adopts an existing conversation. The caller
// picks a topic name that collides with neither a Zulip topic nor a
// journal entry, so a taken key here means something raced it — and
// overwriting that conversation's origin would hand its session a
// parent its own users never declared.
//
// It also refuses a parent that is the conversation ITSELF. A
// conversation that is its own origin would make
// `history(origin: true)` a second, clamped way to read the topic the
// agent is already in — harmless, but a lie about where the context
// came from, and the sort of self-reference a permission model should
// never have to reason about.
func (j *Journal) Branch(k Key, p Parent) (Conv, error) {
	if p.MessageID == 0 {
		return Conv{}, fmt.Errorf("journal: a branch needs the message id it branched at")
	}
	p.Key = p.Key.normalise()
	if p.Key.index() == k.index() {
		return Conv{}, fmt.Errorf("journal: a conversation cannot be its own origin")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, taken := j.byKey[k.index()]; taken {
		return Conv{}, fmt.Errorf("journal: a conversation already lives in %s", k.Label())
	}
	c := &Conv{ID: j.newID(), Key: k, Parent: &p, Created: nowMillis()}
	j.index(c)
	out := *c
	return out, j.commitSync(func() {
		delete(j.byID, c.ID)
		delete(j.byKey, k.index())
	}, c)
}

// LookupMessage returns the conversation that owns a message id the
// journal itself recorded — the tail of a turn that was in flight, the
// conversation's `!opts` panel, or the relay's last own message.
//
// It exists for the reaction path, which is handed a message id and
// nothing else and must decide whether it belongs to us without
// spending an API call. LastOwnID matters most after a restart: it is
// exactly the message the archive gesture is defined on, and resolving
// it here keeps that gesture off the rate-limited GET /messages/{id}
// the reaction path would otherwise fall back to. Retired
// conversations never match: they no longer answer to anything.
func (j *Journal) LookupMessage(msgID int64) (Conv, bool) {
	if msgID == 0 {
		return Conv{}, false
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, c := range j.byID {
		if !c.Retired && (c.TailID == msgID || c.OptsID == msgID || c.PollID == msgID || c.LastOwnID == msgID) {
			return *c, true
		}
	}
	return Conv{}, false
}

// OpenTails returns every conversation with a tail message still
// recorded — i.e. a turn that was in flight when the relay stopped.
// On startup these are marked as interrupted and cleared.
func (j *Journal) OpenTails() []Conv {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []Conv
	for _, c := range j.byID {
		if c.TailID != 0 {
			out = append(out, *c)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// ActiveCount returns the number of conversations that can still be
// reached — i.e. excluding retired ones.
//
// Retired entries stay in the file as the record of which state
// directories are dead, so a caller reporting "active conversations"
// must not count them, or the number only ever grows with every
// `!new`. Whether an entry is retired is this package's business, so
// the counting is too.
func (j *Journal) ActiveCount() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	n := 0
	for _, c := range j.byID {
		if !c.Retired {
			n++
		}
	}
	return n
}

// Convs returns every known conversation, ordered by conv-id.
func (j *Journal) Convs() []Conv {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]Conv, 0, len(j.byID))
	for _, c := range j.byID {
		out = append(out, *c)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// newID mints an unused conv-id. Caller holds mu.
func (j *Journal) newID() string {
	for {
		var b [6]byte
		mustRandom(b[:])
		id := "c" + hex.EncodeToString(b[:])
		if _, taken := j.byID[id]; !taken {
			return id
		}
	}
}

// commit persists the journal and, if the write fails, runs undo to
// put the in-memory state back exactly as it was.
//
// Every mutation here goes through it, because the alternative is the
// worst possible outcome: the caller is told the change failed, tells
// the user so, and the relay then behaves as though it succeeded —
// right up until a restart reloads the untouched file and silently
// un-does it. The journal is a cache of the topic, and a cache that
// disagrees with its own error returns is worse than no cache.
//
// Caller holds mu.
func (j *Journal) commit(undo func()) error {
	err := j.save()
	if err != nil {
		undo()
	}
	return err
}

// commitSync is commit, and on success writes the sidecars of the
// conversations the change touched. Caller holds mu.
func (j *Journal) commitSync(undo func(), touched ...*Conv) error {
	if err := j.commit(undo); err != nil {
		return err
	}
	j.syncSidecars(nil, touched...)
	return nil
}

// save writes the whole journal atomically. Caller holds mu.
func (j *Journal) save() error {
	convs := make([]Conv, 0, len(j.byID))
	for _, c := range j.byID {
		convs = append(convs, *c)
	}
	sort.Slice(convs, func(a, b int) bool { return convs[a].ID < convs[b].ID })
	b := append(mustMarshal(file{Version: currentVersion, Convs: convs, Alarms: j.alarms, Heartbeats: j.heartbeats, Views: j.views}), '\n')
	if err := os.MkdirAll(filepath.Dir(j.path), 0o755); err != nil {
		return fmt.Errorf("journal: mkdir: %w", err)
	}
	tmp := j.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("journal: write: %w", err)
	}
	if err := os.Rename(tmp, j.path); err != nil {
		return fmt.Errorf("journal: commit: %w", err)
	}
	return nil
}

// randomRead is crypto/rand.Read, indirected so the must-helper stays
// trivially auditable.
var randomRead = rand.Read

// SessionKey is the acp-kit state manager key of the session that
// serves this turn: ID for a shared session, or ID plus the user for a
// per-user session. It is a safe single path component, as ID is.
func (c Conv) SessionKey() string {
	if c.User == 0 {
		return c.ID
	}
	return c.ID + "-u" + strconv.FormatInt(c.User, 10)
}
