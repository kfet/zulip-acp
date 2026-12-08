package sealing

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"sync"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/envelope"
)

// Declassify is the one way plaintext leaves a sealed channel: when an
// owner adds Emoji to a message there, the relay posts ONE plaintext
// copy of it to (StreamID, Topic), which must be an unsealed channel.
type Declassify struct {
	StreamID int64
	Topic    string
	Emoji    string
	// Owners are the only users whose reaction counts.
	Owners []int64
	// DonePath keeps the ids already copied (sealed), so that a
	// reaction removed and added again, or a restart, makes no second
	// copy. Empty keeps them in memory only.
	DonePath string

	mu   sync.Mutex
	done map[int64]bool
}

const doneLabel = "declassified"

// load reads the done set once.
func (d *Declassify) load(ring *envelope.Keyring) error {
	if d.done != nil {
		return nil
	}
	done := map[int64]bool{}
	if d.DonePath != "" {
		b, err := os.ReadFile(d.DonePath)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err == nil {
			pt, err := ring.OpenState(doneLabel, string(b))
			if err != nil {
				return err
			}
			var ids []int64
			if err := json.Unmarshal(pt, &ids); err != nil {
				return err
			}
			for _, id := range ids {
				done[id] = true
			}
		}
	}
	d.done = done
	return nil
}

// save writes the done set, sealed. The write is atomic.
func (d *Declassify) save(ring *envelope.Keyring) error {
	if d.DonePath == "" {
		return nil
	}
	ids := make([]int64, 0, len(d.done))
	for id := range d.done {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	b, _ := json.Marshal(ids)
	tmp := d.DonePath + ".tmp"
	if err := os.WriteFile(tmp, []byte(ring.SealState(doneLabel, b)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.DonePath)
}

// Declassify handles a reaction event. When the event is an owner adding
// the agreed emoji to a message in a sealed channel with declassify on,
// it posts one plaintext copy and reports true. It logs ids, never
// content.
func (c *Client) Declassify(ctx context.Context, ev zulipproto.Event) bool {
	if ev.Type != zulipproto.EventReaction || ev.Op != zulipproto.ReactionAdd {
		return false
	}
	var ch *Channel
	for _, x := range c.chans {
		d := x.Declassify
		if d != nil && d.Emoji == ev.EmojiName && slices.Contains(d.Owners, ev.UserID) {
			ch = x
		}
	}
	if ch == nil {
		return false
	}
	m, err := c.GetMessage(ctx, ev.MessageID)
	if err != nil {
		c.logf("sealing: declassify message %d: %v", ev.MessageID, err)
		return false
	}
	ch, ok := c.chans[m.StreamID]
	if !ok || m.Type != zulipproto.MessageTypeStream || ch.Declassify == nil || !slices.Contains(ch.Declassify.Owners, ev.UserID) || ch.Declassify.Emoji != ev.EmojiName {
		return false
	}
	d := ch.Declassify
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.load(ch.Ring); err != nil {
		c.logf("sealing: declassify: read %s: %v", d.DonePath, err)
		return false
	}
	if d.done[m.ID] {
		c.logf("sealing: message %d is already declassified", m.ID)
		return false
	}
	if _, err := c.Inner.SendMessage(ctx, d.StreamID, d.Topic, attribute(m.SenderName, m.Content)); err != nil {
		c.logf("sealing: declassify message %d: post: %v", m.ID, err)
		return false
	}
	d.done[m.ID] = true
	if err := d.save(ch.Ring); err != nil {
		c.logf("sealing: declassify: save %s: %v", d.DonePath, err)
	}
	c.logf("sealing: DECLASSIFIED message %d of sealed channel %d by user %d to channel %d", m.ID, m.StreamID, ev.UserID, d.StreamID)
	return true
}
