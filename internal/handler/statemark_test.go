package handler

import (
	"strings"
	"testing"
	"time"

	"github.com/kfet/zulip-acp/internal/journal"
)

// TestFooterShowsTheTopicState: the footer of the turn that records a
// state shows it, and a human reply that reopens the topic clears it.
func TestFooterShowsTheTopicState(t *testing.T) {
	for _, c := range []struct {
		name, state, want string
		sched             bool
	}{
		{"done", journal.StateDone, "✅ done*", false},
		{"fyi", journal.StateFYI, "✅ done*", false},
		{"needs you", journal.StateNeedsYou, "👉 needs you*", false},
		{"done with a schedule", journal.StateDone, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			lh := newLoopHarness(t, newAgent("answer"), nil)
			lh.engage(t, "loopback")
			conv, _ := lh.j.Lookup(journal.Channel(4, "loopback"))
			lh.armDuring(func() {
				if _, err := lh.h.SetTopicState(conv.ID, c.state, "r"); err != nil {
					t.Error(err)
				}
				if c.sched {
					mustSchedule(t, lh.h, chanToken("loopback"), "wake", fireEpoch.Add(time.Hour))
				}
			})
			lh.z.reset()
			lh.deliverTurn(t, "loopback", mention("go"))
			got := strings.Join(lh.z.stored(), "\n")
			if c.want == "" {
				if strings.Contains(got, "✅") || !strings.Contains(got, "⏰") {
					t.Fatalf("a pending schedule must hide done: %q", got)
				}
				return
			}
			if !strings.HasSuffix(got, c.want) {
				t.Fatalf("answer = %q, want suffix %q", got, c.want)
			}
			lh.z.reset()
			lh.deliverTurn(t, "loopback", mention("one more thing"))
			if got := strings.Join(lh.z.stored(), "\n"); strings.Contains(got, "✅") || strings.Contains(got, "👉") {
				t.Fatalf("a reply reopens the topic, but the footer says %q", got)
			}
		})
	}
	if got := (&Handler{cfg: Config{Journal: newLoopHarness(t, newAgent("x"), nil).j}}).stateMarker("nope", false); got != "" {
		t.Fatalf("unknown conversation = %q", got)
	}
}
