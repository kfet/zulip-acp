package handler

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/journal"
)

// titlesOf strips the session ids from fakeAgent.titleCalls.
func titlesOf(a *fakeAgent) []string {
	var out []string
	for _, c := range a.titleCalls() {
		_, title, _ := strings.Cut(c, "=")
		out = append(out, title)
	}
	return out
}

// TestTitleIsTheTopicWhenTheSessionOpens: the first turn names the new
// session after its topic, and a later turn does not repeat the call.
func TestTitleIsTheTopicWhenTheSessionOpens(t *testing.T) {
	hh := branchHarness(t)
	hh.a.titleCap = true
	origin := engagedOrigin(t, hh)
	hh.deliver(t, "planning", mention("again"))
	want := []string{"sid-" + origin.ID + "=planning"}
	if got := hh.a.titleCalls(); !slices.Equal(got, want) {
		t.Fatalf("SetTitle calls = %v, want %v", got, want)
	}
}

// TestTitleIsSkippedWithoutTheCapability: an agent that does not
// advertise sessionCapabilities.title is never asked.
func TestTitleIsSkippedWithoutTheCapability(t *testing.T) {
	hh := branchHarness(t)
	engagedOrigin(t, hh)
	if got := hh.a.titleCalls(); len(got) != 0 {
		t.Fatalf("SetTitle calls = %v, want none", got)
	}
}

// TestTitleFailureDoesNotFailTheTurn: the error is logged, and the
// turn still answers.
func TestTitleFailureDoesNotFailTheTurn(t *testing.T) {
	hh := branchHarness(t)
	hh.a.titleCap = true
	hh.a.titleErr = errors.New("boom")
	engagedOrigin(t, hh)
	if !hh.logged("failed: boom") {
		t.Fatalf("title failure not logged: %v", hh.logs)
	}
	if len(hh.a.titleCalls()) != 1 {
		t.Fatalf("SetTitle calls = %v", hh.a.titleCalls())
	}
}

// TestTitleFollowsABranch: the forked session is named after the
// child topic at once, not on its first turn.
func TestTitleFollowsABranch(t *testing.T) {
	hh := branchHarness(t)
	hh.a.titleCap = true
	origin := engagedOrigin(t, hh)
	hh.branch(t, "planning", "!branch rework the splitter")
	want := "fork-of-sid-" + origin.ID + "=rework the splitter"
	if got := hh.a.titleCalls(); !slices.Contains(got, want) {
		t.Fatalf("SetTitle calls = %v, want %q among them", got, want)
	}
}

// TestTitleFollowsARename: the agent renames its topic, and the live
// session takes the new name when the move lands.
func TestTitleFollowsARename(t *testing.T) {
	agent := newAgent("ok")
	agent.titleCap = true
	lh := renameHarness(t, agent)
	var reply string
	var rerr error
	renameDuringTurn(agent, &lh.h, "Deferred topic rename design", &reply, &rerr)
	deliverLobby(t, lh, mention("auto move tooic never properly rensmes it!!!"))
	if rerr != nil {
		t.Fatalf("RenameTopic: %v", rerr)
	}
	lh.h.titles.Wait()
	got := titlesOf(agent)
	if len(got) != 2 || got[1] != "Deferred topic rename design" {
		t.Fatalf("titles = %v, want the auto topic then the rename", got)
	}
}

// TestTitleIgnoresTheStatusPrefix: a resolve or busy mark moves the
// topic, but the session keeps its name.
func TestTitleIgnoresTheStatusPrefix(t *testing.T) {
	hh := branchHarness(t)
	hh.a.titleCap = true
	origin := engagedOrigin(t, hh)
	hh.h.syncLiveTitle(origin.ID, journal.ResolvedPrefix+"planning")
	hh.h.titles.Wait()
	if got := hh.a.titleCalls(); len(got) != 1 {
		t.Fatalf("SetTitle calls = %v, want only the first", got)
	}
}
