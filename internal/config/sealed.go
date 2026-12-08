package config

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// DefaultDeclassifyEmoji is the reaction that declassifies a message
// when the config names none.
const DefaultDeclassifyEmoji = "outbox_tray"

// SealedChannel makes one served channel SEALED: the server stores and
// routes only ciphertext for it, in the zlite-relay wire format, and a
// zlite-edge opens it for the user's clients.
type SealedChannel struct {
	// Channel is the channel name or id. An id is safer: a sealed
	// channel that does not resolve stops the relay at start, because
	// the relay could otherwise serve it in plaintext.
	Channel string `json:"channel"`
	// KeyFile is the key file ("<epoch> <base64url key>" lines, mode
	// 0600) made by `zlite-bridge keygen` and enrolled to the edge.
	KeyFile string `json:"key_file"`
	// TopicCache is where the token → topic name map is saved, sealed.
	// Default: <state_dir>/sealed/<channel id>.topics.
	TopicCache string `json:"topic_cache,omitempty"`
	// Declassify, when set, lets an owner's reaction copy one message
	// out of this channel, in plaintext, to an unsealed channel.
	Declassify *Declassify `json:"declassify,omitempty"`
}

// Declassify is the one way plaintext leaves a sealed channel.
type Declassify struct {
	// Channel is the unsealed channel (name or id) that gets the copy.
	Channel string `json:"channel"`
	// Topic is the topic of the copy.
	Topic string `json:"topic"`
	// Emoji is the bare emoji name that declassifies. Default
	// "outbox_tray" (DefaultDeclassifyEmoji).
	Emoji string `json:"emoji,omitempty"`
	// OwnerIDs are the only users whose reaction counts. Required.
	OwnerIDs []int64 `json:"owner_ids"`
}

// GetEmoji returns the declassify emoji.
func (d *Declassify) GetEmoji() string {
	if d.Emoji == "" {
		return DefaultDeclassifyEmoji
	}
	return d.Emoji
}

// ResolvedSealed is a sealed channel with ids.
type ResolvedSealed struct {
	StreamID   int64
	KeyFile    string
	TopicCache string
	// DonePath keeps the ids already declassified (sealed).
	DonePath   string
	Declassify *ResolvedDeclassify
}

// ResolvedDeclassify is Declassify with ids.
type ResolvedDeclassify struct {
	StreamID int64
	Topic    string
	Emoji    string
	OwnerIDs []int64
}

func (c *Config) validateSealed() error {
	for i, s := range c.SealedChannels {
		field := "sealed_channels[" + strconv.Itoa(i) + "]"
		if strings.TrimSpace(s.Channel) == "" || strings.TrimSpace(s.KeyFile) == "" {
			return fmt.Errorf("%s needs a channel and a key_file", field)
		}
		d := s.Declassify
		if d == nil {
			continue
		}
		if strings.TrimSpace(d.Channel) == "" || strings.TrimSpace(d.Topic) == "" || len(d.OwnerIDs) == 0 {
			return fmt.Errorf("%s.declassify needs a channel, a topic and owner_ids", field)
		}
		if e := d.GetEmoji(); strings.ContainsAny(e, ": \t") {
			return fmt.Errorf("%s.declassify.emoji %q must be a bare Zulip emoji name such as %q", field, e, DefaultDeclassifyEmoji)
		}
	}
	return nil
}

// ResolveSealed maps the sealed channels onto ids. Unlike the other
// Resolve* calls it FAILS on a channel it cannot find: a sealed channel
// that is not known as sealed could be served in plaintext. A declassify
// target that is itself sealed is an error too.
func (c *Config) ResolveSealed(available []zulipproto.Stream) ([]ResolvedSealed, error) {
	find := func(field, want string) (int64, error) {
		want = strings.TrimSpace(want)
		id, err := strconv.ParseInt(want, 10, 64)
		for _, s := range available {
			if (err == nil && s.StreamID == id) || (err != nil && s.Name == want) {
				return s.StreamID, nil
			}
		}
		return 0, fmt.Errorf("%s: channel %q not visible to the bot; the relay does not start, so that it cannot serve a sealed channel in plaintext", field, want)
	}
	out := make([]ResolvedSealed, 0, len(c.SealedChannels))
	sealed := map[int64]bool{}
	for i, s := range c.SealedChannels {
		field := "sealed_channels[" + strconv.Itoa(i) + "]"
		id, err := find(field+".channel", s.Channel)
		if err != nil {
			return nil, err
		}
		if sealed[id] {
			return nil, fmt.Errorf("%s: channel %q is sealed twice", field, s.Channel)
		}
		sealed[id] = true
		dir := filepath.Join(c.StateDir, "sealed")
		r := ResolvedSealed{
			StreamID:   id,
			KeyFile:    s.KeyFile,
			TopicCache: s.TopicCache,
			DonePath:   filepath.Join(dir, strconv.FormatInt(id, 10)+".declassified"),
		}
		if r.TopicCache == "" {
			r.TopicCache = filepath.Join(dir, strconv.FormatInt(id, 10)+".topics")
		}
		if d := s.Declassify; d != nil {
			to, err := find(field+".declassify.channel", d.Channel)
			if err != nil {
				return nil, err
			}
			r.Declassify = &ResolvedDeclassify{StreamID: to, Topic: d.Topic, Emoji: d.GetEmoji(), OwnerIDs: d.OwnerIDs}
		}
		out = append(out, r)
	}
	for _, r := range out {
		if r.Declassify != nil && sealed[r.Declassify.StreamID] {
			return nil, fmt.Errorf("sealed_channels: declassify target channel %d is sealed", r.Declassify.StreamID)
		}
	}
	return out, nil
}
