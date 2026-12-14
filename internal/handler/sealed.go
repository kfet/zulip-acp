package handler

import (
	"context"
	"errors"
	"strings"

	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/sealing"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// errSealedUpload refuses a file in a sealed channel. The server would
// store the file in plaintext, and only text is sealed.
var errSealedUpload = errors.New("files cannot be sent in a sealed channel: the server would store them in plaintext")

// errSealedBranch refuses a branch out of a sealed channel: the seed
// and the origin history would reach another channel in plaintext.
var errSealedBranch = errors.New("a sealed channel can branch only into itself")

// sealed reports whether key is a conversation in a sealed channel.
func (h *Handler) sealed(key journal.Key) bool {
	return h.cfg.Sealed != nil && key.StreamID != 0 && h.cfg.Sealed(key.StreamID)
}

// batch reports whether key is in quiet mode: no edits in the turn.
func (h *Handler) batch(key journal.Key) bool {
	return h.cfg.BatchEdits || (h.cfg.QuietSealed && h.sealed(key))
}

// budget is the splitter budget for key: in a sealed channel, a message
// must fit in one envelope.
func (h *Handler) budget(key journal.Key) int {
	b := h.cfg.Budget
	if !h.sealed(key) {
		return b
	}
	if b == 0 {
		b = rollover.DefaultBudget
	}
	return min(b, sealing.Budget)
}

// uploadAllowed refuses an upload for a sealed conversation.
func (h *Handler) uploadAllowed(key journal.Key) error {
	if h.sealed(key) {
		return errSealedUpload
	}
	return nil
}

// uploadAllowedToken is uploadAllowed for a conversation token.
func (h *Handler) uploadAllowedToken(token string) error {
	key, err := journal.ParseToken(token)
	if err != nil {
		return err
	}
	return h.uploadAllowed(key)
}

// messageDeleter deletes one message. The relay bot and the delete bot
// both are one.
type messageDeleter interface {
	DeleteMessage(ctx context.Context, id int64) error
}

// sealedMove is the autotopic move in a sealed channel. The envelope
// of a human's message binds its topic and only its sender can seal it
// again, so the server cannot move it: it would no longer open. The
// relay instead posts a sealed copy of m, which names its author, in
// topic, and returns the id of the copy: the conversation runs there.
// Then it deletes m, with the relay bot or else the delete bot. When
// neither may, it leaves m and posts a sealed pointer to topic under it.
//
// Every post goes through the sealed client, in the current epoch:
// nothing leaves in plaintext.
func (h *Handler) sealedMove(ctx context.Context, m *zulipproto.Message, topic string) (int64, error) {
	id, err := h.cfg.Client.SendMessage(ctx, m.StreamID, topic, sealedCopy(m))
	if err != nil {
		return 0, err
	}
	err = h.cfg.Client.DeleteMessage(ctx, m.ID)
	if d, ok := h.cfg.Deleter.(messageDeleter); err != nil && ok {
		err = d.DeleteMessage(ctx, m.ID)
	}
	if err == nil {
		return id, nil
	}
	h.cfg.Logf("handler: autotopic: cannot delete message %d after its sealed copy (%v); leaving a pointer", m.ID, err)
	if _, err := h.cfg.Client.SendMessage(ctx, m.StreamID, m.Topic, "Moved to topic **"+topic+"**: this conversation continues there."); err != nil {
		h.cfg.Logf("handler: autotopic: pointer to topic %q: %v", topic, err)
	}
	return id, nil
}

// sealedCopy is the text of the relay's copy of m. The relay is the
// sender of record, so the copy says who wrote it and that the relay
// copied it.
func sealedCopy(m *zulipproto.Message) string {
	fence := "```"
	for strings.Contains(m.Content, fence) {
		fence += "`"
	}
	return "**" + m.SenderName + "** wrote in general chat (copied by the relay: a sealed message can move only by its sender):\n" +
		fence + "quote\n" + m.Content + "\n" + fence
}
