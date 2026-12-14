package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	sshspeech "github.com/kunker002/xiaozhi-ai-server-go/deploy/ssh"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/kaggle"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/sshdeploy"
)

// SSH speech service: the console logs in to the user's GPU server, uploads the launcher and
// the speech server, starts them in the background and follows launcher.log until the ngrok
// URL answers, then points the "SSH" ASR / TTS providers at it. Same phases as Kaggle.

const (
	sshSettingsKey = "ssh_speech"
	sshStateKey    = "ssh_speech_state"
)

type sshState struct {
	Phase     string    `json:"phase"`
	Message   string    `json:"message,omitempty"`
	Host      string    `json:"host,omitempty"`
	PublicURL string    `json:"public_url,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
	ReadyAt   time.Time `json:"ready_at,omitempty"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
}

func (st sshState) active() bool {
	switch st.Phase {
	case phasePushing, phaseStarting, phaseRunning, phaseStopping:
		return true
	}
	return false
}

type sshManager struct {
	srv    *Server
	health *http.Client
	poll   time.Duration

	mu     sync.Mutex
	state  sshState
	logs   []string
	cancel context.CancelFunc
	gen    int

	// where the next read of metrics.jsonl starts (-1: near the end)
	metricsOff    int64
	metricsHost   string
	metricsDir    string
	metricsPruned time.Time
}

func newSSHManager(s *Server) *sshManager {
	m := &sshManager{
		srv:    s,
		health: &http.Client{Timeout: 10 * time.Second},
		poll:   10 * time.Second,
		state:  sshState{Phase: phaseIdle},

		metricsOff: -1,
	}
	_ = s.store.GetSetting(sshStateKey, &m.state)
	return m
}

func (m *sshManager) resume() {
	m.mu.Lock()
	active := m.state.active()
	m.mu.Unlock()
	if active {
		m.startMonitor()
	}
}

func (m *sshManager) settings() (sshdeploy.Settings, error) {
	s := sshdeploy.Settings{ApplyToDefaultAgent: true}
	err := m.srv.store.GetSetting(sshSettingsKey, &s)
	s.Normalize()
	return s, err
}

func (m *sshManager) snapshot() (sshState, []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state, append([]string(nil), m.logs...)
}

func (m *sshManager) save(st sshState) {
	if err := m.srv.store.SetSetting(sshStateKey, st); err != nil {
		m.srv.log.Warn("save ssh speech state", "err", err)
	}
}

func (m *sshManager) update(fn func(*sshState)) {
	m.mu.Lock()
	fn(&m.state)
	m.state.UpdatedAt = time.Now()
	st := m.state
	m.mu.Unlock()
	m.save(st)
}

// updateFor changes the state only while gen is still the current monitor.
func (m *sshManager) updateFor(gen int, fn func(*sshState)) {
	m.mu.Lock()
	if m.gen != gen {
		m.mu.Unlock()
		return
	}
	fn(&m.state)
	m.state.UpdatedAt = time.Now()
	st := m.state
	m.mu.Unlock()
	m.save(st)
}

// dial logs in, trusting the host key on first use and remembering it.
func (m *sshManager) dial(ctx context.Context, s *sshdeploy.Settings, trustNew bool) (*sshdeploy.Conn, error) {
	c, err := sshdeploy.Dial(ctx, s, trustNew)
	if err != nil {
		return nil, err
	}
	if s.HostKey != c.HostKey || s.HostKeyFor != s.Addr() {
		stored, err := m.settings()
		if err == nil {
			stored.HostKey, stored.HostKeyFor = c.HostKey, s.Addr()
			_ = m.srv.store.SetSetting(sshSettingsKey, stored)
		}
		s.HostKey, s.HostKeyFor = c.HostKey, s.Addr()
	}
	return c, nil
}

const (
	sshAlive    = "__XZ_ALIVE__"
	sshDead     = "__XZ_DEAD__"
	sshShutdown = "__XZ_SHUTDOWN__"
	sshLog      = "__XZ_LOG__"
)

// statusCmd prints whether the launcher runs, whether a stop was requested, and the log tail.
func statusCmd(dir string) string {
	return "cd " + dir + " 2>/dev/null || { echo " + sshDead + "; exit 0; }; " +
		`pid=$(cat launcher.pid 2>/dev/null); ` +
		`if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then echo ` + sshAlive + `; else echo ` + sshDead + `; fi; ` +
		`[ -e shutdown ] && echo ` + sshShutdown + `; echo ` + sshLog + `; tail -n 200 launcher.log 2>/dev/null; true`
}

// stopCmd asks the launcher to exit, then kills its process group if it does not.
func stopCmd(dir string) string {
	return "cd " + dir + " 2>/dev/null || exit 0; touch shutdown; " +
		`pid=$(cat launcher.pid 2>/dev/null); [ -n "$pid" ] || exit 0; ` +
		`i=0; while [ $i -lt 20 ]; do kill -0 "$pid" 2>/dev/null || exit 0; sleep 1; i=$((i+1)); done; ` +
		`kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null; sleep 3; ` +
		`kill -KILL -- "-$pid" 2>/dev/null; true`
}

func randomServiceKey(s *sshdeploy.Settings) string {
	if s.ServiceKey == "" {
		s.ServiceKey = randomKey()
	}
	return s.ServiceKey
}

func (m *sshManager) start(ctx context.Context) error {
	m.mu.Lock()
	if m.state.active() && m.state.Phase != phaseStopping {
		m.mu.Unlock()
		return errors.New("服务器上的语音服务已经在运行，请先停止")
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
		randomServiceKey(&s)
		if err := m.srv.store.SetSetting(sshSettingsKey, s); err != nil {
			return err
		}
	}
	m.stopMonitor()
	m.mu.Lock()
	m.gen++
	m.logs = nil
	m.mu.Unlock()
	m.update(func(st *sshState) {
		*st = sshState{Phase: phasePushing, Host: s.Host, StartedAt: time.Now(), Message: "正在连接服务器并上传脚本"}
		if s.NgrokDomain != "" {
			st.PublicURL = "https://" + s.NgrokDomain + "/v1"
		}
	})
	fail := func(err error) error {
		m.update(func(st *sshState) { st.Phase, st.Message = phaseError, err.Error() })
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := m.dial(cctx, &s, false)
	if err != nil {
		return fail(err)
	}
	defer c.Close()
	dir := sshdeploy.Quote(s.Dir)
	out, err := c.Run(cctx, statusCmd(dir), nil)
	if err != nil {
		return fail(errors.New("读取服务器状态失败：" + err.Error()))
	}
	if strings.Contains(out, sshAlive) {
		return fail(errors.New("服务器上已经有一个语音服务在运行（可能是上次启动的），请先点「停止」"))
	}
	if _, err := c.Run(cctx, "mkdir -p "+dir+" && chmod 700 "+dir, nil); err != nil {
		return fail(errors.New("创建工作目录失败：" + err.Error()))
	}
	for name, data := range map[string][]byte{
		"xiaozhi_speech.py": sshspeech.Launcher,
		"speech_server.py":  sshspeech.Server,
		"config.json":       s.ConfigJSON(),
	} {
		if err := c.Upload(cctx, dir+"/"+name, data); err != nil {
			return fail(errors.New("上传 " + name + " 失败：" + err.Error()))
		}
	}
	py := sshdeploy.Quote(s.Python)
	launch := "cd " + dir + " && rm -f shutdown && command -v " + py + " >/dev/null || { echo \"找不到 Python：" + s.Python + "\" >&2; exit 1; }; " +
		"(setsid nohup " + py + " xiaozhi_speech.py > launcher.log 2>&1 < /dev/null & echo $! > launcher.pid)"
	if _, err := c.Run(cctx, launch, nil); err != nil {
		return fail(errors.New("启动失败：" + err.Error()))
	}
	m.update(func(st *sshState) {
		st.Phase, st.Message = phaseStarting, "已启动：正在安装依赖、下载并加载模型（首次约 10 到 30 分钟，之后几分钟），可以随时停止"
	})
	m.startMonitor()
	return nil
}

// stop logs in and stops the launcher; it works whatever the console thinks the state is.
func (m *sshManager) stop(ctx context.Context) error {
	s, err := m.settings()
	if err != nil {
		return err
	}
	if err := s.ValidateConn(); err != nil {
		return err
	}
	m.stopMonitor()
	prev, _ := m.snapshot()
	m.mu.Lock()
	m.gen++
	gen := m.gen
	m.mu.Unlock()
	m.update(func(st *sshState) { st.Phase, st.Message = phaseStopping, "正在停止" })
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	fail := func(err error) error {
		m.updateFor(gen, func(st *sshState) { *st = prev; st.Message = err.Error() })
		if prev.active() {
			m.startMonitor()
		}
		return err
	}
	c, err := m.dial(cctx, &s, false)
	if err != nil {
		return fail(err)
	}
	defer c.Close()
	dir := sshdeploy.Quote(s.Dir)
	if _, err := c.Run(cctx, stopCmd(dir), nil); err != nil {
		return fail(errors.New("停止失败：" + err.Error()))
	}
	if out, err := c.Run(cctx, statusCmd(dir), nil); err == nil {
		m.readStatus(gen, out)
	}
	m.ingestMetrics(cctx, c, &s)
	m.updateFor(gen, func(st *sshState) { st.Phase, st.Message = phaseStopped, "已停止，GPU 已释放" })
	return nil
}

func (m *sshManager) stopMonitor() {
	m.mu.Lock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.mu.Unlock()
}

func (m *sshManager) startMonitor() {
	m.stopMonitor()
	ctx, cancel := context.WithCancel(context.Background())
	m.mu.Lock()
	m.cancel = cancel
	m.gen++
	gen := m.gen
	m.mu.Unlock()
	go m.monitor(ctx, gen)
}

func (m *sshManager) monitor(ctx context.Context, gen int) {
	failures := 0
	for {
		if !m.check(ctx, gen, &failures) {
			m.mu.Lock()
			if m.gen == gen && m.cancel != nil {
				m.cancel()
				m.cancel = nil
			}
			m.mu.Unlock()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(m.poll):
		}
	}
}

// readStatus stores the log tail and public URL from a statusCmd output; it returns whether
// the launcher is alive and whether a stop was requested.
func (m *sshManager) readStatus(gen int, out string) (alive, shutdown bool) {
	head, logText, _ := strings.Cut(out, sshLog+"\n")
	alive = strings.Contains(head, sshAlive)
	shutdown = strings.Contains(head, sshShutdown)
	lines := strings.Split(strings.TrimRight(logText, "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		lines = nil
	}
	url := ""
	for _, l := range lines {
		if mm := kaggle.PublicURLRe.FindStringSubmatch(l); mm != nil {
			url = mm[1]
		}
	}
	m.mu.Lock()
	if m.gen == gen && len(lines) > 0 {
		m.logs = lines
	}
	m.mu.Unlock()
	if url != "" {
		m.updateFor(gen, func(st *sshState) { st.PublicURL = url })
	}
	return alive, shutdown
}

// check runs one poll; it returns false once the launcher has exited.
func (m *sshManager) check(ctx context.Context, gen int, failures *int) bool {
	s, err := m.settings()
	if err != nil {
		return true
	}
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	out, err := func() (string, error) {
		c, err := m.dial(cctx, &s, false)
		if err != nil {
			return "", err
		}
		defer c.Close()
		out, err := c.Run(cctx, statusCmd(sshdeploy.Quote(s.Dir)), nil)
		if err == nil {
			m.ingestMetrics(cctx, c, &s)
		}
		return out, err
	}()
	if ctx.Err() != nil {
		return false
	}
	st, _ := m.snapshot()
	if err != nil {
		*failures++
		var hk *sshdeploy.ErrHostKeyChanged
		if errors.As(err, &hk) || *failures >= 30 { // ~5 minutes of errors
			m.updateFor(gen, func(st *sshState) {
				st.Phase, st.Message = phaseError, "连接服务器失败，已停止跟踪："+err.Error()
			})
			return false
		}
		m.updateFor(gen, func(st *sshState) { st.Message = "连接服务器失败（会自动重试）：" + err.Error() })
		return true
	}
	*failures = 0
	alive, shutdown := m.readStatus(gen, out)
	if !alive {
		phase, msg := phaseError, "服务进程退出了，详情见日志"
		if shutdown || st.Phase == phaseStopping {
			phase, msg = phaseStopped, "已停止，GPU 已释放"
		}
		m.updateFor(gen, func(st *sshState) { st.Phase, st.Message = phase, msg })
		return false
	}
	if st.Phase == phaseStopping {
		return true
	}
	st, _ = m.snapshot()
	if st.PublicURL == "" {
		m.updateFor(gen, func(st *sshState) {
			st.Phase, st.Message = phaseStarting, "正在安装依赖、下载并加载模型（首次约 10 到 30 分钟），可以随时停止"
		})
		return true
	}
	if err := speechHealth(ctx, m.health, st.PublicURL); err != nil {
		if st.Phase == phaseRunning {
			m.updateFor(gen, func(st *sshState) { st.Message = "服务暂时无法访问：" + err.Error() })
		} else {
			m.updateFor(gen, func(st *sshState) {
				st.Phase, st.Message = phaseStarting, "ngrok 已连通，正在安装依赖、下载并加载模型（首次约 10 到 30 分钟），可以随时停止"
			})
		}
		return true
	}
	if st.Phase != phaseRunning {
		msg := "运行中"
		if err := m.applyProviders(st.PublicURL); err != nil {
			msg = "服务已启动，但更新模型配置失败：" + err.Error()
		}
		m.updateFor(gen, func(st *sshState) {
			if st.Phase != phaseStopping {
				st.Phase, st.ReadyAt, st.Message = phaseRunning, time.Now(), msg
			}
		})
	} else if st.Message != "运行中" {
		m.updateFor(gen, func(st *sshState) { st.Message = "运行中" })
	}
	return true
}

func (m *sshManager) applyProviders(publicURL string) error {
	s, err := m.settings()
	if err != nil {
		return err
	}
	asrID, ttsID, err := m.srv.applySpeechProviders(speechProviders{
		ASRID: s.ASRProviderID, TTSID: s.TTSProviderID, ASRName: "自有服务器语音识别", TTSName: "自有服务器语音合成",
		URL: publicURL, Key: s.ServiceKey, ASREngine: s.ASREngine, ASRModel: s.ASRModel,
		TTSEngine: s.TTSEngine, TTSModel: s.TTSModel, ApplyToDefaultAgent: s.ApplyToDefaultAgent,
	})
	if err != nil {
		return err
	}
	if asrID != s.ASRProviderID || ttsID != s.TTSProviderID {
		s.ASRProviderID, s.TTSProviderID = asrID, ttsID
		return m.srv.store.SetSetting(sshSettingsKey, s)
	}
	return nil
}

// probe logs in and reports the Python version and GPUs.
func (m *sshManager) probe(ctx context.Context, s *sshdeploy.Settings, trustNew bool) (string, error) {
	cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	c, err := m.dial(cctx, s, trustNew)
	if err != nil {
		return "", err
	}
	defer c.Close()
	py := sshdeploy.Quote(s.Python)
	out, err := c.Run(cctx, py+` -c 'import sys; print("Python", sys.version.split()[0])' 2>&1 || echo "找不到 Python：`+s.Python+`"; `+
		`nvidia-smi --query-gpu=index,name,memory.total --format=csv,noheader 2>/dev/null || echo "没有找到 NVIDIA GPU（nvidia-smi 不可用）"; `+
		`df -h `+sshdeploy.Quote(parentDir(s.Dir))+` 2>/dev/null | tail -n 1 | awk '{print "磁盘可用 " $4}'; true`, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// parentDir is the closest directory of the working dir that already exists, roughly.
func parentDir(dir string) string {
	if strings.HasPrefix(dir, "~") {
		return "~"
	}
	return "/"
}

// ---- HTTP handlers ----

func maskSSH(s sshdeploy.Settings) sshdeploy.Settings {
	for _, p := range []*string{&s.Password, &s.PrivateKey, &s.Passphrase, &s.NgrokToken, &s.ServiceKey} {
		if *p != "" {
			*p = secretMask
		}
	}
	return s
}

func (s *Server) handleGetSSHSpeech(w http.ResponseWriter, r *http.Request) {
	set, err := s.ssh.settings()
	if err != nil {
		storeErr(w, err)
		return
	}
	st, logs := s.ssh.snapshot()
	writeJSON(w, http.StatusOK, map[string]any{"settings": maskSSH(set), "state": st, "logs": logs})
}

func (s *Server) decodeSSH(w http.ResponseWriter, r *http.Request, in *sshdeploy.Settings) bool {
	if !decode(w, r, in) {
		return false
	}
	old, err := s.ssh.settings()
	if err != nil {
		storeErr(w, err)
		return false
	}
	for _, f := range []struct{ in, old *string }{
		{&in.Password, &old.Password}, {&in.PrivateKey, &old.PrivateKey},
		{&in.Passphrase, &old.Passphrase}, {&in.NgrokToken, &old.NgrokToken},
	} {
		if *f.in == secretMask {
			*f.in = *f.old
		}
	}
	// server-managed fields are never taken from the client
	in.ServiceKey, in.ASRProviderID, in.TTSProviderID = old.ServiceKey, old.ASRProviderID, old.TTSProviderID
	in.HostKey, in.HostKeyFor = old.HostKey, old.HostKeyFor
	in.Normalize()
	return true
}

func (s *Server) handleSaveSSHSpeech(w http.ResponseWriter, r *http.Request) {
	var in sshdeploy.Settings
	if !s.decodeSSH(w, r, &in) {
		return
	}
	if err := s.store.SetSetting(sshSettingsKey, in); err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maskSSH(in))
}

// handleTestSSHSpeech logs in with the settings in the body. trust_new_host_key accepts a
// changed host key.
func (s *Server) handleTestSSHSpeech(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	var flags struct {
		TrustNewHostKey bool `json:"trust_new_host_key"`
	}
	_ = json.Unmarshal(body, &flags)
	r.Body = io.NopCloser(bytes.NewReader(body))
	var set sshdeploy.Settings
	if !s.decodeSSH(w, r, &set) {
		return
	}
	if err := set.ValidateConn(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	info, err := s.ssh.probe(r.Context(), &set, flags.TrustNewHostKey)
	if err != nil {
		var hk *sshdeploy.ErrHostKeyChanged
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "host_key_changed": errors.As(err, &hk)})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "info": info, "host_key": set.HostKey})
}

func (s *Server) handleStartSSHSpeech(w http.ResponseWriter, r *http.Request) {
	if err := s.ssh.start(r.Context()); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st, _ := s.ssh.snapshot()
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleStopSSHSpeech(w http.ResponseWriter, r *http.Request) {
	if err := s.ssh.stop(r.Context()); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st, _ := s.ssh.snapshot()
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleResetSSHSpeech(w http.ResponseWriter, r *http.Request) {
	m := s.ssh
	m.stopMonitor()
	m.mu.Lock()
	m.gen++
	m.logs = nil
	m.mu.Unlock()
	m.update(func(st *sshState) { *st = sshState{Phase: phaseIdle} })
	st, _ := m.snapshot()
	writeJSON(w, http.StatusOK, st)
}
