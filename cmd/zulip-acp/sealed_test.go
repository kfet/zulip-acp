package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/config"
	"github.com/kfet/zulip-acp/internal/handler"
	"github.com/kfet/zulip-acp/internal/sealing"
	"github.com/kfet/zulip-acp/internal/zulipproto"
	"github.com/kfet/zulip-seal/keyfile"
	"github.com/kfet/zulip-seal/keysource"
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

	c, release, err := openSealed(nil, inner, 1, false, logf)
	if err != nil || c != nil {
		t.Fatal(err)
	}
	release()

	dir := t.TempDir()
	key := writeKey(t, dir, 0o600)
	r := config.ResolvedSealed{StreamID: 7, Key: keysource.Source{File: key}, TopicCache: filepath.Join(dir, "s", "7.topics"), DonePath: filepath.Join(dir, "s", "7.done"),
		Declassify: &config.ResolvedDeclassify{StreamID: 8, Topic: "out", Emoji: "outbox_tray", OwnerIDs: []int64{1}}}
	c, release, err = openSealed([]config.ResolvedSealed{r}, inner, 1, false, logf)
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
		if _, _, err := openSealed([]config.ResolvedSealed{x}, inner, 1, false, logf); err == nil {
			t.Fatal("want error")
		}
	}
	bad(func(x *config.ResolvedSealed) { x.Key = keysource.Source{File: filepath.Join(dir, "none")} })
	bad(func(x *config.ResolvedSealed) {
		x.Key = keysource.Source{File: filepath.Join(dir, "garbage")}
		os.WriteFile(x.Key.File, []byte("x"), 0o600)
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
	if _, _, err := openSealed([]config.ResolvedSealed{r, r}, inner, 1, false, logf); err == nil {
		t.Fatal("duplicate")
	}
}

func TestKeyAllocFallsBack(t *testing.T) {
	old := secretAlloc
	t.Cleanup(func() { secretAlloc = old })
	var warned bool
	secretAlloc = func(int) ([]byte, func(), error) { return nil, nil, errors.New("no secretmem") }
	b, free, err := keyAlloc(false, func(string, ...any) { warned = true })(32)
	if err != nil || len(b) != 32 || !warned {
		t.Fatal(err)
	}
	free()
	secretAlloc = func(n int) ([]byte, func(), error) { return make([]byte, n), func() {}, nil }
	if b, _, err := keyAlloc(false, nil)(16); err != nil || len(b) != 16 {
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

func TestOpenSealedStrict(t *testing.T) {
	dir := t.TempDir()
	r := config.ResolvedSealed{StreamID: 7, Key: keysource.Source{File: writeKey(t, dir, 0o600)}, TopicCache: filepath.Join(dir, "t"), DonePath: filepath.Join(dir, "d")}
	c, release, err := openSealed([]config.ResolvedSealed{r}, &zulipproto.Client{}, 1, true, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := c.SendDirectMessage(context.Background(), []int64{2}, "x"); !errors.Is(err, sealing.ErrStrict) {
		t.Fatal(err)
	}
}

func TestSealTargets(t *testing.T) {
	got := sealTargets([]config.ResolvedView{{Key: "view:a", StreamID: 3}}, []config.ResolvedNotify{{Key: "notify:b", StreamID: 4}}, map[int64]handler.Route{2: {To: 5}}, 6)
	if len(got) != 4 || got["view:a"] != 3 || got["notify:b"] != 4 || got["routes (from channel 2)"] != 5 || got["archive_channel"] != 6 {
		t.Fatal(got)
	}
	if got := sealTargets(nil, nil, nil, 0); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestExplicitArchive(t *testing.T) {
	name := "arch"
	if explicitArchive(&config.Config{}, 9) != 0 || explicitArchive(&config.Config{ArchiveChannel: &name}, 9) != 9 {
		t.Fatal("explicitArchive")
	}
}

func TestStrictKeyMemoryAndProtect(t *testing.T) {
	oldA, oldP := secretAlloc, protect
	t.Cleanup(func() { secretAlloc, protect = oldA, oldP })
	secretAlloc = func(int) ([]byte, func(), error) { return nil, nil, errors.New("no lock") }
	if _, _, err := keyAlloc(true, nil)(32); err == nil || !strings.Contains(err.Error(), "seal.required") {
		t.Fatal(err)
	}
	dir := t.TempDir()
	r := config.ResolvedSealed{StreamID: 7, Key: keysource.Source{File: writeKey(t, dir, 0o600)}, TopicCache: filepath.Join(dir, "t"), DonePath: filepath.Join(dir, "d")}
	// Strict: no locked memory stops the start.
	if _, _, err := openSealed([]config.ResolvedSealed{r}, &zulipproto.Client{}, 1, true, func(string, ...any) {}); err == nil {
		t.Fatal("heap fallback in strict mode")
	}
	secretAlloc = func(n int) ([]byte, func(), error) { return make([]byte, n), func() {}, nil }
	protect = func() error { return errors.New("no rlimit") }
	if _, _, err := openSealed([]config.ResolvedSealed{r}, &zulipproto.Client{}, 1, true, func(string, ...any) {}); err == nil {
		t.Fatal("unprotected start in strict mode")
	}
	var warned bool
	c, release, err := openSealed([]config.ResolvedSealed{r}, &zulipproto.Client{}, 1, false, func(string, ...any) { warned = true })
	if err != nil || c == nil || !warned {
		t.Fatal(err)
	}
	release()
}
