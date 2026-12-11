package session

import (
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/mcphub"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/asr"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/llm"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/tts"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// Manager tracks live device sessions.
type Manager struct {
	cfg   *config.Config
	store *store.Store
	log   *slog.Logger
	mcp   *mcphub.Hub // external MCP servers, may be nil

	mu       sync.Mutex
	sessions map[string]*Session
}

func NewManager(cfg *config.Config, st *store.Store, log *slog.Logger) *Manager {
	return &Manager{cfg: cfg, store: st, log: log, sessions: map[string]*Session{}}
}

// SetMCP attaches the external MCP hub whose tools every session can call.
func (m *Manager) SetMCP(h *mcphub.Hub) { m.mcp = h }

// MCP returns the external MCP hub (nil when none is attached).
func (m *Manager) MCP() *mcphub.Hub { return m.mcp }

// Info describes a live session for the manager console.
type Info struct {
	SessionID   string    `json:"session_id"`
	DeviceID    string    `json:"device_id"`
	ClientID    string    `json:"client_id"`
	AgentID     int64     `json:"agent_id"`
	AgentName   string    `json:"agent_name"`
	RemoteAddr  string    `json:"remote_addr"`
	AudioFormat string    `json:"audio_format"`
	State       string    `json:"state"`
	ConnectedAt time.Time `json:"connected_at"`
	LastActive  time.Time `json:"last_active"`
	DeviceTools int       `json:"device_tools"`
}

func (m *Manager) add(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[s.id] = s
}

func (m *Manager) remove(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, s.id)
}

func (m *Manager) List() []Info {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]Info, 0, len(list))
	for _, s := range list {
		out = append(out, s.Info())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectedAt.After(out[j].ConnectedAt) })
	return out
}

func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Online reports whether a device has a live session.
func (m *Manager) Online(deviceID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.sessions {
		if s.deviceID == deviceID {
			return true
		}
	}
	return false
}

// Kick closes a session by id.
func (m *Manager) Kick(sessionID string) bool {
	m.mu.Lock()
	s := m.sessions[sessionID]
	m.mu.Unlock()
	if s == nil {
		return false
	}
	s.Close()
	return true
}

// pipeline holds the providers resolved for an agent.
type pipeline struct {
	agent *store.Agent
	asr   asr.Provider
	llm   llm.Provider
	tts   tts.Provider
}

// resolve loads the agent bound to the device (or the default agent) and builds its providers.
func (m *Manager) resolve(deviceID string) (*pipeline, error) {
	var agent *store.Agent
	if d, err := m.store.GetDevice(deviceID); err == nil && d.AgentID != 0 {
		agent, _ = m.store.GetAgent(d.AgentID)
	}
	if agent == nil {
		a, err := m.store.DefaultAgent()
		if err != nil {
			return nil, fmt.Errorf("no agent configured: %w", err)
		}
		agent = a
	}
	p := &pipeline{agent: agent}
	if pr, err := m.store.GetProvider(agent.ASRID); err == nil {
		if p.asr, err = asr.New(pr.Type, pr.Config); err != nil {
			return nil, err
		}
	}
	pr, err := m.store.GetProvider(agent.LLMID)
	if err != nil {
		return nil, fmt.Errorf("agent %q has no LLM", agent.Name)
	}
	if p.llm, err = llm.New(pr.Type, pr.Config); err != nil {
		return nil, err
	}
	if pr, err := m.store.GetProvider(agent.TTSID); err == nil {
		if p.tts, err = tts.New(pr.Type, pr.Config); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// KickDevice closes every live session of a device and returns how many were closed.
func (m *Manager) KickDevice(deviceID string) int {
	m.mu.Lock()
	var list []*Session
	for _, s := range m.sessions {
		if s.deviceID == deviceID {
			list = append(list, s)
		}
	}
	m.mu.Unlock()
	for _, s := range list {
		s.Close()
	}
	return len(list)
}
