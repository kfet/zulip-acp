package handler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// archivedHarness archives #fleet > "t" through `!archive` and its
// confirmation, and returns the harness and the retired conversation.
func archivedHarness(t *testing.T, tune func(*Config)) (*harness, journal.Conv) {
	t.Helper()
	hh, _ := archiveHarness(t, tune)
	conv := archiveConv(t, hh)
	hh.deliver(t, "t", "!archive")
	prompt, ok := hh.armed(conv.ID)
	if !ok {
		t.Fatal("nothing armed")
	}
	hh.tap(humanID, prompt)
	archiveGone(t, hh)
	return hh, conv
}

// archiveEvent is a message in the archive channel.
func archiveEvent(sender int64, topic, content string) zulipproto.Event {
	ev := channelEvent(sender, topic, content)
	ev.Message.StreamID = archiveStream
	return ev
}

// sayInArchive feeds a message in the archive channel.
func (hh *harness) sayInArchive(t *testing.T, sender int64, topic, content string) {
	t.Helper()
	hh.deliverAsEvent(t, archiveEvent(sender, topic, content))
}

func (hh *harness) deliverAsEvent(t *testing.T, ev zulipproto.Event) {
	t.Helper()
	hh.h.Handle(context.Background(), ev)
	ctx, cancel := context.WithTimeout(context.Background(), turnWait)
	defer cancel()
	if err := hh.h.WaitIdle(ctx); err != nil {
		t.Fatalf("turn did not finish: %v", err)
	}
	hh.h.echoWG.Wait()
}

// archivedMsg places a message with id in the archive channel topic.
func (hh *harness) archivedMsg(id int64, topic string) {
	hh.z.mu.Lock()
	defer hh.z.mu.Unlock()
	hh.z.messages[id] = zulipproto.Message{ID: id, SenderID: humanID, StreamID: archiveStream, Topic: topic, Type: zulipproto.MessageTypeStream}
}

// recycle feeds one :recycle: reaction.
func (hh *harness) recycle(user, msgID int64) {
	hh.h.Handle(context.Background(), reactionEvent(user, msgID, restoreEmoji, zulipproto.ReactionAdd))
	hh.h.echoWG.Wait()
}

// assertRestored checks that the last move took the topic home and
// that a fresh conversation, not old, answers there.
func assertRestored(t *testing.T, hh *harness, old journal.Conv) {
	t.Helper()
	moves := hh.z.moved()
	anchor := hh.z.lastID()
	if want := fmt.Sprintf("%d:->4::%s", anchor, propagateAll); moves[len(moves)-1] != want {
		t.Fatalf("moves = %v, want last %q", moves, want)
	}
	if body := hh.z.body(anchor); !strings.Contains(body, "Restored by") {
		t.Fatalf("restore notice = %q", body)
	}
	fresh, ok := hh.j.Lookup(journal.Channel(4, "t"))
	if !ok || fresh.ID == old.ID {
		t.Fatalf("fresh conversation = %+v ok=%v (old %s)", fresh, ok, old.ID)
	}
	if c, _ := hh.j.LookupID(old.ID); !c.Retired || c.Archived == nil || *c.Archived != (journal.Place{}) {
		t.Fatalf("old conversation = %+v", c)
	}
}

func TestArchiveRecordsWhereTheTopicWent(t *testing.T) {
	hh, conv := archivedHarness(t, nil)
	c, _ := hh.j.LookupID(conv.ID)
	if c.Archived == nil || c.Archived.StreamID != archiveStream || c.Archived.Topic != "t" {
		t.Fatalf("archive record = %+v", c.Archived)
	}
	if body := hh.z.body(hh.z.lastID()); !strings.Contains(body, "!restore") || !strings.Contains(body, ":recycle:") {
		t.Fatalf("archive notice = %q", body)
	}
}

func TestRestoreCommand(t *testing.T) {
	for _, verb := range []string{"!restore", "!revive", "!UNARCHIVE"} {
		t.Run(verb, func(t *testing.T) {
			hh, conv := archivedHarness(t, nil)
			hh.sayInArchive(t, humanID, "t", verb)
			assertRestored(t, hh, conv)
			if !hh.logged("Kfet restored") {
				t.Fatal("no log line")
			}
		})
	}
}

func TestRestoreReaction(t *testing.T) {
	hh, conv := archivedHarness(t, nil)
	hh.archivedMsg(500, "t")
	hh.recycle(humanID, 500)
	assertRestored(t, hh, conv)
}

func TestArchiveChannelIgnoresEverythingElse(t *testing.T) {
	hh, _ := archivedHarness(t, func(c *Config) {
		c.AllowedUsers = map[int64]struct{}{humanID: {}}
	})
	n, moves := hh.z.count(), len(hh.z.moved())
	hh.sayInArchive(t, humanID, "t", mention("hello there"))
	hh.sayInArchive(t, humanID, "t", "!restore now please")
	hh.sayInArchive(t, 4242, "t", "!restore")
	// The relay's own echo there is news for the echo wait only.
	hh.sayInArchive(t, botID, "t", "!restore")
	if hh.z.count() != n || len(hh.z.moved()) != moves {
		t.Fatalf("the archive channel got an answer: %v", hh.z.stored())
	}
	if _, ok := hh.j.Lookup(journal.Channel(archiveStream, "t")); ok {
		t.Fatal("a conversation started in the archive channel")
	}
}

func TestRestoreReactionElsewhereIsOrdinary(t *testing.T) {
	hh, own := archiveHarness(t, nil)
	moves := len(hh.z.moved())
	hh.recycle(humanID, own)
	// A remove is no trigger either.
	hh.h.Handle(context.Background(), reactionEvent(humanID, own, restoreEmoji, zulipproto.ReactionRemove))
	if len(hh.z.moved()) != moves {
		t.Fatal(":recycle: outside the archive channel moved a topic")
	}
}

func TestRestoreReactionGetFails(t *testing.T) {
	hh, _ := archivedHarness(t, nil)
	hh.z.mu.Lock()
	hh.z.getErr = errors.New("boom")
	hh.z.mu.Unlock()
	moves := len(hh.z.moved())
	hh.recycle(humanID, 500)
	if len(hh.z.moved()) != moves {
		t.Fatal("moved on an unreadable message")
	}
}

func TestRestoreReactionFromABot(t *testing.T) {
	hh, _ := archivedHarness(t, nil)
	hh.z.users[77] = zulipproto.User{UserID: 77, FullName: "Nagios", IsBot: true}
	hh.archivedMsg(500, "t")
	moves := len(hh.z.moved())
	hh.recycle(77, 500)
	if len(hh.z.moved()) != moves {
		t.Fatal("a bot restored a topic")
	}
}

func TestRestoreDisabledWithoutArchive(t *testing.T) {
	hh := cmdHarness(t, newAgent("hello"), func(c *Config) { c.Reactions = true })
	hh.archivedMsg(500, "t")
	hh.h.restoreReaction(context.Background(), reactionEvent(humanID, 500, restoreEmoji, zulipproto.ReactionAdd))
	if len(hh.z.gets) != 0 {
		t.Fatal("restore without an archive channel read a message")
	}
	if hh.h.inArchive(&zulipproto.Message{StreamID: archiveStream}) {
		t.Fatal("inArchive without an archive channel")
	}
}

// ownMessage makes the bot's probe of an archived topic find its own
// message.
func (hh *harness) ownMessage() {
	hh.z.mu.Lock()
	defer hh.z.mu.Unlock()
	hh.z.history = []zulipproto.Message{{ID: 77, SenderID: botID}}
}

func TestRestoreUnknownTopicIsSilent(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	sent := hh.z.lastID()
	hh.z.mu.Lock()
	hh.z.history = []zulipproto.Message{{ID: 77, SenderID: humanID}}
	hh.z.mu.Unlock()
	hh.sayInArchive(t, humanID, "never archived", "!restore")
	if hh.z.lastID() != sent {
		t.Fatalf("a relay with no claim replied %q", hh.z.lastBody())
	}
	if len(hh.z.moved()) != 0 {
		t.Fatal("moved an unknown topic")
	}
	if !hh.logged("another relay owns it") {
		t.Fatal("no log")
	}
	if hh.z.narrowCalls() != 1 {
		t.Fatalf("probes = %d, want 1", hh.z.narrowCalls())
	}
}

func TestRestoreUnknownTopicProbeFails(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	sent := hh.z.lastID()
	hh.z.mu.Lock()
	hh.z.historyErr = errors.New("down")
	hh.z.mu.Unlock()
	hh.sayInArchive(t, humanID, "never archived", "!restore")
	if hh.z.lastID() != sent || !hh.logged("looking for my messages") {
		t.Fatal("a failed probe did not keep the relay silent")
	}
}

func TestRestoreUnknownTopicWithOwnMessage(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	hh.ownMessage()
	hh.sayInArchive(t, humanID, "never archived", "!restore")
	if body := hh.z.lastBody(); !strings.Contains(body, "no record of the channel") {
		t.Fatalf("reply = %q", body)
	}
	if len(hh.z.moved()) != 0 {
		t.Fatal("moved an unknown topic")
	}
}

func TestRestoreLegacyArchive(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	// An archive from before the record: retired, no Archived.
	old, _, err := hh.j.RetireGone(journal.Channel(4, "t"))
	if err != nil {
		t.Fatal(err)
	}
	hh.ownMessage()
	hh.sayInArchive(t, humanID, "t", "!restore")
	assertRestored(t, hh, old)
}

func TestRestoreLegacyArchiveWithoutOwnMessage(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	if _, _, err := hh.j.RetireGone(journal.Channel(4, "t")); err != nil {
		t.Fatal(err)
	}
	sent := hh.z.lastID()
	hh.sayInArchive(t, humanID, "t", "!restore")
	if len(hh.z.moved()) != 0 || hh.z.lastID() != sent {
		t.Fatal("a relay with only a match by name acted")
	}
	if !hh.logged("only a match by name") {
		t.Fatal("no log")
	}
}

func TestRestoreOwnedNeedsNoProbe(t *testing.T) {
	hh, conv := archivedHarness(t, nil)
	reads := hh.z.narrowCalls()
	hh.sayInArchive(t, humanID, "t", "!restore")
	if hh.z.narrowCalls() != reads {
		t.Fatal("a recorded archive probed for own messages")
	}
	assertRestored(t, hh, conv)
}

func TestRestoreToAnUnservedChannel(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	if _, err := hh.j.Ensure(journal.Channel(5, "gone")); err != nil {
		t.Fatal(err)
	}
	prev, _, err := hh.j.RetireGone(journal.Channel(5, "gone"))
	if err != nil {
		t.Fatal(err)
	}
	if err := hh.j.SetArchived(prev.ID, &journal.Place{StreamID: archiveStream, Topic: "renamed"}); err != nil {
		t.Fatal(err)
	}
	hh.sayInArchive(t, humanID, "renamed", "!restore")
	moves := hh.z.moved()
	if want := fmt.Sprintf("%d:->5:gone:%s", hh.z.lastID(), propagateAll); moves[len(moves)-1] != want {
		t.Fatalf("moves = %v", moves)
	}
	if _, ok := hh.j.Lookup(journal.Channel(5, "gone")); ok {
		t.Fatal("a conversation started in an unserved channel")
	}
}

func TestRestoreMergeAsksFirst(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	hh, conv := archivedHarness(t, func(c *Config) { c.Now = func() time.Time { return now } })
	hh.z.addTopic(4, "other", "✔ T")
	moves := len(hh.z.moved())
	hh.sayInArchive(t, humanID, "t", "!restore")
	warning := hh.z.lastID()
	if body := hh.z.body(warning); !strings.Contains(body, "Merge into an existing topic?") || !strings.Contains(body, "#fleet") {
		t.Fatalf("warning = %q", body)
	}
	if len(hh.z.moved()) != moves {
		t.Fatal("moved before the merge was confirmed")
	}
	if added, _ := hh.z.reactions(); !strings.Contains(strings.Join(added, ","), fmt.Sprintf("%d:%s", warning, restoreEmoji)) {
		t.Fatalf("the warning was not pre-reacted: %v", added)
	}

	// A late confirmation is not one: it asks again.
	now = now.Add(restoreConfirmTTL)
	hh.archivedMsg(warning, "t")
	hh.recycle(humanID, warning)
	second := hh.z.lastID()
	if second == warning || len(hh.z.moved()) != moves {
		t.Fatalf("a lapsed confirmation merged: %v", hh.z.moved())
	}
	// A third arm sweeps the lapsed second one.
	now = now.Add(restoreConfirmTTL)
	hh.sayInArchive(t, humanID, "t", "!restore")
	third := hh.z.lastID()
	hh.h.restoreMu.Lock()
	_, kept := hh.h.restorePending[second]
	hh.h.restoreMu.Unlock()
	if kept {
		t.Fatal("a lapsed arm was not swept")
	}

	hh.archivedMsg(third, "t")
	hh.recycle(humanID, third)
	assertRestored(t, hh, conv)
	if hh.h.restoreLive(third) {
		t.Fatal("the arm survived its confirmation")
	}
}

func TestRestoreRefusals(t *testing.T) {
	cases := []struct {
		name  string
		setup func(hh *harness)
		reply string
		log   string
	}{
		{
			name:  "topic listing fails",
			setup: func(hh *harness) { hh.z.topicsErr = errors.New("nope") },
			reply: "could not check whether #fleet",
		},
		{
			name: "too old to move",
			setup: func(hh *harness) {
				hh.h.cfg.ArchiveMoveLimit = time.Hour
				hh.z.oldest = zulipproto.Message{ID: 1, Timestamp: 1}
			},
			reply: "I cannot restore this topic: it reaches back further than 1 hour",
		},
		{
			name:  "move fails",
			setup: func(hh *harness) { hh.z.moveErr = errors.New("denied") },
			reply: "Moving this topic back to #fleet failed (denied)",
		},
		{
			name: "notice post fails",
			setup: func(hh *harness) {
				hh.z.sendHook = func(content string) error {
					if strings.Contains(content, "Restored by") {
						return errors.New("down")
					}
					return nil
				}
			},
			log: "could not post the restore notice",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hh, _ := archivedHarness(t, nil)
			moves := len(hh.z.moved())
			hh.z.mu.Lock()
			tc.setup(hh)
			hh.z.mu.Unlock()
			hh.sayInArchive(t, humanID, "t", "!restore")
			if len(hh.z.moved()) != moves {
				t.Fatal("a refused restore moved the topic")
			}
			if tc.reply != "" && !strings.Contains(hh.z.lastBody(), tc.reply) {
				t.Fatalf("reply = %q, want %q", hh.z.lastBody(), tc.reply)
			}
			if tc.log != "" && !hh.logged(tc.log) {
				t.Fatalf("no log %q", tc.log)
			}
		})
	}
}

func TestRestoreWarningPostFails(t *testing.T) {
	hh, _ := archivedHarness(t, nil)
	hh.z.addTopic(4, "t")
	hh.z.mu.Lock()
	hh.z.sendErr = errors.New("down")
	hh.z.mu.Unlock()
	hh.sayInArchive(t, humanID, "t", "!restore")
	if !hh.logged("could not post the restore confirmation") {
		t.Fatal("no log line")
	}
}

// TestRestoreJournalWriteFails makes the journal read-only while the
// move is in flight: the topic is home, and both journal writes after
// the move are only logged.
func TestRestoreJournalWriteFails(t *testing.T) {
	hh, _ := archivedHarness(t, nil)
	hh.z.mu.Lock()
	hh.z.moveHook = func() {
		if err := os.Chmod(hh.jdir, 0o500); err != nil {
			t.Errorf("chmod: %v", err)
		}
	}
	hh.z.mu.Unlock()
	t.Cleanup(func() { _ = os.Chmod(hh.jdir, 0o700) })
	hh.sayInArchive(t, humanID, "t", "!restore")
	if !hh.logged("marking it restored failed") || !hh.logged("starting its fresh conversation failed") {
		t.Fatalf("logs = %v", hh.logs)
	}
}

func TestArchiveRecordWriteFails(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	conv := archiveConv(t, hh)
	hh.deliver(t, "t", "!archive")
	prompt, _ := hh.armed(conv.ID)
	hh.z.mu.Lock()
	hh.z.moveHook = func() {
		if err := os.Chmod(hh.jdir, 0o500); err != nil {
			t.Errorf("chmod: %v", err)
		}
	}
	hh.z.mu.Unlock()
	t.Cleanup(func() { _ = os.Chmod(hh.jdir, 0o700) })
	hh.tap(humanID, prompt)
	if !hh.logged("recording where it went failed") {
		t.Fatal("no log line")
	}
}

func TestHelpMentionsRestore(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	hh.deliver(t, "t", "!help")
	if !strings.Contains(hh.z.lastBody(), "!restore") {
		t.Fatalf("help = %q", hh.z.lastBody())
	}
}

// TestArchiveControlsWithReactionsOff pins that :recycle: is a relay
// control: it restores with ambient reactions off, while another
// emoji in the archive channel does nothing.
func TestArchiveControlsWithReactionsOff(t *testing.T) {
	hh, conv := archivedHarness(t, func(c *Config) { c.Reactions = false })
	hh.archivedMsg(500, "t")
	moves := len(hh.z.moved())
	hh.h.Handle(context.Background(), reactionEvent(humanID, 500, "thumbs_up", zulipproto.ReactionAdd))
	hh.h.echoWG.Wait()
	if len(hh.z.moved()) != moves {
		t.Fatal("another emoji moved the topic")
	}
	hh.recycle(humanID, 500)
	assertRestored(t, hh, conv)
}

func TestIsArchiveControl(t *testing.T) {
	hh, _ := archiveHarness(t, nil)
	if !hh.h.isArchiveControl(restoreEmoji) || !hh.h.isArchiveControl(archiveEmoji) || hh.h.isArchiveControl("tada") {
		t.Fatal("isArchiveControl: want the two archive emoji only")
	}
	hh.h.cfg.ArchiveStreamID = 0
	if hh.h.isArchiveControl(restoreEmoji) {
		t.Fatal("isArchiveControl: want false with archiving off")
	}
}
