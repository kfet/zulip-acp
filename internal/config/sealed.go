package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/devconf"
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

// SealDevice is the relay's device key pair and the stream descriptors
// it reads (package devconf of zulip-seal). One device serves every
// sealed channel.
type SealDevice struct {
	// Backend is "tpm" (Linux TPM 2.0), "se" (macOS Secure Enclave) or
	// "file" (insecure: the private keys in a plain file; it needs
	// insecure, and seal.required refuses it).
	Backend string `json:"backend"`
	// KeyFile is the device key file (mode 0600). For "tpm" and "se" it
	// holds blobs that open on this machine only.
	KeyFile string `json:"key_file"`
	// TPM is the TPM device. Default /dev/tpmrm0.
	TPM string `json:"tpm,omitempty"`
	// Helper is the absolute path of the zulip-seal-se helper ("se").
	Helper string `json:"helper,omitempty"`
	// Insecure permits the "file" backend.
	Insecure bool `json:"insecure,omitempty"`
	// Descriptors are the stream descriptor files, every epoch of every
	// sealed channel. Every sealed channel needs one.
	Descriptors []string `json:"descriptors"`
}

// Devconf is d in the shape of zulip-seal's devconf.
func (d SealDevice) Devconf() devconf.Config {
	return devconf.Config{Backend: d.Backend, KeyFile: d.KeyFile, TPM: d.TPM, Helper: d.Helper, Insecure: d.Insecure, Descriptors: d.Descriptors}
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
	if len(c.SealedChannels) > 0 {
		if c.Seal == nil || c.Seal.Device == nil {
			return errors.New("sealed_channels needs seal.device")
		}
		if err := c.Seal.Device.Devconf().Validate(c.SealRequired()); err != nil {
			return fmt.Errorf("seal.device: %v", err)
		}
	}
	for i, s := range c.SealedChannels {
		field := "sealed_channels[" + strconv.Itoa(i) + "]"
		if strings.TrimSpace(s.Channel) == "" {
			return fmt.Errorf("%s needs a channel", field)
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

// SealPolicy is the global sealing policy.
type SealPolicy struct {
	// Required is strict mode. The relay does not start unless every
	// channel it serves is sealed with a key that loads, DMs are off
	// and `channels` names its channels (no "*"). At run time it
	// refuses, and logs without content, every call that would reach
	// an unsealed target: a DM, an unsealed channel, an upload.
	Required bool `json:"required,omitempty"`
	// AllowDeclassify permits the `declassify` blocks of
	// sealed_channels in strict mode, the only plaintext path. Off by
	// default: with it off, a declassify block stops the relay.
	AllowDeclassify bool `json:"allow_declassify,omitempty"`
	// Device is the relay's device key pair and stream descriptors.
	// Required when sealed_channels is set. With required, the backend
	// must be "tpm" or "se".
	Device *SealDevice `json:"device,omitempty"`
}

// SealRequired reports whether strict mode is on.
func (c *Config) SealRequired() bool { return c.Seal != nil && c.Seal.Required }

// validateSealRequired is the static half of strict mode; the channel
// half needs the server and is CheckSealRequired. It reports EVERY
// problem, not only the first, and names config fields and channel
// names only, never content.
//
// Without the server a name and an id of one channel cannot be matched,
// so in strict mode a channel must be written the same way in
// `channels` (and every target) as in sealed_channels.
func (c *Config) validateSealRequired() error {
	if !c.SealRequired() {
		return nil
	}
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf("seal.required: "+format, args...)) }
	sealed := map[string]bool{}
	for _, s := range c.SealedChannels {
		sealed[strings.TrimSpace(s.Channel)] = true
	}
	if len(c.SealedChannels) == 0 {
		bad("sealed_channels is empty")
	}
	if c.DMs {
		bad("dms must be false: a direct message cannot be sealed")
	}
	if c.FilesEnabled() {
		bad("files.public_url must be unset: an upload cannot be sealed")
	}
	for i, ch := range c.Channels {
		ch = strings.TrimSpace(ch)
		switch {
		case ch == ChannelSentinel:
			bad("channels[%d] is %q: a new subscription would be served unsealed; name the channels", i, ChannelSentinel)
		case !sealed[ch]:
			bad("channels[%d] %q is not in sealed_channels (write it the same way, name or id, in both)", i, ch)
		}
	}
	target := func(field, ch string) {
		if ch = strings.TrimSpace(ch); ch != "" && !sealed[ch] {
			bad("%s posts to channel %q, which is not in sealed_channels", field, ch)
		}
	}
	for i, r := range c.Routes {
		target(fmt.Sprintf("routes[%d].to", i), r.To)
	}
	for i, v := range c.Views {
		ch, _, _ := strings.Cut(v.At, "/")
		target(fmt.Sprintf("views[%d].at", i), ch)
	}
	for i, n := range c.Notify {
		ch, _, _ := strings.Cut(n.At, "/")
		target(fmt.Sprintf("notify[%d].at", i), ch)
	}
	if c.ArchiveChannel != nil {
		target("archive_channel", *c.ArchiveChannel)
	}
	for i, s := range c.SealedChannels {
		d := s.Declassify
		if d == nil {
			continue
		}
		if !c.Seal.AllowDeclassify {
			bad("sealed_channels[%d].declassify is set but seal.allow_declassify is not true", i)
		} else if sealed[strings.TrimSpace(d.Channel)] {
			bad("sealed_channels[%d].declassify.channel %q is sealed: a declassified copy must go to an unsealed channel", i, d.Channel)
		}
	}
	return errors.Join(errs...)
}

// checkSealKeys checks the device without using it: the key file exists
// with mode 0600, the helper is safe, the descriptors exist. It never
// reads a key into the log.
func (c *Config) checkSealKeys() error {
	if c.Seal == nil || c.Seal.Device == nil {
		return nil
	}
	if err := c.Seal.Device.Devconf().Check(c.SealRequired()); err != nil {
		return fmt.Errorf("seal.device: %v", err)
	}
	return nil
}

// CheckSealRequired is the start check of strict mode: every served
// channel and every target the relay posts to (views, notices) must be
// sealed. targets maps a config field to its channel id.
func (c *Config) CheckSealRequired(served map[int64]string, sealed []ResolvedSealed, targets map[string]int64) error {
	if !c.SealRequired() {
		return nil
	}
	is := map[int64]bool{}
	for _, s := range sealed {
		is[s.StreamID] = true
	}
	for id, name := range served {
		if !is[id] {
			return fmt.Errorf("seal.required: channel %q (%d) is served but not in sealed_channels", name, id)
		}
	}
	for field, id := range targets {
		if !is[id] {
			return fmt.Errorf("seal.required: %s posts to channel %d, which is not sealed", field, id)
		}
	}
	return nil
}
