package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/keyfile"
)

func writeKey(t *testing.T, dir string, mode os.FileMode) string {
	t.Helper()
	var b bytes.Buffer
	if err := keyfile.Generate(&b, 1, nil); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "key")
	if err := os.WriteFile(p, b.Bytes(), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenSealed(t *testing.T) {
	var logs []string
	logf := func(f string, a ...any) { logs = append(logs, f) }
	inner := &zulipproto.Client{}

	c, release, err := openSealed(nil, inner, 1, logf)
	if err != nil || c != nil {
		t.Fatal(err)
	}
	release()

	dir := t.TempDir()
	key := writeKey(t, dir, 0o600)
	r := config.ResolvedSealed{StreamID: 7, KeyFile: key, TopicCache: filepath.Join(dir, "s", "7.topics"), DonePath: filepath.Join(dir, "s", "7.done"),
		Declassify: &config.ResolvedDeclassify{StreamID: 8, Topic: "out", Emoji: "outbox_tray", OwnerIDs: []int64{1}}}
	c, release, err = openSealed([]config.ResolvedSealed{r}, inner, 1, logf)
	if err != nil || !c.Sealed(7) || c.Sealed(8) {
		t.Fatal(err)
	}
	release()
	if !strings.Contains(strings.Join(logs, "\n"), "SEALED") {
		t.Fatal(logs)
	}

	bad := func(mod func(*config.ResolvedSealed)) {
		t.Helper()
		x := r
		mod(&x)
		if _, _, err := openSealed([]config.ResolvedSealed{x}, inner, 1, logf); err == nil {
			t.Fatal("want error")
		}
	}
	bad(func(x *config.ResolvedSealed) { x.KeyFile = filepath.Join(dir, "none") })
	bad(func(x *config.ResolvedSealed) {
		x.KeyFile = filepath.Join(dir, "garbage")
		os.WriteFile(x.KeyFile, []byte("x"), 0o600)
	})
	bad(func(x *config.ResolvedSealed) {
		os.WriteFile(filepath.Join(dir, "file"), nil, 0o600)
		x.TopicCache = filepath.Join(dir, "file", "sub", "t")
	})
	bad(func(x *config.ResolvedSealed) {
		x.TopicCache = filepath.Join(dir, "badcache")
		os.WriteFile(x.TopicCache, []byte("zs1.x"), 0o600)
	})
	// Two entries for one channel: sealing.New refuses.
	if _, _, err := openSealed([]config.ResolvedSealed{r, r}, inner, 1, logf); err == nil {
		t.Fatal("duplicate")
	}
}

func TestKeyAllocFallsBack(t *testing.T) {
	old := secretAlloc
	t.Cleanup(func() { secretAlloc = old })
	var warned bool
	secretAlloc = func(int) ([]byte, func(), error) { return nil, nil, errors.New("no secretmem") }
	b, free, err := keyAlloc(func(string, ...any) { warned = true })(32)
	if err != nil || len(b) != 32 || !warned {
		t.Fatal(err)
	}
	free()
	secretAlloc = func(n int) ([]byte, func(), error) { return make([]byte, n), func() {}, nil }
	if b, _, err := keyAlloc(nil)(16); err != nil || len(b) != 16 {
		t.Fatal(err)
	}
	// The real allocator: secret memory, or an error on a kernel or
	// platform without it.
	if _, _, err := old(0); err == nil {
		t.Fatal("size 0")
	}
	if b, free, err := old(32); err == nil {
		if len(b) != 32 {
			t.Fatal(len(b))
		}
		free()
	}
}
