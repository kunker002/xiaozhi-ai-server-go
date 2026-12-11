package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/kaggle"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// TestKaggleService drives the console flow against a fake Kaggle API and a fake notebook:
// save settings, push the notebook, pick up the ngrok URL from the log, configure the
// providers and the default agent, then stop the notebook.
func TestKaggleService(t *testing.T) {
	var mu sync.Mutex
	status := "QUEUED"
	var pushed kaggle.SaveKernelRequest
	var pushAuth string
	shutdown := ""
	healthy := false         // models loaded
	stopStatus := "COMPLETE" // what Kaggle reports after a stop

	// Fake notebook gateway behind "ngrok".
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			mu.Lock()
			fmt.Fprintf(w, `{"ok":%v,"asr":null,"tts":null}`, healthy)
			mu.Unlock()
		case "/admin/shutdown":
			mu.Lock()
			shutdown = r.Header.Get("Authorization")
			status = stopStatus
			mu.Unlock()
			w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gw.Close()

	// Fake Kaggle API.
	kmux := http.NewServeMux()
	kmux.HandleFunc("POST /v1/kernels.KernelsApiService/SaveKernel", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		json.NewDecoder(r.Body).Decode(&pushed)
		u, p, _ := r.BasicAuth()
		pushAuth = u + ":" + p
		status = "RUNNING"
		w.Write([]byte(`{"ref":"/code/alice/xiaozhi-speech","url":"https://www.kaggle.com/code/alice/xiaozhi-speech","versionNumber":3}`))
	})
	kmux.HandleFunc("POST /v1/kernels.KernelsApiService/GetKernelSessionStatus", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if status == "DENIED" { // what Kaggle answers once the notebook is deleted
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"error":{"code":403,"message":"Permission 'kernels.get' was denied","status":"PERMISSION_DENIED"}}`))
			return
		}
		fmt.Fprintf(w, `{"status":%q}`, status)
	})
	kmux.HandleFunc("POST /v1/kernels.KernelsApiService/GetAcceleratorQuotaStatistics", func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "alice" || p != "kaggle-key" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"code":401,"message":"Unauthenticated"}`))
			return
		}
		w.Write([]byte(`{"quotaRefreshTime":"2026-12-12T00:00:00Z","gpuQuota":{"timeUsed":"5400s","totalTimeAllowed":"108000s"}}`))
	})
	kmux.HandleFunc("GET /v1/kernels/logs/stream/alice/xiaozhi-speech", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, l := range []string{"安装依赖...", "✓ asr ready", "XIAOZHI_PUBLIC_URL=" + gw.URL + "/v1\n在小智服务端的 ASR / TTS 配置里填写："} {
			b, _ := json.Marshal(map[string]string{"stream_name": "stdout", "data": l})
			fmt.Fprintf(w, "data: %s\n\n", b)
		}
		fmt.Fprint(w, "data: END_OF_LOG\n\n")
	})
	kapi := httptest.NewServer(kmux)
	defer kapi.Close()

	cfg := config.Default()
	cfg.Database.Path = filepath.Join(t.TempDir(), "test.db")
	cfg.Admin.Secret = "s"
	st, err := store.Open(cfg.Database.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg.Seed = config.SeedConfig{
		Providers: []config.SeedProvider{{Kind: "llm", Name: "llm", Type: "openai", Config: map[string]any{"base_url": "http://x/v1"}}},
		Agent:     config.SeedAgent{Name: "小智", LLM: "llm"},
	}
	if err := store.Seed(st, cfg.Seed); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := New(cfg, st, session.NewManager(cfg, st, log), log, nil)
	srv.kaggle.newCli = func(u, k string) *kaggle.Client {
		c := kaggle.NewClient(u, k)
		c.BaseURL = kapi.URL + "/v1"
		return c
	}
	srv.kaggle.health = gw.Client()
	srv.kaggle.poll = 50 * time.Millisecond
	hs := httptest.NewServer(srv.Handler())
	defer hs.Close()

	call := func(method, path, token string, body any, out any) int {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, hs.URL+path, rd)
		req.Header.Set("Authorization", "Bearer "+token)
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
	tok := login.Token

	// Starting without settings is refused.
	if code := call("POST", "/api/kaggle/start", tok, nil, nil); code != http.StatusBadRequest {
		t.Fatalf("start without settings: %d", code)
	}

	// Wrong key fails the test; the right one reports the quota.
	var test struct {
		OK    bool          `json:"ok"`
		Error string        `json:"error"`
		Quota *kaggle.Quota `json:"quota"`
	}
	call("POST", "/api/kaggle/test", tok, map[string]any{"username": "alice", "api_key": "wrong"}, &test)
	if test.OK || !strings.Contains(test.Error, "认证失败") {
		t.Fatalf("bad key test: %+v", test)
	}
	call("POST", "/api/kaggle/test", tok, map[string]any{"username": "alice", "api_key": "kaggle-key"}, &test)
	if !test.OK || test.Quota.UsedHours != 1.5 || test.Quota.TotalHours != 30 {
		t.Fatalf("test: %+v", test)
	}

	settings := map[string]any{
		"username": "alice", "api_key": "kaggle-key", "ngrok_token": "ngrok-secret",
		"asr_engine": "qwen3", "tts_engine": "cosyvoice", "max_hours": 6, "apply_to_default_agent": true,
	}
	var saved kaggle.Settings
	if code := call("PUT", "/api/kaggle", tok, settings, &saved); code != 200 || saved.APIKey != secretMask || saved.NgrokToken != secretMask {
		t.Fatalf("save: %d %+v", code, saved)
	}
	// Saving the masked values back keeps the stored secrets.
	settings["api_key"], settings["ngrok_token"] = secretMask, secretMask
	call("PUT", "/api/kaggle", tok, settings, nil)

	if code := call("POST", "/api/kaggle/start", tok, nil, nil); code != 200 {
		t.Fatalf("start: %d", code)
	}
	mu.Lock()
	if pushAuth != "alice:kaggle-key" || pushed.Slug != "alice/xiaozhi-speech" || !pushed.IsPrivate || !pushed.EnableGPU ||
		!pushed.EnableInternet || pushed.MachineShape != "NvidiaTeslaT4" || pushed.KernelType != "notebook" {
		t.Fatalf("push: %s %+v", pushAuth, pushed)
	}
	text := pushed.Text
	mu.Unlock()
	// The notebook is valid JSON with joined sources and carries the configuration.
	var nb struct {
		Cells []struct {
			Source any `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal([]byte(text), &nb); err != nil {
		t.Fatalf("pushed notebook is not JSON: %v", err)
	}
	var src strings.Builder
	for _, c := range nb.Cells {
		s, ok := c.Source.(string)
		if !ok {
			t.Fatalf("cell source not joined: %T", c.Source)
		}
		src.WriteString(s)
	}
	m := regexp.MustCompile(`b64decode\("([^"]+)"\)`).FindStringSubmatch(src.String())
	if m == nil {
		t.Fatal("no XIAOZHI_AUTO in pushed notebook")
	}
	raw, _ := base64.StdEncoding.DecodeString(m[1])
	var auto struct {
		NgrokToken string         `json:"ngrok_token"`
		APIKey     string         `json:"api_key"`
		Config     map[string]any `json:"config"`
	}
	json.Unmarshal(raw, &auto)
	if auto.NgrokToken != "ngrok-secret" || !strings.HasPrefix(auto.APIKey, "xz-") || auto.Config["ASR_ENGINE"] != "qwen3" || auto.Config["MAX_HOURS"] != 6.0 {
		t.Fatalf("auto config: %+v", auto)
	}
	type view struct {
		Settings kaggle.Settings `json:"settings"`
		State    kaggleState     `json:"state"`
		Logs     []string        `json:"logs"`
	}
	var v view
	waitPhase := func(phase string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			call("GET", "/api/kaggle", tok, nil, &v)
			if v.State.Phase == phase {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("want phase %s, got %+v", phase, v.State)
	}
	// The gateway is up (URL in the log) while the models still load.
	waitPhase(phaseStarting)
	for deadline := time.Now().Add(5 * time.Second); v.State.PublicURL == "" && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		call("GET", "/api/kaggle", tok, nil, &v)
	}
	if v.State.PublicURL != gw.URL+"/v1" {
		t.Fatalf("no public url while starting: %+v", v.State)
	}
	mu.Lock()
	healthy = true
	mu.Unlock()
	waitPhase(phaseRunning)
	if v.State.Phase != phaseRunning || v.State.PublicURL != gw.URL+"/v1" || len(v.Logs) == 0 {
		t.Fatalf("not running: %+v logs=%v", v.State, v.Logs)
	}
	if v.Settings.ServiceKey != secretMask {
		t.Fatalf("service key leaked: %q", v.Settings.ServiceKey)
	}
	// Providers point at the notebook and the default agent uses them.
	var set kaggle.Settings
	st.GetSetting(kaggleSettingsKey, &set)
	asrP, err := st.GetProvider(set.ASRProviderID)
	if err != nil || asrP.Config["base_url"] != gw.URL+"/v1" || asrP.Config["api_key"] != auto.APIKey || asrP.Config["model"] != "qwen3" {
		t.Fatalf("asr provider: %+v %v", asrP, err)
	}
	ttsP, err := st.GetProvider(set.TTSProviderID)
	if err != nil || ttsP.Config["voice"] != "default" || ttsP.Config["response_format"] != "pcm" {
		t.Fatalf("tts provider: %+v %v", ttsP, err)
	}
	agent, _ := st.DefaultAgent()
	if agent.ASRID != asrP.ID || agent.TTSID != ttsP.ID {
		t.Fatalf("agent not switched: %+v", agent)
	}

	// A second start is refused while running; stop asks the notebook to exit.
	if code := call("POST", "/api/kaggle/start", tok, nil, nil); code != http.StatusBadRequest {
		t.Fatalf("second start: %d", code)
	}
	if code := call("POST", "/api/kaggle/stop", tok, nil, nil); code != 200 {
		t.Fatalf("stop: %d", code)
	}
	mu.Lock()
	if shutdown != "Bearer "+auto.APIKey {
		t.Fatalf("shutdown auth: %q", shutdown)
	}
	mu.Unlock()
	waitPhase(phaseStopped)

	// Stopping while the models are still loading: the notebook aborts its run, which Kaggle
	// reports as ERROR; after a stop request that counts as stopped.
	mu.Lock()
	healthy, stopStatus, shutdown = false, "ERROR", ""
	mu.Unlock()
	if code := call("POST", "/api/kaggle/start", tok, nil, nil); code != 200 {
		t.Fatalf("restart: %d", code)
	}
	waitPhase(phaseStarting)
	for deadline := time.Now().Add(5 * time.Second); v.State.PublicURL == "" && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
		call("GET", "/api/kaggle", tok, nil, &v)
	}
	if code := call("POST", "/api/kaggle/stop", tok, nil, nil); code != 200 {
		t.Fatalf("stop while starting: %d", code)
	}
	waitPhase(phaseStopped)
	mu.Lock()
	if shutdown == "" {
		t.Fatal("shutdown not sent while starting")
	}
	mu.Unlock()

	// The notebook is deleted on Kaggle while running: the status poll gets 403 and the
	// console stops following it instead of retrying forever.
	if code := call("POST", "/api/kaggle/start", tok, nil, nil); code != 200 {
		t.Fatalf("start again: %d", code)
	}
	mu.Lock()
	status = "DENIED"
	mu.Unlock()
	waitPhase(phaseStopped)
	if !strings.Contains(v.State.Message, "找不到") {
		t.Fatalf("deleted notebook message: %q", v.State.Message)
	}

	// Reset clears the recorded session.
	if code := call("POST", "/api/kaggle/reset", tok, nil, nil); code != 200 {
		t.Fatalf("reset: %d", code)
	}
	v = view{}
	call("GET", "/api/kaggle", tok, nil, &v)
	if v.State.Phase != phaseIdle || v.State.PublicURL != "" || len(v.Logs) != 0 {
		t.Fatalf("after reset: %+v logs=%v", v.State, v.Logs)
	}
}
