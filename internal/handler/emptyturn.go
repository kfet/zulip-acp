package handler

import (
	"os"
	"path/filepath"
	"strings"

	acp "github.com/coder/acp-go-sdk"

	"github.com/kfet/zulip-acp/internal/prompts"
)

// emptyTurnNote is the one follow-up prompt the relay sends when a turn
// ends with no reply. It states facts and gives no order: the topic has
// nothing from the agent after its last tool call, and those tool calls
// already ran. before is true when the turn wrote text before a tool
// call, which the topic does show.
func emptyTurnNote(before bool) string {
	return prompts.Note("empty-turn", struct{ Before bool }{before})
}

// emptyTurn reports whether a finished turn left the topic with no
// answer: it ended normally, wrote no text after its last tool call,
// posted nothing through a tool and left no file in the outbox. Text
// written before a tool call does not count: it is a progress note,
// and a turn that stops after its bookkeeping calls leaves only that
// note. A cancelled or failed turn never gets here.
func (h *Handler) emptyTurn(token string, stop acp.StopReason, sink *streamingSink, cwd string) bool {
	if stop != "" && stop != acp.StopReasonEndTurn {
		return false
	}
	if !sink.endedOnTool() {
		return false
	}
	if _, ok := h.outOfBand.Load(token); ok {
		return false
	}
	return !outboxHasFiles(filepath.Join(cwd, OutboxDir))
}

func outboxHasFiles(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			return true
		}
	}
	return false
}
