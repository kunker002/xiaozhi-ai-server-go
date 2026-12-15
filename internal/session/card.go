package session

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/mediaurl"
)

// Tool cards: when a web client (the talk page or the console playground) says
// features.tool_cards in its hello, the result of a tool call that has something
// to show (a live stream, device telemetry, photos or videos) is sent to it as
// {"type":"tool_card", ...} and kept in the history with role "card". The client
// decides how to draw it; the server only picks which results are worth a card.

// maxCardBytes caps a card so a huge tool result never floods the socket or the history.
const maxCardBytes = 256 << 10

var mediaURL = regexp.MustCompile(`(?i)https?://[^"\s]+?\.(jpe?g|png|webp|gif|mp4|mov|m4v|m3u8|flv)\b`)

// cardWorthy reports whether a JSON tool result has something a client can show.
func cardWorthy(result string) bool {
	return strings.Contains(result, `"play_urls"`) ||
		strings.Contains(result, `"summary"`) ||
		mediaURL.MatchString(result)
}

// ToolCard is one tool result shown in the conversation.
type ToolCard struct {
	Type string `json:"type"`
	// Tool is the function name, as the client must send it to re-run the tool.
	Tool  string `json:"tool"`
	Title string `json:"title,omitempty"`
	// Refreshable means the tool is read-only, so the client may re-run it.
	Refreshable bool            `json:"refreshable"`
	Args        json.RawMessage `json:"args"`
	Result      json.RawMessage `json:"result"`
	At          int64           `json:"at"`
}

// toolCard builds the card for a tool result, or returns nil if there is nothing to show.
func (s *Session) toolCard(name, args, result string) *ToolCard {
	result = strings.TrimSpace(result)
	if len(result) > maxCardBytes || !json.Valid([]byte(result)) || !cardWorthy(result) {
		return nil
	}
	a := json.RawMessage("{}")
	if t := strings.TrimSpace(args); t != "" && json.Valid([]byte(t)) {
		a = json.RawMessage(t)
	}
	c := &ToolCard{Type: "tool_card", Tool: name, Args: a, Result: json.RawMessage(result), At: time.Now().UnixMilli()}
	if s.m.mcp != nil {
		c.Title, c.Refreshable, _ = s.m.mcp.ToolMeta(name)
		// 127.0.0.1 in an external server's result means that server's machine.
		c.Result = json.RawMessage(mediaurl.RewriteJSON(result, s.m.mcp.ToolHost(name)))
	}
	return c
}

// emitToolCard sends a card for a tool result to clients that asked for cards and saves it.
func (s *Session) emitToolCard(name, args, result string) {
	if v, _ := s.features["tool_cards"].(bool); !v {
		return
	}
	c := s.toolCard(name, args, result)
	if c == nil {
		return
	}
	b, err := json.Marshal(c)
	if err != nil {
		return
	}
	s.sendJSON(c)
	s.saveMessage("card", string(b))
}
