package handler

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/journal"
)

// TestDoneAnswerOffersTheArchive: an answer that finished its topic
// carries the relay's own :wastebasket:, a human tap on it arms the
// archive, and the next answer takes the offer back.
func TestDoneAnswerOffersTheArchive(t *testing.T) {
	for _, c := range []struct {
		name, state string
		on, want    bool
	}{
		{"done", journal.StateDone, true, true},
		{"fyi", journal.StateFYI, true, true},
		{"needs you", journal.StateNeedsYou, true, false},
		{"archive off", journal.StateDone, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			lh := newLoopHarness(t, newAgent("answer"), func(cfg *Config) {
				cfg.Reactions = true
				if c.on {
					cfg.ArchiveStreamID = archiveStream
					cfg.ArchiveChannel = "archive"
				}
			})
			lh.h.cfg.ReactionTrigger = lh.h.ArchiveReaction
			lh.engage(t, "loopback")
			conv, _ := lh.j.Lookup(journal.Channel(4, "loopback"))
			lh.armDuring(func() {
				if _, err := lh.h.SetTopicState(conv.ID, c.state, "r"); err != nil {
					t.Error(err)
				}
			})
			lh.deliverTurn(t, "loopback", mention("go"))
			lh.h.echoWG.Wait()
			id := lh.z.lastID()
			chip := fmt.Sprintf("%d:%s", id, archiveEmoji)
			if added, _ := lh.z.reactions(); slices.Contains(added, chip) != c.want {
				t.Fatalf("added %v, want %s: %t", added, chip, c.want)
			}
			if !c.want {
				return
			}

			// The tap starts the archive: a warning, no move.
			lh.tap(humanID, id)
			if _, ok := lh.armed(conv.ID); !ok || len(lh.z.moved()) != 0 {
				t.Fatalf("tap on the offer: armed=%t moved=%v", ok, lh.z.moved())
			}

			// The next answer reopens the topic: the offer goes.
			lh.z.mu.Lock()
			lh.z.reactDelErr = errors.New("gone")
			lh.z.mu.Unlock()
			lh.deliverTurn(t, "loopback", mention("one more thing"))
			lh.h.echoWG.Wait()
			if _, removed := lh.z.reactions(); !slices.Contains(removed, chip) {
				t.Fatalf("removed %v, want %s", removed, chip)
			}
			if !lh.logged("removing :" + archiveEmoji + ":") {
				t.Fatal("failed removal not logged")
			}
			added, _ := lh.z.reactions()
			if last := fmt.Sprintf("%d:%s", lh.z.lastID(), archiveEmoji); slices.Contains(added, last) {
				t.Fatalf("an answer that is not done carries %s: %s", last, strings.Join(added, " "))
			}
		})
	}
}
