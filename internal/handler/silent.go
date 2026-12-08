package handler

import (
	"context"
	"regexp"
	"strings"
)

// harnessNotices match lines that an agent harness writes into the
// answer stream on its own, not as part of a reply. fir writes the
// first one after a self-handoff, next to the sentinel of each turn it
// carried over. A turn that holds only these lines and the sentinel
// is a silent turn.
var harnessNotices = []*regexp.Regexp{
	regexp.MustCompile(`(?i)^\d+ unanswered messages? carried (?:over )?into the new session\.?$`),
}

// silentOnly reports whether text is silent: after every sentinel is
// removed, only whitespace and harness notice lines remain. found
// tells whether text held the sentinel at all. A text without the
// sentinel is never silent: a notice alone is not an abstain.
func silentOnly(text, sentinel string) (silent, found bool) {
	if sentinel == "" || !strings.Contains(text, sentinel) {
		return false, false
	}
	for _, line := range strings.Split(strings.ReplaceAll(text, sentinel, ""), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !isHarnessNotice(line) {
			return false, true
		}
	}
	return true, true
}

func isHarnessNotice(line string) bool {
	for _, re := range harnessNotices {
		if re.MatchString(line) {
			return true
		}
	}
	return false
}

// blankRuns matches three or more line breaks, with optional
// whitespace between them, that removing a sentinel can leave.
var blankRuns = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)

// stripSentinel removes every sentinel from the text the turn
// streamed, so a real answer never shows the sentinel. It reports
// whether it removed one (sentinel must not be empty), and any error from taking back a message
// the shorter text no longer needs. Call it after dropRestatement: it changes
// the transcript, and the segment spans are not valid after it.
func (s *streamingSink) stripSentinel(ctx context.Context, sentinel string) (bool, error) {
	s.msgMu.Lock()
	defer s.msgMu.Unlock()
	raw := s.split.Transcript()
	if !strings.Contains(raw, sentinel) {
		return false, nil
	}
	cut := blankRuns.ReplaceAllString(strings.ReplaceAll(raw, sentinel, ""), "\n\n")
	cut = strings.TrimLeft(cut, " \t\r\n")
	// Rewrite replaces the text before it takes back surplus
	// messages, so the strip holds even when it returns an error.
	err := s.split.Rewrite(ctx, cut)
	s.segs = nil
	return true, err
}
