// Package statusline is the Zulip-markdown renderer for the
// dev.acp-kit.status-line/v1 ACP extension. The wire contract
// (ExtensionID, Status, ParseMeta, ProviderEmoji, ShortModelName,
// Segments) lives in github.com/kfet/acp-kit/statusline so poe-acp,
// slack-acp, zulip-acp and the fir agent stay byte-identical on the
// wire; this package owns only the Zulip markup.
//
// Two surfaces, one line:
//
//   - Spinner/Thinking — the live placeholder, a blockquoted italic
//     line ending in "Thinking…", edited in place while the turn runs.
//   - Footer — the same segments appended in italics under the
//     FINISHED answer, after a blank line.
//
// Footer, not header: mood and plan are agent-supplied and normally
// arrive mid-turn, so a line rendered on the first chunk showed a
// status the agent had not published yet — usually the emoji alone.
// Rendered at the end, it always carries the latest snapshot.
//
// Zulip's markdown is CommonMark-ish: `*text*` is italic, `**text**`
// is bold, and `> ` opens a blockquote. That is deliberately the same
// shape slack-acp renders in mrkdwn, so one agent reads the same on
// both surfaces.
package statusline

import (
	"strings"

	kit "github.com/kfet/acp-kit/statusline"
)

// ExtensionID is the _meta key both sides use to advertise support and
// to carry per-update mood/plan payloads.
const ExtensionID = kit.ExtensionID

// Status is the renderable state of one status header.
type Status = kit.Status

// ParseMeta extracts the v1 mood/plan fields from a session/update
// _meta map.
var ParseMeta = kit.ParseMeta

// ProviderEmojiForModel resolves the provider emoji from a fully
// qualified "<provider>/<model>" id.
var ProviderEmojiForModel = kit.ProviderEmojiForModel

// StateSegment re-exports the shared footer text of a topic state.
var StateSegment = kit.StateSegment

// ShortModelName derives the compact display name shown next to the
// provider emoji from a fully qualified model id
// ("anthropic/claude-opus-4-5-20251001" → "opus-4.5"). Lossy by
// design: it is a label, never an id to send back on the wire.
var ShortModelName = kit.ShortModelName

// Footer renders the status line as it is appended to the END of a
// finished answer: a blank line, then the line in Zulip italics.
//
//	\n\n*🏛️ opus-4.5 • steady • 2/5*
//
// Returns "" when every segment is empty (unknown provider, no model,
// no agent _meta), so the caller appends nothing at all rather than a
// stray blank line or an empty pair of asterisks.
//
// The leading blank line is part of the footer, not the caller's job:
// it is what stops Zulip's markdown renderer folding the italic line
// into the answer's last paragraph.
func Footer(s Status) string { return FooterWith(s) }

// FooterWith is Footer with relay-owned segments appended after the
// agent's: the topic state and the schedule marker (see the handler's
// stateMarker and schedmark.go). An empty extra is dropped. A non-empty
// one renders even when every status segment is empty: it reports
// something the user must see, whether or not the model is known.
func FooterWith(s Status, extra ...string) string {
	segs := kit.Segments(s)
	for _, e := range extra {
		if e != "" {
			segs = append(segs, e)
		}
	}
	l := strings.Join(segs, " • ")
	if l == "" {
		return ""
	}
	return "\n\n*" + l + "*"
}

// Live is the transient "still writing" marker appended to the END of
// the partially-streamed answer while the turn runs:
//
//	\n\n*(…)*
//
// It is the streaming counterpart of Spinner: Spinner covers the time
// before any text exists, Live covers the time after. The relay drops
// it at the end of the turn, where Footer takes its place — so the
// last line of a message is either "still going" or the signature,
// never nothing.
func Live() string {
	return "\n\n*(…)*"
}

// Thinking renders the eager placeholder posted before the agent has
// produced anything. Zulip has no typing indicator, so this is the
// user's only acknowledgement that the relay received them.
func Thinking(s Status) string {
	return Spinner(s, "…", "")
}

// Spinner renders one live placeholder frame. dots is the animation
// phase appended to "Thinking"; empty defaults to "…" so the frame is
// always visible even with no mood or plan known yet. The segments
// include the model identity ("🏛️ opus-4.5"), so the live line names
// the model servicing the turn just as the final footer does.
//
// notice, when non-empty, is an out-of-band operational message from
// the agent (see the acp-kit notice extension) — a provider rate-limit
// retry, a failed compaction. It is rendered as a SECOND blockquoted
// line under the spinner rather than folded into the segments, because
// it is a sentence, not a label, and crowding it in beside the model
// name makes both unreadable on a phone.
//
// It belongs here and nowhere else: a notice is not part of the
// answer, and the whole reason the extension exists is that putting it
// in the answer stream corrupted replies mid-sentence.
func Spinner(s Status, dots string, notice string) string {
	if dots == "" {
		dots = "…"
	}
	parts := append(kit.Segments(s), "Thinking"+dots)
	out := "> *" + strings.Join(parts, " • ") + "*"
	if notice = strings.TrimSpace(oneLine(notice)); notice != "" {
		out += "\n> *" + notice + "*"
	}
	return out
}

// oneLine flattens a notice to a single line capped at 160 runes,
// never splitting a code point. Provider error bodies are long and the
// placeholder is one line of a phone screen.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const maxRunes = 160
	if r := []rune(s); len(r) > maxRunes {
		s = string(r[:maxRunes]) + "…"
	}
	return s
}
