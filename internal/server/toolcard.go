package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// handleToolRefresh re-runs a read-only external MCP tool so the talk page and the
// console can refresh a tool card (for example a drone dashboard) while it is open.
// Tools that change anything are refused: only the server's read-only hint lets one through.
func (s *Server) handleToolRefresh(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tool string          `json:"tool"`
		Args json.RawMessage `json:"args"`
	}
	if !decode(w, r, &in) {
		return
	}
	hub := s.sessions.MCP()
	if hub == nil || strings.TrimSpace(in.Tool) == "" {
		writeErr(w, http.StatusBadRequest, "unknown tool")
		return
	}
	args := strings.TrimSpace(string(in.Args))
	if args == "" || args == "null" {
		args = "{}"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	out, err := hub.CallReadOnly(ctx, in.Tool, args)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	out = strings.TrimSpace(out)
	if json.Valid([]byte(out)) {
		writeJSON(w, http.StatusOK, map[string]json.RawMessage{"result": json.RawMessage(out)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"result": out})
}
