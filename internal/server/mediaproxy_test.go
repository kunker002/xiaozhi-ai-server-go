package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

func TestMediaProxy(t *testing.T) {
	photo := bytes.Repeat([]byte("JPEGDATA"), 1000)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/a.jpg":
			http.ServeContent(w, r, "a.jpg", time.Time{}, bytes.NewReader(photo))
		case "/live/s.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n#EXTINF:2,\nseg0.ts\n#EXTINF:2,\nhttp://localhost:1/live/seg1.ts\n")
		case "/live/seg0.ts":
			io.WriteString(w, "TS")
		default:
			http.NotFound(w, r)
		}
	}))
	defer origin.Close()

	cfg := config.Default()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	cfg.Admin.Secret = "s"
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	photoURL := origin.URL + "/media/a.jpg?x=1&y=2"
	liveURL := origin.URL + "/live/s.m3u8"
	card, _ := json.Marshal(map[string]any{"type": "tool_card", "result": map[string]any{
		"media": []any{map[string]any{"url": photoURL}}, "play_urls": map[string]string{"hls": liveURL}}})
	st.AddMessage(&store.Message{DeviceID: "user-1", Role: "card", Content: string(card)})

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(cfg, st, session.NewManager(cfg, st, log), log, nil)
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()
	admin := srv.admin.AdminToken("admin")

	sign := func(urls ...string) map[string]string {
		b, _ := json.Marshal(map[string]any{"urls": urls})
		req, _ := http.NewRequest("POST", hs.URL+"/api/media-sign", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+admin)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct{ URLs map[string]string }
		json.NewDecoder(resp.Body).Decode(&out)
		return out.URLs
	}
	get := func(path string, hdr ...string) (*http.Response, string) {
		req, _ := http.NewRequest("GET", hs.URL+path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}

	signed := sign(photoURL, liveURL, origin.URL+"/secret")
	if len(signed) != 2 || signed[origin.URL+"/secret"] != "" {
		t.Fatalf("signed = %v; only card URLs may be signed", signed)
	}
	if resp, body := get(signed[photoURL]); resp.StatusCode != 200 || body != string(photo) {
		t.Errorf("photo = %d (%d bytes)", resp.StatusCode, len(body))
	}
	if resp, body := get(signed[photoURL], "Range", "bytes=0-7"); resp.StatusCode != 206 || body != "JPEGDATA" {
		t.Errorf("range = %d %q", resp.StatusCode, body)
	}
	if resp, _ := get(strings.Replace(signed[photoURL], "s=", "s=x", 1)); resp.StatusCode != 403 {
		t.Errorf("tampered signature = %d", resp.StatusCode)
	}
	resp, playlist := get(signed[liveURL])
	if resp.StatusCode != 200 || strings.Contains(playlist, "\nseg0.ts\n") || !strings.Contains(playlist, `URI="/api/media-proxy?`) {
		t.Fatalf("playlist not rewritten: %q", playlist)
	}
	// Native HLS players ask for a byte range; the playlist must still come back whole and rewritten.
	if _, again := get(signed[liveURL], "Range", "bytes=0-"); again != playlist[:len(again)] || !strings.Contains(again, "/api/media-proxy?") {
		t.Errorf("ranged playlist not rewritten: %q", again)
	}
	// An absolute localhost segment is moved to the playlist's host (here also 127.0.0.1, so unchanged).
	if !strings.Contains(playlist, "seg1.ts") {
		t.Errorf("absolute segment dropped: %q", playlist)
	}
	var seg string
	for _, l := range strings.Split(playlist, "\n") {
		if strings.HasPrefix(l, "/api/media-proxy") && strings.Contains(l, "seg0.ts") {
			seg = l
		}
	}
	if resp, body := get(seg); resp.StatusCode != 200 || body != "TS" {
		t.Errorf("segment = %d %q", resp.StatusCode, body)
	}
}
