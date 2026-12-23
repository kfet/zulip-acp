package zulipproto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// recordedReq captures what the client actually put on the wire.
type recordedReq struct {
	method string
	path   string
	query  url.Values
	form   url.Values
	body   []byte
	ctype  string
	user   string
	pass   string
}

// testServer is a scriptable Zulip stand-in.
type testServer struct {
	*httptest.Server
	mu   chan struct{} // 1-buffered mutex
	reqs []recordedReq
	// handler returns (status, jsonBody) for a recorded request.
	handler func(r recordedReq) (int, string)
}

func newServer(t *testing.T, h func(r recordedReq) (int, string)) *testServer {
	t.Helper()
	ts := &testServer{mu: make(chan struct{}, 1), handler: h}
	ts.mu <- struct{}{}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec := recordedReq{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.Query(),
			body:   body,
			ctype:  r.Header.Get("Content-Type"),
		}
		rec.user, rec.pass, _ = r.BasicAuth()
		if strings.HasPrefix(rec.ctype, "application/x-www-form-urlencoded") {
			rec.form, _ = url.ParseQuery(string(body))
		}
		<-ts.mu
		ts.reqs = append(ts.reqs, rec)
		ts.mu <- struct{}{}
		status, out := ts.handler(rec)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (ts *testServer) requests() []recordedReq {
	<-ts.mu
	defer func() { ts.mu <- struct{}{} }()
	out := make([]recordedReq, len(ts.reqs))
	copy(out, ts.reqs)
	return out
}

func okJSON(extra string) string {
	if extra == "" {
		return `{"result":"success","msg":""}`
	}
	return `{"result":"success","msg":"",` + extra + `}`
}

func newClient(t *testing.T, ts *testServer) *Client {
	t.Helper()
	c, err := New(Config{Site: ts.URL, Email: "bot@example.com", APIKey: "key", HTTPClient: ts.Client()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
	}{
		{"empty site", Config{Email: "a", APIKey: "b"}},
		{"empty email", Config{Site: "https://z", APIKey: "b"}},
		{"empty key", Config{Site: "https://z", Email: "a"}},
		{"bad url", Config{Site: "://nope", Email: "a", APIKey: "b"}},
		{"bad scheme", Config{Site: "ftp://z", Email: "a", APIKey: "b"}},
	}
	for _, c := range cases {
		if _, err := New(c.cfg); err == nil {
			t.Fatalf("%s: want error", c.name)
		}
	}
	// Trailing slash and an explicit /api/v1 are both tolerated, and
	// the default HTTP client is long-poll friendly.
	for _, site := range []string{"https://z.example/", "https://z.example", "https://z.example/api/v1"} {
		c, err := New(Config{Site: site, Email: "a", APIKey: "b"})
		if err != nil {
			t.Fatalf("New(%q): %v", site, err)
		}
		if c.base != "https://z.example/api/v1" {
			t.Fatalf("New(%q).base = %q", site, c.base)
		}
		if c.hc.Timeout != DefaultLongPollTimeout {
			t.Fatalf("default client timeout = %s", c.hc.Timeout)
		}
	}
}

func TestMeAndAuth(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"user_id":9,"email":"bot@example.com","full_name":"fir-relay","is_bot":true`)
	})
	u, err := newClient(t, ts).Me(context.Background())
	if err != nil {
		t.Fatalf("Me: %v", err)
	}
	if u.UserID != 9 || !u.IsBot || u.FullName != "fir-relay" {
		t.Fatalf("Me = %+v", u)
	}
	req := ts.requests()[0]
	if req.path != "/api/v1/users/me" || req.user != "bot@example.com" || req.pass != "key" {
		t.Fatalf("request = %+v", req)
	}
}

func TestStreams(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"streams":[{"stream_id":4,"name":"fleet"},{"stream_id":5,"name":"general"}]`)
	})
	got, err := newClient(t, ts).Streams(context.Background())
	if err != nil {
		t.Fatalf("Streams: %v", err)
	}
	if len(got) != 2 || got[0].StreamID != 4 || got[0].Name != "fleet" {
		t.Fatalf("Streams = %+v", got)
	}
}

func TestSendMessage(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON(`"id":42`) })
	id, err := newClient(t, ts).SendMessage(context.Background(), 4, "a topic", "hello")
	if err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if id != 42 {
		t.Fatalf("id = %d", id)
	}
	req := ts.requests()[0]
	if req.method != http.MethodPost || req.path != "/api/v1/messages" {
		t.Fatalf("request = %+v", req)
	}
	for k, want := range map[string]string{"type": "stream", "to": "4", "topic": "a topic", "content": "hello"} {
		if got := req.form.Get(k); got != want {
			t.Fatalf("form[%s] = %q, want %q", k, got, want)
		}
	}
}

// TestOversizedMessageRefused is the guard against Zulip's silent
// truncation: the API would return success and eat the tail.
func TestOversizedMessageRefused(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON(`"id":1`) })
	c := newClient(t, ts)
	big := strings.Repeat("x", MaxMessageLength+1)
	if _, err := c.SendMessage(context.Background(), 4, "t", big); err == nil {
		t.Fatal("want error on oversized send")
	}
	if err := c.EditMessage(context.Background(), 1, big); err == nil {
		t.Fatal("want error on oversized edit")
	}
	// Code points, not bytes: 10000 emoji is 40000 bytes and legal.
	if _, err := c.SendMessage(context.Background(), 4, "t", strings.Repeat("🙂", MaxMessageLength)); err != nil {
		t.Fatalf("emoji at the exact limit must be accepted: %v", err)
	}
	if n := len(ts.requests()); n != 1 {
		t.Fatalf("oversized payloads must not reach the wire; %d requests", n)
	}
}

func TestEditMessage(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON("") })
	if err := newClient(t, ts).EditMessage(context.Background(), 7, "new body"); err != nil {
		t.Fatalf("EditMessage: %v", err)
	}
	req := ts.requests()[0]
	if req.method != http.MethodPatch || req.path != "/api/v1/messages/7" || req.form.Get("content") != "new body" {
		t.Fatalf("request = %+v", req)
	}
}

func TestMoveMessage(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON("") })
	if err := newClient(t, ts).MoveMessage(context.Background(), 7, "a new topic", "change_one"); err != nil {
		t.Fatalf("MoveMessage: %v", err)
	}
	req := ts.requests()[0]
	if req.method != http.MethodPatch || req.path != "/api/v1/messages/7" {
		t.Fatalf("request = %+v", req)
	}
	// Both move notices must be suppressed: Zulip defaults them to
	// true and each one renders as an EMPTY mobile push.
	for k, want := range map[string]string{
		"topic":                           "a new topic",
		"propagate_mode":                  "change_one",
		"send_notification_to_old_thread": "false",
		"send_notification_to_new_thread": "false",
	} {
		if got := req.form.Get(k); got != want {
			t.Fatalf("form[%s] = %q, want %q", k, got, want)
		}
	}
	// A move must never touch the body: Zulip re-renders content on
	// any edit that carries one.
	if _, ok := req.form["content"]; ok {
		t.Fatalf("a topic move must not send content: %+v", req.form)
	}
}

// TestMoveMessageRefused covers the case the handler must survive: a
// realm where the bot may not move messages.
func TestMoveMessageRefused(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 400, `{"result":"error","msg":"You don't have permission to edit this message","code":"BAD_REQUEST"}`
	})
	err := newClient(t, ts).MoveMessage(context.Background(), 7, "topic", "change_one")
	if err == nil {
		t.Fatal("MoveMessage: want error")
	}
	if !RejectedByServer(err) {
		t.Fatalf("err = %v, want a server rejection", err)
	}
}

// TestMoveMessageOversizedTopic: Zulip truncates an over-long topic
// silently, so the client must refuse it before the wire.
func TestMoveMessageOversizedTopic(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON("") })
	c := newClient(t, ts)
	if err := c.MoveMessage(context.Background(), 7, strings.Repeat("x", MaxTopicLength+1), "change_one"); err == nil {
		t.Fatal("want error on an oversized topic")
	}
	// Code points, not bytes.
	if err := c.MoveMessage(context.Background(), 7, strings.Repeat("é", MaxTopicLength), "change_one"); err != nil {
		t.Fatalf("a topic at the exact limit must be accepted: %v", err)
	}
	if n := len(ts.requests()); n != 1 {
		t.Fatalf("an oversized topic must not reach the wire; %d requests", n)
	}
}

func TestGetMessage(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"message":{"id":7,"sender_id":9,"content":"raw **md**","stream_id":4,"subject":"topic"}`)
	})
	m, err := newClient(t, ts).GetMessage(context.Background(), 7)
	if err != nil {
		t.Fatalf("GetMessage: %v", err)
	}
	if m.ID != 7 || m.Content != "raw **md**" || m.Topic != "topic" {
		t.Fatalf("message = %+v", m)
	}
	if ts.requests()[0].query.Get("apply_markdown") != "false" {
		t.Fatal("must fetch raw markdown")
	}
}

func TestMessagesTopicNarrow(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[{"id":1,"content":"a"},{"id":2,"content":"b"}]`)
	})
	got, err := newClient(t, ts).Messages(context.Background(), TopicNarrow(4, "sess"), 10, 0)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(got) != 2 || got[1].Content != "b" {
		t.Fatalf("messages = %+v", got)
	}
	q := ts.requests()[0].query
	if q.Get("anchor") != "newest" || q.Get("num_before") != "10" || q.Get("num_after") != "0" || q.Get("apply_markdown") != "false" {
		t.Fatalf("query = %v", q)
	}
	// include_anchor must not be sent with anchor=newest: excluding a
	// synthetic anchor risks dropping the newest real message.
	if q.Has("include_anchor") {
		t.Fatalf("include_anchor sent with anchor=newest: %v", q)
	}
	var narrow []map[string]any
	if err := json.Unmarshal([]byte(q.Get("narrow")), &narrow); err != nil {
		t.Fatalf("narrow: %v", err)
	}
	if len(narrow) != 2 || narrow[0]["operator"] != "channel" || narrow[1]["operand"] != "sess" {
		t.Fatalf("narrow = %+v", narrow)
	}
}

// TestMessagesSenderNarrow: the archive gesture asks "which message in
// this topic did I post last", which is a topic narrow AND a sender
// narrow, with the numeric user id as the operand.
func TestMessagesSenderNarrow(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[{"id":7,"sender_id":9}]`)
	})
	narrow := append(TopicNarrow(4, "sess"), SenderNarrow(9))
	got, err := newClient(t, ts).Messages(context.Background(), narrow, 1, 0)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(got) != 1 || got[0].ID != 7 || got[0].SenderID != 9 {
		t.Fatalf("messages = %+v", got)
	}
	var sent []map[string]any
	if err := json.Unmarshal([]byte(ts.requests()[0].query.Get("narrow")), &sent); err != nil {
		t.Fatalf("narrow: %v", err)
	}
	if len(sent) != 3 || sent[2]["operator"] != "sender" || sent[2]["operand"] != float64(9) {
		t.Fatalf("narrow = %+v", sent)
	}
}

// TestMessagesDMNarrow: a DM conversation is not in any channel, so it
// needs the `dm` operator with the full participant set — otherwise the
// history tool would simply not work in a direct message.
func TestMessagesDMNarrow(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[{"id":5,"content":"hi"}]`)
	})
	got, err := newClient(t, ts).Messages(context.Background(), DMNarrow([]int64{4, 9}), 7, 0)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}
	if len(got) != 1 || got[0].ID != 5 {
		t.Fatalf("messages = %+v", got)
	}
	q := ts.requests()[0].query
	if q.Get("anchor") != "newest" || q.Get("num_before") != "7" || q.Get("apply_markdown") != "false" {
		t.Fatalf("query = %v", q)
	}
	var narrow []map[string]any
	if err := json.Unmarshal([]byte(q.Get("narrow")), &narrow); err != nil {
		t.Fatalf("narrow: %v", err)
	}
	if len(narrow) != 1 || narrow[0]["operator"] != "dm" {
		t.Fatalf("narrow = %+v", narrow)
	}
	ids, ok := narrow[0]["operand"].([]any)
	if !ok || len(ids) != 2 || ids[0] != float64(4) || ids[1] != float64(9) {
		t.Fatalf("operand = %#v", narrow[0]["operand"])
	}
}

// TestDMNarrowCopiesItsInput: the operand must not alias the caller's
// slice — journal.Key hands out its own UserIDs.
func TestDMNarrowCopiesItsInput(t *testing.T) {
	ids := []int64{4, 9}
	n := DMNarrow(ids)
	ids[0] = 99
	if got := n[0].Operand.([]int64); got[0] != 4 {
		t.Fatalf("operand aliased the caller's slice: %v", got)
	}
}

// TestMessagesPagesBackwards: before_id anchors EXCLUSIVE, so feeding
// back the oldest id of a page yields the page before it with neither
// overlap nor gap.
func TestMessagesPagesBackwards(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[]`)
	})
	if _, err := newClient(t, ts).Messages(context.Background(), TopicNarrow(4, "sess"), 3, 42); err != nil {
		t.Fatalf("Messages: %v", err)
	}
	q := ts.requests()[0].query
	if q.Get("anchor") != "42" || q.Get("include_anchor") != "false" {
		t.Fatalf("query = %v", q)
	}
}

func TestUpload(t *testing.T) {
	var gotBody string
	ts := newServer(t, func(r recordedReq) (int, string) {
		gotBody = string(r.body)
		return 200, okJSON(`"url":"/user_uploads/2/ab/file.log"`)
	})
	u, err := newClient(t, ts).Upload(context.Background(), "file.log", "text/plain; charset=utf-8", strings.NewReader("payload"))
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if u != "/user_uploads/2/ab/file.log" {
		t.Fatalf("url = %q", u)
	}
	if !strings.Contains(gotBody, "payload") || !strings.Contains(gotBody, `filename="file.log"`) {
		t.Fatalf("multipart body = %q", gotBody)
	}
	if !strings.HasPrefix(ts.requests()[0].ctype, "multipart/form-data") {
		t.Fatalf("content type = %q", ts.requests()[0].ctype)
	}
	// The part carries the declared type, not multipart's hardcoded
	// application/octet-stream — Zulip serves back what we declare here.
	if !strings.Contains(gotBody, "Content-Type: text/plain; charset=utf-8") {
		t.Fatalf("part content type missing: %q", gotBody)
	}
}

// TestUploadRejectsUnusableContentType pins the header-injection guard:
// a type with CRLF in it would otherwise be written into the multipart
// part verbatim.
func TestUploadRejectsUnusableContentType(t *testing.T) {
	var gotBody string
	ts := newServer(t, func(r recordedReq) (int, string) {
		gotBody = string(r.body)
		return 200, okJSON(`"url":"/user_uploads/2/ab/f"`)
	})
	if _, err := newClient(t, ts).Upload(context.Background(), "f", "text/plain\r\nX-Evil: 1", strings.NewReader("x")); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if strings.Contains(gotBody, "X-Evil") {
		t.Fatalf("injected header survived: %q", gotBody)
	}
	if !strings.Contains(gotBody, "Content-Type: "+DefaultContentType) {
		t.Fatalf("did not fall back to %s: %q", DefaultContentType, gotBody)
	}
}

// errReader fails on Read so Upload's io.Copy error branch is driven
// explicitly rather than by luck.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, fmt.Errorf("read boom") }

func TestUploadReadError(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON(`"url":"/x"`) })
	if _, err := newClient(t, ts).Upload(context.Background(), "f", "application/octet-stream", errReader{}); err == nil {
		t.Fatal("want read error")
	}
}

func TestUploadRequestError(t *testing.T) {
	c, err := New(Config{Site: "https://z.example", Email: "a", APIKey: "b"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// A cancelled context makes newRequest's caller fail at send time;
	// an invalid method makes it fail at build time.
	c.base = "https://z.example/api/v1\n"
	if _, err := c.Upload(context.Background(), "f", "application/octet-stream", strings.NewReader("x")); err == nil {
		t.Fatal("want request build error")
	}
}

func TestRegisterAndEvents(t *testing.T) {
	ts := newServer(t, func(r recordedReq) (int, string) {
		if r.path == "/api/v1/register" {
			return 200, okJSON(`"queue_id":"q1","last_event_id":-1,"max_message_id":30`)
		}
		return 200, okJSON(`"events":[{"id":0,"type":"heartbeat"},{"id":1,"type":"message","message":{"id":33,"sender_id":5,"content":"hi","stream_id":4,"subject":"t"}}]`)
	})
	c := newClient(t, ts)
	res, err := c.Register(context.Background(), []string{"message", "update_message"}, [][2]string{{"channel", "4"}}, true, 45*time.Minute)
	if err != nil {
		t.Fatalf("Register: %v", err)
	}
	if res.QueueID != "q1" || res.LastEventID != -1 || res.MaxMessageID != 30 {
		t.Fatalf("register = %+v", res)
	}
	form := ts.requests()[0].form
	if form.Get("apply_markdown") != "false" {
		t.Fatal("register must ask for raw markdown")
	}
	var types []string
	if err := json.Unmarshal([]byte(form.Get("event_types")), &types); err != nil || len(types) != 2 {
		t.Fatalf("event_types = %q (%v)", form.Get("event_types"), err)
	}
	var narrow [][]string
	if err := json.Unmarshal([]byte(form.Get("narrow")), &narrow); err != nil || narrow[0][0] != "channel" || narrow[0][1] != "4" {
		t.Fatalf("narrow = %q (%v)", form.Get("narrow"), err)
	}
	// The queue must outlive a reload drain; nothing a client does
	// afterwards can extend it.
	if got := form.Get("all_public_streams"); got != "true" {
		t.Fatalf("all_public_streams = %q, want true", got)
	}
	if got := form.Get("queue_lifespan_secs"); got != "2700" {
		t.Fatalf("queue_lifespan_secs = %q, want 2700", got)
	}

	evs, err := c.GetEvents(context.Background(), "q1", -1)
	if err != nil {
		t.Fatalf("GetEvents: %v", err)
	}
	if len(evs) != 2 || evs[0].Type != EventHeartbeat || evs[1].Message.Content != "hi" {
		t.Fatalf("events = %+v", evs)
	}
	q := ts.requests()[1].query
	if q.Get("queue_id") != "q1" || q.Get("last_event_id") != "-1" {
		t.Fatalf("query = %v", q)
	}
	// The `timeout` parameter is deliberately NOT sent: Zulip 12.2
	// reports it in ignored_parameters_unsupported.
	if q.Has("timeout") {
		t.Fatal("timeout parameter must not be sent")
	}
}

func TestRegisterWithoutNarrowOrTypes(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"queue_id":"q","last_event_id":0`)
	})
	if _, err := newClient(t, ts).Register(context.Background(), nil, nil, false, 0); err != nil {
		t.Fatalf("Register: %v", err)
	}
	form := ts.requests()[0].form
	if form.Has("event_types") || form.Has("narrow") {
		t.Fatalf("form = %v", form)
	}
}

func TestDeleteQueue(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON("") })
	if err := newClient(t, ts).DeleteQueue(context.Background(), "q1"); err != nil {
		t.Fatalf("DeleteQueue: %v", err)
	}
	req := ts.requests()[0]
	if req.method != http.MethodDelete || req.form.Get("queue_id") != "q1" {
		t.Fatalf("request = %+v", req)
	}
}

func TestAPIErrors(t *testing.T) {
	ts := newServer(t, func(r recordedReq) (int, string) {
		switch r.query.Get("queue_id") {
		case "dead":
			return 400, `{"result":"error","msg":"Bad event queue ID: dead","code":"BAD_EVENT_QUEUE_ID"}`
		case "nocode":
			return 500, `{"result":"error","msg":""}`
		case "garbage":
			return 200, `not json at all`
		case "baddecode":
			return 200, `{"result":"success","msg":"","events":"not-an-array"}`
		}
		return 400, `{"result":"error","msg":"nope","code":"BAD_REQUEST"}`
	})
	c := newClient(t, ts)
	ctx := context.Background()

	_, err := c.GetEvents(ctx, "dead", 5)
	if !IsBadEventQueue(err) {
		t.Fatalf("want BAD_EVENT_QUEUE_ID, got %v", err)
	}
	if !strings.Contains(err.Error(), "BAD_EVENT_QUEUE_ID") {
		t.Fatalf("error text = %q", err.Error())
	}

	_, err = c.GetEvents(ctx, "other", 5)
	if err == nil || IsBadEventQueue(err) {
		t.Fatalf("want plain API error, got %v", err)
	}

	// An error with no msg falls back to the HTTP status text and
	// renders without a code.
	_, err = c.GetEvents(ctx, "nocode", 5)
	if err == nil || !strings.Contains(err.Error(), "Internal Server Error") {
		t.Fatalf("error = %v", err)
	}

	if _, err := c.GetEvents(ctx, "garbage", 5); err == nil || !strings.Contains(err.Error(), "bad JSON") {
		t.Fatalf("error = %v", err)
	}
	if _, err := c.GetEvents(ctx, "baddecode", 5); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Fatalf("error = %v", err)
	}
}

func TestIsBadEventQueueOnNonAPIError(t *testing.T) {
	if IsBadEventQueue(nil) {
		t.Fatal("nil is not a bad-queue error")
	}
	if IsBadEventQueue(fmt.Errorf("plain")) {
		t.Fatal("plain error is not a bad-queue error")
	}
	// Wrapped API errors are still recognised.
	wrapped := fmt.Errorf("outer: %w", &APIError{Status: 400, Code: "BAD_EVENT_QUEUE_ID", Msg: "gone"})
	if !IsBadEventQueue(wrapped) {
		t.Fatal("wrapped API error not recognised")
	}
	// A wrapper chain that bottoms out on a non-API error.
	if IsBadEventQueue(fmt.Errorf("outer: %w", fmt.Errorf("inner"))) {
		t.Fatal("non-API chain misclassified")
	}
}

func TestTransportError(t *testing.T) {
	c, err := New(Config{Site: "http://127.0.0.1:1", Email: "a", APIKey: "b",
		HTTPClient: &http.Client{Timeout: 2 * time.Second}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.Me(context.Background()); err == nil {
		t.Fatal("want transport error")
	}
}

func TestBuildRequestError(t *testing.T) {
	c, err := New(Config{Site: "https://z.example", Email: "a", APIKey: "b"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	c.base = "https://z.example/api/v1\x7f"
	if err := c.EditMessage(context.Background(), 1, "x"); err == nil {
		t.Fatal("want build error")
	}
}

// bodyErrServer returns a Content-Length that outruns the body, so the
// read-body error branch is driven deterministically.
func TestReadBodyError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		_, _ = io.WriteString(w, "{")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer srv.Close()
	c, err := New(Config{Site: srv.URL, Email: "a", APIKey: "b", HTTPClient: srv.Client()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.Me(context.Background()); err == nil {
		t.Fatal("want body read error")
	}
}

// TestServerErrorsPropagate drives the error return of every wrapper
// so a failure at the transport can never be mistaken for success.
func TestServerErrorsPropagate(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 500, `{"result":"error","msg":"realm on fire"}`
	})
	c := newClient(t, ts)
	ctx := context.Background()
	if _, err := c.Me(ctx); err == nil {
		t.Fatal("Me: want error")
	}
	if _, err := c.Streams(ctx); err == nil {
		t.Fatal("Streams: want error")
	}
	if _, err := c.SendMessage(ctx, 4, "t", "x"); err == nil {
		t.Fatal("SendMessage: want error")
	}
	if err := c.EditMessage(ctx, 1, "x"); err == nil {
		t.Fatal("EditMessage: want error")
	}
	if _, err := c.GetMessage(ctx, 1); err == nil {
		t.Fatal("GetMessage: want error")
	}
	if _, err := c.Messages(ctx, TopicNarrow(4, "t"), 5, 0); err == nil {
		t.Fatal("Messages: want error")
	}
	if _, err := c.Upload(ctx, "f", "application/octet-stream", strings.NewReader("x")); err == nil {
		t.Fatal("Upload: want error")
	}
	if _, err := c.Register(ctx, nil, nil, false, 0); err == nil {
		t.Fatal("Register: want error")
	}
	if err := c.DeleteQueue(ctx, "q"); err == nil {
		t.Fatal("DeleteQueue: want error")
	}
	if _, err := c.GetEvents(ctx, "q", 0); err == nil {
		t.Fatal("GetEvents: want error")
	}
}

// TestNarrowChannels pins both silent-delivery traps: the operand is a
// channel NAME, and narrow terms are a conjunction, so more than one
// channel cannot be narrowed at all.
func TestNarrowChannels(t *testing.T) {
	got := NarrowChannels([]string{"fleet"}, false)
	if len(got) != 1 || got[0][0] != "channel" || got[0][1] != "fleet" {
		t.Fatalf("one channel = %v", got)
	}
	if got := NarrowChannels([]string{"fleet", "ops"}, false); got != nil {
		t.Fatalf("two channels must not be narrowed (a narrow is a conjunction; the queue would deliver nothing), got %v", got)
	}
	if got := NarrowChannels(nil, false); got != nil {
		t.Fatalf("no channels = %v", got)
	}
}

func TestUsers(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"members":[{"user_id":8,"email":"a@b","is_bot":false},{"user_id":9,"email":"bot@b","is_bot":true}]`)
	})
	got, err := newClient(t, ts).Users(context.Background())
	if err != nil {
		t.Fatalf("Users: %v", err)
	}
	if len(got) != 2 || got[1].UserID != 9 || !got[1].IsBot {
		t.Fatalf("users = %+v", got)
	}
	if ts.requests()[0].path != "/api/v1/users" {
		t.Fatalf("path = %q", ts.requests()[0].path)
	}
}

func TestUsersError(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 500, `{"result":"error","msg":"down"}`
	})
	if _, err := newClient(t, ts).Users(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

func TestReactions(t *testing.T) {
	cases := []struct {
		name    string
		add     bool
		status  int
		body    string
		method  string
		wantErr string
	}{
		{name: "add ok", add: true, status: 200, body: okJSON(""), method: http.MethodPost},
		{name: "remove ok", status: 200, body: okJSON(""), method: http.MethodDelete},
		{
			name: "add is idempotent", add: true, status: 400, method: http.MethodPost,
			body: `{"result":"error","msg":"Reaction already exists.","code":"REACTION_ALREADY_EXISTS"}`,
		},
		{
			name: "remove is idempotent", status: 400, method: http.MethodDelete,
			body: `{"result":"error","msg":"Reaction doesn't exist.","code":"REACTION_DOES_NOT_EXIST"}`,
		},
		{
			name: "add surfaces a real error", add: true, status: 400, method: http.MethodPost,
			body:    `{"result":"error","msg":"Emoji 'nope' does not exist.","code":"BAD_REQUEST"}`,
			wantErr: "does not exist",
		},
		{
			name: "remove surfaces a real error", status: 404, method: http.MethodDelete,
			body:    `{"result":"error","msg":"Invalid message(s)","code":"BAD_REQUEST"}`,
			wantErr: "Invalid message",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := newServer(t, func(recordedReq) (int, string) { return c.status, c.body })
			cl := newClient(t, ts)
			var err error
			if c.add {
				err = cl.AddReaction(context.Background(), 77, "eyes")
			} else {
				err = cl.RemoveReaction(context.Background(), 77, "eyes")
			}
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)):
				t.Fatalf("error = %v, want containing %q", err, c.wantErr)
			}
			reqs := ts.requests()
			if len(reqs) != 1 {
				t.Fatalf("requests = %d, want 1", len(reqs))
			}
			r := reqs[0]
			if r.method != c.method {
				t.Fatalf("method = %s, want %s", r.method, c.method)
			}
			if r.path != "/api/v1/messages/77/reactions" {
				t.Fatalf("path = %s", r.path)
			}
			if got := r.form.Get("emoji_name"); got != "eyes" {
				t.Fatalf("emoji_name = %q", got)
			}
		})
	}
}

func TestSubscriptions(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"subscriptions":[{"stream_id":4,"name":"fleet"},{"stream_id":2,"name":"sandbox"}]`)
	})
	got, err := newClient(t, ts).Subscriptions(context.Background())
	if err != nil {
		t.Fatalf("Subscriptions: %v", err)
	}
	if len(got) != 2 || got[1].StreamID != 2 || got[1].Name != "sandbox" {
		t.Fatalf("subscriptions = %+v", got)
	}
	if p := ts.requests()[0].path; p != "/api/v1/users/me/subscriptions" {
		t.Fatalf("path = %q", p)
	}
}

func TestSubscriptionsError(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 500, `{"result":"error","msg":"down"}`
	})
	if _, err := newClient(t, ts).Subscriptions(context.Background()); err == nil {
		t.Fatal("want error")
	}
}

// TestRenamedTo pins the rename decoder, including the reason Value is
// raw: a non-string value must be ignored, not break decoding.
func TestRenamedTo(t *testing.T) {
	rename := Event{Type: EventStream, Op: "update", Property: "name", Value: json.RawMessage(`"ops"`)}
	if got, ok := rename.RenamedTo(); !ok || got != "ops" {
		t.Fatalf("RenamedTo = %q, %v", got, ok)
	}
	for _, ev := range []Event{
		{Type: EventMessage, Op: "update", Property: "name", Value: json.RawMessage(`"ops"`)},
		{Type: EventStream, Op: "create", Property: "name", Value: json.RawMessage(`"ops"`)},
		{Type: EventStream, Op: "update", Property: "invite_only", Value: json.RawMessage(`true`)},
		{Type: EventStream, Op: "update", Property: "name", Value: json.RawMessage(`true`)},
		{Type: EventStream, Op: "update", Property: "name", Value: json.RawMessage(`""`)},
	} {
		if got, ok := ev.RenamedTo(); ok {
			t.Fatalf("%+v: RenamedTo = %q", ev, got)
		}
	}
}

// TestSubscriptionEventDecodes pins that a real subscription event —
// whose stream objects carry dozens of fields the relay ignores —
// decodes into the subset it needs.
func TestSubscriptionEventDecodes(t *testing.T) {
	body := okJSON(`"events":[{"id":7,"type":"subscription","op":"add","subscriptions":[{"stream_id":9,"name":"ops","color":"#fae589","invite_only":false,"desktop_notifications":null}]}]`)
	ts := newServer(t, func(recordedReq) (int, string) { return 200, body })
	evs, err := newClient(t, ts).GetEvents(context.Background(), "q", 3)
	if err != nil {
		t.Fatalf("GetEvents: %v", err)
	}
	if len(evs) != 1 || evs[0].Op != "add" || len(evs[0].Subscriptions) != 1 {
		t.Fatalf("events = %+v", evs)
	}
	if s := evs[0].Subscriptions[0]; s.StreamID != 9 || s.Name != "ops" {
		t.Fatalf("subscription = %+v", s)
	}
}

// TestReactionEventDecode pins the exact payload Zulip 12.2 sends for
// an emoji reaction, captured live against a self-hosted realm. Note
// what is NOT in it: no stream id, no topic, no message body and no
// user name — only ids.
func TestReactionEventDecode(t *testing.T) {
	const raw = `{"type":"reaction","op":"add","user_id":8,"message_id":692,` +
		`"emoji_name":"wastebasket","emoji_code":"1f5d1","reaction_type":"unicode_emoji","id":1}`
	var ev Event
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if ev.Type != EventReaction || ev.Op != ReactionAdd {
		t.Fatalf("event = %+v", ev)
	}
	if ev.UserID != 8 || ev.MessageID != 692 || ev.ID != 1 {
		t.Fatalf("ids = %+v", ev)
	}
	if ev.EmojiName != "wastebasket" || ev.EmojiCode != "1f5d1" || ev.ReactionType != "unicode_emoji" {
		t.Fatalf("emoji = %+v", ev)
	}
	if ev.StreamID != 0 || ev.Topic != "" || ev.Message != nil {
		t.Fatalf("a reaction event carries no location: %+v", ev)
	}
	// A removal differs only in op, which is the whole v1 gate.
	var rem Event
	if err := json.Unmarshal([]byte(strings.Replace(raw, `"op":"add"`, `"op":"remove"`, 1)), &rem); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rem.Op != ReactionRemove {
		t.Fatalf("op = %q", rem.Op)
	}
	// It must not be mistaken for a stream rename.
	if _, ok := ev.RenamedTo(); ok {
		t.Fatal("a reaction event is not a channel rename")
	}
}

func TestUserByID(t *testing.T) {
	ts := newServer(t, func(r recordedReq) (int, string) {
		if strings.HasSuffix(r.path, "/users/8") {
			return 200, okJSON(`"user":{"user_id":8,"full_name":"Ada Lovelace","is_bot":false}`)
		}
		return 400, `{"result":"error","msg":"No such user","code":"BAD_REQUEST"}`
	})
	c := newClient(t, ts)
	u, err := c.UserByID(context.Background(), 8)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}
	if u.UserID != 8 || u.FullName != "Ada Lovelace" || u.IsBot {
		t.Fatalf("user = %+v", u)
	}
	if _, err := c.UserByID(context.Background(), 99999); err == nil {
		t.Fatal("want an error for an unknown user")
	}
}

// TestTopics: `!branch` reads this to avoid creating a topic that
// collides with one already there. Zulip returns the names as stored;
// the case-insensitive compare is the caller's job.
func TestTopics(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"topics":[{"max_id":9,"name":"Design notes"},{"max_id":4,"name":"old"}]`)
	})
	got, err := newClient(t, ts).Topics(context.Background(), 4)
	if err != nil {
		t.Fatalf("Topics: %v", err)
	}
	if len(got) != 2 || got[0] != "Design notes" || got[1] != "old" {
		t.Fatalf("Topics = %+v", got)
	}
	req := ts.requests()[0]
	if req.method != http.MethodGet || req.path != "/api/v1/users/me/4/topics" {
		t.Fatalf("request = %+v", req)
	}
}

func TestTopicsPropagatesAnError(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 500, `{"result":"error","msg":"boom"}` })
	if _, err := newClient(t, ts).Topics(context.Background(), 4); err == nil {
		t.Fatal("a failed listing must be reported, not read as an empty channel")
	}
}

// TestOldestMessage pins the one-round-trip shape of the archive
// preflight: anchor=oldest with a window that reaches FORWARD, since
// the anchor itself is only returned when something is asked for on
// its far side.
func TestOldestMessage(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[{"id":3,"timestamp":1700000000}]`)
	})
	got, ok, err := newClient(t, ts).OldestMessage(context.Background(), TopicNarrow(4, "sess"))
	if err != nil || !ok {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
	if got.ID != 3 || got.Timestamp != 1700000000 {
		t.Fatalf("message = %+v", got)
	}
	q := ts.requests()[0].query
	if q.Get("anchor") != "oldest" || q.Get("num_before") != "0" || q.Get("num_after") != "1" {
		t.Fatalf("query = %v", q)
	}
}

// TestOldestMessageEmptyAndFailure: an empty narrow is "there is no
// such message", NOT an error — and a refused read is an error rather
// than a silent absence, because the caller's two responses differ.
func TestOldestMessageEmptyAndFailure(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"messages":[]`)
	})
	_, ok, err := newClient(t, ts).OldestMessage(context.Background(), TopicNarrow(4, "sess"))
	if ok || err != nil {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
	bad := newServer(t, func(recordedReq) (int, string) {
		return 400, `{"result":"error","msg":"nope"}`
	})
	if _, ok, err := newClient(t, bad).OldestMessage(context.Background(), TopicNarrow(4, "sess")); ok || err == nil {
		t.Fatalf("ok = %v, err = %v", ok, err)
	}
}

// TestMessagesAfter: the forward pager anchors at the mark EXCLUSIVE
// and reports found_newest, so the catch-up knows when to stop.
func TestMessagesAfter(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"found_newest":true,"messages":[{"id":8},{"id":9}]`)
	})
	got, newest, err := newClient(t, ts).MessagesAfter(context.Background(), nil, 7, 50)
	if err != nil || !newest || len(got) != 2 || got[0].ID != 8 {
		t.Fatalf("got = %+v, newest = %v, err = %v", got, newest, err)
	}
	q := ts.requests()[0].query
	if q.Get("anchor") != "7" || q.Get("include_anchor") != "false" || q.Get("num_after") != "50" || q.Get("narrow") != "[]" {
		t.Fatalf("query = %v", q)
	}
	bad := newServer(t, func(recordedReq) (int, string) {
		return 400, `{"result":"error","msg":"nope"}`
	})
	if _, _, err := newClient(t, bad).MessagesAfter(context.Background(), TopicNarrow(1, "x"), 7, 50); err == nil {
		t.Fatal("want error")
	}
}

func TestMoveAndEdit(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) { return 200, okJSON("") })
	c := newClient(t, ts)
	if err := c.MoveAndEdit(context.Background(), 7, "t.new", "zb2.1.body"); err != nil {
		t.Fatal(err)
	}
	req := ts.requests()[0]
	if req.method != http.MethodPatch || req.path != "/api/v1/messages/7" {
		t.Fatalf("request = %+v", req)
	}
	for k, want := range map[string]string{
		"topic":                           "t.new",
		"content":                         "zb2.1.body",
		"propagate_mode":                  "change_one",
		"send_notification_to_old_thread": "false",
		"send_notification_to_new_thread": "false",
	} {
		if got := req.form.Get(k); got != want {
			t.Fatalf("form[%s] = %q, want %q", k, got, want)
		}
	}
	if err := c.MoveAndEdit(context.Background(), 7, strings.Repeat("x", MaxTopicLength+1), "b"); err == nil {
		t.Fatal("long topic")
	}
	if err := c.MoveAndEdit(context.Background(), 7, "t", strings.Repeat("x", MaxMessageLength+1)); err == nil {
		t.Fatal("long content")
	}
	if len(ts.requests()) != 1 {
		t.Fatal("a refused move reached the server")
	}
}

func TestSubscribe(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 200, okJSON(`"subscribed":{},"already_subscribed":{}`)
	})
	if err := newClient(t, ts).Subscribe(context.Background(), "archive"); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	r := ts.requests()[0]
	if r.method != http.MethodPost || r.path != "/api/v1/users/me/subscriptions" || r.form.Get("subscriptions") != `[{"name":"archive"}]` {
		t.Fatalf("request = %s %s %v", r.method, r.path, r.form)
	}
}

func TestSubscribeError(t *testing.T) {
	ts := newServer(t, func(recordedReq) (int, string) {
		return 400, `{"result":"error","msg":"no"}`
	})
	if err := newClient(t, ts).Subscribe(context.Background(), "archive"); err == nil {
		t.Fatal("want error")
	}
}
