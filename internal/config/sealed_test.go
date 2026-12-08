package config

import (
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func TestValidateSealed(t *testing.T) {
	good := Declassify{Channel: "notes", Topic: "out", OwnerIDs: []int64{1}}
	bad := []SealedChannel{
		{Channel: "", KeyFile: "k"},
		{Channel: "w", KeyFile: " "},
		{Channel: "w", KeyFile: "k", Declassify: &Declassify{Channel: "n", Topic: "t"}},
		{Channel: "w", KeyFile: "k", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}, Emoji: ":x:"}},
	}
	for i, s := range bad {
		c := &Config{SealedChannels: []SealedChannel{s}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "sealed_channels[0]") {
			t.Errorf("case %d: %v", i, err)
		}
	}
	c := &Config{SealedChannels: []SealedChannel{{Channel: "w", KeyFile: "k"}, {Channel: "x", KeyFile: "k", Declassify: &good}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if good.GetEmoji() != DefaultDeclassifyEmoji || (&Declassify{Emoji: "e"}).GetEmoji() != "e" {
		t.Fatal("emoji")
	}
}

func TestResolveSealed(t *testing.T) {
	avail := []zulipproto.Stream{{StreamID: 7, Name: "work"}, {StreamID: 8, Name: "notes"}}
	c := &Config{StateDir: "/state", SealedChannels: []SealedChannel{
		{Channel: "work", KeyFile: "/k", Declassify: &Declassify{Channel: "8", Topic: "out", OwnerIDs: []int64{1}}},
	}}
	got, err := c.ResolveSealed(avail)
	if err != nil || len(got) != 1 {
		t.Fatal(err)
	}
	r := got[0]
	if r.StreamID != 7 || r.TopicCache != "/state/sealed/7.topics" || r.DonePath != "/state/sealed/7.declassified" ||
		r.Declassify.StreamID != 8 || r.Declassify.Emoji != DefaultDeclassifyEmoji || r.Declassify.Topic != "out" {
		t.Fatalf("%+v %+v", r, r.Declassify)
	}
	c.SealedChannels[0].TopicCache = "/tc"
	if got, _ := c.ResolveSealed(avail); got[0].TopicCache != "/tc" {
		t.Fatal("topic_cache")
	}
	for i, s := range [][]SealedChannel{
		{{Channel: "gone", KeyFile: "k"}},
		{{Channel: "work", KeyFile: "k"}, {Channel: "7", KeyFile: "k"}},
		{{Channel: "work", KeyFile: "k", Declassify: &Declassify{Channel: "gone"}}},
		{{Channel: "work", KeyFile: "k", Declassify: &Declassify{Channel: "notes"}}, {Channel: "notes", KeyFile: "k"}},
	} {
		c := &Config{SealedChannels: s}
		if _, err := c.ResolveSealed(avail); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
}

func TestValidateSealRequired(t *testing.T) {
	sc := []SealedChannel{{Channel: "7", KeyFile: "k"}}
	dc := []SealedChannel{{Channel: "7", KeyFile: "k", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}}}}
	req := &SealPolicy{Required: true}
	for i, c := range []*Config{
		{Seal: req},
		{Seal: req, SealedChannels: sc, DMs: true},
		{Seal: req, SealedChannels: sc, Channels: []string{ChannelSentinel}},
		{Seal: req, SealedChannels: dc, Channels: []string{"7"}},
	} {
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "seal") {
			t.Errorf("case %d: %v", i, err)
		}
	}
	for i, c := range []*Config{
		{Seal: req, SealedChannels: sc, Channels: []string{"7"}},
		{Seal: &SealPolicy{Required: true, AllowDeclassify: true}, SealedChannels: dc, Channels: []string{"7"}},
		{Seal: &SealPolicy{}, DMs: true, Channels: []string{ChannelSentinel}},
		{DMs: true},
	} {
		if err := c.Validate(); err != nil {
			t.Errorf("ok case %d: %v", i, err)
		}
	}
}

func TestCheckSealRequired(t *testing.T) {
	sealed := []ResolvedSealed{{StreamID: 7}}
	off := &Config{}
	if err := off.CheckSealRequired(map[int64]string{8: "x"}, nil, map[string]int64{"v": 9}); err != nil {
		t.Fatal(err)
	}
	c := &Config{Seal: &SealPolicy{Required: true}}
	if err := c.CheckSealRequired(map[int64]string{7: "work"}, sealed, map[string]int64{"views[0]": 7}); err != nil {
		t.Fatal(err)
	}
	if err := c.CheckSealRequired(map[int64]string{7: "work", 8: "home"}, sealed, nil); err == nil || !strings.Contains(err.Error(), "home") {
		t.Fatal(err)
	}
	if err := c.CheckSealRequired(map[int64]string{7: "work"}, sealed, map[string]int64{"notify[0]": 8}); err == nil || !strings.Contains(err.Error(), "notify[0]") {
		t.Fatal(err)
	}
}
