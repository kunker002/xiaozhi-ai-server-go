package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/audio"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// TestPhoneUser covers user management and a push-to-talk turn from the phone page.
func TestPhoneUser(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"你好，我听到了。"}}]}`+"\n\ndata: [DONE]\n\n")
	})
	mux.HandleFunc("POST /v1/audio/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"text":"今天天气怎么样"}`))
	})
	mux.HandleFunc("POST /v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		w.Write(audio.PCMToBytes(tone(24000, 200, 440)))
	})
	ai := httptest.NewServer(mux)
	defer ai.Close()

	cfg := config.Default()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	cfg.Admin.Secret = "s"
	cfg.Server.Auth.Secret = "d"
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	base := ai.URL + "/v1"
	cfg.Seed = config.SeedConfig{
		Providers: []config.SeedProvider{
			{Kind: "llm", Name: "llm", Type: "openai", Config: map[string]any{"base_url": base, "model": "m"}},
			{Kind: "asr", Name: "asr", Type: "openai", Config: map[string]any{"base_url": base}},
			{Kind: "tts", Name: "tts", Type: "openai", Config: map[string]any{"base_url": base, "response_format": "pcm"}},
		},
		Agent: config.SeedAgent{Name: "小智", SystemPrompt: "你是小智", LLM: "llm", ASR: "asr", TTS: "tts"},
	}
	if err := store.Seed(st, cfg.Seed); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hs := httptest.NewServer(New(cfg, st, session.NewManager(cfg, st, log), log, nil).Handler())
	defer hs.Close()

	call := func(method, path, token string, body any, out any) int {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, hs.URL+path, rd)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if out != nil {
			json.NewDecoder(resp.Body).Decode(out)
		}
		return resp.StatusCode
	}

	var login struct{ Token string }
	call("POST", "/api/login", "", map[string]string{"username": cfg.Admin.Username, "password": cfg.Admin.Password}, &login)
	admin := login.Token

	// Admin creates a user; duplicates and weak passwords are refused.
	var u struct {
		ID      int64 `json:"id"`
		Enabled bool  `json:"enabled"`
	}
	if code := call("POST", "/api/users", admin, map[string]any{"username": "alice", "password": "secret1", "nickname": "Alice"}, &u); code != 200 || u.ID == 0 || !u.Enabled {
		t.Fatalf("create user: %d %+v", code, u)
	}
	if code := call("POST", "/api/users", admin, map[string]any{"username": "ALICE", "password": "secret1"}, nil); code != http.StatusConflict {
		t.Fatalf("duplicate user: %d", code)
	}
	if code := call("POST", "/api/users", admin, map[string]any{"username": "bob", "password": "123"}, nil); code != http.StatusBadRequest {
		t.Fatalf("weak password: %d", code)
	}

	// User login; user tokens cannot reach the admin API.
	var ul struct{ Token string }
	if code := call("POST", "/api/user/login", "", map[string]string{"username": "alice", "password": "wrong"}, nil); code != http.StatusUnauthorized {
		t.Fatalf("bad password: %d", code)
	}
	call("POST", "/api/user/login", "", map[string]string{"username": "alice", "password": "secret1"}, &ul)
	if ul.Token == "" {
		t.Fatal("user login failed")
	}
	if code := call("GET", "/api/users", ul.Token, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("user token reached admin API: %d", code)
	}
	if code := call("GET", "/api/user/me", admin, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("admin token reached user API: %d", code)
	}

	// The reserved device id is refused by OTA and without a token.
	devID := fmt.Sprintf("user-%d", u.ID)
	req, _ := http.NewRequest("POST", hs.URL+"/xiaozhi/ota/", strings.NewReader(`{}`))
	req.Header.Set("Device-Id", devID)
	if resp, _ := http.DefaultClient.Do(req); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("OTA for user device: %d", resp.StatusCode)
	}
	wsBase := "ws" + strings.TrimPrefix(hs.URL, "http") + "/xiaozhi/v1/"
	if _, resp, err := websocket.DefaultDialer.Dial(wsBase+"?device-id="+devID+"&client-id=x", nil); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("user device connected without token")
	}

	// Push-to-talk over the WebSocket with the issued credentials.
	var vc struct {
		DeviceID string `json:"device_id"`
		ClientID string `json:"client_id"`
		Token    string `json:"token"`
	}
	call("GET", "/api/user/voice-client", ul.Token, nil, &vc)
	q := url.Values{"device-id": {vc.DeviceID}, "client-id": {vc.ClientID}, "authorization": {"Bearer " + vc.Token}}
	ws, _, err := websocket.DefaultDialer.Dial(wsBase+"?"+q.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.WriteJSON(map[string]any{"type": "hello", "version": 1, "audio_params": map[string]any{"format": "pcm", "sample_rate": 16000, "channels": 1, "frame_duration": 60}})
	ws.WriteJSON(map[string]any{"type": "listen", "state": "start", "mode": "manual"})
	ws.WriteMessage(websocket.BinaryMessage, audio.PCMToBytes(tone(16000, 800, 300)))
	ws.WriteJSON(map[string]any{"type": "listen", "state": "stop"})
	ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var got []string
	for {
		typ, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v (got %v)", err, got)
		}
		if typ != websocket.TextMessage {
			continue
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		if m["type"] == "stt" {
			got = append(got, "stt:"+m["text"].(string))
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			break
		}
	}
	if len(got) != 1 || got[0] != "stt:今天天气怎么样" {
		t.Fatalf("events: %v", got)
	}

	var msgs []store.Message
	call("GET", "/api/user/messages", ul.Token, nil, &msgs)
	if len(msgs) != 2 || msgs[0].DeviceID != devID {
		t.Fatalf("history: %+v", msgs)
	}
	if d, err := st.GetDevice(devID); err != nil || !strings.Contains(d.Alias, "Alice") {
		t.Fatalf("user device not registered: %+v %v", d, err)
	}

	// Disabling the user ends the session and blocks the token.
	if code := call("PUT", fmt.Sprintf("/api/users/%d", u.ID), admin, map[string]any{"username": "alice", "enabled": false}, nil); code != 200 {
		t.Fatalf("disable: %d", code)
	}
	if _, _, err := ws.ReadMessage(); err == nil {
		t.Fatal("session not closed after disabling user")
	}
	if code := call("GET", "/api/user/me", ul.Token, nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("disabled user still authorized: %d", code)
	}
	if code := call("DELETE", fmt.Sprintf("/api/users/%d", u.ID), admin, nil, nil); code != http.StatusNoContent {
		t.Fatalf("delete: %d", code)
	}
	if _, err := st.GetDevice(devID); err == nil {
		t.Fatal("user device not removed")
	}
}
