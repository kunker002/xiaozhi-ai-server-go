// Package config loads the static server configuration (config.yaml).
// Runtime settings such as agents, model providers and device bindings live in
// the database and are edited from the manager console.
package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server   ServerConfig   `yaml:"server"`
	Admin    AdminConfig    `yaml:"admin"`
	Database DatabaseConfig `yaml:"database"`
	Audio    AudioConfig    `yaml:"audio"`
	VAD      VADConfig      `yaml:"vad"`
	Chat     ChatConfig     `yaml:"chat"`
	// Seed providers and agent are written to the database on first start only.
	Seed SeedConfig `yaml:"seed"`
}

type ServerConfig struct {
	// Listen address, e.g. ":8000".
	Addr string `yaml:"addr"`
	// Public WebSocket URL sent to devices by the OTA endpoint. When empty the
	// server derives it from the OTA request's Host header.
	WebsocketURL string `yaml:"websocket_url"`
	// Timezone offset in hours, reported to devices by OTA.
	TimezoneOffset int `yaml:"timezone_offset"`
	// Device authentication.
	Auth DeviceAuthConfig `yaml:"auth"`
	// Directory that holds firmware binaries named <model>_<version>.bin.
	FirmwareDir string `yaml:"firmware_dir"`
}

type DeviceAuthConfig struct {
	Enabled bool `yaml:"enabled"`
	// HMAC secret used to sign device tokens.
	Secret string `yaml:"secret"`
	// Token lifetime in seconds (default 30 days).
	ExpireSeconds int64 `yaml:"expire_seconds"`
	// Devices in this list may connect without a token.
	AllowedDevices []string `yaml:"allowed_devices"`
}

type AdminConfig struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	// Secret used to sign manager console sessions.
	Secret string `yaml:"secret"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
}

type AudioConfig struct {
	// Sample rate of audio sent to devices (opus). 16000 or 24000 are typical.
	OutputSampleRate int `yaml:"output_sample_rate"`
	// Opus frame duration in milliseconds.
	FrameDuration int `yaml:"frame_duration"`
}

type VADConfig struct {
	// RMS threshold (0-32767) above which a 20ms frame counts as speech.
	Threshold float64 `yaml:"threshold"`
	// Silence after speech, in ms, that ends an utterance in auto mode.
	MinSilenceMs int `yaml:"min_silence_ms"`
	// Minimum speech duration to accept an utterance.
	MinSpeechMs int `yaml:"min_speech_ms"`
}

type ChatConfig struct {
	WakeupWords []string `yaml:"wakeup_words"`
	// Reply spoken when the device sends a wake word.
	Greeting string `yaml:"greeting"`
	// Phrases that end the conversation.
	ExitWords []string `yaml:"exit_words"`
	// Close the connection after this many seconds without voice.
	IdleTimeoutSeconds int `yaml:"idle_timeout_seconds"`
	// Maximum number of tool-call rounds per user turn.
	MaxToolRounds int `yaml:"max_tool_rounds"`
}

type SeedConfig struct {
	Providers []SeedProvider `yaml:"providers"`
	Agent     SeedAgent      `yaml:"agent"`
}

type SeedProvider struct {
	Kind   string         `yaml:"kind"` // asr | llm | tts
	Name   string         `yaml:"name"`
	Type   string         `yaml:"type"`
	Config map[string]any `yaml:"config"`
}

type SeedAgent struct {
	Name         string `yaml:"name"`
	SystemPrompt string `yaml:"system_prompt"`
	ASR          string `yaml:"asr"`
	LLM          string `yaml:"llm"`
	TTS          string `yaml:"tts"`
	Voice        string `yaml:"voice"`
}

func Default() *Config {
	return &Config{
		Server: ServerConfig{Addr: ":8000", TimezoneOffset: 8, FirmwareDir: "data/firmware",
			Auth: DeviceAuthConfig{ExpireSeconds: 30 * 24 * 3600}},
		Admin:    AdminConfig{Username: "admin", Password: "admin123"},
		Database: DatabaseConfig{Path: "data/xiaozhi.db"},
		Audio:    AudioConfig{OutputSampleRate: 24000, FrameDuration: 60},
		VAD:      VADConfig{Threshold: 600, MinSilenceMs: 800, MinSpeechMs: 200},
		Chat: ChatConfig{
			WakeupWords:        []string{"你好小智", "嘿你好呀", "你好小志", "小爱同学"},
			Greeting:           "我在呢，请说。",
			ExitWords:          []string{"再见", "拜拜", "退出"},
			IdleTimeoutSeconds: 120,
			MaxToolRounds:      5,
		},
	}
}

func Load(path string) (*Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return nil, err
	}
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.Audio.OutputSampleRate == 0 {
		cfg.Audio.OutputSampleRate = 24000
	}
	if cfg.Audio.FrameDuration == 0 {
		cfg.Audio.FrameDuration = 60
	}
	if cfg.Admin.Secret == "" {
		cfg.Admin.Secret = cfg.Admin.Password + "-xiaozhi-admin"
	}
	if cfg.Server.Auth.Secret == "" {
		cfg.Server.Auth.Secret = cfg.Admin.Secret + "-device"
	}
	if cfg.Chat.MaxToolRounds <= 0 {
		cfg.Chat.MaxToolRounds = 5
	}
	return cfg, nil
}
