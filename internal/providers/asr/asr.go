// Package asr provides speech recognition providers.
package asr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/audio"
)

// Provider transcribes 16kHz mono PCM.
type Provider interface {
	Transcribe(ctx context.Context, pcm []int16, sampleRate int) (string, error)
}

func New(typ string, cfg map[string]any) (Provider, error) {
	switch typ {
	case "openai", "":
		return NewOpenAI(cfg)
	default:
		return nil, fmt.Errorf("unknown asr type %q", typ)
	}
}

// OpenAI calls an OpenAI-compatible /audio/transcriptions endpoint. Works with
// OpenAI Whisper, Groq, SiliconFlow (FunAudioLLM/SenseVoiceSmall), local
// faster-whisper servers and others.
type OpenAI struct {
	BaseURL  string
	APIKey   string
	Model    string
	Language string
	Client   *http.Client
}

func str(cfg map[string]any, k string) string {
	if v, ok := cfg[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func NewOpenAI(cfg map[string]any) (*OpenAI, error) {
	o := &OpenAI{
		BaseURL:  strings.TrimRight(str(cfg, "base_url"), "/"),
		APIKey:   str(cfg, "api_key"),
		Model:    str(cfg, "model"),
		Language: str(cfg, "language"),
		Client:   &http.Client{Timeout: 60 * time.Second},
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com/v1"
	}
	if o.Model == "" {
		o.Model = "whisper-1"
	}
	return o, nil
}

func (o *OpenAI) Transcribe(ctx context.Context, pcm []int16, sampleRate int) (string, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, err := w.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	fw.Write(audio.WAV(pcm, sampleRate))
	w.WriteField("model", o.Model)
	w.WriteField("response_format", "json")
	if o.Language != "" {
		w.WriteField("language", o.Language)
	}
	w.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/audio/transcriptions", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if o.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asr http %d: %s", resp.StatusCode, data)
	}
	var r struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return strings.TrimSpace(string(data)), nil
	}
	return cleanSenseVoice(strings.TrimSpace(r.Text)), nil
}

// cleanSenseVoice removes SenseVoice tags such as <|zh|><|NEUTRAL|>.
func cleanSenseVoice(s string) string {
	for {
		i := strings.Index(s, "<|")
		if i < 0 {
			return strings.TrimSpace(s)
		}
		j := strings.Index(s[i:], "|>")
		if j < 0 {
			return strings.TrimSpace(s)
		}
		s = s[:i] + s[i+j+2:]
	}
}
