// Package sshdeploy runs the speech service on the user's own GPU server over SSH.
package sshdeploy

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// Settings is what the console stores for the SSH speech service.
type Settings struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	AuthType   string `json:"auth_type"` // password | key
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
	Passphrase string `json:"passphrase"`

	// HostKey is the SHA256 fingerprint HostKeyFor ("host:port") presented on first connect.
	HostKey    string `json:"host_key"`
	HostKeyFor string `json:"host_key_for"`

	NgrokToken  string `json:"ngrok_token"`
	NgrokDomain string `json:"ngrok_domain"`

	Dir         string `json:"dir"`    // working directory on the server
	Python      string `json:"python"` // interpreter whose torch the virtualenvs reuse
	Port0       int    `json:"service_port"`
	GPUs        string `json:"gpus"` // e.g. "0,1"; empty = all
	HFEndpoint  string `json:"hf_endpoint"`
	PipIndexURL string `json:"pip_index_url"`

	ASREngine  string  `json:"asr_engine"`
	ASRModel   string  `json:"asr_model"`
	TTSEngine  string  `json:"tts_engine"`
	TTSModel   string  `json:"tts_model"`
	ModelDType string  `json:"model_dtype"`
	MaxHours   float64 `json:"max_hours"` // 0 = until stopped

	ApplyToDefaultAgent bool `json:"apply_to_default_agent"`

	ServiceKey    string `json:"service_key"`
	ASRProviderID int64  `json:"asr_provider_id"`
	TTSProviderID int64  `json:"tts_provider_id"`
}

var (
	ASREngines = []string{"sensevoice", "qwen3", "firered", "whisper"}
	TTSEngines = []string{"cosyvoice", "qwen3"}
	gpusRe     = regexp.MustCompile(`^[0-9]+(,[0-9]+)*$`)
	pathRe     = regexp.MustCompile(`^[A-Za-z0-9_./~+-]+$`)
)

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Normalize fills defaults.
func (s *Settings) Normalize() {
	for _, p := range []*string{&s.Host, &s.User, &s.NgrokToken, &s.Dir, &s.Python, &s.HFEndpoint, &s.PipIndexURL, &s.ASRModel, &s.TTSModel} {
		*p = strings.TrimSpace(*p)
	}
	s.GPUs = strings.ReplaceAll(strings.TrimSpace(s.GPUs), " ", "")
	s.NgrokDomain = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s.NgrokDomain), "https://"), "http://"), "/")
	if s.Port == 0 {
		s.Port = 22
	}
	if s.User == "" {
		s.User = "root"
	}
	if s.AuthType != "key" {
		s.AuthType = "password"
	}
	if s.Dir == "" {
		s.Dir = "~/xiaozhi-speech"
	}
	if s.Python == "" {
		s.Python = "python3"
	}
	if s.Port0 == 0 {
		s.Port0 = 18000
	}
	if s.ASREngine == "" {
		s.ASREngine = "sensevoice"
	}
	if s.TTSEngine == "" {
		s.TTSEngine = "cosyvoice"
	}
	if s.ModelDType == "" {
		s.ModelDType = "float16"
	}
	if s.MaxHours < 0 {
		s.MaxHours = 0
	}
}

// ValidateConn checks what is needed to log in.
func (s *Settings) ValidateConn() error {
	switch {
	case s.Host == "":
		return errors.New("请填写服务器地址")
	case s.Port < 1 || s.Port > 65535:
		return errors.New("SSH 端口不对")
	case s.AuthType == "password" && s.Password == "":
		return errors.New("请填写 SSH 密码")
	case s.AuthType == "key" && s.PrivateKey == "":
		return errors.New("请填写 SSH 私钥")
	}
	return nil
}

// Validate checks what is needed to start the service.
func (s *Settings) Validate() error {
	if err := s.ValidateConn(); err != nil {
		return err
	}
	switch {
	case s.NgrokToken == "":
		return errors.New("请填写 ngrok Authtoken")
	case !pathRe.MatchString(s.Dir) || strings.Contains(s.Dir, ".."):
		return errors.New("工作目录只能包含字母、数字和 _ . / ~ + -")
	case !pathRe.MatchString(s.Python):
		return errors.New("Python 路径只能包含字母、数字和 _ . / ~ + -")
	case s.Port0 < 1024 || s.Port0 > 65533:
		return errors.New("服务端口要在 1024 到 65533 之间")
	case s.GPUs != "" && !gpusRe.MatchString(s.GPUs):
		return errors.New("GPU 编号格式像 0 或 0,1")
	case !contains(ASREngines, s.ASREngine):
		return fmt.Errorf("不支持的语音识别引擎 %q", s.ASREngine)
	case !contains(TTSEngines, s.TTSEngine):
		return fmt.Errorf("不支持的语音合成引擎 %q", s.TTSEngine)
	case s.ModelDType != "float16" && s.ModelDType != "float32" && s.ModelDType != "bfloat16":
		return errors.New("精度只能是 float16、bfloat16 或 float32")
	}
	return nil
}

// Addr is host:port.
func (s *Settings) Addr() string { return net.JoinHostPort(s.Host, strconv.Itoa(s.Port)) }

// ConfigJSON is the config.json the launcher reads; it holds the ngrok token and service key.
func (s *Settings) ConfigJSON() []byte {
	b, _ := json.MarshalIndent(map[string]any{
		"ngrok_token":  s.NgrokToken,
		"ngrok_domain": s.NgrokDomain,
		"api_key":      s.ServiceKey,
		"config": map[string]any{
			"ASR_ENGINE":    s.ASREngine,
			"ASR_MODEL":     s.ASRModel,
			"TTS_ENGINE":    s.TTSEngine,
			"TTS_MODEL":     s.TTSModel,
			"MODEL_DTYPE":   s.ModelDType,
			"MAX_HOURS":     s.MaxHours,
			"PORT":          s.Port0,
			"GPUS":          s.GPUs,
			"HF_ENDPOINT":   s.HFEndpoint,
			"PIP_INDEX_URL": s.PipIndexURL,
		},
	}, "", "  ")
	return b
}

// Quote returns a shell word for a validated path; a leading ~/ still expands to $HOME.
func Quote(p string) string {
	if p == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(p, "~/") {
		return `"$HOME"/'` + p[2:] + `'`
	}
	return "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
}

// ErrHostKeyChanged means the server presented a different key than the trusted one.
type ErrHostKeyChanged struct{ Got, Want string }

func (e *ErrHostKeyChanged) Error() string {
	return fmt.Sprintf("服务器指纹变了（之前是 %s，现在是 %s）。如果服务器重装过系统，点「测试连接」并信任新指纹；否则可能有人在冒充这台服务器", e.Want, e.Got)
}

// Conn is a logged-in SSH connection.
type Conn struct {
	c       *ssh.Client
	HostKey string // fingerprint the server presented
}

// Dial logs in. With trustNew, any host key is accepted (and returned in HostKey); otherwise
// it must match s.HostKey when that is set.
func Dial(ctx context.Context, s *Settings, trustNew bool) (*Conn, error) {
	var auth []ssh.AuthMethod
	if s.AuthType == "key" {
		var signer ssh.Signer
		var err error
		if s.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(s.PrivateKey), []byte(s.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(s.PrivateKey))
		}
		if err != nil {
			var pe *ssh.PassphraseMissingError
			if errors.As(err, &pe) {
				return nil, errors.New("私钥有密码保护，请填写私钥密码")
			}
			return nil, fmt.Errorf("私钥格式不对：%v", err)
		}
		auth = append(auth, ssh.PublicKeys(signer))
	} else {
		pw := s.Password
		auth = append(auth, ssh.Password(pw), ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
			out := make([]string, len(qs))
			for i := range out {
				out[i] = pw
			}
			return out, nil
		}))
	}
	conn := &Conn{}
	cfg := &ssh.ClientConfig{
		User: s.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fp := ssh.FingerprintSHA256(key)
			conn.HostKey = fp
			if !trustNew && s.HostKey != "" && s.HostKeyFor == s.Addr() && subtle.ConstantTimeCompare([]byte(fp), []byte(s.HostKey)) != 1 {
				return &ErrHostKeyChanged{Got: fp, Want: s.HostKey}
			}
			return nil
		},
		Timeout: 15 * time.Second,
	}
	addr := s.Addr()
	d := net.Dialer{Timeout: 15 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("连不上 %s：%v", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = nc.SetDeadline(dl)
	} else {
		_ = nc.SetDeadline(time.Now().Add(30 * time.Second))
	}
	sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		var hk *ErrHostKeyChanged
		if errors.As(err, &hk) {
			return nil, hk
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return nil, errors.New("SSH 登录失败：用户名、密码或私钥不对")
		}
		return nil, fmt.Errorf("SSH 握手失败：%v", err)
	}
	_ = nc.SetDeadline(time.Time{})
	conn.c = ssh.NewClient(sc, chans, reqs)
	return conn, nil
}

func (c *Conn) Close() error { return c.c.Close() }

// Run runs a shell command, feeding stdin, and returns stdout; a non-zero exit is an error
// carrying stderr.
func (c *Conn) Run(ctx context.Context, cmd string, stdin []byte) (string, error) {
	sess, err := c.c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	var out, errb bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errb
	if stdin != nil {
		sess.Stdin = bytes.NewReader(stdin)
	}
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		sess.Close()
		return out.String(), ctx.Err()
	}
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if len(msg) > 800 {
			msg = msg[len(msg)-800:]
		}
		var ee *ssh.ExitError
		if errors.As(err, &ee) && msg != "" {
			return out.String(), errors.New(msg)
		}
		if msg != "" {
			return out.String(), fmt.Errorf("%v: %s", err, msg)
		}
		return out.String(), err
	}
	return out.String(), nil
}

// Upload writes data to path (a quoted shell word) with mode 600.
func (c *Conn) Upload(ctx context.Context, path string, data []byte) error {
	_, err := c.Run(ctx, "umask 077 && cat > "+path, data)
	return err
}
