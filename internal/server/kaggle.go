package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	kagglenb "github.com/kunker002/xiaozhi-ai-server-go/deploy/kaggle"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/kaggle"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// Kaggle speech service: the console stores Kaggle / ngrok credentials, pushes the speech
// notebook through the Kaggle API, follows its log until the ngrok URL appears and then points
// the "Kaggle" ASR / TTS providers at it.

const (
	kaggleSettingsKey = "kaggle"
	kaggleStateKey    = "kaggle_state"
	kaggleLogLines    = 200
)

// Phases shown in the console.
const (
	phaseIdle     = "idle"     // never started
	phasePushing  = "pushing"  // uploading the notebook
	phaseQueued   = "queued"   // Kaggle has not given it a GPU yet
	phaseStarting = "starting" // running: installing, downloading, loading models
	phaseRunning  = "running"  // the public URL answers /health
	phaseStopping = "stopping" // shutdown requested
	phaseStopped  = "stopped"
	phaseError    = "error"
)

type kaggleState struct {
	Phase      string    `json:"phase"`
	Message    string    `json:"message,omitempty"`
	KernelURL  string    `json:"kernel_url,omitempty"`
	Version    int       `json:"version,omitempty"`
	PublicURL  string    `json:"public_url,omitempty"`
	StartedAt  time.Time `json:"started_at,omitempty"`
	ReadyAt    time.Time `json:"ready_at,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
	KaggleStat string    `json:"kaggle_status,omitempty"`
	LogError   string    `json:"log_error,omitempty"` // last error reading the Kaggle log
}

func (st kaggleState) active() bool {
	switch st.Phase {
	case phasePushing, phaseQueued, phaseStarting, phaseRunning, phaseStopping:
		return true
	}
	return false
}

type kaggleManager struct {
	srv      *Server
	template []byte
	newCli   func(username, key string) *kaggle.Client
	health   *http.Client
	poll     time.Duration

	mu      sync.Mutex
	state   kaggleState
	logs    []string
	cancel  context.CancelFunc
	gen     int // monitor generation, so an old monitor never cancels a newer one
	quota   *kaggle.Quota
	quotaAt time.Time
}

func newKaggleManager(s *Server) *kaggleManager {
	m := &kaggleManager{
		srv:      s,
		template: kagglenb.Notebook,
		newCli:   kaggle.NewClient,
		health:   &http.Client{Timeout: 10 * time.Second},
		poll:     15 * time.Second,
		state:    kaggleState{Phase: phaseIdle},
	}
	_ = s.store.GetSetting(kaggleStateKey, &m.state)
	return m
}

// resume follows a session that was still active when the server last stopped.
func (m *kaggleManager) resume() {
	m.mu.Lock()
	active := m.state.active()
	m.mu.Unlock()
	if active {
		m.startMonitor()
	}
}

func (m *kaggleManager) settings() (kaggle.Settings, error) {
	s := kaggle.Settings{ApplyToDefaultAgent: true} // defaults before the first save
	err := m.srv.store.GetSetting(kaggleSettingsKey, &s)
	s.Normalize()
	return s, err
}

func (m *kaggleManager) client(s *kaggle.Settings) *kaggle.Client {
	return m.newCli(s.Username, s.APIKey)
}

func (m *kaggleManager) snapshot() (kaggleState, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, append([]string(nil), m.logs...)
}

// updateFor is update for a monitor goroutine: it does nothing once a newer start or a
// reset has replaced that monitor.
func (m *kaggleManager) updateFor(gen int, fn func(*kaggleState)) {
	m.mu.Lock()
	if m.gen != gen {
		m.mu.Unlock()
		return
	}
	fn(&m.state)
	m.state.UpdatedAt = time.Now()
	st := m.state
	m.mu.Unlock()
	if err := m.srv.store.SetSetting(kaggleStateKey, st); err != nil {
		m.srv.log.Warn("save kaggle state", "err", err)
	}
}

// update changes the state under the lock and persists it.
func (m *kaggleManager) update(fn func(*kaggleState)) {
	m.mu.Lock()
	fn(&m.state)
	m.state.UpdatedAt = time.Now()
	st := m.state
	m.mu.Unlock()
	if err := m.srv.store.SetSetting(kaggleStateKey, st); err != nil {
		m.srv.log.Warn("save kaggle state", "err", err)
	}
}

func randomKey() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return "xz-" + hex.EncodeToString(b)
}

// start pushes a new notebook version and begins following it.
func (m *kaggleManager) start(ctx context.Context) error {
	m.mu.Lock()
	if m.state.active() && m.state.Phase != phaseStopping {
		m.mu.Unlock()
		return errors.New("Kaggle 语音服务已经在运行，请先停止")
	}
	m.mu.Unlock()

	s, err := m.settings()
	if err != nil {
		return err
	}
	if err := s.Validate(); err != nil {
		return err
	}
	if s.ServiceKey == "" {
		s.ServiceKey = randomKey()
		if err := m.srv.store.SetSetting(kaggleSettingsKey, s); err != nil {
			return err
		}
	}
	text, err := kaggle.BuildNotebook(m.template, &s)
	if err != nil {
		return err
	}
	m.stopMonitor()
	m.mu.Lock()
	m.logs = nil
	m.mu.Unlock()
	m.update(func(st *kaggleState) {
		*st = kaggleState{Phase: phasePushing, StartedAt: time.Now(), Message: "正在上传 notebook"}
	})

	pctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	resp, err := m.client(&s).SaveKernel(pctx, &kaggle.SaveKernelRequest{
		Slug:                  s.Username + "/" + s.KernelSlug,
		NewTitle:              s.KernelSlug,
		Text:                  text,
		Language:              "python",
		KernelType:            "notebook",
		IsPrivate:             true, // the notebook carries the ngrok token
		EnableGPU:             true,
		EnableInternet:        true,
		MachineShape:          "NvidiaTeslaT4", // GPU T4 x2
		SessionTimeoutSeconds: int(s.MaxHours*3600) + 1200,
	})
	if err != nil {
		m.update(func(st *kaggleState) { st.Phase, st.Message = phaseError, err.Error() })
		return err
	}
	kernelURL := resp.URL
	if kernelURL == "" {
		kernelURL = fmt.Sprintf("https://www.kaggle.com/code/%s/%s", s.Username, s.KernelSlug)
	}
	m.update(func(st *kaggleState) {
		st.Phase, st.Message = phaseQueued, "已提交，等待 Kaggle 分配 GPU"
		st.KernelURL, st.Version = kernelURL, resp.VersionNumber
		if s.NgrokDomain != "" { // a fixed domain is known before the log shows it
			st.PublicURL = "https://" + s.NgrokDomain + "/v1"
		}
	})
	m.startMonitor()
	return nil
}

// stop asks the notebook (through its gateway) to exit, which frees the GPU.
func (m *kaggleManager) stop(ctx context.Context) error {
	s, _ := m.settings()
	st, _ := m.snapshot()
	if !st.active() {
		return errors.New("Kaggle 语音服务没有在运行")
	}
	if st.PublicURL == "" {
		if st.Phase == phaseQueued || st.Phase == phasePushing {
			return errors.New("notebook 还在排队等待 GPU，平台无法远程停止。请点「在 Kaggle 上停止」，在 Kaggle 页面点 Cancel run")
		}
		return errors.New("notebook 还没连上 ngrok（通常运行后 1 分钟内连上），请稍后再试，或点「在 Kaggle 上停止」")
	}
	base := strings.TrimSuffix(st.PublicURL, "/v1")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/admin/shutdown", nil)
	req.Header.Set("Authorization", "Bearer "+s.ServiceKey)
	// Mark the stop first: the notebook may exit before the request returns.
	prev := st.Phase
	m.update(func(st *kaggleState) {
		st.Phase, st.Message = phaseStopping, "已发送停止请求，等待 notebook 退出"
	})
	fail := func(err error) error {
		m.update(func(st *kaggleState) {
			if st.Phase == phaseStopping {
				st.Phase, st.Message = prev, err.Error()
			}
		})
		return err
	}
	resp, err := m.health.Do(req)
	if err != nil {
		return fail(fmt.Errorf("无法连接 notebook（%v），请点「在 Kaggle 上停止」", err))
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fail(fmt.Errorf("notebook 没有响应停止请求（HTTP %d），可能还没连上 ngrok，请稍后再试或点「在 Kaggle 上停止」", resp.StatusCode))
	}
	m.startMonitor()
	return nil
}

func (m *kaggleManager) stopMonitor() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
}

func (m *kaggleManager) startMonitor() {
	m.stopMonitor()
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancel = cancel
	m.gen++
	gen := m.gen
	m.mu.Unlock()
	go m.monitor(ctx, gen)
	go m.followLogs(ctx, gen)
}

// monitor polls the Kaggle session status and the public URL until the session ends.
func (m *kaggleManager) monitor(ctx context.Context, gen int) {
	failures := 0
	for {
		if !m.check(ctx, gen, &failures) {
			if ctx.Err() != nil {
				return // replaced by a newer monitor
			}
			m.mu.Lock()
			if m.gen == gen && m.cancel != nil {
				m.cancel()
				m.cancel = nil
			}
			m.mu.Unlock()
			m.finalLogs(gen)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(m.poll):
		}
	}
}

// check runs one poll; it returns false once the session has ended.
func (m *kaggleManager) check(ctx context.Context, gen int, failures *int) bool {
	s, err := m.settings()
	if err != nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ks, err := m.client(&s).Status(cctx, s.Username, s.KernelSlug)
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		var ae *kaggle.APIError
		if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusNotFound) {
			// the notebook was deleted, renamed, or the key changed: nothing left to follow
			m.updateFor(gen, func(st *kaggleState) {
				st.Phase, st.LogError = phaseStopped, ""
				st.Message = "Kaggle 上找不到这个 notebook 或没有访问权限（可能已被删除），已停止跟踪"
			})
			return false
		}
		*failures++
		if *failures >= 40 { // give up after ~10 minutes of errors
			m.updateFor(gen, func(st *kaggleState) {
				st.Phase, st.Message = phaseError, "多次查询 Kaggle 状态失败，已停止跟踪："+err.Error()
			})
			return false
		}
		m.updateFor(gen, func(st *kaggleState) { st.Message = "查询 Kaggle 状态失败：" + err.Error() })
		return true
	}
	*failures = 0
	st, _ := m.snapshot()
	switch ks.Status {
	case kaggle.StatusQueued, kaggle.StatusNewScript:
		if st.Phase != phaseStopping {
			m.updateFor(gen, func(st *kaggleState) {
				if st.Phase != phaseStopping {
					st.Phase, st.KaggleStat, st.Message = phaseQueued, ks.Status, "排队中，等待 Kaggle 分配 GPU"
				}
			})
		}
	case kaggle.StatusRunning, kaggle.StatusCancelRequested:
		m.updateFor(gen, func(st *kaggleState) { st.KaggleStat = ks.Status })
		if st.Phase == phaseStopping {
			return true
		}
		if st.PublicURL == "" {
			m.updateFor(gen, func(st *kaggleState) {
				if st.Phase != phaseStopping {
					st.Phase, st.Message = phaseStarting, "运行中：正在安装依赖、下载并加载模型（首次约 5 到 15 分钟）"
				}
			})
			return true
		}
		if err := m.checkHealth(ctx, st.PublicURL); err != nil {
			if st.Phase == phaseRunning {
				m.updateFor(gen, func(st *kaggleState) { st.Message = "服务暂时无法访问：" + err.Error() })
			} else {
				m.updateFor(gen, func(st *kaggleState) {
					if st.Phase != phaseStopping {
						st.Phase, st.Message = phaseStarting, "运行中：正在安装依赖、下载并加载模型（首次约 5 到 15 分钟），可以随时停止"
					}
				})
			}
			return true
		}
		if st.Phase != phaseRunning {
			msg := "运行中"
			if err := m.applyProviders(st.PublicURL); err != nil {
				msg = "服务已启动，但更新模型配置失败：" + err.Error()
			}
			m.updateFor(gen, func(st *kaggleState) {
				if st.Phase != phaseStopping {
					st.Phase, st.ReadyAt, st.Message = phaseRunning, time.Now(), msg
				}
			})
		} else if st.Message != "运行中" {
			m.updateFor(gen, func(st *kaggleState) { st.Message = "运行中" })
		}
	default: // COMPLETE, ERROR, CANCEL_ACKNOWLEDGED
		msg := "已停止"
		phase := phaseStopped
		if ks.Status == kaggle.StatusError && st.Phase != phaseStopping {
			phase, msg = phaseError, "notebook 运行出错"
			if ks.FailureMessage != "" {
				msg += "：" + ks.FailureMessage
			}
			msg += "，详情见日志"
		}
		m.updateFor(gen, func(st *kaggleState) {
			if st.Phase == phaseStopping { // an aborted run after our stop request is a stop
				phase, msg = phaseStopped, "已停止"
			}
			st.Phase, st.KaggleStat, st.Message = phase, ks.Status, msg
		})
		return false
	}
	return true
}

func (m *kaggleManager) checkHealth(ctx context.Context, publicURL string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(publicURL, "/v1")+"/health", nil)
	resp, err := m.health.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	// the gateway answers before the models are loaded; it is ready once ok is true
	var h struct {
		OK bool `json:"ok"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&h); err != nil || !h.OK {
		return errors.New("模型还在加载")
	}
	return nil
}

// finalLogs reads the stored log of a finished session once.
func (m *kaggleManager) finalLogs(gen int) {
	s, err := m.settings()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var lines []string
	if err := m.client(&s).StreamLogs(ctx, s.Username, s.KernelSlug, func(l string) { lines = append(lines, l) }); err != nil || len(lines) == 0 {
		return
	}
	if len(lines) > kaggleLogLines {
		lines = lines[len(lines)-kaggleLogLines:]
	}
	m.mu.Lock()
	if m.gen == gen {
		m.logs = lines
	}
	m.mu.Unlock()
}

// followLogs reads the notebook log, keeping the tail and picking up the public URL.
func (m *kaggleManager) followLogs(ctx context.Context, gen int) {
	backoff := 10 * time.Second
	for ctx.Err() == nil {
		s, err := m.settings()
		if err == nil {
			var lines []string
			err = m.client(&s).StreamLogs(ctx, s.Username, s.KernelSlug, func(line string) {
				lines = append(lines, line)
				if mm := kaggle.PublicURLRe.FindStringSubmatch(line); mm != nil {
					url := mm[1]
					m.updateFor(gen, func(st *kaggleState) {
						if st.PublicURL != url {
							st.PublicURL = url
						}
					})
				}
				m.mu.Lock()
				if m.gen == gen {
					// a reconnect replays the log from the start: rebuild the tail from this stream
					if len(lines) == 1 {
						m.logs = nil
					}
					m.logs = append(m.logs, line)
					if len(m.logs) > kaggleLogLines {
						m.logs = m.logs[len(m.logs)-kaggleLogLines:]
					}
				}
				m.mu.Unlock()
			})
		}
		if ctx.Err() != nil {
			return
		}
		logErr := ""
		var ae *kaggle.APIError
		switch {
		case err == nil:
		case errors.As(err, &ae) && ae.Status < 500:
			// 400 "live logs are not available" while queued or just finished, 403/404 for a
			// deleted notebook: the status poll reports those, so stay quiet here
		default:
			logErr = "读取 Kaggle 日志失败：" + err.Error()
		}
		m.updateFor(gen, func(st *kaggleState) { st.LogError = logErr })
		st, _ := m.snapshot()
		if !st.active() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
	}
}

// applyProviders creates or updates the "Kaggle" ASR / TTS providers for the public URL.
func (m *kaggleManager) applyProviders(publicURL string) error {
	s, err := m.settings()
	if err != nil {
		return err
	}
	asrModel := s.ASRModel
	if asrModel == "" {
		asrModel = s.ASREngine
	}
	ttsModel := s.TTSModel
	if ttsModel == "" {
		ttsModel = s.TTSEngine
	}
	voice := "default"
	if s.TTSEngine == "qwen3" {
		voice = "Vivian"
		if strings.Contains(strings.ToLower(s.TTSModel), "base") {
			voice = ""
		}
	}
	upsert := func(id int64, kind, name string, cfg map[string]any) (int64, error) {
		p := &store.Provider{Kind: kind, Name: name, Type: "openai", Config: cfg}
		if id != 0 {
			if old, err := m.srv.store.GetProvider(id); err == nil && old.Kind == kind {
				p.ID = old.ID
				p.Name = old.Name
			}
		}
		if err := m.srv.store.SaveProvider(p); err != nil {
			return 0, err
		}
		return p.ID, nil
	}
	asrID, err := upsert(s.ASRProviderID, "asr", "Kaggle 语音识别", map[string]any{
		"base_url": publicURL, "api_key": s.ServiceKey, "model": asrModel, "language": "auto",
	})
	if err != nil {
		return err
	}
	ttsID, err := upsert(s.TTSProviderID, "tts", "Kaggle 语音合成", map[string]any{
		"base_url": publicURL, "api_key": s.ServiceKey, "model": ttsModel, "voice": voice,
		"response_format": "pcm", "sample_rate": 24000,
	})
	if err != nil {
		return err
	}
	if asrID != s.ASRProviderID || ttsID != s.TTSProviderID {
		s.ASRProviderID, s.TTSProviderID = asrID, ttsID
		if err := m.srv.store.SetSetting(kaggleSettingsKey, s); err != nil {
			return err
		}
	}
	if s.ApplyToDefaultAgent {
		a, err := m.srv.store.DefaultAgent()
		if err != nil {
			return err
		}
		if a.ASRID != asrID || a.TTSID != ttsID {
			a.ASRID, a.TTSID, a.Voice = asrID, ttsID, ""
			if err := m.srv.store.SaveAgent(a); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *kaggleManager) gpuQuota(ctx context.Context, s *kaggle.Settings, force bool) (*kaggle.Quota, error) {
	m.mu.Lock()
	if !force && m.quota != nil && time.Since(m.quotaAt) < 5*time.Minute {
		q := m.quota
		m.mu.Unlock()
		return q, nil
	}
	m.mu.Unlock()
	qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	q, err := m.client(s).GPUQuota(qctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.quota, m.quotaAt = q, time.Now()
	m.mu.Unlock()
	return q, nil
}

// ---- HTTP handlers ----

func maskKaggle(s kaggle.Settings) kaggle.Settings {
	for _, p := range []*string{&s.APIKey, &s.NgrokToken, &s.ServiceKey} {
		if *p != "" {
			*p = secretMask
		}
	}
	return s
}

func (s *Server) handleGetKaggle(w http.ResponseWriter, r *http.Request) {
	m := s.kaggle
	set, err := m.settings()
	if err != nil {
		storeErr(w, err)
		return
	}
	st, logs := m.snapshot()
	out := map[string]any{
		"settings": maskKaggle(set),
		"state":    st,
		"logs":     logs,
		"engines":  map[string]any{"asr": kaggle.ASREngines, "tts": kaggle.TTSEngines},
	}
	if set.Username != "" && set.APIKey != "" {
		if q, err := m.gpuQuota(r.Context(), &set, false); err == nil {
			out["quota"] = q
		} else {
			out["quota_error"] = err.Error()
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// decodeKaggle reads settings from the body, keeping stored secrets the console sent back masked.
func (s *Server) decodeKaggle(w http.ResponseWriter, r *http.Request) (*kaggle.Settings, bool) {
	var in kaggle.Settings
	if !decode(w, r, &in) {
		return nil, false
	}
	old, err := s.kaggle.settings()
	if err != nil {
		storeErr(w, err)
		return nil, false
	}
	if in.APIKey == secretMask {
		in.APIKey = old.APIKey
	}
	if in.NgrokToken == secretMask {
		in.NgrokToken = old.NgrokToken
	}
	// server-managed fields are never taken from the client
	in.ServiceKey, in.ASRProviderID, in.TTSProviderID = old.ServiceKey, old.ASRProviderID, old.TTSProviderID
	in.Normalize()
	return &in, true
}

func (s *Server) handleSaveKaggle(w http.ResponseWriter, r *http.Request) {
	in, ok := s.decodeKaggle(w, r)
	if !ok {
		return
	}
	if err := s.store.SetSetting(kaggleSettingsKey, in); err != nil {
		storeErr(w, err)
		return
	}
	s.kaggle.mu.Lock()
	s.kaggle.quota = nil
	s.kaggle.mu.Unlock()
	writeJSON(w, http.StatusOK, maskKaggle(*in))
}

// handleTestKaggle checks the Kaggle credentials in the body by reading the GPU quota.
func (s *Server) handleTestKaggle(w http.ResponseWriter, r *http.Request) {
	in, ok := s.decodeKaggle(w, r)
	if !ok {
		return
	}
	if in.Username == "" || in.APIKey == "" {
		writeErr(w, http.StatusBadRequest, "请填写 Kaggle 用户名和 API Key")
		return
	}
	q, err := s.kaggle.gpuQuota(r.Context(), in, true)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "quota": q})
}

func (s *Server) handleStartKaggle(w http.ResponseWriter, r *http.Request) {
	if err := s.kaggle.start(r.Context()); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st, _ := s.kaggle.snapshot()
	writeJSON(w, http.StatusOK, st)
}

// handleResetKaggle forgets the current session (it does not stop anything on Kaggle).
func (s *Server) handleResetKaggle(w http.ResponseWriter, r *http.Request) {
	m := s.kaggle
	m.stopMonitor()
	m.mu.Lock()
	m.gen++ // ignore anything the old monitor still reports
	m.logs = nil
	m.mu.Unlock()
	m.update(func(st *kaggleState) { *st = kaggleState{Phase: phaseIdle} })
	st, _ := m.snapshot()
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleStopKaggle(w http.ResponseWriter, r *http.Request) {
	if err := s.kaggle.stop(r.Context()); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st, _ := s.kaggle.snapshot()
	writeJSON(w, http.StatusOK, st)
}
