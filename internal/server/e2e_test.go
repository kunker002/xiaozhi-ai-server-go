package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/audio"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/mcphub"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// mockAI serves OpenAI-compatible chat, transcription and speech endpoints.
func mockAI(t *testing.T) *httptest.Server {
	var chatCalls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []map[string]any `json:"messages"`
			Tools    []map[string]any `json:"tools"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "text/event-stream")
		n := chatCalls.Add(1)
		last := req.Messages[len(req.Messages)-1]
		content, _ := last["content"].(string)
		sse := func(parts ...string) {
			for _, part := range parts {
				b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": part}}}})
				fmt.Fprintf(w, "data: %s\n\n", b)
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
		switch {
		case content == "现在几点了":
			// The model promises to check but calls no tool; the server must nudge it.
			sse("我查一下时间，", "稍等。")
			return
		case last["role"] == "user" && strings.Contains(content, "没有调用任何工具"):
			fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"要调用工具","tool_calls":[{"index":0,"id":"call_t","type":"function","function":{"name":"get_current_time","arguments":"{}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		case last["role"] == "tool" && last["tool_call_id"] == "call_t":
			prev := req.Messages[len(req.Messages)-2]
			if prev["reasoning_content"] != "要调用工具" {
				t.Errorf("reasoning_content not sent back with the tool call: %v", prev)
			}
			sse("现在是下午三点。")
			return
		}
		if last["role"] == "user" {
			// First round: ask the device to change its volume via MCP.
			hasTool, hasExternal := false, false
			for _, tl := range req.Tools {
				switch tl["function"].(map[string]any)["name"] {
				case "self_audio_speaker_set_volume":
					hasTool = true
				case "get_weather":
					hasExternal = true
				}
			}
			if !hasTool {
				t.Errorf("device MCP tool not offered to LLM (call %d)", n)
			}
			if !hasExternal {
				t.Errorf("external MCP tool not offered to LLM (call %d)", n)
			}
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"self_audio_speaker_set_volume","arguments":""}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"volume\":50}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		for _, part := range []string{"好的😊，", "音量已经调到", "百分之五十了。", "还有什么需要吗？"} {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": part}}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	mux.HandleFunc("POST /v1/audio/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Errorf("asr: %v", err)
			return
		}
		b, _ := io.ReadAll(f)
		if pcm, rate, ok := audio.ParseWAV(b); !ok || rate != 16000 || len(pcm) < 8000 {
			t.Errorf("asr got bad wav: ok=%v rate=%d samples=%d", ok, rate, len(pcm))
		}
		w.Write([]byte(`{"text":"<|zh|><|NEUTRAL|>把音量调到一半"}`))
	})
	mux.HandleFunc("POST /v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		w.Write(audio.PCMToBytes(tone(24000, 300, 440)))
	})
	return httptest.NewServer(mux)
}

func tone(rate, ms int, freq float64) []int16 {
	n := rate * ms / 1000
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(8000 * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return out
}

func TestVoiceRoundTrip(t *testing.T) {
	ai := mockAI(t)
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
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	mcpSrv := externalMCP()
	defer mcpSrv.Close()
	ext := store.MCPServer{Name: "weather", Transport: "http", URL: mcpSrv.URL, Enabled: true}
	if err := st.SaveMCPServer(&ext); err != nil {
		t.Fatal(err)
	}
	hub := mcphub.New(st, log)
	defer hub.Close()
	hub.Reload()
	waitMCP(t, hub, st)
	sm := session.NewManager(cfg, st, log)
	sm.SetMCP(hub)
	srv := New(cfg, st, sm, log, nil)
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	// OTA
	req, _ := http.NewRequest("POST", hs.URL+"/xiaozhi/ota/", strings.NewReader(`{"application":{"version":"1.6.0"},"board":{"type":"bread-compact-wifi"}}`))
	req.Header.Set("Device-Id", "aa:bb:cc:dd:ee:ff")
	req.Header.Set("Client-Id", "c1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ota map[string]any
	json.NewDecoder(resp.Body).Decode(&ota)
	resp.Body.Close()
	wsURL, _ := ota["websocket"].(map[string]any)["url"].(string)
	if !strings.HasSuffix(wsURL, "/xiaozhi/v1/") {
		t.Fatalf("bad ota response: %v", ota)
	}

	h := http.Header{}
	h.Set("Device-Id", "aa:bb:cc:dd:ee:ff")
	h.Set("Client-Id", "c1")
	h.Set("Protocol-Version", "1")
	ws, _, err := websocket.DefaultDialer.Dial(wsURL, h)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.WriteJSON(map[string]any{"type": "hello", "version": 1, "transport": "websocket", "features": map[string]any{"mcp": true},
		"audio_params": map[string]any{"format": "opus", "sample_rate": 16000, "channels": 1, "frame_duration": 60}})

	type event struct {
		text   map[string]any
		binary []byte
	}
	events := make(chan event, 1000)
	go func() {
		for {
			typ, data, err := ws.ReadMessage()
			if err != nil {
				close(events)
				return
			}
			if typ == websocket.BinaryMessage {
				events <- event{binary: data}
				continue
			}
			var m map[string]any
			json.Unmarshal(data, &m)
			events <- event{text: m}
		}
	}()
	next := func() event {
		select {
		case e, ok := <-events:
			if !ok {
				t.Fatal("connection closed")
			}
			return e
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for server")
		}
		return event{}
	}
	hello := next().text
	if hello["type"] != "hello" || hello["session_id"] == "" {
		t.Fatalf("bad hello: %v", hello)
	}

	// Answer the MCP handshake like the firmware does.
	answerMCP := func(m map[string]any) {
		p := m["payload"].(map[string]any)
		id := p["id"]
		var result any
		switch p["method"] {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "serverInfo": map[string]any{"name": "esp32"}}
		case "tools/list":
			result = map[string]any{"tools": []any{map[string]any{
				"name": "self.audio_speaker.set_volume", "description": "Set volume",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"volume": map[string]any{"type": "integer"}}},
			}}}
		case "tools/call":
			params := p["params"].(map[string]any)
			if params["name"] != "self.audio_speaker.set_volume" {
				t.Errorf("unexpected tool call %v", params)
			}
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": "true"}}, "isError": false}
		}
		ws.WriteJSON(map[string]any{"type": "mcp", "payload": map[string]any{"jsonrpc": "2.0", "id": id, "result": result}})
	}
	for i := 0; i < 2; i++ {
		e := next()
		if e.text["type"] != "mcp" {
			t.Fatalf("expected mcp, got %v", e.text)
		}
		answerMCP(e.text)
	}

	// Speak: silence, a tone (voiced), then silence so VAD ends the utterance.
	ws.WriteJSON(map[string]any{"type": "listen", "state": "start", "mode": "auto"})
	enc, _ := audio.NewOpusEncoder(16000, 60)
	var pcm []int16
	pcm = append(pcm, make([]int16, 16000*600/1000)...)
	pcm = append(pcm, tone(16000, 1200, 300)...)
	pcm = append(pcm, make([]int16, 16000*1500/1000)...)
	frames, _ := enc.Encode(pcm)
	for _, f := range frames {
		ws.WriteMessage(websocket.BinaryMessage, f)
		time.Sleep(5 * time.Millisecond)
	}

	var got []string
	audioFrames := 0
	dec, _ := audio.NewOpusDecoder(24000)
	for {
		e := next()
		if e.binary != nil {
			if _, err := dec.Decode(e.binary); err != nil {
				t.Fatalf("server sent undecodable opus: %v", err)
			}
			audioFrames++
			continue
		}
		m := e.text
		switch m["type"] {
		case "mcp":
			answerMCP(m)
			got = append(got, "mcp:"+m["payload"].(map[string]any)["method"].(string))
			continue
		case "stt":
			got = append(got, "stt:"+m["text"].(string))
		case "llm":
			got = append(got, "llm:"+m["emotion"].(string))
		case "tts":
			s := "tts:" + m["state"].(string)
			if txt, ok := m["text"].(string); ok && m["state"] == "sentence_start" {
				s += ":" + txt
			}
			got = append(got, s)
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			break
		}
	}
	t.Logf("events: %v, audio frames: %d", got, audioFrames)
	want := []string{"stt:把音量调到一半", "tts:start", "mcp:tools/call", "llm:happy", "tts:sentence_start:好的，音量已经调到百分之五十了。", "tts:sentence_end", "tts:sentence_start:还有什么需要吗？"}
	for i, w := range want {
		if i >= len(got) || got[i] != w {
			t.Fatalf("event %d: want %q, got %v", i, w, got)
		}
	}
	// 2 sentences x 300ms at 60ms frames = 10 frames.
	if audioFrames < 10 {
		t.Fatalf("expected >=10 audio frames, got %d", audioFrames)
	}

	msgs, _ := st.ListMessages("aa:bb:cc:dd:ee:ff", 0, 10)
	if len(msgs) != 2 || msgs[0].Role != "user" || !strings.Contains(msgs[1].Content, "百分之五十") {
		t.Fatalf("unexpected history: %+v", msgs)
	}

	// Text input (wake word path) gets the configured greeting without the LLM.
	ws.WriteJSON(map[string]any{"type": "listen", "state": "detect", "text": "你好小智"})
	for {
		e := next()
		if e.text != nil && e.text["state"] == "sentence_start" {
			if e.text["text"] != cfg.Chat.Greeting {
				t.Fatalf("greeting: %v", e.text)
			}
			break
		}
	}

	// A reply that only promises to check ("我查一下，稍等") must not end the turn.
	ws.WriteJSON(map[string]any{"type": "listen", "state": "detect", "text": "现在几点了"})
	var spoken []string
	for {
		e := next()
		if e.text == nil || e.text["type"] != "tts" {
			continue
		}
		if e.text["state"] == "sentence_start" {
			spoken = append(spoken, e.text["text"].(string))
		}
		if e.text["state"] == "stop" {
			break
		}
	}
	if len(spoken) == 0 || spoken[len(spoken)-1] != "现在是下午三点。" {
		t.Fatalf("promise without a tool call was not followed up: %v", spoken)
	}
}
