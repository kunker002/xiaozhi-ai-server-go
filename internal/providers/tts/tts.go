// Package tts provides text-to-speech providers that stream 16-bit mono PCM.
package tts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/audio"
)

// Provider synthesizes text. onPCM is called with successive PCM chunks at SampleRate().
type Provider interface {
	Synthesize(ctx context.Context, text, voice string, onPCM func([]int16) error) error
	SampleRate() int
}

func New(typ string, cfg map[string]any) (Provider, error) {
	switch typ {
	case "openai", "":
		return NewOpenAI(cfg)
	default:
		return nil, fmt.Errorf("unknown tts type %q", typ)
	}
}

func str(cfg map[string]any, k string) string {
	if v, ok := cfg[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// OpenAI calls an OpenAI-compatible /audio/speech endpoint with response_format
// "pcm" (streamed) or "wav". Works with OpenAI, SiliconFlow (CosyVoice2 and
// others), Kokoro-FastAPI, openedai-speech and similar servers.
type OpenAI struct {
	BaseURL        string
	APIKey         string
	Model          string
	Voice          string
	ResponseFormat string
	Rate           int
	Speed          float64
	sendRate       bool
	Instructions   string
	Client         *http.Client
}

func NewOpenAI(cfg map[string]any) (*OpenAI, error) {
	o := &OpenAI{
		BaseURL:        strings.TrimRight(str(cfg, "base_url"), "/"),
		APIKey:         str(cfg, "api_key"),
		Model:          str(cfg, "model"),
		Voice:          str(cfg, "voice"),
		ResponseFormat: strings.ToLower(str(cfg, "response_format")),
		Instructions:   str(cfg, "instructions"),
		Client:         &http.Client{Timeout: 120 * time.Second},
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com/v1"
	}
	if o.Model == "" {
		o.Model = "gpt-4o-mini-tts"
	}
	if o.ResponseFormat == "" {
		o.ResponseFormat = "pcm"
	}
	if o.ResponseFormat != "pcm" && o.ResponseFormat != "wav" {
		return nil, fmt.Errorf("tts: response_format must be pcm or wav")
	}
	o.Rate = 24000
	if r, err := strconv.Atoi(str(cfg, "sample_rate")); err == nil && r > 0 {
		o.Rate = r
		o.sendRate = true
	}
	if s, err := strconv.ParseFloat(str(cfg, "speed"), 64); err == nil {
		o.Speed = s
	}
	return o, nil
}

func (o *OpenAI) SampleRate() int { return o.Rate }

func (o *OpenAI) Synthesize(ctx context.Context, text, voice string, onPCM func([]int16) error) error {
	if voice == "" {
		voice = o.Voice
	}
	if voice == "" {
		voice = "alloy"
	}
	body := map[string]any{
		"model":           o.Model,
		"input":           text,
		"voice":           voice,
		"response_format": o.ResponseFormat,
	}
	// OpenAI always returns 24kHz PCM; other servers (e.g. SiliconFlow) accept a rate.
	if o.sendRate {
		body["sample_rate"] = o.Rate
	}
	if o.Speed > 0 {
		body["speed"] = o.Speed
	}
	if o.Instructions != "" {
		body["instructions"] = o.Instructions
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/audio/speech", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	resp, err := o.Client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("tts http %d: %s", resp.StatusCode, b)
	}
	if o.ResponseFormat == "wav" {
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		pcm, rate, ok := audio.ParseWAV(b)
		if !ok {
			return fmt.Errorf("tts: invalid wav response")
		}
		return onPCM(audio.Resample(pcm, rate, o.Rate))
	}
	// Raw PCM: forward chunks as they arrive, keeping sample alignment.
	buf := make([]byte, 8192)
	var carry []byte
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			chunk := append(carry, buf[:n]...)
			even := len(chunk) &^ 1
			if even > 0 {
				if cbErr := onPCM(audio.BytesToPCM(chunk[:even])); cbErr != nil {
					return cbErr
				}
			}
			carry = append([]byte(nil), chunk[even:]...)
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
