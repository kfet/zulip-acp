package sealing

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// strictFake counts every call that reaches the server.
type strictFake struct {
	*fake
	reached []string
}

func (f *strictFake) Upload(context.Context, string, string, io.Reader) (string, error) {
	f.reached = append(f.reached, "upload")
	return "/user_uploads/x", nil
}

func (f *strictFake) AddReaction(context.Context, int64, string) error {
	f.reached = append(f.reached, "react")
	return nil
}

func (f *strictFake) RemoveReaction(context.Context, int64, string) error {
	f.reached = append(f.reached, "unreact")
	return nil
}

func strictSetup(t *testing.T, strict bool) (*Client, *strictFake, *logs) {
	t.Helper()
	f := &strictFake{fake: newFake()}
	l := &logs{}
	c, err := New(Config{Inner: f, Self: self, Strict: strict, Channels: []Channel{{StreamID: sealed, Ring: ring(t, 1)}}, Logf: l.logf})
	if err != nil {
		t.Fatal(err)
	}
	return c, f, l
}

// TestStrictRefusesEveryUnsealedTarget proves each refusal: nothing
// reaches the server, each refusal is logged, and the log holds no
// content.
func TestStrictRefusesEveryUnsealedTarget(t *testing.T) {
	c, f, l := strictSetup(t, true)
	const secret = "SECRET-TEXT"
	// Messages outside a sealed channel that the relay could act on.
	f.msgs[500] = zulipproto.Message{ID: 500, StreamID: plain, Type: zulipproto.MessageTypeStream, Content: "x"}
	f.msgs[501] = zulipproto.Message{ID: 501, Type: zulipproto.MessageTypePrivate, Content: "x"}

	cases := map[string]func() error{
		"send to unsealed channel": func() error { _, err := c.SendMessage(ctx, plain, secret, secret); return err },
		"widget to unsealed":       func() error { _, err := c.SendMessageWidget(ctx, plain, "t", secret, "w"); return err },
		"direct message":           func() error { _, err := c.SendDirectMessage(ctx, []int64{1}, secret); return err },
		"direct widget":            func() error { _, err := c.SendDirectMessageWidget(ctx, []int64{1}, secret, "w"); return err },
		"edit unsealed":            func() error { return c.EditMessage(ctx, 500, secret) },
		"edit DM":                  func() error { return c.EditMessage(ctx, 501, secret) },
		"move unsealed":            func() error { return c.MoveMessage(ctx, 500, secret, "change_one") },
		"move between unsealed":    func() error { return c.MoveMessageToChannel(ctx, 500, plain+1, secret, "change_all") },
		"delete unsealed topic":    func() error { return c.DeleteTopic(ctx, plain, secret) },
		"typing in unsealed":       func() error { return c.SetTyping(ctx, "start", plain, secret, nil) },
		"typing in DM":             func() error { return c.SetTyping(ctx, "start", 0, "", []int64{1}) },
		"upload":                   func() error { _, err := c.Upload(ctx, secret, "text/plain", strings.NewReader(secret)); return err },
		"reaction unsealed":        func() error { return c.AddReaction(ctx, 500, "eyes") },
		"unreaction DM":            func() error { return c.RemoveReaction(ctx, 501, "eyes") },
		"reaction unknown":         func() error { return c.AddReaction(ctx, 999, "eyes") },
	}
	for name, call := range cases {
		if err := call(); !errors.Is(err, ErrStrict) {
			t.Errorf("%s: err = %v, want ErrStrict", name, err)
		}
	}
	if len(f.sent) != 0 || len(f.reached) != 0 || f.typed != "" || len(f.moved) != 0 {
		t.Fatalf("a refused call reached the server: sent=%d reached=%v typed=%q deleted=%v calls=%v", len(f.sent), f.reached, f.typed, f.moved, f.calls)
	}
	if len(f.calls) != 0 {
		t.Fatalf("refused call reached the server: %v", f.calls)
	}
	if len(l.lines) < len(cases) {
		t.Fatalf("not every refusal was logged: %d", len(l.lines))
	}
	for _, line := range l.lines {
		if strings.Contains(line, secret) {
			t.Fatal("a log line holds content")
		}
	}
}

func TestStrictAllowsSealedTargets(t *testing.T) {
	c, f, _ := strictSetup(t, true)
	id, err := c.SendMessage(ctx, sealed, "t", "x")
	if err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"edit":    c.EditMessage(ctx, id, "y"),
		"move":    c.MoveMessage(ctx, id, "u", "change_one"),
		"typing":  c.SetTyping(ctx, "start", sealed, "u", nil),
		"delete":  c.DeleteTopic(ctx, sealed, "u"),
		"react":   c.AddReaction(ctx, id, "eyes"),
		"unreact": c.RemoveReaction(ctx, id, "eyes"),
	} {
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.reached) != 2 {
		t.Fatal(f.reached)
	}
}

func TestNotStrictPassesThrough(t *testing.T) {
	c, f, _ := strictSetup(t, false)
	if _, err := c.Upload(ctx, "a", "text/plain", strings.NewReader("x")); err != nil {
		t.Fatal(err)
	}
	if err := c.AddReaction(ctx, 999, "eyes"); err != nil {
		t.Fatal(err)
	}
	if err := c.RemoveReaction(ctx, 999, "eyes"); err != nil {
		t.Fatal(err)
	}
	if len(f.reached) != 3 {
		t.Fatal(f.reached)
	}
}
