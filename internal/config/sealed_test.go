package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/device"
)

func TestValidateSealed(t *testing.T) {
	good := Declassify{Channel: "notes", Topic: "out", OwnerIDs: []int64{1}}
	bad := []SealedChannel{
		{Channel: ""},
		{Channel: "w", Declassify: &Declassify{Channel: "n", Topic: "t"}},
		{Channel: "w", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}, Emoji: ":x:"}},
	}
	for i, s := range bad {
		c := &Config{Seal: &SealPolicy{Device: hwDevice}, SealedChannels: []SealedChannel{s}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "sealed_channels[0]") {
			t.Errorf("case %d: %v", i, err)
		}
	}
	c := &Config{Seal: &SealPolicy{Device: hwDevice}, SealedChannels: []SealedChannel{{Channel: "w"}, {Channel: "x", Declassify: &good}}}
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
		{Channel: "work", Declassify: &Declassify{Channel: "8", Topic: "out", OwnerIDs: []int64{1}}},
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
		{{Channel: "gone"}},
		{{Channel: "work"}, {Channel: "7"}},
		{{Channel: "work", Declassify: &Declassify{Channel: "gone"}}},
		{{Channel: "work", Declassify: &Declassify{Channel: "notes"}}, {Channel: "notes"}},
	} {
		c := &Config{SealedChannels: s}
		if _, err := c.ResolveSealed(avail); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
}

func TestValidateSealRequired(t *testing.T) {
	sc := []SealedChannel{{Channel: "7"}}
	dc := []SealedChannel{{Channel: "7", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}}}}
	req := &SealPolicy{Required: true, Device: hwDevice}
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
		{Seal: &SealPolicy{Required: true, AllowDeclassify: true, Device: hwDevice}, SealedChannels: dc, Channels: []string{"7"}},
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

func TestValidateSealRequiredReportsEverything(t *testing.T) {
	arch := "notes"
	c := &Config{
		Seal:     &SealPolicy{Required: true},
		DMs:      true,
		Files:    &Files{PublicURL: "https://relay.example"},
		Channels: []string{"work", "home", ChannelSentinel},
		SealedChannels: []SealedChannel{{Channel: "work",
			Declassify: &Declassify{Channel: "notes", Topic: "t", OwnerIDs: []int64{1}}}},
		Routes:         []Route{{From: "work", To: "home"}},
		Views:          []View{{At: "home/list"}},
		Notify:         []Notify{{At: "home/n"}},
		ArchiveChannel: &arch,
	}
	err := c.validateSealRequired()
	if err == nil {
		t.Fatal("want errors")
	}
	for _, want := range []string{"dms", "files.public_url", `channels[1] "home"`, "channels[2]", "routes[0].to", "views[0].at", "notify[0].at", "archive_channel", "allow_declassify"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
	// With the flag, a declassify into a sealed channel is still wrong.
	c = &Config{Seal: &SealPolicy{Required: true, AllowDeclassify: true}, Channels: []string{"work"},
		SealedChannels: []SealedChannel{{Channel: "work", Declassify: &Declassify{Channel: "work", Topic: "t", OwnerIDs: []int64{1}}}}}
	if err := c.validateSealRequired(); err == nil || !strings.Contains(err.Error(), "is sealed") {
		t.Fatal(err)
	}
	c = &Config{Seal: &SealPolicy{Required: true}, Channels: []string{"work"}, Views: []View{{At: "work/x"}},
		SealedChannels: []SealedChannel{{Channel: "work"}}}
	if err := c.validateSealRequired(); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{Seal: &SealPolicy{Required: true}}).validateSealRequired(); err == nil || !strings.Contains(err.Error(), "sealed_channels is empty") {
		t.Fatal(err)
	}
}

// hwDevice is a valid hardware device block. Validate does not touch
// the disk.
var hwDevice = &SealDevice{Backend: "tpm", KeyFile: "k", Descriptors: []string{"d"}}

func TestValidateSealDevice(t *testing.T) {
	file := &SealDevice{Backend: "file", KeyFile: "k", Descriptors: []string{"d"}}
	insecure := &SealDevice{Backend: "file", KeyFile: "k", Insecure: true, Descriptors: []string{"d"}}
	sc := []SealedChannel{{Channel: "7"}}
	for i, c := range []*Config{
		{SealedChannels: sc},
		{Seal: &SealPolicy{}, SealedChannels: sc},
		{Seal: &SealPolicy{Device: file}, SealedChannels: sc},
		{Seal: &SealPolicy{Device: &SealDevice{Backend: "tpm"}}, SealedChannels: sc},
		{Seal: &SealPolicy{Required: true, Device: insecure}, SealedChannels: sc, Channels: []string{"7"}},
	} {
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "seal.device") {
			t.Errorf("case %d: %v", i, err)
		}
	}
	if err := (&Config{Seal: &SealPolicy{Device: insecure}, SealedChannels: sc}).Validate(); err != nil {
		t.Fatal(err)
	}
	d := SealDevice{Backend: "se", KeyFile: "k", TPM: "/t", Helper: "/h", Insecure: true, Descriptors: []string{"d"}}.Devconf()
	if d.Backend != "se" || d.KeyFile != "k" || d.TPM != "/t" || d.Helper != "/h" || !d.Insecure || d.Descriptors[0] != "d" {
		t.Fatalf("%+v", d)
	}
}

// fileDevice writes an insecure file device key and one descriptor.
func fileDevice(t *testing.T) *SealDevice {
	t.Helper()
	dir := t.TempDir()
	var b bytes.Buffer
	if err := device.GenerateFile(&b, nil); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(dir, "device.json")
	desc := filepath.Join(dir, "desc.json")
	os.WriteFile(key, b.Bytes(), 0o600)
	os.WriteFile(desc, []byte("{}"), 0o600)
	return &SealDevice{Backend: "file", KeyFile: key, Insecure: true, Descriptors: []string{desc}}
}

func TestCheckSealKeys(t *testing.T) {
	if err := (&Config{}).checkSealKeys(); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{Seal: &SealPolicy{}}).checkSealKeys(); err != nil {
		t.Fatal(err)
	}
	d := fileDevice(t)
	if err := (&Config{Seal: &SealPolicy{Device: d}}).checkSealKeys(); err != nil {
		t.Fatal(err)
	}
	// Strict mode refuses the file backend.
	if err := (&Config{Seal: &SealPolicy{Required: true, Device: d}}).checkSealKeys(); err == nil || !strings.Contains(err.Error(), "seal.device") {
		t.Fatal(err)
	}
	os.Chmod(d.KeyFile, 0o644)
	err := (&Config{Seal: &SealPolicy{Device: d}}).checkSealKeys()
	if err == nil {
		t.Fatal("want error: key file too open")
	}
	b, _ := os.ReadFile(d.KeyFile)
	if strings.Contains(err.Error(), string(b[:20])) {
		t.Fatal("report holds key material")
	}
}
