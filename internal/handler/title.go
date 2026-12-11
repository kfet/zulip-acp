package handler

import (
	"context"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/kfet/zulip-acp/internal/journal"
)

// titleTimeout bounds one session/set_title call. A title is cosmetic:
// a slow agent must not hold up a turn or a topic move for it.
const titleTimeout = 10 * time.Second

// syncTitle gives agent session sid the Zulip topic name as its title
// (ACP session/set_title), so the agent's own session list names the
// conversation the way the humans see it.
//
// It does nothing when the agent does not advertise
// sessionCapabilities.title, or when the session already has this
// title. The title is the BASE topic: a status prefix ("✔ ", "⧗ ")
// changes with every turn and is not part of the name. A failure is logged and never returned: a title must not fail
// a turn or a rename.
func (h *Handler) syncTitle(ctx context.Context, sid acp.SessionId, topic string) {
	topic = journal.BaseTopic(topic)
	if sid == "" || topic == "" || !h.cfg.Agent.Caps().SessionTitle {
		return
	}
	if t, ok := h.cfg.Agent.SessionTitle(sid); ok && t == topic {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), titleTimeout)
	defer cancel()
	if _, err := h.cfg.Agent.SetTitle(ctx, sid, topic); err != nil {
		h.cfg.Logf("handler: setting the title of session %s to %q failed: %v", sid, topic, err)
	}
}

// syncLiveTitle is syncTitle for a conversation that has just moved to
// topic: it retitles the conversation's live session, if it has one. A
// session that is not live gets its title on its next turn.
//
// It runs in the background: moveConv is called from the event loop
// and from endTurn, and a slow agent must not stall either of them.
func (h *Handler) syncLiveTitle(convID, topic string) {
	if sid, _, live := h.cfg.Sessions.Live(convID); live {
		h.titles.Go(func() { h.syncTitle(context.Background(), sid, topic) })
	}
}
