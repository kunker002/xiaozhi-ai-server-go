// Package server wires HTTP routes: the device WebSocket, OTA, the manager API and the web console.
package server

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/auth"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

type Server struct {
	cfg      *config.Config
	store    *store.Store
	sessions *session.Manager
	log      *slog.Logger
	device   *auth.Signer
	admin    *auth.Signer
	web      fs.FS
	upgrader websocket.Upgrader
	kaggle   *kaggleManager
	ssh      *sshManager
}

func New(cfg *config.Config, st *store.Store, sm *session.Manager, log *slog.Logger, web fs.FS) *Server {
	s := &Server{
		cfg: cfg, store: st, sessions: sm, log: log, web: web,
		device:   auth.NewSigner(cfg.Server.Auth.Secret, time.Duration(cfg.Server.Auth.ExpireSeconds)*time.Second),
		admin:    auth.NewSigner(cfg.Admin.Secret, 7*24*time.Hour),
		upgrader: websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 4096, CheckOrigin: func(*http.Request) bool { return true }},
	}
	s.kaggle = newKaggleManager(s)
	s.kaggle.resume()
	s.ssh = newSSHManager(s)
	s.ssh.resume()
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// Device endpoints.
	mux.HandleFunc("/xiaozhi/v1/", s.handleWS)
	mux.HandleFunc("GET /xiaozhi/ota/", s.handleOTAStatus)
	mux.HandleFunc("POST /xiaozhi/ota/", s.handleOTA)
	mux.HandleFunc("GET /xiaozhi/ota/download/{file}", s.handleFirmwareDownload)

	// Manager API.
	mux.HandleFunc("POST /api/login", s.handleLogin)
	api := http.NewServeMux()
	api.HandleFunc("GET /api/me", s.handleMe)
	api.HandleFunc("GET /api/stats", s.handleStats)
	api.HandleFunc("GET /api/providers", s.handleListProviders)
	api.HandleFunc("POST /api/providers", s.handleSaveProvider)
	api.HandleFunc("PUT /api/providers/{id}", s.handleSaveProvider)
	api.HandleFunc("DELETE /api/providers/{id}", s.handleDeleteProvider)
	api.HandleFunc("GET /api/agents", s.handleListAgents)
	api.HandleFunc("POST /api/agents", s.handleSaveAgent)
	api.HandleFunc("PUT /api/agents/{id}", s.handleSaveAgent)
	api.HandleFunc("DELETE /api/agents/{id}", s.handleDeleteAgent)
	api.HandleFunc("GET /api/devices", s.handleListDevices)
	api.HandleFunc("PUT /api/devices/{id}", s.handleUpdateDevice)
	api.HandleFunc("DELETE /api/devices/{id}", s.handleDeleteDevice)
	api.HandleFunc("GET /api/sessions", s.handleListSessions)
	api.HandleFunc("DELETE /api/sessions/{id}", s.handleKickSession)
	api.HandleFunc("GET /api/messages", s.handleListMessages)
	api.HandleFunc("DELETE /api/messages", s.handleDeleteMessages)
	api.HandleFunc("POST /api/test-connection", s.handleTestConnection)
	api.HandleFunc("GET /api/mcp-servers", s.handleListMCPServers)
	api.HandleFunc("POST /api/mcp-servers", s.handleSaveMCPServer)
	api.HandleFunc("PUT /api/mcp-servers/{id}", s.handleSaveMCPServer)
	api.HandleFunc("DELETE /api/mcp-servers/{id}", s.handleDeleteMCPServer)
	api.HandleFunc("POST /api/mcp-servers/{id}/reconnect", s.handleReconnectMCPServer)
	api.HandleFunc("POST /api/mcp-servers/test", s.handleTestMCPServer)
	api.HandleFunc("POST /api/mcp-servers/import", s.handleImportMCPServers)
	api.HandleFunc("GET /api/test-client", s.handleTestClient)
	api.HandleFunc("POST /api/tool-refresh", s.handleToolRefresh)
	api.HandleFunc("POST /api/media-sign", s.handleMediaSign)
	api.HandleFunc("GET /api/kaggle", s.handleGetKaggle)
	api.HandleFunc("PUT /api/kaggle", s.handleSaveKaggle)
	api.HandleFunc("POST /api/kaggle/test", s.handleTestKaggle)
	api.HandleFunc("POST /api/kaggle/start", s.handleStartKaggle)
	api.HandleFunc("POST /api/kaggle/stop", s.handleStopKaggle)
	api.HandleFunc("POST /api/kaggle/reset", s.handleResetKaggle)
	api.HandleFunc("GET /api/ssh-speech", s.handleGetSSHSpeech)
	api.HandleFunc("PUT /api/ssh-speech", s.handleSaveSSHSpeech)
	api.HandleFunc("POST /api/ssh-speech/test", s.handleTestSSHSpeech)
	api.HandleFunc("POST /api/ssh-speech/start", s.handleStartSSHSpeech)
	api.HandleFunc("POST /api/ssh-speech/stop", s.handleStopSSHSpeech)
	api.HandleFunc("POST /api/ssh-speech/reset", s.handleResetSSHSpeech)
	api.HandleFunc("GET /api/ssh-speech/metrics", s.handleSSHMetrics)
	api.HandleFunc("DELETE /api/ssh-speech/metrics", s.handleClearSSHMetrics)
	api.HandleFunc("GET /api/users", s.handleListUsers)
	api.HandleFunc("POST /api/users", s.handleSaveUser)
	api.HandleFunc("PUT /api/users/{id}", s.handleSaveUser)
	api.HandleFunc("DELETE /api/users/{id}", s.handleDeleteUser)
	mux.Handle("/api/", s.requireAdmin(api))
	// Signed links: the signature is the credential, so <img> and <video> can use them.
	mux.HandleFunc("GET /api/media-proxy", s.handleMediaProxy)
	mux.HandleFunc("HEAD /api/media-proxy", s.handleMediaProxy)

	// App user API (phone voice chat at /talk).
	mux.HandleFunc("POST /api/user/login", s.handleUserLogin)
	user := http.NewServeMux()
	user.HandleFunc("GET /api/user/me", s.handleUserMe)
	user.HandleFunc("POST /api/user/password", s.handleUserPassword)
	user.HandleFunc("GET /api/user/voice-client", s.handleUserVoiceClient)
	user.HandleFunc("GET /api/user/messages", s.handleUserMessages)
	user.HandleFunc("DELETE /api/user/messages", s.handleUserClearMessages)
	user.HandleFunc("POST /api/user/tool-refresh", s.handleToolRefresh)
	user.HandleFunc("POST /api/user/media-sign", s.handleUserMediaSign)
	mux.Handle("/api/user/", s.requireUser(user))

	// Web console (single-page app).
	mux.HandleFunc("/", s.handleWeb)
	return logRequests(s.log, mux)
}

// ---- helpers ----

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func logRequests(log *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h.ServeHTTP(w, r)
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/xiaozhi/ota") {
			log.Debug("http", "method", r.Method, "path", r.URL.Path, "took", time.Since(start).Round(time.Millisecond))
		}
	})
}

func headerOrQuery(r *http.Request, keys ...string) string {
	for _, k := range keys {
		if v := r.Header.Get(k); v != "" {
			return v
		}
	}
	q := r.URL.Query()
	for _, k := range keys {
		if v := q.Get(strings.ToLower(k)); v != "" {
			return v
		}
	}
	return ""
}

func clientIP(r *http.Request) string {
	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		return strings.TrimSpace(strings.Split(v, ",")[0])
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// ---- device WebSocket ----

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	deviceID := headerOrQuery(r, "Device-Id", "device-id")
	clientID := headerOrQuery(r, "Client-Id", "client-id")
	if deviceID == "" {
		http.Error(w, "missing Device-Id", http.StatusBadRequest)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		w.Write([]byte("Server is running. Connect with a WebSocket client.\n"))
		return
	}
	if strings.HasPrefix(deviceID, store.UserDevicePrefix) {
		if !s.userDeviceAllowed(r, deviceID, clientID) {
			s.log.Warn("user device auth failed", "device", deviceID)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	} else if s.cfg.Server.Auth.Enabled && !contains(s.cfg.Server.Auth.AllowedDevices, deviceID) {
		token := strings.TrimSpace(strings.TrimPrefix(headerOrQuery(r, "Authorization", "authorization", "token"), "Bearer "))
		if !s.device.VerifyDevice(token, clientID, deviceID) {
			s.log.Warn("device auth failed", "device", deviceID)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	version, _ := strconv.Atoi(headerOrQuery(r, "Protocol-Version", "protocol-version"))
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.sessions.Serve(ws, session.Params{DeviceID: deviceID, ClientID: clientID, ProtocolVersion: version, RemoteAddr: clientIP(r)})
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}

// ---- OTA ----

func (s *Server) websocketURL(r *http.Request) string {
	if s.cfg.Server.WebsocketURL != "" {
		return s.cfg.Server.WebsocketURL
	}
	scheme := "ws"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "wss"
	}
	return scheme + "://" + r.Host + "/xiaozhi/v1/"
}

func (s *Server) handleOTAStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("OTA接口运行正常，向设备发送的websocket地址是：" + s.websocketURL(r) + "\n"))
}

func (s *Server) handleOTA(w http.ResponseWriter, r *http.Request) {
	deviceID := headerOrQuery(r, "Device-Id", "device-id")
	clientID := headerOrQuery(r, "Client-Id", "client-id")
	var body struct {
		MacAddress  string `json:"mac_address"`
		Application struct {
			Version string `json:"version"`
		} `json:"application"`
		Board struct {
			Type string `json:"type"`
			Name string `json:"name"`
		} `json:"board"`
		Model string `json:"model"`
	}
	json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body)
	if deviceID == "" {
		deviceID = body.MacAddress
	}
	if deviceID == "" {
		writeErr(w, http.StatusBadRequest, "missing Device-Id")
		return
	}
	if strings.HasPrefix(deviceID, store.UserDevicePrefix) {
		// Reserved for app users; their tokens come from /api/user/voice-client.
		writeErr(w, http.StatusForbidden, "reserved Device-Id")
		return
	}
	board := body.Board.Type
	if board == "" {
		board = body.Model
	}
	version := body.Application.Version
	if version == "" {
		version = "0.0.0"
	}
	s.store.TouchDevice(deviceID, clientID, board, body.Application.Version)

	token := ""
	if s.cfg.Server.Auth.Enabled {
		token = s.device.DeviceToken(clientID, deviceID)
	}
	resp := map[string]any{
		"server_time": map[string]any{
			"timestamp":       time.Now().UnixMilli(),
			"timezone_offset": s.cfg.Server.TimezoneOffset * 60,
		},
		"firmware":  map[string]any{"version": version, "url": ""},
		"websocket": map[string]any{"url": s.websocketURL(r), "token": token},
	}
	if v, file := s.latestFirmware(board, version); file != "" {
		scheme := "http"
		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			scheme = "https"
		}
		resp["firmware"] = map[string]any{"version": v, "url": scheme + "://" + r.Host + "/xiaozhi/ota/download/" + file}
	}
	writeJSON(w, http.StatusOK, resp)
}

// latestFirmware finds <board>_<version>.bin newer than current in the firmware directory.
func (s *Server) latestFirmware(board, current string) (string, string) {
	if board == "" || s.cfg.Server.FirmwareDir == "" {
		return "", ""
	}
	entries, err := os.ReadDir(s.cfg.Server.FirmwareDir)
	if err != nil {
		return "", ""
	}
	type fw struct{ version, file string }
	var list []fw
	prefix := board + "_"
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, ".bin") {
			continue
		}
		v := strings.TrimSuffix(strings.TrimPrefix(name, prefix), ".bin")
		if compareVersion(v, current) > 0 {
			list = append(list, fw{v, name})
		}
	}
	if len(list) == 0 {
		return "", ""
	}
	sort.Slice(list, func(i, j int) bool { return compareVersion(list[i].version, list[j].version) > 0 })
	return list[0].version, list[0].file
}

func compareVersion(a, b string) int {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			if x > y {
				return 1
			}
			return -1
		}
	}
	return 0
}

func (s *Server) handleFirmwareDownload(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(r.PathValue("file"))
	if !strings.HasSuffix(name, ".bin") {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(s.cfg.Server.FirmwareDir, name))
}

// ---- web console ----

func (s *Server) handleWeb(w http.ResponseWriter, r *http.Request) {
	if s.web == nil {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p != "" {
		if f, err := s.web.Open(p); err == nil {
			st, _ := f.Stat()
			f.Close()
			if st != nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				http.FileServerFS(s.web).ServeHTTP(w, r)
				return
			}
		}
	}
	// SPA fallback.
	data, err := fs.ReadFile(s.web, "index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("xiaozhi-ai-server-go is running. The web console has not been built: run `make web`.\n"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(data)
}
