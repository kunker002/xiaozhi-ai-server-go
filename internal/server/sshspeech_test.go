package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	kagglenb "github.com/kunker002/xiaozhi-ai-server-go/deploy/kaggle"
	sshspeech "github.com/kunker002/xiaozhi-ai-server-go/deploy/ssh"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/config"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/session"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/sshdeploy"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// fakeSSHServer accepts password "pw" for user "gpu" and runs exec requests with sh -c,
// with HOME set to home.
func fakeSSHServer(t *testing.T, home string) string {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
		if c.User() == "gpu" && string(pw) == "pw" {
			return nil, nil
		}
		return nil, fmt.Errorf("denied")
	}}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					nc.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					if nch.ChannelType() != "session" {
						nch.Reject(ssh.UnknownChannelType, "")
						continue
					}
					ch, creqs, _ := nch.Accept()
					go func() {
						defer ch.Close()
						for req := range creqs {
							if req.Type != "exec" {
								req.Reply(false, nil)
								continue
							}
							var p struct{ Cmd string }
							ssh.Unmarshal(req.Payload, &p)
							req.Reply(true, nil)
							cmd := exec.Command("sh", "-c", p.Cmd)
							cmd.Env = append(os.Environ(), "HOME="+home)
							cmd.Dir = home
							cmd.Stdin, cmd.Stdout, cmd.Stderr = ch, ch, ch.Stderr()
							code := 0
							if err := cmd.Run(); err != nil {
								code = 1
								if ee, ok := err.(*exec.ExitError); ok {
									code = ee.ExitCode()
								}
							}
							b := make([]byte, 4)
							binary.BigEndian.PutUint32(b, uint32(code))
							ch.SendRequest("exit-status", false, b)
							return
						}
					}()
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// TestSSHSpeechService drives the console flow against a fake SSH server whose "python"
// pretends to be the launcher: test the login, start, pick up the URL, configure providers,
// stop, notice a crashed launcher, and handle a changed host key.
func TestSSHSpeechService(t *testing.T) {
	home := t.TempDir()
	addr := fakeSSHServer(t, home)
	host, port, _ := net.SplitHostPort(addr)

	var mu sync.Mutex
	healthy := false
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(w, `{"ok":%v}`, healthy)
	}))
	defer gw.Close()

	// The fake interpreter: answers the version probe, and as the launcher prints the URL and
	// waits for the shutdown file.
	fakePy := filepath.Join(home, "fakepy")
	os.WriteFile(fakePy, []byte(`#!/bin/sh
if [ "$1" = "-c" ]; then echo "Python 3.12.1"; exit 0; fi
echo "小智语音服务启动"
echo "XIAOZHI_PUBLIC_URL=`+gw.URL+`/v1"
t=$(date +%s)
for d in 20 10 0; do
  echo '{"t":'$((t-d))',"run":"1","stage":"running","host":{"cpu":40,"ncpu":8,"mem_used":4000,"mem_total":16000,"disk_used":50,"disk_total":100},"gpus":[{"index":"0","name":"T4","util":30,"mem_used":5000,"mem_total":15000}],"procs":{"asr":{"engine":"sensevoice","model":"iic/SenseVoiceSmall","gpu":"0","pid":1,"n":1,"rss":1200,"cpu":'$((d+5))',"gpu_mem":2000,"gpu_util":null},"tts":{"engine":"qwen3","model":"Qwen3-TTS","gpu":"0","pid":2,"n":2,"rss":3000,"cpu":80,"gpu_mem":3000,"gpu_util":25}}}' >> metrics.jsonl
done
printf '{"t":' >> metrics.jsonl
while [ ! -e shutdown ]; do sleep 0.05; done
echo "已停止"
`), 0o755)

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
	srv.ssh.health = gw.Client()
	srv.ssh.poll = 50 * time.Millisecond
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

	settings := map[string]any{
		"host": host, "port": json.Number(port), "user": "gpu", "auth_type": "password", "password": "wrong",
		"python": fakePy, "dir": "~/xz", "ngrok_token": "ngrok-secret", "asr_engine": "sensevoice",
		"tts_engine": "qwen3", "apply_to_default_agent": true,
	}
	type testResult struct {
		OK             bool   `json:"ok"`
		Error          string `json:"error"`
		Info           string `json:"info"`
		HostKey        string `json:"host_key"`
		HostKeyChanged bool   `json:"host_key_changed"`
	}
	var tr testResult
	call("POST", "/api/ssh-speech/test", tok, settings, &tr)
	if tr.OK || !strings.Contains(tr.Error, "登录失败") {
		t.Fatalf("wrong password: %+v", tr)
	}
	settings["password"] = "pw"
	tr = testResult{}
	call("POST", "/api/ssh-speech/test", tok, settings, &tr)
	if !tr.OK || !strings.Contains(tr.Info, "Python 3.12.1") || !strings.HasPrefix(tr.HostKey, "SHA256:") {
		t.Fatalf("test: %+v", tr)
	}

	var saved sshdeploy.Settings
	if code := call("PUT", "/api/ssh-speech", tok, settings, &saved); code != 200 || saved.Password != secretMask ||
		saved.NgrokToken != secretMask || saved.HostKey != tr.HostKey {
		t.Fatalf("save: %d %+v", code, saved)
	}
	settings["password"], settings["ngrok_token"] = secretMask, secretMask
	call("PUT", "/api/ssh-speech", tok, settings, nil)

	type view struct {
		Settings sshdeploy.Settings `json:"settings"`
		State    sshState           `json:"state"`
		Logs     []string           `json:"logs"`
	}
	waitPhase := func(want string) view {
		t.Helper()
		var v view
		for i := 0; i < 200; i++ {
			v = view{}
			call("GET", "/api/ssh-speech", tok, nil, &v)
			if v.State.Phase == want {
				return v
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("phase %q, want %q: %+v", v.State.Phase, want, v)
		return v
	}

	if code := call("POST", "/api/ssh-speech/start", tok, nil, nil); code != 200 {
		var e map[string]any
		call("GET", "/api/ssh-speech", tok, nil, &e)
		t.Fatalf("start: %d %v", code, e)
	}
	work := filepath.Join(home, "xz")
	conf, err := os.ReadFile(filepath.Join(work, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(filepath.Join(work, "config.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("config.json mode %v", fi.Mode())
	}
	var c struct {
		NgrokToken string         `json:"ngrok_token"`
		APIKey     string         `json:"api_key"`
		Config     map[string]any `json:"config"`
	}
	json.Unmarshal(conf, &c)
	if c.NgrokToken != "ngrok-secret" || !strings.HasPrefix(c.APIKey, "xz-") || c.Config["TTS_ENGINE"] != "qwen3" || c.Config["PORT"] != 18000.0 {
		t.Fatalf("config.json: %s", conf)
	}
	for name, want := range map[string][]byte{"xiaozhi_speech.py": sshspeech.Launcher, "speech_server.py": sshspeech.Server} {
		if got, _ := os.ReadFile(filepath.Join(work, name)); !bytes.Equal(got, want) {
			t.Fatalf("%s not uploaded", name)
		}
	}

	v := waitPhase(phaseStarting)
	for i := 0; i < 100 && v.State.PublicURL == ""; i++ {
		time.Sleep(25 * time.Millisecond)
		call("GET", "/api/ssh-speech", tok, nil, &v)
	}
	if v.State.PublicURL != gw.URL+"/v1" {
		t.Fatalf("public url: %+v", v.State)
	}
	mu.Lock()
	healthy = true
	mu.Unlock()
	v = waitPhase(phaseRunning)
	if len(v.Logs) == 0 || v.Logs[0] != "小智语音服务启动" {
		t.Fatalf("logs: %q", v.Logs)
	}
	asr, _ := st.GetProvider(v.Settings.ASRProviderID)
	tts, _ := st.GetProvider(v.Settings.TTSProviderID)
	if asr == nil || tts == nil || asr.Name != "自有服务器语音识别" || tts.Config["base_url"] != gw.URL+"/v1" ||
		tts.Config["voice"] != "Vivian" || tts.Config["api_key"] != c.APIKey {
		t.Fatalf("providers: %+v %+v", asr, tts)
	}
	if a, _ := st.DefaultAgent(); a.ASRID != asr.ID || a.TTSID != tts.ID {
		t.Fatalf("default agent not switched: %+v", a)
	}
	if code := call("POST", "/api/ssh-speech/start", tok, nil, nil); code != http.StatusBadRequest {
		t.Fatalf("second start: %d", code)
	}

	// The resource samples the launcher writes are stored per model; the cut last line is not.
	var mv metricsView
	for i := 0; i < 100 && mv.Samples < 3; i++ {
		mv = metricsView{}
		call("GET", "/api/ssh-speech/metrics?range=1h", tok, nil, &mv)
		time.Sleep(25 * time.Millisecond)
	}
	if mv.Samples != 3 || len(mv.Models) != 2 || mv.Models[0].Role != "asr" || mv.Models[1].Model != "Qwen3-TTS" ||
		len(mv.GPUs) != 1 || mv.Latest == nil || !mv.Live || mv.Interval != 10 {
		t.Fatalf("metrics: %+v", mv)
	}
	if sum := mv.Models[0].Summary; sum.Samples != 3 || *sum.CPUMax != 25 || *sum.CPUAvg != 15 || sum.Seconds != 20 ||
		sum.GPUUtilAvg != nil || *sum.GPUMemMax != 2000 {
		t.Fatalf("asr summary: %+v", sum)
	}

	if code := call("POST", "/api/ssh-speech/stop", tok, nil, nil); code != 200 {
		t.Fatalf("stop: %d", code)
	}
	v = waitPhase(phaseStopped)
	pid, _ := os.ReadFile(filepath.Join(work, "launcher.pid"))
	if exec.Command("kill", "-0", strings.TrimSpace(string(pid))).Run() == nil {
		t.Fatal("launcher still running after stop")
	}

	// A launcher that dies on its own is an error.
	mu.Lock()
	healthy = false
	mu.Unlock()
	if code := call("POST", "/api/ssh-speech/start", tok, nil, nil); code != 200 {
		t.Fatalf("restart: %d", code)
	}
	waitPhase(phaseStarting)
	pid, _ = os.ReadFile(filepath.Join(work, "launcher.pid"))
	exec.Command("kill", "-KILL", strings.TrimSpace(string(pid))).Run()
	v = waitPhase(phaseError)
	if !strings.Contains(v.State.Message, "退出") {
		t.Fatalf("crash message: %+v", v.State)
	}
	call("POST", "/api/ssh-speech/reset", tok, nil, nil)
	waitPhase(phaseIdle)

	// A changed host key is refused until the user trusts it.
	stored, _ := srv.ssh.settings()
	stored.HostKey = "SHA256:old"
	st.SetSetting(sshSettingsKey, stored)
	tr = testResult{}
	call("POST", "/api/ssh-speech/test", tok, settings, &tr)
	if tr.OK || !tr.HostKeyChanged {
		t.Fatalf("changed host key accepted: %+v", tr)
	}
	if code := call("POST", "/api/ssh-speech/start", tok, nil, nil); code != http.StatusBadRequest {
		t.Fatalf("start with changed host key: %d", code)
	}
	settings["trust_new_host_key"] = true
	tr = testResult{}
	call("POST", "/api/ssh-speech/test", tok, settings, &tr)
	if !tr.OK {
		t.Fatalf("trust new host key: %+v", tr)
	}
	if stored, _ := srv.ssh.settings(); stored.HostKey != tr.HostKey {
		t.Fatalf("new host key not stored: %q", stored.HostKey)
	}
}

// The SSH launcher uploads the same speech server the Kaggle notebook writes.
func TestSSHSpeechServerMatchesNotebook(t *testing.T) {
	var nb struct {
		Cells []struct {
			Source []string `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(kagglenb.Notebook, &nb); err != nil {
		t.Fatal(err)
	}
	for _, c := range nb.Cells {
		src := strings.Join(c.Source, "")
		if strings.HasPrefix(src, "%%writefile") {
			_, body, _ := strings.Cut(src, "\n")
			if strings.TrimSpace(body) != strings.TrimSpace(string(sshspeech.Server)) {
				t.Fatal("deploy/ssh/speech_server.py differs from the server in the Kaggle notebook")
			}
			return
		}
	}
	t.Fatal("notebook has no %%writefile cell")
}
