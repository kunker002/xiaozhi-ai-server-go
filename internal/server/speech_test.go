package server

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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

// TestSpeechHasNoGaps checks that a slow TTS does not leave silent gaps between
// passages: the next passage is synthesized while the current one plays.
func TestSpeechHasNoGaps(t *testing.T) {
	const ttsDelay = 600 * time.Millisecond
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, part := range []string{
			"好的，今天天气很好，阳光明媚，气温大约二十度，非常适合出门散步或者去公园走一走。",
			"如果你打算出门，记得带上水和帽子，下午的太阳可能会有点晒，注意防晒。",
			"晚上会降温，最好再带一件薄外套，免得着凉。还有别的需要我帮忙的吗？",
		} {
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": part}}}})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	})
	mux.HandleFunc("POST /v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(ttsDelay)
		w.Write(audio.PCMToBytes(tone(24000, 1000, 440)))
	})
	ai := httptest.NewServer(mux)
	defer ai.Close()

	cfg := config.Default()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	base := ai.URL + "/v1"
	cfg.Seed = config.SeedConfig{
		Providers: []config.SeedProvider{
			{Kind: "llm", Name: "llm", Type: "openai", Config: map[string]any{"base_url": base, "model": "m"}},
			{Kind: "tts", Name: "tts", Type: "openai", Config: map[string]any{"base_url": base, "response_format": "pcm"}},
		},
		Agent: config.SeedAgent{Name: "小智", LLM: "llm", TTS: "tts"},
	}
	if err := store.Seed(st, cfg.Seed); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	hs := httptest.NewServer(New(cfg, st, session.NewManager(cfg, st, log), log, nil).Handler())
	defer hs.Close()

	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(hs.URL, "http")+"/xiaozhi/v1/?device-id=gap-test&client-id=c", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.WriteJSON(map[string]any{"type": "hello", "version": 1, "audio_params": map[string]any{"format": "pcm", "sample_rate": 16000, "channels": 1, "frame_duration": 60}})
	ws.WriteJSON(map[string]any{"type": "listen", "state": "detect", "text": "今天天气怎么样"})

	ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	var passages int
	var last time.Time
	var maxGap time.Duration
	for {
		typ, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if typ == websocket.BinaryMessage {
			now := time.Now()
			if !last.IsZero() {
				maxGap = max(maxGap, now.Sub(last))
			}
			last = now
			continue
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		if m["type"] == "tts" && m["state"] == "sentence_start" {
			passages++
		}
		if m["type"] == "tts" && m["state"] == "stop" {
			break
		}
	}
	if passages < 2 {
		t.Fatalf("expected several passages, got %d", passages)
	}
	// Frames are paced at 60 ms; a gap near the TTS delay means playback starved.
	if maxGap > 250*time.Millisecond {
		t.Fatalf("audio stalled for %v between frames (%d passages)", maxGap, passages)
	}
	t.Logf("%d passages, max gap between frames %v", passages, maxGap)
}
