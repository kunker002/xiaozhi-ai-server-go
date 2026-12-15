// Package mcphub connects the server to external MCP servers (stdio, SSE and
// streamable HTTP) and offers their tools to the LLM next to the device tools.
package mcphub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/llm"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

const (
	connectTimeout = 30 * time.Second
	callTimeout    = 60 * time.Second
	maxBackoff     = 5 * time.Minute
	maxNameLen     = 64
)

// Transports supported by the hub.
var Transports = []string{"stdio", "sse", "http"}

// Validate checks that a server definition can be connected.
func Validate(m *store.MCPServer) error {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return errors.New("name is required")
	}
	switch m.Transport {
	case "stdio":
		if strings.TrimSpace(m.Command) == "" {
			return errors.New("stdio 方式需要填写启动命令")
		}
	case "sse", "http":
		if !strings.HasPrefix(m.URL, "http://") && !strings.HasPrefix(m.URL, "https://") {
			return errors.New("请填写以 http:// 或 https:// 开头的 URL")
		}
	default:
		return errors.New("transport must be stdio, sse or http")
	}
	return nil
}

// State of a server connection.
const (
	StateDisabled   = "disabled"
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateError      = "error"
)

// ToolInfo describes a tool for the manager console.
type ToolInfo struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Exposed is the function name shown to the LLM ("" when filtered out).
	Exposed string `json:"exposed"`
}

// Status describes one server's connection for the manager console.
type Status struct {
	ID          int64      `json:"id"`
	State       string     `json:"state"`
	Error       string     `json:"error,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
	Tools       []ToolInfo `json:"tools"`
}

// conn is the live connection to one configured server.
type conn struct {
	hub    *Hub
	cfg    store.MCPServer
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu          sync.Mutex
	session     *mcp.ClientSession
	tools       []*mcp.Tool
	state       string
	err         string
	connectedAt time.Time
}

type route struct {
	c    *conn
	name string // original tool name
}

// Hub owns the connections to every enabled server.
type Hub struct {
	store *store.Store
	log   *slog.Logger

	mu     sync.Mutex
	conns  map[int64]*conn
	routes map[string]route
	tools  []llm.Tool
	closed bool
}

func New(st *store.Store, log *slog.Logger) *Hub {
	return &Hub{store: st, log: log.With("component", "mcp"), conns: map[int64]*conn{}, routes: map[string]route{}}
}

// Reload syncs connections with the servers stored in the database: new or
// changed servers are (re)connected, removed or disabled ones are closed.
func (h *Hub) Reload() error {
	list, err := h.store.ListMCPServers()
	if err != nil {
		return err
	}
	want := map[int64]store.MCPServer{}
	for _, m := range list {
		if m.Enabled {
			want[m.ID] = m
		}
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return nil
	}
	var stop []*conn
	for id, c := range h.conns {
		if m, ok := want[id]; !ok || !reflect.DeepEqual(connKey(m), connKey(c.cfg)) {
			stop = append(stop, c)
			delete(h.conns, id)
		} else {
			c.mu.Lock()
			c.cfg = m // name or tool filter may have changed
			c.mu.Unlock()
		}
	}
	for id, m := range want {
		if _, ok := h.conns[id]; !ok {
			h.conns[id] = h.start(m)
		}
	}
	h.mu.Unlock()
	for _, c := range stop {
		c.stop()
	}
	h.rebuild()
	return nil
}

// Reconnect drops and re-opens one server's connection.
func (h *Hub) Reconnect(id int64) {
	h.mu.Lock()
	c := h.conns[id]
	delete(h.conns, id)
	h.mu.Unlock()
	if c != nil {
		c.stop()
	}
	h.Reload()
}

// Close disconnects every server.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	conns := h.conns
	h.conns = map[int64]*conn{}
	h.routes = map[string]route{}
	h.tools = nil
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range conns {
		wg.Add(1)
		go func() { defer wg.Done(); c.stop() }()
	}
	wg.Wait()
}

// connKey holds the fields that require a reconnect when they change.
func connKey(m store.MCPServer) any {
	return []any{m.Transport, m.Command, m.Args, m.Env, m.URL, m.Headers}
}

func (h *Hub) start(m store.MCPServer) *conn {
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{hub: h, cfg: m, ctx: ctx, cancel: cancel, done: make(chan struct{}), state: StateConnecting}
	go c.run()
	return c
}

func (c *conn) stop() {
	c.cancel()
	c.mu.Lock()
	s := c.session
	c.mu.Unlock()
	if s != nil {
		s.Close()
	}
	select {
	case <-c.done:
	case <-time.After(10 * time.Second):
	}
}

func (c *conn) name() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Name
}

// run keeps the connection open, reconnecting with backoff when it drops.
func (c *conn) run() {
	defer close(c.done)
	backoff := 2 * time.Second
	for c.ctx.Err() == nil {
		start := time.Now()
		err := c.connectOnce()
		if c.ctx.Err() != nil {
			return
		}
		c.mu.Lock()
		c.session = nil
		c.tools = nil
		c.state = StateError
		if err == nil {
			err = errors.New("连接已断开")
		}
		c.err = err.Error()
		c.mu.Unlock()
		c.hub.rebuild()
		c.hub.log.Warn("mcp server disconnected", "server", c.name(), "err", err, "retry_in", backoff)
		if time.Since(start) > time.Minute {
			backoff = 2 * time.Second
		}
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, maxBackoff)
		c.mu.Lock()
		c.state = StateConnecting
		c.mu.Unlock()
	}
}

// connectOnce connects, loads the tools and blocks until the session ends.
func (c *conn) connectOnce() error {
	c.mu.Lock()
	cfg := c.cfg
	c.mu.Unlock()
	transport, err := newTransport(c.ctx, cfg)
	if err != nil {
		return err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "xiaozhi-ai-server-go", Version: "0.1.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
		KeepAlive:    30 * time.Second,
		ToolListChangedHandler: func(ctx context.Context, _ *mcp.ToolListChangedRequest) {
			go c.refreshTools()
		},
	})
	ctx, cancel := context.WithTimeout(c.ctx, connectTimeout)
	session, err := client.Connect(ctx, transport, nil)
	cancel()
	if err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	c.mu.Lock()
	c.session = session
	c.mu.Unlock()
	if err := c.refreshTools(); err != nil {
		session.Close()
		return fmt.Errorf("读取工具列表失败: %w", err)
	}
	c.mu.Lock()
	c.state = StateConnected
	c.err = ""
	c.connectedAt = time.Now()
	n := len(c.tools)
	c.mu.Unlock()
	c.hub.rebuild()
	c.hub.log.Info("mcp server connected", "server", cfg.Name, "transport", cfg.Transport, "tools", n)
	return session.Wait()
}

func (c *conn) refreshTools() error {
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == nil {
		return errors.New("not connected")
	}
	ctx, cancel := context.WithTimeout(c.ctx, connectTimeout)
	defer cancel()
	var tools []*mcp.Tool
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		tools = append(tools, t)
	}
	c.mu.Lock()
	c.tools = tools
	c.mu.Unlock()
	c.hub.rebuild()
	return nil
}

func newTransport(ctx context.Context, m store.MCPServer) (mcp.Transport, error) {
	switch m.Transport {
	case "stdio":
		cmd := exec.CommandContext(ctx, m.Command, m.Args...)
		cmd.Env = os.Environ()
		for k, v := range m.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		cmd.Stderr = &stderrLog{name: m.Name}
		return &mcp.CommandTransport{Command: cmd}, nil
	case "sse":
		return &mcp.SSEClientTransport{Endpoint: m.URL, HTTPClient: httpClient(m.Headers)}, nil
	case "http":
		return &mcp.StreamableClientTransport{Endpoint: m.URL, HTTPClient: httpClient(m.Headers)}, nil
	}
	return nil, fmt.Errorf("unknown transport %q", m.Transport)
}

// stderrLog forwards a stdio server's stderr to the debug log.
type stderrLog struct{ name string }

func (w *stderrLog) Write(p []byte) (int, error) {
	slog.Debug("mcp stderr", "server", w.name, "line", strings.TrimSpace(string(p)))
	return len(p), nil
}

type headerTransport struct {
	headers map[string]string
	base    http.RoundTripper
}

func (t *headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	for k, v := range t.headers {
		r.Header.Set(k, v)
	}
	return t.base.RoundTrip(r)
}

func httpClient(headers map[string]string) *http.Client {
	if len(headers) == 0 {
		return &http.Client{}
	}
	return &http.Client{Transport: &headerTransport{headers: headers, base: http.DefaultTransport}}
}

// ---- tools for the LLM ----

var invalidName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func sanitize(name string) string {
	name = invalidName.ReplaceAllString(name, "_")
	if len(name) > maxNameLen {
		name = name[:maxNameLen]
	}
	return name
}

func allowed(filter []string, name string) bool {
	if len(filter) == 0 {
		return true
	}
	for _, f := range filter {
		if f == name {
			return true
		}
	}
	return false
}

// rebuild recomputes the LLM tool list and the name routing table.
func (h *Hub) rebuild() {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]int64, 0, len(h.conns))
	for id := range h.conns {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	routes := map[string]route{}
	var tools []llm.Tool
	for _, id := range ids {
		c := h.conns[id]
		c.mu.Lock()
		for _, t := range c.tools {
			if !allowed(c.cfg.Tools, t.Name) {
				continue
			}
			name := exposedName(routes, t.Name, id)
			routes[name] = route{c: c, name: t.Name}
			tools = append(tools, llm.Tool{Type: "function", Function: llm.Function{
				Name: name, Description: t.Description, Parameters: schemaMap(t.InputSchema),
			}})
		}
		c.mu.Unlock()
	}
	h.routes = routes
	h.tools = tools
}

// exposedName picks a unique, OpenAI-safe function name for a tool.
func exposedName(taken map[string]route, name string, serverID int64) string {
	n := sanitize(name)
	if _, dup := taken[n]; !dup {
		return n
	}
	suffix := fmt.Sprintf("_s%d", serverID)
	if len(n)+len(suffix) > maxNameLen {
		n = n[:maxNameLen-len(suffix)]
	}
	return n + suffix
}

func schemaMap(s any) map[string]any {
	var m map[string]any
	switch v := s.(type) {
	case map[string]any:
		m = v
	case nil:
	default:
		if b, err := json.Marshal(v); err == nil {
			_ = json.Unmarshal(b, &m)
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	if _, ok := m["type"]; !ok {
		m["type"] = "object"
	}
	if _, ok := m["properties"]; !ok {
		m["properties"] = map[string]any{}
	}
	return m
}

// Tools returns the tools of every connected server, ready for the LLM.
func (h *Hub) Tools() []llm.Tool {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]llm.Tool(nil), h.tools...)
}

// Has reports whether name is an external MCP tool.
func (h *Hub) Has(name string) bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.routes[name]
	return ok
}

// CallTool runs a tool on the server that owns it and returns its text output.
func (h *Hub) CallTool(ctx context.Context, name, args string) (string, error) {
	h.mu.Lock()
	r, ok := h.routes[name]
	h.mu.Unlock()
	if !ok {
		return "", errors.New("unknown tool " + name)
	}
	r.c.mu.Lock()
	session := r.c.session
	r.c.mu.Unlock()
	if session == nil {
		return "", errors.New("MCP 服务未连接")
	}
	var a map[string]any
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if a == nil {
		a = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: r.name, Arguments: a})
	if err != nil {
		return "", err
	}
	out := resultText(res)
	if res.IsError {
		if out == "" {
			out = "tool error"
		}
		return "", errors.New(out)
	}
	if out == "" {
		out = "ok"
	}
	return out, nil
}

// ToolMeta returns the display title of an external tool and whether its server marks it
// read-only, so a client may re-run it (for example to refresh a dashboard).
func (h *Hub) ToolMeta(name string) (title string, readOnly bool, ok bool) {
	if h == nil {
		return "", false, false
	}
	h.mu.Lock()
	r, ok := h.routes[name]
	h.mu.Unlock()
	if !ok {
		return "", false, false
	}
	r.c.mu.Lock()
	defer r.c.mu.Unlock()
	for _, t := range r.c.tools {
		if t.Name != r.name {
			continue
		}
		title = t.Title
		if t.Annotations != nil {
			if title == "" {
				title = t.Annotations.Title
			}
			readOnly = t.Annotations.ReadOnlyHint
		}
		return title, readOnly, true
	}
	return "", false, true
}

// ToolHost returns the host (without port) of the HTTP / SSE server that owns a tool,
// or "" for stdio servers and unknown tools. Tool results that point at 127.0.0.1 mean
// that server's machine, not ours.
func (h *Hub) ToolHost(name string) string {
	if h == nil {
		return ""
	}
	h.mu.Lock()
	r, ok := h.routes[name]
	h.mu.Unlock()
	if !ok || r.c.cfg.Transport == "stdio" {
		return ""
	}
	u, err := url.Parse(r.c.cfg.URL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// CallReadOnly runs an external tool only if its server marks it read-only.
func (h *Hub) CallReadOnly(ctx context.Context, name, args string) (string, error) {
	_, ro, ok := h.ToolMeta(name)
	if !ok {
		return "", errors.New("unknown tool " + name)
	}
	if !ro {
		return "", errors.New("该工具不是只读工具，不能直接刷新")
	}
	return h.CallTool(ctx, name, args)
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			parts = append(parts, v.Text)
		case *mcp.ImageContent:
			parts = append(parts, "[图片 "+v.MIMEType+"]")
		case *mcp.AudioContent:
			parts = append(parts, "[音频 "+v.MIMEType+"]")
		case *mcp.EmbeddedResource:
			if v.Resource != nil && v.Resource.Text != "" {
				parts = append(parts, v.Resource.Text)
			}
		case *mcp.ResourceLink:
			parts = append(parts, v.URI)
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n")
}

// ---- status ----

// Statuses reports every configured server, including disabled ones.
func (h *Hub) Statuses(servers []store.MCPServer) map[int64]Status {
	h.mu.Lock()
	conns := make(map[int64]*conn, len(h.conns))
	for id, c := range h.conns {
		conns[id] = c
	}
	exposed := map[*conn]map[string]string{}
	for n, r := range h.routes {
		if exposed[r.c] == nil {
			exposed[r.c] = map[string]string{}
		}
		exposed[r.c][r.name] = n
	}
	h.mu.Unlock()
	out := map[int64]Status{}
	for _, m := range servers {
		st := Status{ID: m.ID, State: StateDisabled, Tools: []ToolInfo{}}
		if c := conns[m.ID]; c != nil {
			c.mu.Lock()
			st.State, st.Error = c.state, c.err
			if c.state == StateConnected {
				t := c.connectedAt
				st.ConnectedAt = &t
			}
			for _, t := range c.tools {
				st.Tools = append(st.Tools, ToolInfo{Name: t.Name, Description: t.Description, Exposed: exposed[c][t.Name]})
			}
			c.mu.Unlock()
		}
		out[m.ID] = st
	}
	return out
}

// Probe connects to a server definition once and lists its tools, without
// keeping the connection. Used by the console's test button.
func Probe(ctx context.Context, m store.MCPServer) ([]ToolInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	transport, err := newTransport(ctx, m)
	if err != nil {
		return nil, err
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "xiaozhi-ai-server-go", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, fmt.Errorf("连接失败: %w", err)
	}
	defer session.Close()
	tools := []ToolInfo{}
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("读取工具列表失败: %w", err)
		}
		tools = append(tools, ToolInfo{Name: t.Name, Description: t.Description, Exposed: sanitize(t.Name)})
	}
	return tools, nil
}
