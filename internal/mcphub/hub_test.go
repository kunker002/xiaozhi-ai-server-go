package mcphub

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

type addIn struct {
	A int `json:"a" jsonschema:"first number"`
	B int `json:"b" jsonschema:"second number"`
}

type weatherIn struct {
	City string `json:"city"`
}

func testServer(tag string) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "test-" + tag, Version: "1"}, nil)
	mcp.AddTool(s, &mcp.Tool{Name: "add", Description: "add two numbers"}, func(ctx context.Context, _ *mcp.CallToolRequest, in addIn) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s:%d", tag, in.A+in.B)}}}, nil, nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "get.weather", Description: "weather"}, func(ctx context.Context, _ *mcp.CallToolRequest, in weatherIn) (*mcp.CallToolResult, any, error) {
		if in.City == "" {
			return nil, nil, fmt.Errorf("city is required")
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.City + " 晴"}}}, nil, nil
	})
	return s
}

// TestMain lets the test binary act as a stdio MCP server for the stdio test.
func TestMain(m *testing.M) {
	if os.Getenv("MCPHUB_TEST_STDIO") == "1" {
		if err := testServer("stdio").Run(context.Background(), &mcp.StdioTransport{}); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func waitConnected(t *testing.T, h *Hub, st *store.Store, n int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		list, _ := st.ListMCPServers()
		ok := 0
		for _, s := range h.Statuses(list) {
			if s.State == StateConnected {
				ok++
			}
		}
		if ok == n {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	list, _ := st.ListMCPServers()
	t.Fatalf("servers not connected: %+v", h.Statuses(list))
}

func TestHubTransports(t *testing.T) {
	var gotAuth string
	streamable := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return testServer("http") }, nil)
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := r.Header.Get("Authorization"); a != "" {
			gotAuth = a
		}
		streamable.ServeHTTP(w, r)
	}))
	defer httpSrv.Close()
	sseSrv := httptest.NewServer(mcp.NewSSEHandler(func(*http.Request) *mcp.Server { return testServer("sse") }, nil))
	defer sseSrv.Close()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	servers := []store.MCPServer{
		{Name: "http", Transport: "http", URL: httpSrv.URL, Headers: map[string]string{"Authorization": "Bearer x"}, Enabled: true},
		{Name: "sse", Transport: "sse", URL: sseSrv.URL, Enabled: true, Tools: []string{"add"}},
		{Name: "stdio", Transport: "stdio", Command: exe, Args: []string{"-test.run=^$"}, Env: map[string]string{"MCPHUB_TEST_STDIO": "1"}, Enabled: true},
		{Name: "off", Transport: "http", URL: "http://127.0.0.1:1", Enabled: false},
	}
	for i := range servers {
		if err := st.SaveMCPServer(&servers[i]); err != nil {
			t.Fatal(err)
		}
	}

	h := New(st, slog.New(slog.NewTextHandler(os.Stderr, nil)))
	defer h.Close()
	if err := h.Reload(); err != nil {
		t.Fatal(err)
	}
	waitConnected(t, h, st, 3)
	if gotAuth != "Bearer x" {
		t.Errorf("custom header not sent, got %q", gotAuth)
	}

	names := map[string]bool{}
	for _, tl := range h.Tools() {
		names[tl.Function.Name] = true
		if p, _ := tl.Function.Parameters.(map[string]any); p["type"] != "object" {
			t.Errorf("tool %s has bad schema %v", tl.Function.Name, tl.Function.Parameters)
		}
	}
	// http: add, get_weather; sse: add (filtered); stdio: add, get_weather.
	for _, want := range []string{"add", "get_weather", "add_s2", "add_s3", "get_weather_s3"} {
		if !names[want] {
			t.Errorf("missing tool %q in %v", want, names)
		}
	}
	if len(names) != 5 {
		t.Errorf("want 5 tools, got %v", names)
	}

	ctx := context.Background()
	for name, want := range map[string]string{"add": "http:5", "add_s2": "sse:5", "add_s3": "stdio:5"} {
		out, err := h.CallTool(ctx, name, `{"a":2,"b":3}`)
		if err != nil || out != want {
			t.Errorf("CallTool(%s) = %q, %v; want %q", name, out, err, want)
		}
	}
	if out, err := h.CallTool(ctx, "get_weather", `{"city":"北京"}`); err != nil || out != "北京 晴" {
		t.Errorf("get_weather = %q, %v", out, err)
	}
	if _, err := h.CallTool(ctx, "get_weather", `{}`); err == nil || !strings.Contains(err.Error(), "city") {
		t.Errorf("want tool error, got %v", err)
	}

	// Disabling a server removes its tools; the names move to the next server.
	servers[0].Enabled = false
	st.SaveMCPServer(&servers[0])
	h.Reload()
	if out, err := h.CallTool(ctx, "add", `{"a":1,"b":1}`); err != nil || out != "sse:2" {
		t.Errorf("after disable, add = %q, %v; want sse:2", out, err)
	}
	list, _ := st.ListMCPServers()
	if s := h.Statuses(list)[servers[0].ID]; s.State != StateDisabled {
		t.Errorf("disabled server state = %s", s.State)
	}
}

func TestProbeError(t *testing.T) {
	_, err := Probe(context.Background(), store.MCPServer{Name: "x", Transport: "http", URL: "http://127.0.0.1:1/mcp"})
	if err == nil {
		t.Fatal("want error")
	}
}

func TestValidate(t *testing.T) {
	cases := []store.MCPServer{
		{Name: "", Transport: "stdio", Command: "x"},
		{Name: "a", Transport: "stdio"},
		{Name: "a", Transport: "sse", URL: "ftp://x"},
		{Name: "a", Transport: "ws", URL: "http://x"},
	}
	for _, c := range cases {
		if Validate(&c) == nil {
			t.Errorf("want error for %+v", c)
		}
	}
	ok := store.MCPServer{Name: " a ", Transport: "http", URL: "https://x/mcp"}
	if err := Validate(&ok); err != nil || ok.Name != "a" {
		t.Errorf("valid server rejected: %v", err)
	}
}
