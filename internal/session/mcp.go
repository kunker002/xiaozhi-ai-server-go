package session

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/llm"
)

// deviceMCP is a JSON-RPC client for the MCP server running on the device
// (messages travel as {"type":"mcp","payload":{...}} over the WebSocket).
type deviceMCP struct {
	send    func(payload any) error
	mu      sync.Mutex
	nextID  int
	pending map[int]chan json.RawMessage
	tools   []llm.Tool
	names   map[string]string // sanitized -> original
	ready   chan struct{}
	once    sync.Once
}

func newDeviceMCP(send func(any) error) *deviceMCP {
	return &deviceMCP{send: send, nextID: 1, pending: map[int]chan json.RawMessage{}, names: map[string]string{}, ready: make(chan struct{})}
}

var invalidName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func (m *deviceMCP) request(method string, params any) (int, chan json.RawMessage, error) {
	m.mu.Lock()
	id := m.nextID
	m.nextID++
	ch := make(chan json.RawMessage, 1)
	m.pending[id] = ch
	m.mu.Unlock()
	msg := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	return id, ch, m.send(msg)
}

func (m *deviceMCP) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id, ch, err := m.request(method, params)
	if err != nil {
		return nil, err
	}
	defer func() { m.mu.Lock(); delete(m.pending, id); m.mu.Unlock() }()
	select {
	case r := <-ch:
		return r, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Init runs the MCP handshake and loads the device's tools.
func (m *deviceMCP) Init(ctx context.Context) {
	defer m.once.Do(func() { close(m.ready) })
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	_, err := m.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{"roots": map[string]any{"listChanged": true}, "sampling": map[string]any{}},
		"clientInfo":      map[string]any{"name": "xiaozhi-ai-server-go", "version": "0.1.0"},
	})
	if err != nil {
		return
	}
	cursor := ""
	for i := 0; i < 10; i++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := m.call(ctx, "tools/list", params)
		if err != nil {
			return
		}
		var res struct {
			Result struct {
				Tools []struct {
					Name        string         `json:"name"`
					Description string         `json:"description"`
					InputSchema map[string]any `json:"inputSchema"`
				} `json:"tools"`
				NextCursor string `json:"nextCursor"`
			} `json:"result"`
		}
		if json.Unmarshal(raw, &res) != nil {
			return
		}
		m.mu.Lock()
		for _, t := range res.Result.Tools {
			name := invalidName.ReplaceAllString(t.Name, "_")
			m.names[name] = t.Name
			schema := t.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			m.tools = append(m.tools, llm.Tool{Type: "function", Function: llm.Function{Name: name, Description: t.Description, Parameters: schema}})
		}
		m.mu.Unlock()
		cursor = res.Result.NextCursor
		if cursor == "" {
			return
		}
	}
}

// Tools waits briefly for the handshake and returns the device tools.
func (m *deviceMCP) Tools() []llm.Tool {
	select {
	case <-m.ready:
	case <-time.After(2 * time.Second):
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]llm.Tool(nil), m.tools...)
}

func (m *deviceMCP) Has(name string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.names[name]
	return ok
}

func (m *deviceMCP) CallTool(ctx context.Context, name, args string) (string, error) {
	m.mu.Lock()
	orig := m.names[name]
	m.mu.Unlock()
	var a map[string]any
	if strings.TrimSpace(args) != "" {
		if err := json.Unmarshal([]byte(args), &a); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
	}
	if a == nil {
		a = map[string]any{}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	raw, err := m.call(ctx, "tools/call", map[string]any{"name": orig, "arguments": a})
	if err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), nil
	}
	if res.Error != nil {
		return "", fmt.Errorf("%s", res.Error.Message)
	}
	var parts []string
	for _, c := range res.Result.Content {
		if c.Type == "text" {
			parts = append(parts, c.Text)
		}
	}
	out := strings.Join(parts, "\n")
	if res.Result.IsError {
		return "", fmt.Errorf("%s", out)
	}
	if out == "" {
		out = "ok"
	}
	return out, nil
}

// Handle routes a response from the device to the waiting caller.
func (m *deviceMCP) Handle(payload json.RawMessage) {
	var head struct {
		ID *int `json:"id"`
	}
	if json.Unmarshal(payload, &head) != nil || head.ID == nil {
		return
	}
	m.mu.Lock()
	ch := m.pending[*head.ID]
	m.mu.Unlock()
	if ch != nil {
		select {
		case ch <- payload:
		default:
		}
	}
}

// appendExternalTools adds the external MCP tools whose names do not clash
// with built-in or device tools (those take precedence).
func appendExternalTools(tools, external []llm.Tool) []llm.Tool {
	taken := make(map[string]bool, len(tools))
	for _, t := range tools {
		taken[t.Function.Name] = true
	}
	for _, t := range external {
		if !taken[t.Function.Name] {
			tools = append(tools, t)
		}
	}
	return tools
}
