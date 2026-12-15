package mcphub

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

func TestToolMetaAndCallReadOnly(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "dock", Version: "1"}, nil)
	text := func(s string) *mcp.CallToolResult {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "get_device", Title: "设备详情", Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return text(`{"summary":{}}`), nil, nil
		})
	mcp.AddTool(srv, &mcp.Tool{Name: "start_live", Annotations: &mcp.ToolAnnotations{Title: "开启直播"}},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return text("started"), nil, nil
		})
	hs := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	defer hs.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveMCPServer(&store.MCPServer{Name: "dock", Transport: "http", URL: hs.URL, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	h := New(st, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	defer h.Close()
	h.Reload()
	waitConnected(t, h, st, 1)

	if title, ro, ok := h.ToolMeta("get_device"); !ok || !ro || title != "设备详情" {
		t.Errorf("get_device meta = %q %v %v", title, ro, ok)
	}
	if title, ro, ok := h.ToolMeta("start_live"); !ok || ro || title != "开启直播" {
		t.Errorf("start_live meta = %q %v %v", title, ro, ok)
	}
	if host := h.ToolHost("get_device"); host != "127.0.0.1" {
		t.Errorf("ToolHost = %q", host)
	}
	if host := h.ToolHost("nope"); host != "" {
		t.Errorf("ToolHost(unknown) = %q", host)
	}
	if _, _, ok := h.ToolMeta("nope"); ok {
		t.Error("unknown tool reported as known")
	}
	ctx := context.Background()
	if out, err := h.CallReadOnly(ctx, "get_device", `{}`); err != nil || out != `{"summary":{}}` {
		t.Errorf("CallReadOnly(get_device) = %q, %v", out, err)
	}
	if _, err := h.CallReadOnly(ctx, "start_live", `{}`); err == nil {
		t.Error("CallReadOnly ran a tool that is not read-only")
	}
}
