package handler

import (
	"context"
	"os"
	"path/filepath"

	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/rollover"
	"strings"
	"testing"
)

func TestSilentOnly(t *testing.T) {
	const s = "<<SILENT>>"
	cases := []struct {
		name, text    string
		silent, found bool
	}{
		{"no sentinel", "hello", false, false},
		{"notice alone is not silent", "1 unanswered message carried into the new session", false, false},
		{"sentinel only", "\n<<SILENT>>\n", true, true},
		{"handoff turn", "1 unanswered message carried into the new session\n\n<<SILENT>><<SILENT>>", true, true},
		{"plural notice", "3 unanswered messages carried into the new session.\n<<SILENT>>", true, true},
		{"real text", "Done.\n<<SILENT>>", false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			silent, found := silentOnly(c.text, s)
			if silent != c.silent || found != c.found {
				t.Fatalf("silentOnly(%q) = %t,%t want %t,%t", c.text, silent, found, c.silent, c.found)
			}
		})
	}
	if silent, found := silentOnly(s, ""); silent || found {
		t.Fatal("empty sentinel matched")
	}
}

// TestHandoffTurnAbstains: the incident. A turn that holds a harness
// notice and the sentinel twice posts nothing, and leaves a log line.
func TestHandoffTurnAbstains(t *testing.T) {
	hh := dmHarness(t, newAgent("1 unanswered message carried into the new session\n\n", "<<SILENT>>", "\n\n<<SILENT>>"), nil)
	hh.deliverDM(t, humanID, "you there?", humanID, botID)
	for _, b := range hh.z.stored() {
		if strings.Contains(b, "<<SILENT>>") || strings.Contains(b, "unanswered") {
			t.Fatalf("left behind: %q", b)
		}
	}
	if !hh.logged("suppressed") {
		t.Fatal("no log line for the suppressed turn")
	}
}

// TestStraySentinelStripped: real text keeps going out, without the
// sentinel.
func TestStraySentinelStripped(t *testing.T) {
	hh := dmHarness(t, newAgent("<<SILENT>>\n\nHere is the answer.", "\n\n<<SILENT>>"), nil)
	hh.deliverDM(t, humanID, "q", humanID, botID)
	var found bool
	for _, b := range hh.z.stored() {
		if strings.Contains(b, "<<SILENT>>") {
			t.Fatalf("sentinel posted: %q", b)
		}
		if strings.Contains(b, "Here is the answer.") {
			found = true
		}
	}
	if !found {
		t.Fatalf("answer lost: %q", hh.z.stored())
	}
	if !hh.logged("sentinel removed") {
		t.Fatal("no log line for the strip")
	}
}

// TestStripSentinelNoop: a transcript without the sentinel (a repeat
// filter took it out) is left alone.
func TestStripSentinelNoop(t *testing.T) {
	z := newZulip()
	split, err := rollover.New(rollover.Config{Poster: &convPoster{client: z, key: journal.Channel(4, "t")}})
	if err != nil {
		t.Fatalf("rollover.New: %v", err)
	}
	sink := newStreamingSink(split, false)
	sink.appendMessage("plain")
	if ok, err := sink.stripSentinel(context.Background(), "<<SILENT>>"); ok || err != nil {
		t.Fatalf("stripSentinel = %t, %v", ok, err)
	}
	if got := split.Transcript(); got != "plain" {
		t.Fatalf("transcript = %q", got)
	}
}

// TestSentinelWithAttachmentPosts: an attachment is an answer, so the
// turn posts it, without the sentinel.
func TestSentinelWithAttachmentPosts(t *testing.T) {
	agent := newAgent("first")
	hh := newHarness(t, agent, nil)
	hh.deliver(t, "files", mention("prepare a file"))
	cwd := hh.s.sessions[hh.j.Convs()[0].ID].Cwd
	outbox := filepath.Join(cwd, OutboxDir)
	if err := os.MkdirAll(outbox, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outbox, "r.log"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	agent.mu.Lock()
	agent.chunks = []string{"<<SILENT>>"}
	agent.mu.Unlock()
	hh.deliver(t, "files", mention("send it"))
	body := hh.z.lastBody()
	if !strings.Contains(body, "r.log") || strings.Contains(body, "<<SILENT>>") {
		t.Fatalf("body = %q", body)
	}
	if !hh.logged("attachments=true") {
		t.Fatal("no log line")
	}
}
