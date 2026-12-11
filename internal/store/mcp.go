package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// MCPServer is an external MCP server whose tools are offered to the LLM.
type MCPServer struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Transport is stdio, sse or http (streamable HTTP).
	Transport string `json:"transport"`
	// stdio: the command to launch and its arguments / extra environment.
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	// sse / http: the endpoint and extra request headers (e.g. Authorization).
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	// Tools lists the tool names to expose; empty means all tools.
	Tools     []string  `json:"tools,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
}

// mcpConfig is the JSON stored in the config column.
type mcpConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	URL     string            `json:"url,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Tools   []string          `json:"tools,omitempty"`
}

const mcpSchema = `
CREATE TABLE IF NOT EXISTS mcp_servers (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	transport TEXT NOT NULL,
	config TEXT NOT NULL DEFAULT '{}',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL
);
`

func scanMCPServer(r scanner) (*MCPServer, error) {
	var m MCPServer
	var cfg string
	var enabled int
	var created int64
	if err := r.Scan(&m.ID, &m.Name, &m.Transport, &cfg, &enabled, &created); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var c mcpConfig
	_ = json.Unmarshal([]byte(cfg), &c)
	m.Command, m.Args, m.Env, m.URL, m.Headers, m.Tools = c.Command, c.Args, c.Env, c.URL, c.Headers, c.Tools
	m.Enabled = enabled != 0
	m.CreatedAt = fromMs(created)
	return &m, nil
}

func (s *Store) ListMCPServers() ([]MCPServer, error) {
	rows, err := s.db.Query(`SELECT id, name, transport, config, enabled, created_at FROM mcp_servers ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPServer{}
	for rows.Next() {
		m, err := scanMCPServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, rows.Err()
}

func (s *Store) GetMCPServer(id int64) (*MCPServer, error) {
	return scanMCPServer(s.db.QueryRow(`SELECT id, name, transport, config, enabled, created_at FROM mcp_servers WHERE id = ?`, id))
}

func (s *Store) SaveMCPServer(m *MCPServer) error {
	cfg, err := json.Marshal(mcpConfig{Command: m.Command, Args: m.Args, Env: m.Env, URL: m.URL, Headers: m.Headers, Tools: m.Tools})
	if err != nil {
		return err
	}
	if m.ID == 0 {
		m.CreatedAt = time.Now()
		res, err := s.db.Exec(`INSERT INTO mcp_servers(name, transport, config, enabled, created_at) VALUES(?,?,?,?,?)`,
			m.Name, m.Transport, string(cfg), b2i(m.Enabled), ms(m.CreatedAt))
		if err != nil {
			return err
		}
		m.ID, _ = res.LastInsertId()
		return nil
	}
	res, err := s.db.Exec(`UPDATE mcp_servers SET name=?, transport=?, config=?, enabled=? WHERE id=?`,
		m.Name, m.Transport, string(cfg), b2i(m.Enabled), m.ID)
	return affected(res, err)
}

func (s *Store) DeleteMCPServer(id int64) error {
	return affected(s.db.Exec(`DELETE FROM mcp_servers WHERE id=?`, id))
}
