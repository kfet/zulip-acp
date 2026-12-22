package journal

import (
	"os"
	"path/filepath"
	"testing"
)

// retireGone mints a conversation at k and retires it as an archive does.
func retireGone(t *testing.T, j *Journal, k Key) Conv {
	t.Helper()
	if _, err := j.Ensure(k); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	prev, _, err := j.RetireGone(k)
	if err != nil {
		t.Fatalf("RetireGone: %v", err)
	}
	return prev
}

func TestArchivedFindsTheRecordedPlace(t *testing.T) {
	j, path := tmpJournal(t)
	// A DM and a live conversation are never candidates.
	if _, err := j.Ensure(DM([]int64{1, 2})); err != nil {
		t.Fatal(err)
	}
	if _, err := j.Ensure(Channel(4, "x")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := j.Retire(DM([]int64{1, 2})); err != nil {
		t.Fatal(err)
	}
	prev := retireGone(t, j, Channel(4, "design"))
	if err := j.SetArchived(prev.ID, &Place{StreamID: 9, Topic: "design"}); err != nil {
		t.Fatalf("SetArchived: %v", err)
	}
	// Another archived topic of another name is not a match.
	other := retireGone(t, j, Channel(4, "other"))
	if err := j.SetArchived(other.ID, &Place{StreamID: 9, Topic: "other"}); err != nil {
		t.Fatal(err)
	}
	// A legacy candidate from another channel loses to the record.
	retireGone(t, j, Channel(5, "design"))
	re, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	c, legacy, ok := re.Archived(9, "✔ Design")
	if !ok || legacy || c.ID != prev.ID || c.StreamID != 4 {
		t.Fatalf("Archived = %+v legacy=%v ok=%v", c, legacy, ok)
	}
	// Restored: no record, and no legacy candidate either.
	if err := re.SetArchived(prev.ID, &Place{}); err != nil {
		t.Fatal(err)
	}
	if c, legacy, ok := re.Archived(9, "design"); !ok || !legacy || c.StreamID != 5 {
		t.Fatalf("after the restore: Archived = %+v legacy=%v ok=%v", c, legacy, ok)
	}
	// Two legacy channels are ambiguous.
	retireGone(t, re, Channel(6, "design"))
	if _, _, ok := re.Archived(9, "design"); ok {
		t.Fatal("two candidate channels must not resolve")
	}
	if err := re.SetArchived("nope", nil); err == nil {
		t.Fatal("SetArchived on an unknown conversation must fail")
	}
}

func TestArchivedFallsBackToOneLegacyChannel(t *testing.T) {
	j, _ := tmpJournal(t)
	a := retireGone(t, j, Channel(4, "plans"))
	b := retireGone(t, j, Channel(4, "plans"))
	// A topic retired inside the archive channel itself says nothing.
	retireGone(t, j, Channel(9, "plans"))
	c, legacy, ok := j.Archived(9, "plans")
	if !ok || !legacy || c.StreamID != 4 {
		t.Fatalf("Archived = %+v legacy=%v ok=%v", c, legacy, ok)
	}
	if c.ID != a.ID && c.ID != b.ID {
		t.Fatalf("Archived picked %s", c.ID)
	}
	if _, _, ok := j.Archived(9, "unknown"); ok {
		t.Fatal("an unknown topic must not resolve")
	}
}

func TestArchivedPrefersTheNewest(t *testing.T) {
	j, _ := tmpJournal(t)
	saved := nowMillis
	t.Cleanup(func() { nowMillis = saved })
	nowMillis = func() int64 { return 1 }
	a := retireGone(t, j, Channel(4, "t"))
	nowMillis = func() int64 { return 2 }
	b := retireGone(t, j, Channel(5, "t"))
	nowMillis = func() int64 { return 1 }
	c := retireGone(t, j, Channel(6, "t"))
	for _, x := range []Conv{a, b, c} {
		if err := j.SetArchived(x.ID, &Place{StreamID: 9, Topic: "t"}); err != nil {
			t.Fatal(err)
		}
	}
	got, _, _ := j.Archived(9, "t")
	if got.ID != b.ID {
		t.Fatalf("Archived = %s, want the newest %s", got.ID, b.ID)
	}
}

func TestSetArchivedRollsBackOnAWriteFailure(t *testing.T) {
	dir := t.TempDir()
	j, err := Open(filepath.Join(dir, "journal.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	prev := retireGone(t, j, Channel(4, "t"))
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := j.SetArchived(prev.ID, &Place{StreamID: 9, Topic: "t"}); err == nil {
		t.Fatal("want write error")
	}
	if c, _ := j.LookupID(prev.ID); c.Archived != nil {
		t.Fatal("a failed SetArchived left a record")
	}
}
