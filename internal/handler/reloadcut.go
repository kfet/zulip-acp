package handler

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kfet/acp-kit/schedule"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/prompts"
)

// resumeDelay is how long after the cut the resume turn is due. The
// successor image reads the queued messages first, so a message the user
// sent during the reload takes the resume over (takeResume).
const resumeDelay = 30 * time.Second

// maxResumes is how many reload cuts in a row a turn continues after. The
// limit ends a loop: a turn that reloads the relay, resumes and reloads
// it again.
const maxResumes = 3

const (
	cutResumes = "\n\n*(cut by a relay reload — I will continue in a moment)*"
	cutFinal   = "\n\n*(cut by a relay reload — send a message to continue)*"
)

// resumeMark opens every resume prompt. isResume matches on it, not on the
// whole note: the image that fires a resume can be newer than the one that
// armed it, with other wording after the mark.
const resumeMark = "[relay] A relay reload cut your last turn"

func isResume(text string) bool { return strings.HasPrefix(text, resumeMark) }

// resumeCountRE reads the count resumeNote writes. The schedule text is
// the only part of the turn that crosses the exec, so the count is there.
var resumeCountRE = regexp.MustCompile(`\(Resume (\d+) of \d+\.\)$`)

// resumeNote is the prompt of the nth resume in a row.
func resumeNote(n int) string {
	note := prompts.Note("reload-resume", nil)
	if n > 1 {
		note += fmt.Sprintf(" (Resume %d of %d.)", n, maxResumes)
	}
	return note
}

// resumeCount is the n of a resumeNote, and 0 for any other text. A
// resume with no count is the first.
func resumeCount(text string) int {
	if !isResume(text) {
		return 0
	}
	if m := resumeCountRE.FindStringSubmatch(text); m != nil {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
		return maxResumes
	}
	return 1
}

// CancelForReload is CancelAll for a reload whose drain ran out. Nobody
// asked for these turns to stop, so each one gets a one-shot schedule
// that continues it in the new image. The schedule store is on disk, so
// it survives the exec.
//
// A turn that already is the last of maxResumes resumes in a row is not
// resumed again. Neither is a per-user turn, because a schedule runs in
// the shared session. Those topics say so and wait for the user.
func (h *Handler) CancelForReload() []string {
	type cut struct {
		conv journal.Conv
		item string
	}
	cuts := map[string]cut{}
	for _, c := range h.cfg.Journal.Convs() {
		for _, k := range h.turnKeys(c.ID) {
			t, ok := h.convo.Active().Get(k)
			if !ok {
				continue
			}
			cu := cut{conv: c}
			if n := t.Value.(*inflightEntry).resumes; k == c.ID && n < maxResumes {
				cu.item = h.armResume(c, n+1)
			}
			// Before the cancel: failTurn reads it as the turn unwinds.
			h.reloadCuts.Store(k, cu.item != "")
			cuts[k] = cu
		}
	}
	ids := h.convo.Active().CancelAll(context.Background())
	for k, cu := range cuts {
		switch {
		case !slices.Contains(ids, k):
			// It ended by itself before the cancel.
			h.reloadCuts.Delete(k)
			if cu.item != "" {
				h.dropResume(cu.conv.Key.Token(), cu.item)
			}
		case cu.item == "":
			if _, err := h.recordState(cu.conv, journal.TopicState{
				State: journal.StateNeedsYou, Reason: "A relay reload cut the turn. Send a message to continue.", SetBy: journal.SetByAgent,
			}); err != nil {
				h.cfg.Logf("handler: state of %s after a reload cut: %v", cu.conv.ID, err)
			}
		}
	}
	return h.describeKeys(ids)
}

// armResume schedules the nth resume in a row of conv and returns its id,
// or "" when it cannot.
func (h *Handler) armResume(conv journal.Conv, n int) string {
	if h.cfg.Schedules == nil {
		return ""
	}
	it, err := h.cfg.Schedules.Add(conv.Key.Token(), resumeNote(n), h.now().Add(resumeDelay), 0, schedule.Budget{})
	if err != nil {
		h.cfg.Logf("handler: cannot resume %s after the reload: %v", h.describe(conv.Key), err)
		return ""
	}
	return it.ID
}

func (h *Handler) dropResume(token, id string) {
	if err := h.cfg.Schedules.Remove(token, id); err != nil {
		h.cfg.Logf("handler: dropping resume %s: %v", id, err)
	}
}

// takeResume folds a resume that is still due into prompt, so a user
// message sent around the reload starts one turn, not two. A slash
// command goes to the agent verbatim and leaves the resume armed.
func (h *Handler) takeResume(conv journal.Conv, prompt string) string {
	if h.cfg.Schedules == nil || conv.User != 0 || isSlashPrompt(prompt) {
		return prompt
	}
	token := conv.Key.Token()
	for _, it := range h.cfg.Schedules.List(token) {
		if isResume(it.Text) {
			h.dropResume(token, it.ID)
			return strings.Join([]string{it.Text, prompt}, "\n\n")
		}
	}
	return prompt
}
