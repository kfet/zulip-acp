// This file is the restore control: the inverse of the archive control
// in archive.go. It moves an archived topic back to the channel it
// came from.
//
// # Two entry points, one code path
//
//   - COMMAND: `!restore` (or `!revive`, `!unarchive`), typed in the
//     archived topic.
//   - REACTION: :recycle: on any message of the archived topic.
//
// Both work ONLY in the archive channel. The bot is subscribed to that
// channel, because Zulip sends reaction events to subscribers only
// (see cmd/zulip-acp: subscribeArchive), but the served set excludes
// it (channels.Set.Exclude). The relay acts on these two triggers
// alone: every other message or reaction there starts no session and
// gets no reply.
//
// # Where the topic goes
//
// The archive records the place it moved the topic to on the retired
// conversation (journal.Conv.Archived); the conversation's key is the
// place the topic came from. A topic archived before that record
// existed falls back to the retired conversations of the same name
// (journal.Journal.Archived). The archive notice cannot help there: it
// never named the source channel.
//
// # Shared archive channels
//
// Several relays can share one archive channel, and each sees every
// trigger there. A relay acts on a by-name match only when the topic
// holds a message it sent (postedIn), so a relay that was never in the
// topic does not move it. With no record at all, a relay that never posted in the topic
// stays silent: the topic belongs to another relay. A relay that did
// post there refuses and says so.
//
// # What a restore does NOT do
//
// It does not resume the old session. The retired conversation stays
// retired, and the restored topic gets a fresh conversation: the next
// message starts it.
//
// When the destination already has a topic of the same name, the move
// would MERGE the two, and a merge cannot be undone. The restore then
// asks first: a :recycle: on its warning confirms.
package handler

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kfet/acp-kit/command"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

const (
	// restoreEmoji restores a topic, and confirms a merge.
	restoreEmoji = "recycle"

	// restoreVerb is the typed form; restoreAliases are the others.
	restoreVerb = "restore"

	// restoreConfirmTTL is how long a merge confirmation lives.
	restoreConfirmTTL = archiveConfirmTTL
)

var restoreAliases = []string{"revive", "unarchive"}

// pendingRestore is one armed merge confirmation, keyed by the warning.
type pendingRestore struct {
	expires time.Time
}

// isRestoreCommand reports whether text is the bare `!restore` (or an
// alias). Strict like isArchiveCommand: an argument means something
// else.
func isRestoreCommand(text string) bool {
	body, ok := command.StripSigil(strings.TrimSpace(text))
	if !ok {
		return false
	}
	body = strings.TrimSpace(body)
	if strings.EqualFold(body, restoreVerb) {
		return true
	}
	for _, a := range restoreAliases {
		if strings.EqualFold(body, a) {
			return true
		}
	}
	return false
}

// isArchiveControl reports whether emoji is the archive or restore
// control. They are relay controls, like the model switcher, so they
// work with ambient reactions off.
func (h *Handler) isArchiveControl(emoji string) bool {
	return h.archiveEnabled() && (emoji == archiveEmoji || emoji == restoreEmoji)
}

// inArchive reports whether m is a channel message in the archive
// channel.
func (h *Handler) inArchive(m *zulipproto.Message) bool {
	return h.archiveEnabled() && !m.IsDM() && m.StreamID == h.cfg.ArchiveStreamID
}

// archiveMessage handles a message in the archive channel. route
// calls it for every message there, after the bot gates; it acts on
// `!restore` alone and ignores everything else.
func (h *Handler) archiveMessage(ctx context.Context, m *zulipproto.Message, text string) {
	if h.cfg.AllowedUsers != nil {
		if _, ok := h.cfg.AllowedUsers[m.SenderID]; !ok {
			return
		}
	}
	if !isRestoreCommand(text) {
		return
	}
	h.restoreTopic(ctx, m.Topic, senderName(m), false)
}

// restoreReaction handles a :recycle: on a message in the archive
// channel. handleReaction calls it after the free gates (own user,
// bots, allowlist), for a reaction that is in no conversation.
//
// It costs one GET /messages/{id}: the event carries no channel.
func (h *Handler) restoreReaction(ctx context.Context, ev zulipproto.Event) {
	if !h.archiveEnabled() || ev.EmojiName != restoreEmoji || ev.Op != zulipproto.ReactionAdd {
		return
	}
	m, err := h.cfg.Client.GetMessage(ctx, ev.MessageID)
	if err != nil || !h.inArchive(&m) {
		return
	}
	who, isBot := h.reactor(ctx, ev.UserID)
	if isBot {
		return
	}
	h.restoreTopic(ctx, m.Topic, who, h.takeRestoreConfirm(ev.MessageID))
}

// takeRestoreConfirm consumes the merge arm on msgID and reports
// whether it was live.
func (h *Handler) takeRestoreConfirm(msgID int64) bool {
	h.restoreMu.Lock()
	defer h.restoreMu.Unlock()
	p, ok := h.restorePending[msgID]
	delete(h.restorePending, msgID)
	return ok && h.now().Before(p.expires)
}

// restoreLive reports whether the merge arm on msgID is still live.
func (h *Handler) restoreLive(msgID int64) bool {
	h.restoreMu.Lock()
	defer h.restoreMu.Unlock()
	p, ok := h.restorePending[msgID]
	return ok && h.now().Before(p.expires)
}

// restoreTopic moves the archived topic back where it came from.
// merge is true when the user has confirmed a merge into a topic of
// the same name in the destination.
func (h *Handler) restoreTopic(ctx context.Context, topic, who string, merge bool) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), archiveTimeout)
	defer cancel()
	here := journal.Channel(h.cfg.ArchiveStreamID, topic)
	conv, legacy, ok := h.cfg.Journal.Archived(h.cfg.ArchiveStreamID, topic)
	switch {
	case !ok && !h.postedIn(ctx, topic):
		h.cfg.Logf("handler: not restoring %q: no record of it and no message of mine in it — another relay owns it", topic)
		return
	case !ok:
		h.cfg.Logf("handler: cannot restore %q: no record of the channel it came from", topic)
		h.reply(ctx, here, "I cannot restore this topic: I have no record of the channel it came from. Nothing was changed. Move the topic back by hand.")
		return
	case legacy && !h.postedIn(ctx, topic):
		h.cfg.Logf("handler: not restoring %q: only a match by name, and no message of mine in it — another relay owns it", topic)
		return
	}
	dest, destTopic := conv.Key.StreamID, conv.Key.Topic
	channel := h.channelName(dest)
	if !merge {
		topics, err := h.cfg.Client.Topics(ctx, dest)
		if err != nil {
			h.cfg.Logf("handler: not restoring %q: listing the topics of #%s failed (%v)", topic, channel, err)
			h.reply(ctx, here, fmt.Sprintf("I could not check whether #%s already has a topic named **%s** (%v), so I did not move this topic. Nothing was changed. Try again.", channel, destTopic, err))
			return
		}
		for _, t := range topics {
			if strings.EqualFold(journal.BaseTopic(t), journal.BaseTopic(destTopic)) {
				h.armRestore(ctx, here, channel, t, who)
				return
			}
		}
	}
	if ok, why := h.movable(ctx, here, true); !ok {
		h.reply(ctx, here, why)
		return
	}
	post := &convPoster{client: h.cfg.Client, key: here}
	anchor, err := post.Post(ctx, restoreNotice(who))
	if err != nil {
		h.cfg.Logf("handler: not restoring %q: could not post the restore notice (%v) — nothing was changed", topic, err)
		return
	}
	moveTo := destTopic
	if moveTo == topic {
		moveTo = ""
	}
	if err := h.cfg.Client.MoveMessageToChannel(ctx, anchor, dest, moveTo, propagateAll); err != nil {
		h.cfg.Logf("handler: restoring %q: the move to #%s failed (%v)", topic, channel, err)
		h.reply(ctx, here, fmt.Sprintf("Moving this topic back to #%s failed (%v). The topic stays here; try again, or move it by hand.", channel, err))
		return
	}
	if err := h.cfg.Journal.SetArchived(conv.ID, &journal.Place{}); err != nil {
		h.cfg.Logf("handler: restored %q, but marking it restored failed: %v", topic, err)
	}
	// A fresh conversation, so the next message engages without a
	// mention, as it did before the archive. Never the old one.
	if _, served := h.cfg.Channels.Name(dest); served {
		if _, err := h.cfg.Journal.Ensure(journal.Channel(dest, destTopic)); err != nil {
			h.cfg.Logf("handler: restored %q, but starting its fresh conversation failed: %v", topic, err)
		}
		h.viewsDirty()
	}
	h.cfg.Logf("handler: %s restored %q from #%s to #%s topic %q; %s stays retired, the next message starts a fresh conversation",
		who, topic, h.cfg.ArchiveChannel, channel, destTopic, conv.ID)
}

// postedIn reports whether the archived topic holds a message this bot
// sent. Several relays can share one archive channel, and each sees
// every `!restore`; this one cheap read keeps a relay with no claim on
// the topic silent. A failed read counts as no: a silent relay is
// safer than two relays that move one topic.
func (h *Handler) postedIn(ctx context.Context, topic string) bool {
	narrow := append(zulipproto.TopicNarrow(h.cfg.ArchiveStreamID, topic), zulipproto.SenderNarrow(h.cfg.BotUserID))
	msgs, err := h.cfg.Client.Messages(ctx, narrow, 1, 0)
	if err != nil {
		h.cfg.Logf("handler: looking for my messages in archived %q: %v", topic, err)
		return false
	}
	for _, m := range msgs {
		if m.SenderID == h.cfg.BotUserID {
			return true
		}
	}
	return false
}

// armRestore posts the merge warning in the archived topic and arms
// the :recycle: on it.
func (h *Handler) armRestore(ctx context.Context, here journal.Key, channel, existing, who string) {
	post := &convPoster{client: h.cfg.Client, key: here}
	id, err := post.Post(ctx, restoreWarning(who, channel, existing))
	if err != nil {
		h.cfg.Logf("handler: could not post the restore confirmation in %s: %v", h.describe(here), err)
		return
	}
	now := h.now()
	h.restoreMu.Lock()
	for k, p := range h.restorePending {
		if !now.Before(p.expires) {
			delete(h.restorePending, k)
		}
	}
	h.restorePending[id] = pendingRestore{expires: now.Add(restoreConfirmTTL)}
	h.restoreMu.Unlock()
	h.cfg.Logf("handler: %s asked to restore %s into the existing topic %q of #%s; confirm with :%s: on message %d within %s",
		who, h.describe(here), existing, channel, restoreEmoji, id, restoreConfirmTTL)
	h.reactWhenVisible(ctx, id, "the restore confirmation", func() bool { return h.restoreLive(id) }, restoreEmoji)
}

// restoreHelp is the !help line for !restore.
const restoreHelp = "- `" + command.DisplaySigil + restoreVerb + "` — in the archive channel: move an archived topic back to its channel (or react :" + restoreEmoji + ":)\n"

// restoreNotice is posted in the topic before it moves back, so it
// travels with the topic.
func restoreNotice(who string) string {
	return fmt.Sprintf("♻️ **Restored by %s.** This topic is back from the archive. The old session is not resumed: the next message starts a fresh conversation.", who)
}

// restoreWarning asks before a restore merges into an existing topic.
func restoreWarning(who, channel, existing string) string {
	return fmt.Sprintf("⚠️ **Merge into an existing topic?** — %s asked to restore this topic, but **#%s** already has a topic named **%s**. "+
		"The restore moves every message of this topic into it, and the two cannot be separated again.\n\n"+
		"React :%s: **to this message** within %s to merge. Ignore this message to cancel.",
		who, channel, existing, restoreEmoji, restoreConfirmTTL)
}
