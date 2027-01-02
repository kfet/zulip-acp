// This file is zulip-acp's half of the agent→relay loopback.
//
// The generic half — the MCP transport, the tool set, and the shared
// session-control actions — lives in acp-kit (mcphost, relaytool,
// command, schedule). What stays here is what only Zulip knows:
//
//  1. Turning a conv-id (the state manager's session key, which is what
//     mcphost binds from the connection token) into the broker's KEY
//     token, and back into a place to post — and, for the Zulip-specific
//     tools in internal/zulipmcp, into the journal.Key that says which
//     topic or DM narrow may be read.
//  2. Posting out of band, through the same rollover splitter every
//     agent answer goes through — because Zulip truncates at 10000 code
//     points SILENTLY, and a `post` tool that bypassed the splitter
//     would be a brand-new way to lose output.
//  3. Re-applying the relay's gates when a scheduled prompt fires with
//     no human in the loop.
//
// # The loop hazard
//
// The agent posts, Zulip delivers that message back as an event, and
// the relay must not treat its own words as a new turn. handleMessage's
// FIRST guard is `m.SenderID == h.cfg.BotUserID`, before any allowlist.
// That guard was always correct; the loopback is what makes it
// load-bearing, so it has a test of its own
// (TestLoopbackPostDoesNotFeedItselfBack).
package handler

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/kfet/acp-kit/command"
	"github.com/kfet/acp-kit/schedule"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/zulipmcp"
)

// scheduledSender is the name a scheduled prompt is attributed to. Turns
// are prefixed with their sender so the agent can tell who is speaking;
// a scheduled turn must not masquerade as the human who armed it.
const scheduledSender = "scheduled"

// ConvToken maps an MCP session key — the conv-id, resolved server-side
// from the connection's token — to the command broker's conversation
// token. It is relaytool's Config.ConvToken.
//
// ok=false rejects the tool call. That happens when the journal has no
// such conv-id at all, which means the caller is not a conversation
// this relay owns.
func (h *Handler) ConvToken(sessionKey string) (string, bool) {
	k, ok := h.ConvKey(sessionKey)
	if !ok {
		return "", false
	}
	return k.Token(), true
}

// ConvKey maps an MCP session key — the conv-id, resolved server-side
// from the connection's token — to the Zulip conversation it names.
//
// It is the identity check for every Zulip-specific loopback tool
// (today, `history`): the key is what says WHICH topic or DM the call
// may read, and it comes from the connection, never from an argument.
// ok=false rejects the call, which is what happens when the journal
// has no such conv-id — i.e. the caller is not a conversation this
// relay owns.
func (h *Handler) ConvKey(sessionKey string) (journal.Key, bool) {
	c, ok := h.cfg.Journal.LookupID(sessionKey)
	if !ok {
		h.cfg.Logf("handler: loopback call from unknown conversation %q", sessionKey)
		return journal.Key{}, false
	}
	return c.Key, true
}

// ConvOrigin maps an MCP session key to the conversation THIS one was
// branched out of, and reports whether there is one.
//
// It is zulipmcp.Config.Origin, and it is the whole permission surface
// of `history(origin: true)`. ONE HOP by construction: it returns the
// caller's own parent pointer and never follows that parent's, so a
// chain of branches cannot accumulate into a licence to read
// everything.
//
// # The location is resolved from the message id, not from the key
//
// The journal stores the branch point's BARE MESSAGE ID beside the
// channel and topic, and this is what that id is for. A topic can be
// renamed, or moved to another channel by `!archive` or by any human,
// so the stored key rots — and the failure is not merely a miss: a
// LATER topic of the same name in the same channel would be read
// instead, which is the permission model silently pointing somewhere
// nobody granted. So the current location is read back from the
// message itself, every time.
//
// Anything that does not resolve is refused rather than fallen back
// on: an origin whose branch-point message has been deleted, or whose
// topic has moved into a channel the relay no longer serves, is an
// origin nobody can vouch for. The stored key is kept only as the
// clamp's companion, never as an authority.
//
// A retired conversation still resolves — LookupID is deliberately
// id-addressable past retirement — so a turn that is still unwinding
// after `!new` keeps the origin it started with.
func (h *Handler) ConvOrigin(sessionKey string) (journal.Parent, bool) {
	c, ok := h.cfg.Journal.LookupID(sessionKey)
	if !ok {
		return journal.Parent{}, false
	}
	return h.resolveOrigin(c)
}

// resolveOrigin is ConvOrigin for a conversation already in hand. The
// `branch` tool walks a chain of them with it to find the root of a
// branch tree, one hop at a time, with the same refusals at every hop.
func (h *Handler) resolveOrigin(c journal.Conv) (journal.Parent, bool) {
	sessionKey := c.ID
	if c.Parent == nil || c.Parent.MessageID == 0 {
		return journal.Parent{}, false
	}
	parent := *c.Parent
	if parent.Key.IsDM() {
		// A DM cannot be renamed or moved: its key is the participant
		// set, which is fixed forever. There is nothing to resolve and
		// nothing that could have rotted.
		return parent, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), originTimeout)
	defer cancel()
	m, err := h.cfg.Client.GetMessage(ctx, parent.MessageID)
	if err != nil {
		h.cfg.Logf("handler: not resolving the origin of %s: message %d is unreadable (%v)", sessionKey, parent.MessageID, err)
		return journal.Parent{}, false
	}
	if m.IsDM() || m.StreamID == 0 {
		// The branch point was in a channel when it was recorded; a
		// message that is now a DM is not a shape this can happen in,
		// so refuse rather than narrow on a guess.
		h.cfg.Logf("handler: not resolving the origin of %s: message %d is no longer a channel message", sessionKey, parent.MessageID)
		return journal.Parent{}, false
	}
	if _, served := h.cfg.Channels.Name(m.StreamID); !served {
		// The origin topic has left the served set — archived, or
		// moved away. A conversation the relay would refuse to answer
		// in is not one it should read out either.
		h.cfg.Logf("handler: not resolving the origin of %s: channel %d is no longer served", sessionKey, m.StreamID)
		return journal.Parent{}, false
	}
	parent.Key = journal.Channel(m.StreamID, m.Topic)
	return parent, true
}

// ConvChildren maps an MCP session key to the conversations branched
// DIRECTLY out of this one — by the `branch` tool, `!branch` or the
// fork reaction. It is zulipmcp.Config.Children, and the whole
// permission surface of `history(child: …)` and `list_children`.
//
// ONE HOP, as ConvOrigin is: a child's own children are not returned.
//
// The journal's parent pointer is only the candidate list. Every
// candidate is then confirmed twice from Zulip: its branch-point
// message must place its parent at the caller, exactly as ConvOrigin
// confirms an origin, and its own location is read back by
// childLocation. A pointer or a key that has rotted grants nothing.
func (h *Handler) ConvChildren(sessionKey string) ([]zulipmcp.Child, bool) {
	c, ok := h.cfg.Journal.LookupID(sessionKey)
	if !ok {
		return nil, false
	}
	cands := h.cfg.Journal.Children(c.Key)
	// Each candidate costs two Zulip reads. Keep the most recently
	// active ones, so one call cannot burn the rate limit or block the
	// turn for minutes.
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].LastOwnID > cands[b].LastOwnID })
	if len(cands) > zulipmcp.MaxChildren {
		h.cfg.Logf("handler: %s has %d children; resolving the newest %d", c.ID, len(cands), zulipmcp.MaxChildren)
		cands = cands[:zulipmcp.MaxChildren]
	}
	var out []zulipmcp.Child
	for _, ch := range cands {
		p, ok := h.resolveOrigin(ch)
		if !ok || !p.Key.Same(c.Key) {
			h.cfg.Logf("handler: %s is not confirmed as a child of %s; leaving it out", ch.ID, c.ID)
			continue
		}
		key, channel, ok := h.childLocation(ch)
		if !ok {
			continue
		}
		out = append(out, zulipmcp.Child{
			ConvID: ch.ID,
			Key:    key,
			Link:   topicMention(channel, key.Topic),
		})
	}
	return out, true
}

// childLocation reads where a child conversation is NOW, from the
// newest message the relay posted in it — at the least, the branch
// seed. The journal key is only a cache: a topic moved while the relay
// was not watching leaves it pointing at whatever later takes the old
// name. A child the relay has posted nothing in, a DM, and a child in
// a channel the relay no longer serves are refused.
func (h *Handler) childLocation(ch journal.Conv) (journal.Key, string, bool) {
	if ch.IsDM() || ch.LastOwnID == 0 {
		h.cfg.Logf("handler: not reading child %s: it is a DM or holds no relay message", ch.ID)
		return journal.Key{}, "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), originTimeout)
	defer cancel()
	m, err := h.cfg.Client.GetMessage(ctx, ch.LastOwnID)
	if err != nil || m.IsDM() || m.StreamID == 0 {
		h.cfg.Logf("handler: not reading child %s: message %d does not place it (%v)", ch.ID, ch.LastOwnID, err)
		return journal.Key{}, "", false
	}
	channel, served := h.cfg.Channels.Name(m.StreamID)
	if !served {
		h.cfg.Logf("handler: not reading child %s: channel %d is no longer served", ch.ID, m.StreamID)
		return journal.Key{}, "", false
	}
	return journal.Channel(m.StreamID, m.Topic), channel, true
}

// originTimeout bounds the single message read ConvOrigin costs. The
// agent's turn is blocked on the tool call, so it must not be able to
// hang on a wedged request; it is deliberately shorter than a turn.
const originTimeout = 30 * time.Second

// PostTo satisfies command.Poster: it sends a message into the
// conversation the tool call came from, out of band.
//
// There is no target parameter anywhere in this path, by design — see
// command.Poster. The key comes from the token, so the worst an agent
// can do is talk in the topic it was already talking in.
func (h *Handler) PostTo(token, text string) error {
	_, err := h.PostToIDs(token, text)
	return err
}

// PostToIDs satisfies command.IDPoster: it is PostTo, and it returns
// the ids of every message the post put up, oldest first. The agent
// needs them to act on its own post — for example, to add the choice
// emoji to a question with the `react` tool.
func (h *Handler) PostToIDs(token, text string) ([]string, error) {
	if base, ok := h.loginTokens.Load(token); ok {
		token = base.(string)
	}
	key, err := journal.ParseToken(token)
	if err != nil {
		return nil, err
	}
	h.outOfBand.Store(token, true)
	// The token holds the base topic; post where the topic is now.
	key = h.cfg.Journal.Current(key)
	post := &convPoster{client: h.cfg.Client, key: key}
	split, err := rollover.New(rollover.Config{
		Poster:     post,
		Budget:     h.budget(key),
		SealMarker: h.cfg.SealMarker,
		ContMarker: h.cfg.ContinuationMarker,
	})
	if err != nil {
		return nil, err
	}
	// Through the splitter, not straight to SendMessage: Zulip
	// truncates past MAX_MESSAGE_LENGTH silently, and an out-of-band
	// post is exactly as capable of being long as an answer is.
	//
	// Close, with no Start: an out-of-band post is complete when it is
	// composed, so there is nothing to hold a placeholder for.
	//
	// Bounded, and detached from any caller: the tool call is answered
	// only when this returns, so an unbounded context would let one
	// wedged Zulip request hang the agent's turn forever.
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	err = split.Close(ctx, text)
	// Record what went up, exactly as every other posting path does
	// (the turn tail, the archive warning, the archive notice, the
	// branch seed). A message the relay posted but did not remember is
	// invisible to the two FREE ownership tiers — ownMsgs and the
	// journal's message index — and handleSubmessage gates on precisely
	// those, so a widget interaction on an agent-posted `/poll` was
	// dropped in silence. The archive gesture degraded the same way:
	// fetchLastOwn could still recover the id by querying the server,
	// so that one survived at the cost of an API round trip.
	//
	// AFTER Close, not instead of returning its error: a partial chain
	// still put real messages on the surface, and those are ours
	// whether or not the last write failed.
	h.rememberPosted(key, split)
	ids := make([]string, 0, len(split.IDs()))
	for _, id := range split.IDs() {
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	return ids, err
}

// rememberPosted indexes every message a loopback post actually put on
// the surface against the conversation that owns it.
//
// PostTo holds a journal.Key, not a conv-id, so the conversation is
// resolved here. A key with no conversation in the journal is a
// legitimate no-op — there is nothing to remember it against, and
// allocating a conversation for a bare post would invent state the
// user never asked for.
//
// Every id, not just the tail: Close may emit several messages when the
// post is long enough to roll over, and a submessage can arrive on any
// of them. rememberOwn's max rule makes the oldest-first order
// harmless, so the newest id is what ends up recorded as LastOwn. The
// journal can hold only ONE own-id per conversation, so across a
// restart a rolled-over post is remembered by its newest message only —
// the same limit trackTail has always had for a rolled-over answer, and
// not one worth a schema change.
func (h *Handler) rememberPosted(key journal.Key, split *rollover.Splitter) {
	ids := split.IDs()
	if len(ids) == 0 {
		return
	}
	conv, ok := h.cfg.Journal.Lookup(key)
	if !ok {
		return
	}
	for _, id := range ids {
		h.rememberOwn(conv.ID, id)
	}
	h.noteActivity(conv.ID, false)
}

// --- command.Scheduler ---------------------------------------------------

// CanSchedule satisfies command.Scheduler: scheduling exists only when
// the operator turned the loopback on, and this is what keeps
// `!schedules` and `!unschedule` off the command surface otherwise.
// The Handler implements the interface unconditionally, so without this
// the relay would advertise commands nothing could serve.
func (h *Handler) CanSchedule() bool { return h.cfg.Schedules != nil }

// Schedule satisfies command.Scheduler.
func (h *Handler) Schedule(token, text string, at time.Time, every time.Duration, b schedule.Budget) (schedule.Item, error) {
	if h.cfg.Schedules == nil {
		return schedule.Item{}, errors.New("scheduling is not enabled on this relay")
	}
	if _, err := journal.ParseToken(token); err != nil {
		return schedule.Item{}, err
	}
	it, err := h.cfg.Schedules.Add(token, text, at, every, b)
	if err == nil {
		h.noteArmed(it)
		h.viewsDirty()
		// Outside a turn (`!schedule`-style callers) this unresolves
		// the topic now; inside one it waits for endTurn.
		h.settleStatusKey(token, 0)
	}
	return it, err
}

// Retime satisfies command.Scheduler.
func (h *Handler) Retime(token, id string, at time.Time, every time.Duration, b schedule.Budget) (schedule.Item, error) {
	if h.cfg.Schedules == nil {
		return schedule.Item{}, errors.New("scheduling is not enabled on this relay")
	}
	it, err := h.cfg.Schedules.Retime(token, id, at, every, b)
	if err == nil {
		h.viewsDirty()
	}
	return it, err
}

// ScheduleStopped is schedule.Config.Stopped: the store removed an item
// on its own, so its reaction goes. The agent is told in a turn the
// store fires next, and decides there whether to re-arm.
func (h *Handler) ScheduleStopped(it schedule.Item, _ schedule.Stop) {
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	h.unmarkAlarm(ctx, it.ID)
	h.settleStatusKey(it.Conv, 0)
	h.viewsDirty()
}

// Schedules satisfies command.Scheduler.
func (h *Handler) Schedules(token string) []schedule.Item {
	if h.cfg.Schedules == nil {
		return nil
	}
	return h.cfg.Schedules.List(token)
}

// Unschedule satisfies command.Scheduler.
func (h *Handler) Unschedule(token, id string) error {
	if h.cfg.Schedules == nil {
		return errors.New("scheduling is not enabled on this relay")
	}
	if err := h.cfg.Schedules.Remove(token, id); err != nil {
		return err
	}
	h.noteCancelled(token, id)
	ctx, cancel := context.WithTimeout(context.Background(), h.cfg.ZulipCallTimeout)
	defer cancel()
	h.unmarkAlarm(ctx, id)
	h.settleStatusKey(token, 0)
	return nil
}

// --- firing --------------------------------------------------------------

// FireSchedule is schedule.Config.Fire: it runs one scheduled prompt as
// an ordinary turn in the conversation it was armed in.
//
// It BLOCKS for the whole turn. That is not incidental — acp-kit's
// store treats a schedule the turn arms as the child of whatever is
// firing in the conversation right now, so returning early would let
// every such schedule arm a fresh budget. The result says whether the
// turn was silent (see heartbeat.go), which drives the store's backoff
// and silent-streak stop.
//
// # No human in the loop
//
// A scheduled turn has nobody watching it, so every gate an interactive
// turn passes is re-applied HERE, at fire time rather than at arm time:
//
//   - the channel must still be served (a channel unsubscribed since the
//     schedule was armed stops firing);
//   - direct messages must still be enabled;
//   - the conversation must still exist in the journal.
//
// Any of those failing returns schedule.ErrGone, which disarms the item
// rather than retrying it forever. The one gate with no analogue is
// `allowed_user_ids`: a scheduled prompt has no sender. It needs none —
// it can only exist because an allowed user drove a turn that armed it,
// and it re-enters that same conversation, so it can never reach
// anywhere its author could not.
func (h *Handler) FireSchedule(ctx context.Context, it schedule.Item) (res schedule.Result, err error) {
	defer func() { _, res.Silent = h.silentFires.LoadAndDelete(&it) }()
	err = h.fireSchedule(ctx, &it)
	return res, err
}

// fireSchedule is FireSchedule's body; heartbeat and collapseRepeat
// mark it silent through the it pointer.
func (h *Handler) fireSchedule(ctx context.Context, itp *schedule.Item) (err error) {
	it := *itp
	// A one-shot schedule has left the store by now, and one whose
	// conversation is gone is about to: either way its reaction must
	// go. A repeating one stays armed, and so does its reaction.
	defer func() {
		if it.Every == 0 || errors.Is(err, schedule.ErrGone) {
			// Bounded: the store's drain waits for every fire, so a
			// wedged request must not hold up a reload.
			rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.cfg.ZulipCallTimeout)
			defer cancel()
			h.unmarkAlarm(rctx, it.ID)
		}
		// The schedule may be gone now; a turn that ran has settled
		// the mark already, and this is then a no-op.
		h.settleStatusKey(it.Conv, 0)
	}()
	key, err := journal.ParseToken(it.Conv)
	if err != nil {
		return fmt.Errorf("%w: %v", schedule.ErrGone, err)
	}
	if key.IsDM() {
		if !h.cfg.DMs {
			return fmt.Errorf("%w: direct messages are no longer served", schedule.ErrGone)
		}
	} else if _, ok := h.cfg.Channels.Name(key.StreamID); !ok {
		return fmt.Errorf("%w: channel %d is no longer served", schedule.ErrGone, key.StreamID)
	}
	conv, engaged := h.cfg.Journal.Lookup(key)
	if !engaged {
		return fmt.Errorf("%w: no conversation in %s", schedule.ErrGone, h.describe(key))
	}

	// Cancellable only: the turn's liveness clock is armed inside run,
	// after the claim below, so a scheduled turn that waited out a long
	// human one still gets its full window rather than the remainder.
	turnCtx, cancelTurn := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelTurn()
	// A human turn must never be superseded by a scheduled one, so wait
	// for the conversation to go idle instead of cancelling what is
	// running — and claim it in the same critical section, so a message
	// arriving in the gap cannot have its own turn silently displaced.
	// The store fires each item in its own goroutine, so waiting here
	// holds nothing else up.
	// No anchor: a scheduled prompt has no triggering message, so it
	// cannot rename the topic (see rename.go).
	entry := &inflightEntry{cancel: cancelTurn, rename: &pendingRename{}, started: h.now(), resumes: resumeCount(it.Text)}
	conv, err = h.claimFired(ctx, conv, entry)
	if err != nil {
		return err
	}
	// See handleMessage: endTurn runs after the turn has left the
	// inflight map, never before.
	h.endWG.Add(1)
	defer h.endTurn(conv, entry)
	defer h.clearInflight(conv.ID, entry)

	h.cfg.Logf("handler: firing schedule %s in %s (%d fires left)", it.ID, h.describe(conv.Key), it.FiresLeft())
	// Addressed, but run lets a scheduled turn abstain all the same:
	// a check that found nothing new updates the schedule's heartbeat
	// (heartbeat.go) instead of posting the sentinel. msgID 0 skips the
	// :eyes: acknowledgement: there is no triggering message.
	return h.run(turnCtx, conv, "["+scheduledSender+"] "+it.Text, true, 0, itp)
}

// claimFired claims conv for a scheduled turn and returns it as the
// journal holds it once the claim is held.
//
// The claim can wait for a human turn, and that turn can change the
// conversation at its end: `rename_topic` moves the key, and
// `new_session` retires the conv-id. The snapshot taken before the
// wait would post the answer under the old topic name — which makes a
// second topic — or run it in the retired session. So the conversation
// is read again under the claim, and a retired one is followed to the
// conversation that now answers at its key.
func (h *Handler) claimFired(ctx context.Context, conv journal.Conv, entry *inflightEntry) (journal.Conv, error) {
	for {
		if err := h.claimConvIdle(ctx, conv.ID, entry); err != nil {
			return journal.Conv{}, err
		}
		// An unknown id leaves cur zero, and its zero key finds no
		// conversation below.
		cur, ok := h.cfg.Journal.LookupID(conv.ID)
		if ok && !cur.Retired {
			return cur, nil
		}
		h.clearInflight(conv.ID, entry)
		next, ok := h.cfg.Journal.Lookup(cur.Key)
		if !ok {
			return journal.Conv{}, fmt.Errorf("%w: no conversation in %s", schedule.ErrGone, h.describe(cur.Key))
		}
		conv = next
	}
}

// claimConvIdle blocks until no turn is in flight for convID and then
// installs e as the conversation's inflight turn, without releasing the
// lock in between. Returns ctx.Err() if it gives up first, in which case
// nothing is claimed and the caller must not clear anything.
//
// It is acp-kit's convo.Active.Claim, which waits on the registry's
// condition variable, so neither this nor any test polls a clock.
func (h *Handler) claimConvIdle(ctx context.Context, convID string, e *inflightEntry) error {
	t, err := h.convo.Active().Claim(ctx, convID, e.cancel, e)
	if err != nil {
		return err
	}
	e.turn = t
	h.viewsDirty()
	return nil
}

// endTurn applies whatever the agent deferred during the turn that has
// just finished — today, only `new_session`. Called on every completed
// turn, including a scheduled one: a loopback capability must not
// depend on a human having started the turn.
//
// It resolves the token from the conversation as it is NOW, after the
// rename the turn asked for. A topic move re-keys the deferred action
// to the new token (see moveConv), so `new_session` and `rename_topic`
// in one turn both take effect.
//
// Every caller adds one to h.endWG first; endTurn marks it done.
func (h *Handler) endTurn(conv journal.Conv, entry *inflightEntry) {
	defer h.endWG.Done()
	defer h.viewsDirty()
	// However the turn ended, its reload cut is over.
	h.reloadCuts.Delete(conv.SessionKey())
	// The topic may have moved since the turn started — markBusy
	// unresolves it — so act on the topic as it is now.
	if cur, ok := h.cfg.Journal.LookupID(conv.ID); ok {
		conv = cur
	}
	// Before the deferred loopback actions and before OnTurnEnd: the
	// rename is the last thing the turn does to the topic it has been
	// posting into, and nothing after it may assume the old name.
	h.applyRename(conv, entry)
	// The rename moved the key, and with it every token-keyed state
	// (moveConv). Everything below must use the new token, or the
	// deferred `new_session` and the status mark miss the topic.
	if cur, ok := h.cfg.Journal.LookupID(conv.ID); ok {
		conv = cur
	}
	// Read before the loopback drain: `new_session` ends this
	// conversation and forgets its messages, and the fresh one has
	// none of its own yet to move the topic by.
	anchor := h.cachedOwn(conv.ID)
	// A turn that retracted its own answer leaves no message of the
	// relay's to move the topic by; the turn's trigger is the next
	// best one. settleStatus checks that it is still in the topic.
	if anchor == 0 && entry != nil && entry.rename != nil {
		anchor = entry.rename.anchor
	}
	if h.cfg.Loopback != nil {
		h.cfg.Loopback.EndTurn(conv.Key.Token())
	}
	h.noteActivity(conv.ID, false)
	// After the rename and the loopback drain, so the mark is set on
	// the final topic and sees any schedule the turn left armed.
	h.settleStatusKey(conv.Key.Token(), anchor)
	if h.cfg.OnTurnEnd != nil {
		h.cfg.OnTurnEnd(conv.ID)
	}
}

// Compile-time proof that the Handler satisfies the loopback
// capabilities. Without these, a signature drift in acp-kit would
// surface as the `post` and `schedule` tools silently vanishing from
// the agent's tool list at runtime instead of as a build failure.
var (
	_ command.Poster    = (*Handler)(nil)
	_ command.IDPoster  = (*Handler)(nil)
	_ command.Scheduler = (*Handler)(nil)
)
