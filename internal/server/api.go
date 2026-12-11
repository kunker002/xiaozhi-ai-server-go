package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/asr"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/llm"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/tts"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

type ctxKey struct{}

func (s *Server) requireAdmin(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		user, ok := s.admin.VerifyAdmin(token)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, user)))
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func storeErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	writeErr(w, http.StatusInternalServerError, err.Error())
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

// ---- auth ----

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &req) {
		return
	}
	userOK := subtle.ConstantTimeCompare([]byte(req.Username), []byte(s.cfg.Admin.Username)) == 1
	passOK := subtle.ConstantTimeCompare([]byte(req.Password), []byte(s.cfg.Admin.Password)) == 1
	if !userOK || !passOK {
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, "用户名或密码错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": s.admin.AdminToken(req.Username), "username": req.Username})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"username": r.Context().Value(ctxKey{})})
}

// ---- stats ----

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats()
	if err != nil {
		storeErr(w, err)
		return
	}
	daily, err := s.store.DailyMessageCounts(7)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"online":       s.sessions.Count(),
		"totals":       st,
		"daily":        daily,
		"websocket":    s.websocketURL(r),
		"ota":          otaURL(r),
		"auth_enabled": s.cfg.Server.Auth.Enabled,
	})
}

func otaURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host + "/xiaozhi/ota/"
}

// ---- providers ----

var providerTypes = map[string][]string{"asr": {"openai"}, "llm": {"openai"}, "tts": {"openai"}}

func validateProvider(p *store.Provider) error {
	types, ok := providerTypes[p.Kind]
	if !ok {
		return errors.New("kind must be asr, llm or tts")
	}
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("name is required")
	}
	if p.Type == "" {
		p.Type = types[0]
	}
	var err error
	switch p.Kind {
	case "asr":
		_, err = asr.New(p.Type, p.Config)
	case "llm":
		_, err = llm.New(p.Type, p.Config)
	case "tts":
		_, err = tts.New(p.Type, p.Config)
	}
	return err
}

func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListProviders(r.URL.Query().Get("kind"))
	if err != nil {
		storeErr(w, err)
		return
	}
	for i := range list {
		list[i].Config = maskSecrets(list[i].Config)
	}
	writeJSON(w, http.StatusOK, list)
}

const secretMask = "••••••"

// maskSecrets hides API keys in responses; saving the mask keeps the stored value.
func maskSecrets(cfg map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range cfg {
		if isSecretKey(k) {
			if sv, _ := v.(string); sv != "" {
				out[k] = secretMask
				continue
			}
		}
		out[k] = v
	}
	return out
}

func isSecretKey(k string) bool {
	k = strings.ToLower(k)
	return strings.Contains(k, "key") || strings.Contains(k, "secret") || strings.Contains(k, "token")
}

func (s *Server) handleSaveProvider(w http.ResponseWriter, r *http.Request) {
	var p store.Provider
	if !decode(w, r, &p) {
		return
	}
	p.ID = pathID(r)
	if p.ID != 0 {
		old, err := s.store.GetProvider(p.ID)
		if err != nil {
			storeErr(w, err)
			return
		}
		for k, v := range p.Config {
			if v == secretMask {
				p.Config[k] = old.Config[k]
			}
		}
	}
	if err := validateProvider(&p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveProvider(&p); err != nil {
		storeErr(w, err)
		return
	}
	p.Config = maskSecrets(p.Config)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProvider(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	agents, _ := s.store.ListAgents()
	for _, a := range agents {
		if a.ASRID == id || a.LLMID == id || a.TTSID == id {
			writeErr(w, http.StatusConflict, "模型配置正在被智能体「"+a.Name+"」使用")
			return
		}
	}
	if err := s.store.DeleteProvider(id); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleTestConnection runs a provider once with sample input.
func (s *Server) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID int64 `json:"id"`
	}
	if !decode(w, r, &req) {
		return
	}
	p, err := s.store.GetProvider(req.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	start := time.Now()
	result := ""
	switch p.Kind {
	case "llm":
		var prov llm.Provider
		if prov, err = llm.New(p.Type, p.Config); err == nil {
			var b strings.Builder
			for d := range prov.Stream(ctx, []llm.Message{{Role: "user", Content: "用一句话介绍你自己"}}, nil) {
				if d.Err != nil {
					err = d.Err
					break
				}
				b.WriteString(d.Content)
			}
			result = b.String()
		}
	case "tts":
		var prov tts.Provider
		if prov, err = tts.New(p.Type, p.Config); err == nil {
			samples := 0
			err = prov.Synthesize(ctx, "你好，我是小智。", "", func(pcm []int16) error { samples += len(pcm); return nil })
			result = strconv.Itoa(samples*1000/prov.SampleRate()) + " ms 音频"
		}
	case "asr":
		var prov asr.Provider
		if prov, err = asr.New(p.Type, p.Config); err == nil {
			// One second of silence: checks connectivity and credentials.
			_, err = prov.Transcribe(ctx, make([]int16, 16000), 16000)
			result = "连接正常"
		}
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "took_ms": time.Since(start).Milliseconds()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": result, "took_ms": time.Since(start).Milliseconds()})
}

// ---- agents ----

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListAgents()
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleSaveAgent(w http.ResponseWriter, r *http.Request) {
	var a store.Agent
	if !decode(w, r, &a) {
		return
	}
	a.ID = pathID(r)
	if strings.TrimSpace(a.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	if a.LLMID == 0 {
		writeErr(w, http.StatusBadRequest, "请选择大语言模型")
		return
	}
	if err := s.store.SaveAgent(&a); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a)
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteAgent(pathID(r)); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- devices ----

type deviceView struct {
	store.Device
	Online bool `json:"online"`
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDevices()
	if err != nil {
		storeErr(w, err)
		return
	}
	out := make([]deviceView, len(list))
	for i, d := range list {
		out[i] = deviceView{Device: d, Online: s.sessions.Online(d.DeviceID)}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Alias   string `json:"alias"`
		AgentID int64  `json:"agent_id"`
	}
	if !decode(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := s.store.UpdateDevice(id, req.Alias, req.AgentID); err != nil {
		storeErr(w, err)
		return
	}
	// A user's virtual device follows the user's agent: keep both in sync.
	if uid, err := strconv.ParseInt(strings.TrimPrefix(id, store.UserDevicePrefix), 10, 64); err == nil && strings.HasPrefix(id, store.UserDevicePrefix) {
		if u, err := s.store.GetUser(uid); err == nil && u.AgentID != req.AgentID {
			u.AgentID, u.PasswordHash = req.AgentID, ""
			s.store.SaveUser(u)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteDevice(r.PathValue("id")); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- sessions ----

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.sessions.List())
}

func (s *Server) handleKickSession(w http.ResponseWriter, r *http.Request) {
	if !s.sessions.Kick(r.PathValue("id")) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- messages ----

func (s *Server) handleListMessages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	list, err := s.store.ListMessages(q.Get("device_id"), before, limit)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDeleteMessages(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("device_id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "device_id is required")
		return
	}
	if err := s.store.DeleteMessages(id); err != nil {
		storeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ---- browser test client ----

// handleTestClient issues device credentials for the console's browser test page.
func (s *Server) handleTestClient(w http.ResponseWriter, r *http.Request) {
	deviceID := r.URL.Query().Get("device_id")
	if deviceID == "" {
		deviceID = "web-test"
	}
	clientID := uuid.NewString()
	token := ""
	if s.cfg.Server.Auth.Enabled {
		token = s.device.DeviceToken(clientID, deviceID)
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"device_id": deviceID, "client_id": clientID, "token": token, "websocket": s.websocketURL(r),
	})
}
