package handler

import (
	"context"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kfet/acp-kit/schedule"
	"github.com/kfet/zulip-acp/internal/journal"
)

// cutHarness is a loop harness on the real clock whose agent blocks in
// its next prompt.
func cutHarness(t *testing.T) (*loopHarness, journal.Conv) {
	t.Helper()
	lh := newLoopHarness(t, newAgent("half an answer"), nil)
	lh.now = time.Now
	return lh, lh.engage(t, "loopback")
}

func (lh *loopHarness) setBlock(c chan struct{}) {
	lh.a.mu.Lock()
	lh.a.block = c
	lh.a.mu.Unlock()
}

func (lh *loopHarness) lastPrompt() string {
	lh.a.mu.Lock()
	defer lh.a.mu.Unlock()
	return lh.a.prompts[len(lh.a.prompts)-1]
}

func (lh *loopHarness) allStored() string { return strings.Join(lh.z.stored(), "\n") }

// cutTurn starts a turn that blocks, and cuts it as a reload does.
func (lh *loopHarness) cutTurn(t *testing.T) {
	t.Helper()
	lh.setBlock(make(chan struct{}))
	lh.h.Handle(context.Background(), channelEvent(humanID, "loopback", mention("ship it")))
	<-lh.a.entered
	if got := lh.h.CancelForReload(); len(got) != 1 || !strings.Contains(got[0], "loopback") {
		t.Fatalf("cancelled %v", got)
	}
	lh.awaitTurnEnd(t)
	lh.setBlock(nil)
}

// TestReloadCutTurnResumes: a turn a reload cuts says so and runs again by
// itself with the reason, up to maxResumes cuts in a row. The next cut
// waits for the user.
func TestReloadCutTurnResumes(t *testing.T) {
	lh, conv := cutHarness(t)
	var hours atomic.Int64
	lh.now = func() time.Time { return time.Now().Add(time.Duration(hours.Load()) * time.Hour) }
	lh.h.cfg.Now = lh.now
	lh.cutTurn(t)
	if s := lh.allStored(); !strings.Contains(s, "I will continue") || strings.Contains(s, "superseded") {
		t.Fatalf("stored = %q", s)
	}
	lh.run(t)
	for n := 1; n <= maxResumes; n++ {
		items := lh.store.List(chanToken("loopback"))
		if len(items) != 1 || items[0].Text != resumeNote(n) || items[0].Every != 0 {
			t.Fatalf("resume %d: schedules = %+v", n, items)
		}
		if s := lh.allStored(); strings.Contains(s, "send a message to continue") {
			t.Fatalf("resume %d: stored = %q", n, s)
		}
		// The successor fires it, and the next reload cuts that turn too.
		lh.setBlock(make(chan struct{}))
		hours.Add(1)
		lh.ticks <- time.Now()
		<-lh.a.entered
		if p := lh.lastPrompt(); !strings.Contains(p, resumeNote(n)) {
			t.Fatalf("resume %d: prompt = %q", n, p)
		}
		lh.h.CancelForReload()
		lh.awaitTurnEnd(t)
	}
	if n := len(lh.store.List(chanToken("loopback"))); n != 0 {
		t.Fatalf("resumed past the limit: %d schedules", n)
	}
	if !strings.Contains(lh.allStored(), "send a message to continue") {
		t.Fatalf("stored = %q", lh.allStored())
	}
	if c, _ := lh.j.LookupID(conv.ID); c.State == nil || c.State.State != journal.StateNeedsYou {
		t.Fatalf("state = %+v", c.State)
	}
}

// TestResumeCount: the count crosses the exec in the text of the resume.
func TestResumeCount(t *testing.T) {
	for text, want := range map[string]int{
		"check the build (Resume 2 of 3.)": 0,
		resumeNote(1):                      1,
		resumeNote(2):                      2,
		resumeNote(3):                      3,
		resumeMark + ", in older words.":   1,
		resumeMark + " (Resume 99999999999999999999 of 3.)": maxResumes,
	} {
		if got := resumeCount(text); got != want {
			t.Errorf("resumeCount(%q) = %d, want %d", text, got, want)
		}
	}
}

// TestUserMessageTakesTheResumeOver: a message sent around the reload
// starts one turn that holds both, not two turns. A slash command stays
// verbatim.
func TestUserMessageTakesTheResumeOver(t *testing.T) {
	lh, conv := cutHarness(t)
	lh.cutTurn(t)
	if got := lh.h.takeResume(conv, "/compact"); got != "/compact" {
		t.Fatalf("slash prompt = %q", got)
	}
	lh.deliverTurn(t, "loopback", mention("why is this not shipped?"))
	p := lh.lastPrompt()
	if !strings.Contains(p, resumeNote(1)) || !strings.Contains(p, "why is this not shipped?") {
		t.Fatalf("prompt = %q", p)
	}
	if n := len(lh.store.List(chanToken("loopback"))); n != 0 {
		t.Fatalf("%d schedules left", n)
	}
}

// TestReloadCutWithoutASchedule: with no schedule store, or a store that
// refuses, the topic asks the user.
func TestReloadCutWithoutASchedule(t *testing.T) {
	for _, full := range []bool{false, true} {
		lh, _ := cutHarness(t)
		lh.h.cfg.Schedules = nil
		if full {
			s, err := schedule.Open(schedule.Config{
				Path: filepath.Join(t.TempDir(), "s.json"), MaxPerConv: 1, Logf: func(string, ...any) {},
				Fire: func(context.Context, schedule.Item) (schedule.Result, error) { return schedule.Result{}, nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Add(chanToken("loopback"), "x", time.Now().Add(time.Hour), 0, schedule.Budget{}); err != nil {
				t.Fatal(err)
			}
			lh.h.cfg.Schedules = s
		}
		lh.cutTurn(t)
		if !strings.Contains(lh.allStored(), "send a message to continue") || lh.logged("cannot resume") != full {
			t.Fatalf("full=%t stored = %q", full, lh.allStored())
		}
	}
}

// TestReloadCutRaces: a turn that ends just before the cancel keeps no
// resume, and failures to record are logged.
func TestReloadCutRaces(t *testing.T) {
	lh, conv := cutHarness(t)
	// The first cancelled turn takes the others with it, so a turn that
	// was running at the snapshot is gone when CancelAll reaches it.
	other, err := lh.j.Ensure(journal.Channel(4, "other"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lh.j.Ensure(journal.Channel(4, "idle")); err != nil {
		t.Fatal(err)
	}
	var a, b *inflightEntry
	a = &inflightEntry{cancel: func() { lh.h.convo.Active().End(b.turn) }}
	b = &inflightEntry{cancel: func() { lh.h.convo.Active().End(a.turn) }}
	lh.h.setInflight(conv.ID, a)
	lh.h.setInflight(other.ID, b)
	if got := lh.h.CancelForReload(); len(got) != 1 {
		t.Fatalf("cancelled %v", got)
	}
	n := len(lh.store.List(chanToken("loopback"))) + len(lh.store.List(chanToken("other")))
	if n != 1 {
		t.Fatalf("%d resumes for one cut turn", n)
	}

	lh.h.dropResume(chanToken("loopback"), "nope")
	if !lh.logged("dropping resume nope") {
		t.Fatal("failed drop not logged")
	}

	// No resume and no journal: the cut is still made, and logged.
	lh.h.cfg.Schedules = nil
	lh.h.setInflight(conv.ID, &inflightEntry{cancel: func() {}})
	lh.breakJournal(t)
	if got := lh.h.CancelForReload(); len(got) != 1 || !lh.logged("after a reload cut") {
		t.Fatalf("cancelled %v, logs %v", got, lh.logs)
	}
}

// TestResumeOutlivesItsWording: a resume armed by an older image, with
// other wording after the mark, is still known as one.
func TestResumeOutlivesItsWording(t *testing.T) {
	if !isResume(resumeNote(1)) {
		t.Fatalf("the note does not open with the mark: %q", resumeNote(1))
	}
	lh, conv := cutHarness(t)
	old := resumeMark + ", in older words."
	if _, err := lh.store.Add(chanToken("loopback"), old, time.Now().Add(time.Hour), 0, schedule.Budget{}); err != nil {
		t.Fatal(err)
	}
	if got := lh.h.takeResume(conv, "hi"); got != old+"\n\nhi" {
		t.Fatalf("prompt = %q", got)
	}
}

// TestReloadCutMarkEndsWithItsTurn: a cut turn that returns without an
// error leaves no mark for a later supersede to read.
func TestReloadCutMarkEndsWithItsTurn(t *testing.T) {
	lh, conv := cutHarness(t)
	lh.h.reloadCuts.Store(conv.SessionKey(), true)
	lh.deliverTurn(t, "loopback", mention("a turn that ends well"))
	if _, ok := lh.h.reloadCuts.Load(conv.SessionKey()); ok {
		t.Fatal("the mark outlived its turn")
	}
}
