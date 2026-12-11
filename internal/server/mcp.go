package server

import (
	"context"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/mcphub"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// ---- external MCP servers ----

type mcpServerView struct {
	store.MCPServer
	Status mcphub.Status `json:"status"`
}

func isSecretHeader(k string) bool {
	return isSecretKey(k) || strings.EqualFold(k, "authorization") || strings.Contains(strings.ToLower(k), "auth")
}

func maskMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if v != "" && isSecretHeader(k) {
			v = secretMask
		}
		out[k] = v
	}
	return out
}

func maskMCP(m store.MCPServer) store.MCPServer {
	m.Env = maskMap(m.Env)
	m.Headers = maskMap(m.Headers)
	return m
}

// unmaskMCP restores secret values the console sent back as the mask.
func unmaskMCP(m *store.MCPServer, old *store.MCPServer) {
	for k, v := range m.Env {
		if v == secretMask {
			m.Env[k] = old.Env[k]
		}
	}
	for k, v := range m.Headers {
		if v == secretMask {
			m.Headers[k] = old.Headers[k]
		}
	}
}

func (s *Server) reloadMCP() {
	if h := s.sessions.MCP(); h != nil {
		if err := h.Reload(); err != nil {
			s.log.Warn("reload mcp servers", "err", err)
		}
	}
}

func (s *Server) handleListMCPServers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListMCPServers()
	if err != nil {
		storeErr(w, err)
		return
	}
	var statuses map[int64]mcphub.Status
	if h := s.sessions.MCP(); h != nil {
		statuses = h.Statuses(list)
	}
	out := make([]mcpServerView, len(list))
	for i, m := range list {
		st, ok := statuses[m.ID]
		if !ok {
			st = mcphub.Status{ID: m.ID, State: mcphub.StateDisabled, Tools: []mcphub.ToolInfo{}}
		}
		out[i] = mcpServerView{MCPServer: maskMCP(m), Status: st}
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeMCP reads a server definition and fills masked secrets from the stored copy.
func (s *Server) decodeMCP(w http.ResponseWriter, r *http.Request, id int64) (*store.MCPServer, bool) {
	var m store.MCPServer
	if !decode(w, r, &m) {
		return nil, false
	}
	if id == 0 {
		id = m.ID
	}
	m.ID = id
	if id != 0 {
		old, err := s.store.GetMCPServer(id)
		if err != nil {
			storeErr(w, err)
			return nil, false
		}
		unmaskMCP(&m, old)
	}
	if err := mcphub.Validate(&m); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	return &m, true
}

func (s *Server) handleSaveMCPServer(w http.ResponseWriter, r *http.Request) {
	m, ok := s.decodeMCP(w, r, pathID(r))
	if !ok {
		return
	}
	if err := s.store.SaveMCPServer(m); err != nil {
		storeErr(w, err)
		return
	}
	s.reloadMCP()
	writeJSON(w, http.StatusOK, maskMCP(*m))
}

func (s *Server) handleDeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteMCPServer(pathID(r)); err != nil {
		storeErr(w, err)
		return
	}
	s.reloadMCP()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleReconnectMCPServer(w http.ResponseWriter, r *http.Request) {
	if h := s.sessions.MCP(); h != nil {
		h.Reconnect(pathID(r))
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTestMCPServer connects to a (possibly unsaved) server once and lists its tools.
func (s *Server) handleTestMCPServer(w http.ResponseWriter, r *http.Request) {
	m, ok := s.decodeMCP(w, r, 0)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	start := time.Now()
	tools, err := mcphub.Probe(ctx, *m)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "took_ms": time.Since(start).Milliseconds()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tools": tools, "took_ms": time.Since(start).Milliseconds()})
}

// importEntry is one server in the common {"mcpServers": {...}} JSON format
// used by Claude Desktop, Cursor and xiaozhi-esp32-server.
type importEntry struct {
	Type      string            `json:"type"`
	Transport string            `json:"transport"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers"`
	Disabled  bool              `json:"disabled"`
}

func (e importEntry) toServer(name string) store.MCPServer {
	t := strings.ToLower(e.Type)
	if t == "" {
		t = strings.ToLower(e.Transport)
	}
	switch t {
	case "streamable-http", "streamable_http", "streamablehttp", "http":
		t = "http"
	case "sse":
	case "stdio":
	default:
		switch {
		case e.Command != "":
			t = "stdio"
		case strings.HasSuffix(strings.TrimRight(e.URL, "/"), "/sse"):
			t = "sse"
		default:
			t = "http"
		}
	}
	return store.MCPServer{Name: name, Transport: t, Command: e.Command, Args: e.Args, Env: e.Env,
		URL: e.URL, Headers: e.Headers, Enabled: !e.Disabled}
}

func (s *Server) handleImportMCPServers(w http.ResponseWriter, r *http.Request) {
	var req struct {
		MCPServers map[string]importEntry `json:"mcpServers"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.MCPServers) == 0 {
		writeErr(w, http.StatusBadRequest, `没有找到 "mcpServers" 配置`)
		return
	}
	names := make([]string, 0, len(req.MCPServers))
	for n := range req.MCPServers {
		names = append(names, n)
	}
	sort.Strings(names)
	servers := make([]store.MCPServer, 0, len(names))
	for _, n := range names {
		m := req.MCPServers[n].toServer(n)
		if err := mcphub.Validate(&m); err != nil {
			writeErr(w, http.StatusBadRequest, n+": "+err.Error())
			return
		}
		servers = append(servers, m)
	}
	for i := range servers {
		if err := s.store.SaveMCPServer(&servers[i]); err != nil {
			storeErr(w, err)
			return
		}
	}
	s.reloadMCP()
	writeJSON(w, http.StatusOK, map[string]any{"imported": len(servers)})
}
