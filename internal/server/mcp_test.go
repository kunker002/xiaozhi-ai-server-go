package server

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/mcphub"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

type weatherIn struct {
	City string `json:"city"`
}

// externalMCP serves a streamable HTTP MCP server with a get_weather tool.
func externalMCP() *httptest.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "weather", Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "get_weather", Description: "查询天气"}, func(ctx context.Context, _ *mcp.CallToolRequest, in weatherIn) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.City + " 晴"}}}, nil, nil
	})
	return httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
}

func waitMCP(t *testing.T, h *mcphub.Hub, st *store.Store) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := st.ListMCPServers()
		all := true
		for _, s := range h.Statuses(list) {
			if s.State != mcphub.StateConnected && s.State != mcphub.StateDisabled {
				all = false
			}
		}
		if all {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("mcp servers did not connect")
}

func TestMCPServersAPI(t *testing.T) {
	ext := externalMCP()
	defer ext.Close()

	cfg := config.Default()
	cfg.Admin.Secret = "s"
	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	hub := mcphub.New(st, log)
	defer hub.Close()
	sm := session.NewManager(cfg, st, log)
	sm.SetMCP(hub)
	srv := New(cfg, st, sm, log, nil)
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	token := srv.admin.AdminToken("admin")

	call := func(method, path string, body any, out any) int {
		var b bytes.Buffer
		if body != nil {
			json.NewEncoder(&b).Encode(body)
		}
		req, _ := http.NewRequest(method, hs.URL+path, &b)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}

	// Import in the common mcpServers JSON format.
	imp := map[string]any{"mcpServers": map[string]any{
		"weather": map[string]any{"type": "streamableHttp", "url": ext.URL, "headers": map[string]string{"Authorization": "Bearer secret"}},
		"fs":      map[string]any{"command": "npx", "args": []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp"}, "disabled": true},
	}}
	var res map[string]any
	if code := call("POST", "/api/mcp-servers/import", imp, &res); code != 200 || res["imported"] != float64(2) {
		t.Fatalf("import: %d %v", code, res)
	}
	waitMCP(t, hub, st)

	var list []struct {
		store.MCPServer
		Status mcphub.Status `json:"status"`
	}
	call("GET", "/api/mcp-servers", nil, &list)
	if len(list) != 2 {
		t.Fatalf("list: %+v", list)
	}
	fs, weather := list[0], list[1]
	if fs.Transport != "stdio" || fs.Enabled || fs.Status.State != mcphub.StateDisabled {
		t.Errorf("fs: %+v", fs)
	}
	if weather.Transport != "http" || weather.Status.State != mcphub.StateConnected || len(weather.Status.Tools) != 1 {
		t.Errorf("weather: %+v", weather)
	}
	if weather.Headers["Authorization"] != secretMask {
		t.Errorf("secret header not masked: %v", weather.Headers)
	}

	// Saving the masked value keeps the stored secret.
	weather.Tools = []string{"get_weather"}
	if code := call("PUT", "/api/mcp-servers/"+itoa(weather.ID), weather.MCPServer, nil); code != 200 {
		t.Fatalf("save: %d", code)
	}
	stored, _ := st.GetMCPServer(weather.ID)
	if stored.Headers["Authorization"] != "Bearer secret" {
		t.Errorf("secret lost on save: %v", stored.Headers)
	}

	// Test connection with an unsaved definition.
	var probe struct {
		OK    bool              `json:"ok"`
		Tools []mcphub.ToolInfo `json:"tools"`
	}
	call("POST", "/api/mcp-servers/test", map[string]any{"name": "t", "transport": "http", "url": ext.URL}, &probe)
	if !probe.OK || len(probe.Tools) != 1 || probe.Tools[0].Name != "get_weather" {
		t.Errorf("probe: %+v", probe)
	}

	if code := call("POST", "/api/mcp-servers", map[string]any{"name": "bad", "transport": "sse"}, nil); code != 400 {
		t.Errorf("invalid server accepted: %d", code)
	}

	if out, err := hub.CallTool(context.Background(), "get_weather", `{"city":"上海"}`); err != nil || out != "上海 晴" {
		t.Errorf("call: %q %v", out, err)
	}
	if code := call("DELETE", "/api/mcp-servers/"+itoa(weather.ID), nil, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if hub.Has("get_weather") {
		t.Error("tool still present after delete")
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
