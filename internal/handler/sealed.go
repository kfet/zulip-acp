package handler

import (
	"errors"

	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"github.com/kfet/zulip-acp/internal/sealing"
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
