package journal

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func tmpJournal(t *testing.T) (*Journal, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state", "journal.json")
	j, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return j, path
}

func TestEnsureIsStableAndPersisted(t *testing.T) {
	j, path := tmpJournal(t)
	c1, err := j.Ensure(Channel(4, "session: fix the parser"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if c1.ID == "" || c1.StreamID != 4 || c1.Topic != "session: fix the parser" {
		t.Fatalf("conv = %+v", c1)
	}
	c2, err := j.Ensure(Channel(4, "session: fix the parser"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if c2.ID != c1.ID {
		t.Fatalf("conv-id not stable: %q vs %q", c1.ID, c2.ID)
	}
	// The same topic string in a DIFFERENT channel is a different
	// conversation — the key is (stream_id, topic), not topic alone.
	c3, err := j.Ensure(Channel(5, "session: fix the parser"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if c3.ID == c1.ID {
		t.Fatal("same topic in two channels collapsed into one conversation")
	}

	// Reload from disk.
	j2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := j2.Lookup(Channel(4, "session: fix the parser"))
	if !ok || got.ID != c1.ID {
		t.Fatalf("after reload: %+v ok=%v", got, ok)
	}
	if _, ok := j2.Lookup(Channel(4, "unknown topic")); ok {
		t.Fatal("unknown topic must not resolve")
	}
	if n := len(j2.Convs()); n != 2 {
		t.Fatalf("Convs = %d", n)
	}
}

// TestConvIDIsSafePathComponent: the conv-id is used verbatim as an
// acp-kit state directory name, so it must never contain anything
// path-ish, whatever the topic looked like.
func TestConvIDIsSafePathComponent(t *testing.T) {
	j, _ := tmpJournal(t)
	for _, topic := range []string{"../../etc/passwd", "a/b/c", ".hidden", "", "emoji 🙂 topic", strings.Repeat("x", 500)} {
		c, err := j.Ensure(Channel(4, topic))
		if err != nil {
			t.Fatalf("Ensure(%q): %v", topic, err)
		}
		if strings.ContainsAny(c.ID, `/\.`) || c.ID == "" || len(c.ID) != 13 {
			t.Fatalf("unsafe conv-id %q from topic %q", c.ID, topic)
		}
	}
}

// TestRenameKeepsConvID is the whole reason the package exists.
func TestRenameKeepsConvID(t *testing.T) {
	j, path := tmpJournal(t)
	orig, err := j.Ensure(Channel(4, "untitled"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := j.SetTail(orig.ID, 99); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	got, ok, err := j.Rename(4, "untitled", "session: real name")
	if err != nil || !ok {
		t.Fatalf("Rename = %+v ok=%v err=%v", got, ok, err)
	}
	if got.ID != orig.ID {
		t.Fatalf("conv-id changed on rename: %q → %q", orig.ID, got.ID)
	}
	if got.TailID != 99 {
		t.Fatalf("tail lost on rename: %d", got.TailID)
	}
	if _, ok := j.Lookup(Channel(4, "untitled")); ok {
		t.Fatal("old topic still resolves after rename")
	}
	after, ok := j.Lookup(Channel(4, "session: real name"))
	if !ok || after.ID != orig.ID {
		t.Fatalf("new topic = %+v ok=%v", after, ok)
	}
	// Durable across a reload.
	j2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if c, ok := j2.Lookup(Channel(4, "session: real name")); !ok || c.ID != orig.ID {
		t.Fatalf("rename not persisted: %+v ok=%v", c, ok)
	}
}

// TestResolvedPrefixIsOneConversation: "foo" and "✔ foo" are the same
// key, so resolving a topic never costs it its session; a move between
// them only changes the topic string posted to.
func TestResolvedPrefixIsOneConversation(t *testing.T) {
	if BaseTopic("✔ ✔ foo") != "foo" || BaseTopic("foo") != "foo" || !IsResolved("✔ foo") || IsResolved("foo") {
		t.Fatal("BaseTopic / IsResolved")
	}
	j, path := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "foo"))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := j.Lookup(Channel(4, "✔ foo")); !ok || got.ID != c.ID {
		t.Fatalf("resolved lookup = %+v ok=%v", got, ok)
	}
	if Channel(4, "✔ foo").Token() != Channel(4, "foo").Token() {
		t.Fatal("token must ignore the prefix")
	}
	got, ok, err := j.Rename(4, "foo", "✔ foo")
	if err != nil || !ok || got.ID != c.ID || got.Topic != "✔ foo" {
		t.Fatalf("resolve = %+v ok=%v err=%v", got, ok, err)
	}
	if k := j.Current(Channel(4, "foo")); k.Topic != "✔ foo" {
		t.Fatalf("Current = %+v", k)
	}
	if k := j.Current(Channel(4, "other")); k.Topic != "other" {
		t.Fatalf("Current of unknown = %+v", k)
	}
	// The echoed event finds nothing left to do.
	if _, ok, err := j.Rename(4, "foo", "✔ foo"); ok || err != nil {
		t.Fatalf("echo: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := j.Rename(4, "nope", "✔ nope"); ok {
		t.Fatal("unknown topic moved")
	}
	j2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := j2.Lookup(Channel(4, "foo")); !ok || got.Topic != "✔ foo" {
		t.Fatalf("not persisted: %+v", got)
	}
	// A failed write rolls the topic string back.
	j.path = filepath.Join(path, "sub", "journal.json")
	if _, _, err := j.Rename(4, "✔ foo", "foo"); err == nil {
		t.Fatal("want save error")
	}
	if got, _ := j.Lookup(Channel(4, "foo")); got.Topic != "✔ foo" {
		t.Fatalf("not rolled back: %+v", got)
	}
}

// TestOpenRetiresAPrefixClash: an old journal can hold "foo" and
// "✔ foo" as two live conversations. The one answered in last keeps the
// key, whichever order the file lists them in.
func TestOpenRetiresAPrefixClash(t *testing.T) {
	for _, order := range [][2]string{{"a", "b"}, {"b", "a"}} {
		dir := t.TempDir()
		path := filepath.Join(dir, "journal.json")
		convs := map[string]string{
			"a": `{"id":"a","stream_id":4,"topic":"foo","last_own_id":5}`,
			"b": `{"id":"b","stream_id":4,"topic":"✔ foo","last_own_id":9}`,
		}
		body := `{"version":1,"convs":[` + convs[order[0]] + `,` + convs[order[1]] + `]}`
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		j, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if c, ok := j.Lookup(Channel(4, "foo")); !ok || c.ID != "b" {
			t.Fatalf("order %v: key held by %+v", order, c)
		}
		if c, ok := j.LookupID("a"); !ok || !c.Retired {
			t.Fatalf("order %v: loser %+v", order, c)
		}
	}
}

func TestRenameEdgeCases(t *testing.T) {
	j, _ := tmpJournal(t)
	// Unknown source topic: nothing to migrate.
	if _, ok, err := j.Rename(4, "nope", "other"); ok || err != nil {
		t.Fatalf("unknown rename: ok=%v err=%v", ok, err)
	}
	a, err := j.Ensure(Channel(4, "alpha"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// A no-op rename changes nothing.
	if _, ok, err := j.Rename(4, "alpha", "alpha"); ok || err != nil {
		t.Fatalf("no-op rename: ok=%v err=%v", ok, err)
	}
	if c, ok := j.Lookup(Channel(4, "alpha")); !ok || c.ID != a.ID {
		t.Fatal("no-op rename disturbed the conversation")
	}
	// Renaming onto an occupied topic: the destination wins, and the
	// merged-away conv-id is retired rather than leaving two
	// conversations answering to one topic.
	b, err := j.Ensure(Channel(4, "beta"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got, ok, err := j.Rename(4, "alpha", "beta")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if ok {
		t.Fatal("a clashing rename must not report a migration")
	}
	if got.ID != b.ID {
		t.Fatalf("destination did not win: %q vs %q", got.ID, b.ID)
	}
	if _, ok := j.Lookup(Channel(4, "alpha")); ok {
		t.Fatal("source topic still resolves")
	}
	if c, ok := j.LookupID(a.ID); !ok || !c.Retired {
		t.Fatalf("merged-away conversation not retired: %+v %v", c, ok)
	}
}

func TestTailTracking(t *testing.T) {
	j, path := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if len(j.OpenTails()) != 0 {
		t.Fatal("no tails expected yet")
	}
	if err := j.SetTail(c.ID, 100); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	// Setting the same value again is a no-op (no rewrite).
	if err := j.SetTail(c.ID, 100); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	tails := j.OpenTails()
	if len(tails) != 1 || tails[0].TailID != 100 {
		t.Fatalf("OpenTails = %+v", tails)
	}
	// Survives a restart — that is how an interrupted turn is found.
	j2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if tails := j2.OpenTails(); len(tails) != 1 || tails[0].TailID != 100 {
		t.Fatalf("tails after reload = %+v", tails)
	}
	if err := j.SetTail(c.ID, 0); err != nil {
		t.Fatalf("SetTail clear: %v", err)
	}
	if len(j.OpenTails()) != 0 {
		t.Fatal("tail not cleared")
	}
	if err := j.SetTail("nosuchconv", 1); err == nil {
		t.Fatal("want error for unknown conversation")
	}
}

func TestOpenTailsOrderedAndMultiple(t *testing.T) {
	j, _ := tmpJournal(t)
	for i, topic := range []string{"a", "b", "c"} {
		c, err := j.Ensure(Channel(4, topic))
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if i < 2 {
			if err := j.SetTail(c.ID, int64(10+i)); err != nil {
				t.Fatalf("SetTail: %v", err)
			}
		}
	}
	tails := j.OpenTails()
	if len(tails) != 2 {
		t.Fatalf("OpenTails = %+v", tails)
	}
	if tails[0].ID > tails[1].ID {
		t.Fatalf("OpenTails not ordered: %+v", tails)
	}
	convs := j.Convs()
	for i := 1; i < len(convs); i++ {
		if convs[i-1].ID > convs[i].ID {
			t.Fatalf("Convs not ordered: %+v", convs)
		}
	}
}

func TestOpenErrors(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := Open(bad); err == nil {
		t.Fatal("want parse error")
	}
	// A directory where the file should be: unreadable, and not
	// silently treated as absent.
	asDir := filepath.Join(dir, "adir")
	if err := os.Mkdir(asDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, err := Open(asDir); err == nil {
		t.Fatal("want read error")
	}
}

func TestSaveErrors(t *testing.T) {
	dir := t.TempDir()
	// A regular file where the journal's parent directory should be
	// makes MkdirAll fail.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	j, err := Open(filepath.Join(dir, "ok.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	j.path = filepath.Join(blocker, "sub", "journal.json")
	if _, err := j.Ensure(Channel(4, "t")); err == nil {
		t.Fatal("want mkdir error")
	}

	// A read-only directory makes the temp write fail.
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	j2, err := Open(filepath.Join(ro, "journal.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := j2.Ensure(Channel(4, "t")); err == nil {
		t.Fatal("want write error")
	}

	// A directory occupying the destination path makes the rename fail
	// after a successful temp write.
	dest := filepath.Join(dir, "dest.json")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dest, "keep"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	j3, err := Open(filepath.Join(dir, "dest.json.src"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	j3.path = dest
	if _, err := j3.Ensure(Channel(4, "t")); err == nil {
		t.Fatal("want rename error")
	}
}

// TestSetTailAndRenameSaveErrors drives the persistence-failure return
// of the two other mutating methods.
func TestSetTailAndRenameSaveErrors(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := j.Ensure(Channel(4, "alpha"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, err := j.Ensure(Channel(4, "beta")); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// Point the journal at an undwritable path for the mutations below.
	blocked := filepath.Join(dir, "file")
	if err := os.WriteFile(blocked, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	j.path = filepath.Join(blocked, "sub", "journal.json")
	if err := j.SetTail(c.ID, 5); err == nil {
		t.Fatal("SetTail: want save error")
	}
	if _, _, err := j.Rename(4, "alpha", "gamma"); err == nil {
		t.Fatal("Rename: want save error")
	}
	// The failed rename rolled back, so "alpha" is still the live key —
	// which is what makes it usable to drive the clash branch too.
	if _, _, err := j.Rename(4, "alpha", "beta"); err == nil {
		t.Fatal("clashing Rename: want save error")
	}
}

// TestNewIDRetriesOnCollision drives the collision branch of newID by
// feeding it a random source that repeats itself once.
func TestNewIDRetriesOnCollision(t *testing.T) {
	orig := randomRead
	t.Cleanup(func() { randomRead = orig })
	var n int
	randomRead = func(b []byte) (int, error) {
		n++
		for i := range b {
			b[i] = byte(n / 3) // three identical draws, then a new one
		}
		return len(b), nil
	}
	j, _ := tmpJournal(t)
	a, err := j.Ensure(Channel(4, "one"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	b, err := j.Ensure(Channel(4, "two"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if a.ID == b.ID {
		t.Fatal("collision was not retried")
	}
	if n < 3 {
		t.Fatalf("random source called %d times, expected a retry", n)
	}
}

func TestMustRandomPanics(t *testing.T) {
	orig := randomRead
	t.Cleanup(func() { randomRead = orig })
	randomRead = func([]byte) (int, error) { return 0, errors.New("no entropy") }
	defer func() {
		if recover() == nil {
			t.Fatal("want panic")
		}
	}()
	mustRandom(make([]byte, 4))
}

// TestConcurrentEnsure exercises the lock discipline under the race
// detector.
func TestConcurrentEnsure(t *testing.T) {
	j, _ := tmpJournal(t)
	var wg sync.WaitGroup
	ids := make([]string, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, err := j.Ensure(Channel(4, "shared topic"))
			if err != nil {
				t.Errorf("Ensure: %v", err)
				return
			}
			ids[i] = c.ID
		}(i)
	}
	wg.Wait()
	for i := 1; i < len(ids); i++ {
		if ids[i] != ids[0] {
			t.Fatalf("conv-id raced: %q vs %q", ids[0], ids[i])
		}
	}
}

// TestLookupID resolves the reverse direction the MCP loopback needs:
// the session key it is handed is a conv-id, but the command broker is
// addressed by key token.
func TestLookupID(t *testing.T) {
	j, _ := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "loopback"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	got, ok := j.LookupID(c.ID)
	if !ok || got.Key.Token() != Channel(4, "loopback").Token() {
		t.Fatalf("LookupID(%q) = %+v, %v", c.ID, got, ok)
	}
	if _, ok := j.LookupID("cnope"); ok {
		t.Fatal("an unknown conv-id must not resolve")
	}
	// A retired conversation stays resolvable BY ID: a tool call from
	// its session must still be answerable about where it came from.
	if _, _, existed, err := j.Retire(Channel(4, "loopback")); err != nil || !existed {
		t.Fatalf("Retire: %v %v", existed, err)
	}
	if _, ok := j.LookupID(c.ID); !ok {
		t.Fatal("a retired conversation stopped resolving by id")
	}
}

// TestCurrentByID: a conv-id follows its topic through a rename, and
// an unknown or retired conversation does not resolve.
func TestCurrentByID(t *testing.T) {
	j, _ := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "old"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, ok, err := j.Rename(4, "old", "new"); !ok || err != nil {
		t.Fatalf("Rename: %v %v", ok, err)
	}
	if k, ok := j.CurrentByID(c.ID); !ok || k.Topic != "new" {
		t.Fatalf("CurrentByID = %+v, %v", k, ok)
	}
	if _, ok := j.CurrentByID("cnope"); ok {
		t.Fatal("an unknown conv-id must not resolve")
	}
	if _, _, _, err := j.Retire(Channel(4, "new")); err != nil {
		t.Fatalf("Retire: %v", err)
	}
	if _, ok := j.CurrentByID(c.ID); ok {
		t.Fatal("a retired conversation must not resolve")
	}
}

// TestOptsTracking is SetTail's counterpart for the `!opts` control
// message: same shape, separate lifecycle. The panel outlives every
// turn in the conversation, so a streaming turn must not be able to
// clobber it.
func TestOptsTracking(t *testing.T) {
	j, path := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if c.OptsID != 0 {
		t.Fatalf("fresh conversation has panel %d", c.OptsID)
	}
	if err := j.SetOpts(c.ID, 77, 78, []string{"!model a/one", "!model b/two"}); err != nil {
		t.Fatalf("SetOpts: %v", err)
	}
	// Setting the same values again is a no-op (no rewrite).
	if err := j.SetOpts(c.ID, 77, 78, []string{"!model a/one", "!model b/two"}); err != nil {
		t.Fatalf("SetOpts: %v", err)
	}
	// A tail write must leave the panel alone, and vice versa.
	if err := j.SetTail(c.ID, 100); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	got, ok := j.Lookup(Channel(4, "topic"))
	if !ok || got.OptsID != 77 || got.PollID != 78 || got.TailID != 100 ||
		!slices.Equal(got.PollReplies, []string{"!model a/one", "!model b/two"}) {
		t.Fatalf("conv = %+v", got)
	}
	// Survives a restart: the panel is found again after a crash
	// instead of a second one being posted.
	j2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	reloaded, ok := j2.Lookup(Channel(4, "topic"))
	if !ok || reloaded.OptsID != 77 || reloaded.PollID != 78 {
		t.Fatalf("conv after reload = %+v", reloaded)
	}
	// The on-disk KEY is poll_replies, not the old poll_models. The old
	// key held bare model ids, which read as replies carry no sigil and
	// dispatch to nothing — so it is deliberately not reused, and a
	// poll live across the upgrade goes inert rather than resolving
	// against a table written under the other meaning.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the journal: %v", err)
	}
	if !strings.Contains(string(raw), `"poll_replies"`) || strings.Contains(string(raw), `"poll_models"`) {
		t.Fatalf("journal on disk uses the wrong key: %s", raw)
	}
	if err := j.SetOpts(c.ID, 0, 0, nil); err != nil {
		t.Fatalf("SetOpts clear: %v", err)
	}
	// The option table MUST survive a restart: the poll's order
	// depends on state that does not, so recomputing it after a reload
	// would resolve a vote to a different model than the one written
	// on the option.
	if !slices.Equal(reloaded.PollReplies, []string{"!model a/one", "!model b/two"}) {
		t.Fatalf("poll replies after reload = %v", reloaded.PollReplies)
	}
	if got, _ := j.Lookup(Channel(4, "topic")); got.OptsID != 0 || got.PollID != 0 || got.PollReplies != nil {
		t.Fatalf("panel not cleared: %+v", got)
	}
	if err := j.SetOpts("nosuchconv", 1, 1, nil); err == nil {
		t.Fatal("want error for unknown conversation")
	}
}

// TestOptsPanelMovesToTheFreshConversation: `!new` retires a
// conversation, but the panel is a property of the PLACE — it is still
// in the same topic — so the replacement inherits it.
func TestOptsPanelMovesToTheFreshConversation(t *testing.T) {
	j, _ := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := j.SetOpts(c.ID, 42, 43, []string{"!model a/one"}); err != nil {
		t.Fatalf("SetOpts: %v", err)
	}
	prev, fresh, existed, err := j.Retire(Channel(4, "topic"))
	if err != nil || !existed {
		t.Fatalf("Retire: %v, existed=%v", err, existed)
	}
	if prev.OptsID != 0 || prev.PollID != 0 || prev.PollReplies != nil {
		t.Fatalf("retired conversation kept the control pair %+v", prev)
	}
	if fresh.OptsID != 42 || fresh.PollID != 43 || !slices.Equal(fresh.PollReplies, []string{"!model a/one"}) {
		t.Fatalf("fresh conversation controls = %d/%d/%v, want 42/43/[!model a/one]", fresh.OptsID, fresh.PollID, fresh.PollReplies)
	}
}

// TestSetOptsRollsBackOnAWriteFailure: the journal must never report a
// failure and then behave as though the write happened — a restart
// would silently un-do it.
func TestSetOptsRollsBackOnAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := j.SetOpts(c.ID, 5, 0, nil); err != nil {
		t.Fatalf("SetOpts: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := j.SetOpts(c.ID, 6, 0, nil); err == nil {
		t.Fatal("want write error")
	}
	if got, _ := j.Lookup(Channel(4, "topic")); got.OptsID != 5 {
		t.Fatalf("panel = %d after a failed write, want the previous 5", got.OptsID)
	}
}

// TestLookupMessage: the reaction path is handed a message id and
// nothing else, and must resolve the ids the journal itself recorded
// without an API call. A retired conversation never matches.
func TestLookupMessage(t *testing.T) {
	j, _ := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "t"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if _, ok := j.LookupMessage(0); ok {
		t.Fatal("message id 0 is not a message")
	}
	if _, ok := j.LookupMessage(11); ok {
		t.Fatal("an unrecorded id must not match")
	}
	if err := j.SetTail(c.ID, 11); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	if err := j.SetOpts(c.ID, 12, 14, nil); err != nil {
		t.Fatalf("SetOpts: %v", err)
	}
	// The relay's own last message resolves here too: after a restart
	// it is the one id the archive gesture is defined on, and paying
	// a rate-limited GET /messages/{id} for it would let a reaction
	// flood take the gesture away.
	if err := j.SetLastOwn(c.ID, 13); err != nil {
		t.Fatalf("SetLastOwn: %v", err)
	}
	for _, id := range []int64{11, 12, 13, 14} {
		got, ok := j.LookupMessage(id)
		if !ok || got.ID != c.ID {
			t.Fatalf("LookupMessage(%d) = %+v,%v", id, got, ok)
		}
	}
	prev, fresh, existed, err := j.Retire(Channel(4, "t"))
	if err != nil || !existed {
		t.Fatalf("Retire: existed=%v err=%v", existed, err)
	}
	// Retire clears the retired conversation's tail and hands its
	// `!opts` panel — which belongs to the PLACE — to the fresh one.
	if _, ok := j.LookupMessage(11); ok {
		t.Fatal("a retired conversation must not answer to its tail")
	}
	if _, ok := j.LookupMessage(13); ok {
		t.Fatal("a retired conversation must not answer to its last own message")
	}
	got, ok := j.LookupMessage(12)
	if !ok || got.ID != fresh.ID || got.ID == prev.ID {
		t.Fatalf("LookupMessage(12) = %+v,%v, want the fresh conversation %s", got, ok, fresh.ID)
	}
}

// TestLastOwnTracking is the persisted answer to "which message in
// this conversation is mine" — the record the react-to-archive gesture
// needs across a restart, which TailID cannot be because it is cleared
// when a turn ends.
func TestLastOwnTracking(t *testing.T) {
	j, path := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if c.LastOwnID != 0 {
		t.Fatalf("fresh conversation owns message %d", c.LastOwnID)
	}
	if err := j.SetLastOwn(c.ID, 77); err != nil {
		t.Fatalf("SetLastOwn: %v", err)
	}
	// Monotonic: an out-of-band post and a turn's tail are not ordered
	// with respect to each other, so an older id must not win.
	for _, id := range []int64{77, 12} {
		if err := j.SetLastOwn(c.ID, id); err != nil {
			t.Fatalf("SetLastOwn(%d): %v", id, err)
		}
	}
	if got, _ := j.Lookup(Channel(4, "topic")); got.LastOwnID != 77 {
		t.Fatalf("conv = %+v, want last own 77", got)
	}
	// A tail write leaves it alone: the two are separate lifecycles.
	if err := j.SetTail(c.ID, 100); err != nil {
		t.Fatalf("SetTail: %v", err)
	}
	if err := j.SetTail(c.ID, 0); err != nil {
		t.Fatalf("SetTail clear: %v", err)
	}
	// Survives a restart. This is the whole bug: an in-memory-only
	// answer made the gesture stop working on every existing topic.
	j2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reloaded, ok := j2.Lookup(Channel(4, "topic")); !ok || reloaded.LastOwnID != 77 {
		t.Fatalf("conv after reload = %+v", reloaded)
	}
	// Clearing is explicit, and clearing an empty record is a no-op.
	if err := j.SetLastOwn(c.ID, 0); err != nil {
		t.Fatalf("SetLastOwn clear: %v", err)
	}
	if err := j.SetLastOwn(c.ID, 0); err != nil {
		t.Fatalf("SetLastOwn clear again: %v", err)
	}
	if got, _ := j.Lookup(Channel(4, "topic")); got.LastOwnID != 0 {
		t.Fatalf("record not cleared: %+v", got)
	}
	if err := j.SetLastOwn("nosuchconv", 1); err == nil {
		t.Fatal("want error for unknown conversation")
	}
}

// TestLastOwnDiesWithTheConversation: `!new` (and `!archive`) retire a
// conversation, and a conversation that is over owns no message. The
// replacement must not inherit one either — unlike the `!opts` panel,
// this is a property of the SESSION, not of the place.
func TestLastOwnDiesWithTheConversation(t *testing.T) {
	j, _ := tmpJournal(t)
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := j.SetLastOwn(c.ID, 42); err != nil {
		t.Fatalf("SetLastOwn: %v", err)
	}
	prev, fresh, existed, err := j.Retire(Channel(4, "topic"))
	if err != nil || !existed {
		t.Fatalf("Retire: %v, existed=%v", err, existed)
	}
	if prev.LastOwnID != 0 || fresh.LastOwnID != 0 {
		t.Fatalf("prev = %+v, fresh = %+v", prev, fresh)
	}
}

// TestSetLastOwnRollsBackOnAWriteFailure: as everywhere else in this
// package, a reported failure must not leave the in-memory state
// pretending the write happened.
func TestSetLastOwnRollsBackOnAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	c, err := j.Ensure(Channel(4, "topic"))
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := j.SetLastOwn(c.ID, 5); err != nil {
		t.Fatalf("SetLastOwn: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	if err := j.SetLastOwn(c.ID, 6); err == nil {
		t.Fatal("want write error")
	}
	if got, _ := j.Lookup(Channel(4, "topic")); got.LastOwnID != 5 {
		t.Fatalf("record = %d after a failed write, want the previous 5", got.LastOwnID)
	}
}

func TestConvSessionKey(t *testing.T) {
	if got := (Conv{ID: "c1"}).SessionKey(); got != "c1" {
		t.Fatalf("shared = %q", got)
	}
	if got := (Conv{ID: "c1", User: 8}).SessionKey(); got != "c1-u8" {
		t.Fatalf("per-user = %q", got)
	}
}

// TestRetireGone: the topic left, so the key is freed with no
// replacement, and a failed write puts everything back.
func TestRetireGone(t *testing.T) {
	j, _ := openTemp(t)
	k := Channel(4, "gone")
	c, err := j.Ensure(k)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := j.SetState(c.ID, TopicState{State: StateNeedsYou, SetBy: SetByAgent}); err != nil {
		t.Fatal(err)
	}
	prev, existed, err := j.RetireGone(k)
	if err != nil || !existed || prev.ID != c.ID || !prev.Retired {
		t.Fatalf("prev=%+v existed=%v err=%v", prev, existed, err)
	}
	if _, ok := j.Lookup(k); ok {
		t.Fatal("a replacement was minted")
	}
	if _, existed, err := j.RetireGone(k); existed || err != nil {
		t.Fatalf("second retire: existed=%v err=%v", existed, err)
	}
}
