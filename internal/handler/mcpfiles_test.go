package handler

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kfet/acp-kit/mcphost"
	"github.com/kfet/acp-kit/relaytool"
	"github.com/kfet/zulip-acp/internal/journal"
	"github.com/kfet/zulip-acp/internal/zulipmcp"
	"github.com/kfet/zulip-acp/internal/zulipproto"
)

// TestMain serves the MCP redirector role: an agent starts this binary as
// the loopback MCP server, as it starts zulip-acp in production.
func TestMain(m *testing.M) {
	if handled, err := mcphost.MaybeRunRedir(zulipmcp.RedirConfig()); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, "redir:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// wireClient is an agent's MCP client: it runs the loopback server the
// way the relay tells an agent to, and speaks JSON-RPC over its stdio.
type wireClient struct {
	enc  *json.Encoder
	dec  *json.Decoder
	meta map[string]any // the _meta of each request; nil: none
	id   int
}

func newWireClient(t *testing.T, host *mcphost.Host, convID string, meta map[string]any) *wireClient {
	t.Helper()
	srv := host.ServerConfigForSession(convID)
	if len(srv) != 1 || srv[0].Stdio == nil {
		t.Fatalf("server config: %+v", srv)
	}
	s := srv[0].Stdio
	cmd := exec.Command(s.Command, s.Args...)
	cmd.Env = os.Environ()
	for _, e := range s.Env {
		cmd.Env = append(cmd.Env, e.Name+"="+e.Value)
	}
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return &wireClient{enc: json.NewEncoder(in), dec: json.NewDecoder(bufio.NewReader(out)), meta: meta}
}

// call sends one request and decodes its result into result.
func (c *wireClient) call(t *testing.T, method string, params map[string]any, result any) {
	t.Helper()
	if c.meta != nil {
		params["_meta"] = c.meta
	}
	c.id++
	if err := c.enc.Encode(map[string]any{"jsonrpc": "2.0", "id": c.id, "method": method, "params": params}); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := c.dec.Decode(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.ID != c.id || resp.Error != nil {
		t.Fatalf("%s: id %d, error %s", method, resp.ID, resp.Error)
	}
	if err := json.Unmarshal(resp.Result, result); err != nil {
		t.Fatal(err)
	}
}

// TestFilesByClientSupport drives the relay's MCP server as three kinds
// of agent. Each must get the file; only one that declares MCP downloads
// may get it as a link.
func TestFilesByClientSupport(t *testing.T) {
	declare := func(settings map[string]any) map[string]any {
		return map[string]any{mcphost.ClientCapabilitiesMeta: map[string]any{
			"extensions": map[string]any{mcphost.FilesExtension: settings}}}
	}
	for _, tc := range []struct {
		name         string
		meta         map[string]any
		link, upload bool
	}{
		{"no MCP files", nil, false, false},
		{"MCP files without downloads", declare(map[string]any{}), false, true},
		{"MCP files with downloads", declare(map[string]any{"download": map[string]any{}}), true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lh := newLoopHarness(t, newAgent("ok"), nil)
			lh.z.history = []zulipproto.Message{{ID: 1, Content: "[b](/user_uploads/2/ab/book.acsm)"}}
			lh.z.addUpload("/user_uploads/2/ab/book.acsm", "", []byte("ticket"))
			conv, err := lh.h.cfg.Journal.Ensure(journal.Channel(4, "t"))
			if err != nil {
				t.Fatal(err)
			}
			// A unix socket path has a short limit: not under t.TempDir.
			dir, err := os.MkdirTemp("", "za")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			host, err := mcphost.New(zulipmcp.HostConfig(dir))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = host.Close() })
			lh.tools.Register(host)
			if err := host.Listen(); err != nil {
				t.Fatal(err)
			}

			c := newWireClient(t, host, conv.ID, tc.meta)
			var init map[string]any
			c.call(t, "initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}, &init)
			var list struct {
				Tools []struct{ Name string }
			}
			c.call(t, "tools/list", map[string]any{}, &list)
			has := func(name string) bool {
				return slices.ContainsFunc(list.Tools, func(x struct{ Name string }) bool { return x.Name == name })
			}
			if !has(relaytool.ToolListAttachments) || !has(relaytool.ToolFetchAttachment) {
				t.Errorf("no attachment tools: %v", list.Tools)
			}
			// send_file takes its bytes through MCP files. An agent
			// without them sends through the outbox.
			if has(relaytool.ToolSendFile) != tc.upload {
				t.Errorf("send_file listed = %v, want %v", !tc.upload, tc.upload)
			}

			var res struct {
				Content []struct{ Text string }
				IsError bool
				Meta    map[string]any `json:"_meta"`
			}
			c.call(t, "tools/call", map[string]any{"name": relaytool.ToolFetchAttachment, "arguments": map[string]any{"id": "2/ab/book.acsm"}}, &res)
			if res.IsError || len(res.Content) == 0 {
				t.Fatalf("result: %+v", res)
			}
			p := filepath.Join(lh.h.convDir(conv.ID), InboxDir, "book.acsm")
			b, _ := os.ReadFile(p)
			saved := string(b) == "ticket" && strings.Contains(res.Content[0].Text, p)
			if _, link := res.Meta[mcphost.FilesExtension]; link != tc.link || saved == tc.link {
				t.Errorf("link %v, saved %v: %+v", link, saved, res)
			}
		})
	}
}
