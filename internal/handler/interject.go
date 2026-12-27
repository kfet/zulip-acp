package handler

import (
	"context"
	"strings"
	"time"

	"github.com/kfet/acp-kit/interject"
)

// interjectTimeout bounds one side question. The fork prompt has no
// bound of its own.
const interjectTimeout = 60 * time.Second

// interject handles a message that arrives while its conversation's
// main turn runs. It asks a fork of the main session the message, posts
// the short answer, and lets the fork's verdict decide what happens to
// the main turn. It reports false when it does not apply: the caller
// then supersedes the turn, as before.
//
// The fork can take seconds, so it runs off the event loop. When the
// fork fails (an agent without session/fork included), the message
// falls back to the old behaviour.
func (h *Handler) interject(ctx context.Context, r routed, msgID int64) bool {
	ij := h.cfg.Interject
	if ij == nil {
		return false
	}
	key := r.conv.SessionKey()
	sid, _, live := h.cfg.Sessions.Live(key)
	if !live || isSlashPrompt(r.prompt) || !h.turnRunning(key) {
		return false
	}
	h.ops.Add(1)
	go func() {
		defer h.ops.Done()
		release := h.ack(ctx, msgID)
		dctx := context.WithoutCancel(ctx)
		cwd := h.sessionCwd(key)
		// Files go into the inbox at once, as for a normal turn, and the
		// main session must learn where they are. The paths go as text:
		// a side question carries no image blocks.
		ask, q := ij.Ask, r.prompt
		if note, _ := h.ingestAttachments(dctx, h.localDir(r.conv, cwd), q); note != "" {
			ask, q = ij.AskInform, q+note
		}
		actx, cancel := context.WithTimeout(dctx, interjectTimeout)
		rep, err := ask(actx, key, cwd, sid, q)
		cancel()
		release()
		// Re-read the conversation by id: the topic can be renamed while
		// the side question runs, and the old key would make a stray
		// topic. A gone or retired conversation gets no post, but an
		// abort still stops the turn: Stop acts on the session key.
		conv := r.conv
		k, live := h.cfg.Journal.CurrentByID(conv.ID)
		conv.Key = k
		if !live {
			h.cfg.Logf("handler: interject in %s posts nothing: conversation gone or retired", conv.ID)
		}
		if err != nil {
			h.cfg.Logf("handler: interject in %s failed, superseding the turn: %v", conv.ID, err)
			if live {
				h.startTurn(ctx, conv, r.prompt, r.addressed, msgID)
			}
			return
		}
		if live && rep.Text != "" {
			h.reply(ctx, conv.Key, sideReply(rep))
		}
		switch rep.Action {
		case interject.Inform:
			// Delivered: the running turn already has it. Otherwise
			// supersede the turn, as before; Take carries the side Q&A.
			if live && !rep.Delivered {
				h.startTurn(ctx, conv, r.prompt, r.addressed, msgID)
			}
		case interject.Abort:
			h.convo.Active().Stop(ctx, key)
		}
	}()
	return true
}

// turnRunning reports whether a turn runs for one session key. With
// per-user sessions, another user's turn in the same topic is not it.
func (h *Handler) turnRunning(key string) bool {
	_, ok := h.convo.Active().Get(key)
	return ok
}

// sideReply renders a side answer as a label, the answer in a Zulip
// quote block, and the footer saying what happens to the main turn.
// The fence is one backtick longer than any run in the answer so a
// code block inside it nests.
func sideReply(rep interject.Reply) string {
	n, run := 3, 0
	for _, c := range rep.Text {
		if c != '`' {
			run = 0
			continue
		}
		if run++; run >= n {
			n = run + 1
		}
	}
	f := strings.Repeat("`", n)
	return rep.Header() + "\n" + f + "quote\n" + rep.Text + "\n" + f + "\n" + rep.Tag()
}
