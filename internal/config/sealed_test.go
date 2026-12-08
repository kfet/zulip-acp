package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
)

func TestValidateSealed(t *testing.T) {
	good := Declassify{Channel: "notes", Topic: "out", OwnerIDs: []int64{1}}
	bad := []SealedChannel{
		{Channel: "", KeyCredential: "k"},
		{Channel: "w"},
		{Channel: "w", KeyCredential: "k", Declassify: &Declassify{Channel: "n", Topic: "t"}},
		{Channel: "w", KeyCredential: "k", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}, Emoji: ":x:"}},
	}
	for i, s := range bad {
		c := &Config{SealedChannels: []SealedChannel{s}}
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "sealed_channels[0]") {
			t.Errorf("case %d: %v", i, err)
		}
	}
	c := &Config{SealedChannels: []SealedChannel{{Channel: "w", KeyCredential: "k"}, {Channel: "x", KeyCredential: "k", Declassify: &good}}}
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
		{Channel: "work", KeyCredential: "k", Declassify: &Declassify{Channel: "8", Topic: "out", OwnerIDs: []int64{1}}},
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
		{{Channel: "gone", KeyCredential: "k"}},
		{{Channel: "work", KeyCredential: "k"}, {Channel: "7", KeyCredential: "k"}},
		{{Channel: "work", KeyCredential: "k", Declassify: &Declassify{Channel: "gone"}}},
		{{Channel: "work", KeyCredential: "k", Declassify: &Declassify{Channel: "notes"}}, {Channel: "notes", KeyCredential: "k"}},
	} {
		c := &Config{SealedChannels: s}
		if _, err := c.ResolveSealed(avail); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
}

func TestValidateSealRequired(t *testing.T) {
	sc := []SealedChannel{{Channel: "7", KeyCredential: "k"}}
	dc := []SealedChannel{{Channel: "7", KeyCredential: "k", Declassify: &Declassify{Channel: "n", Topic: "t", OwnerIDs: []int64{1}}}}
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

func TestValidateSealRequiredReportsEverything(t *testing.T) {
	arch := "notes"
	c := &Config{
		Seal:     &SealPolicy{Required: true},
		DMs:      true,
		Files:    &Files{PublicURL: "https://relay.example"},
		Channels: []string{"work", "home", ChannelSentinel},
		SealedChannels: []SealedChannel{{Channel: "work", KeyCredential: "k",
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
		SealedChannels: []SealedChannel{{Channel: "work", KeyCredential: "k", Declassify: &Declassify{Channel: "work", Topic: "t", OwnerIDs: []int64{1}}}}}
	if err := c.validateSealRequired(); err == nil || !strings.Contains(err.Error(), "is sealed") {
		t.Fatal(err)
	}
	c = &Config{Seal: &SealPolicy{Required: true}, Channels: []string{"work"}, Views: []View{{At: "work/x"}},
		SealedChannels: []SealedChannel{{Channel: "work", KeyCredential: "k"}}}
	if err := c.validateSealRequired(); err != nil {
		t.Fatal(err)
	}
	if err := (&Config{Seal: &SealPolicy{Required: true}}).validateSealRequired(); err == nil || !strings.Contains(err.Error(), "sealed_channels is empty") {
		t.Fatal(err)
	}
}

func TestCheckSealKeys(t *testing.T) {
	dir := t.TempDir()
	goodKey := "1 AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE\n"
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), mode)
		return p
	}
	good := write("good", goodKey, 0o600)
	open := write("open", goodKey, 0o644)
	junk := write("junk", "SECRETJUNK", 0o600)
	noEnv := func(string) string { return "" }

	c := &Config{SealedChannels: []SealedChannel{
		{KeyFile: good, InsecureKeyFile: true},                       // [0] ok
		{KeyFile: filepath.Join(dir, "none"), InsecureKeyFile: true}, // [1] missing
		{KeyFile: open, InsecureKeyFile: true},                       // [2] too open
		{KeyFile: junk, InsecureKeyFile: true},                       // [3] does not parse
		{KeyFile: good},                                              // [4] plaintext, not permitted
		{KeyCredential: "stream"},                                    // [5] ok: not under a unit
	}}
	err := c.checkSealKeys(noEnv)
	if err == nil {
		t.Fatal("want errors")
	}
	for _, want := range []string{"[1]", "[2]", "too open", "[3]", "[4]", "insecure_key_file"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q: %v", want, err)
		}
	}
	for _, not := range []string{"[0]", "[5]", "SECRETJUNK", "AQEB"} {
		if strings.Contains(err.Error(), not) {
			t.Errorf("report holds %q: %v", not, err)
		}
	}
	// Strict mode refuses a plaintext key even when it is permitted.
	c = &Config{Seal: &SealPolicy{Required: true}, SealedChannels: []SealedChannel{{KeyFile: good, InsecureKeyFile: true}}}
	if err := c.checkSealKeys(noEnv); err == nil || !strings.Contains(err.Error(), "seal.required") {
		t.Fatal(err)
	}
	c = &Config{SealedChannels: []SealedChannel{{KeyFile: good, InsecureKeyFile: true}, {KeyCredential: "x"}}}
	if err := c.checkSealKeys(noEnv); err != nil {
		t.Fatal(err)
	}
}

func TestKeySourceValidation(t *testing.T) {
	for i, s := range []SealedChannel{
		{Channel: "w", KeyFile: "k"},
		{Channel: "w", KeyCredential: "a", KeyFile: "k", InsecureKeyFile: true},
		{Channel: "w", KeyAge: &KeyAge{File: "f"}},
	} {
		c := &Config{SealedChannels: []SealedChannel{s}}
		if err := c.Validate(); err == nil {
			t.Errorf("case %d: want error", i)
		}
	}
	s := SealedChannel{KeyAge: &KeyAge{File: "f", Identity: "i", PluginDir: "/d"}}
	if src := s.KeySource(); src.Age == nil || src.Age.PluginDir != "/d" || src.File != "" {
		t.Fatalf("%+v", src)
	}
	c := &Config{SealedChannels: []SealedChannel{{Channel: "w", KeyFile: "k", InsecureKeyFile: true}}}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestParseKeyFileMissing(t *testing.T) {
	if err := parseKeyFile(filepath.Join(t.TempDir(), "none")); err == nil {
		t.Fatal("want error")
	}
}
