package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
)

// Shared by the Kaggle and SSH speech services, which run the same speech server.

// speechHealth checks the gateway's /health; it is ready once the models report ok.
func speechHealth(ctx context.Context, c *http.Client, publicURL string) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(publicURL, "/v1")+"/health", nil)
	resp, err := c.Do(req)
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

type speechProviders struct {
	ASRID, TTSID        int64
	ASRName, TTSName    string
	URL, Key            string
	ASREngine, ASRModel string
	TTSEngine, TTSModel string
	ApplyToDefaultAgent bool
}

// applySpeechProviders creates or updates the ASR / TTS providers pointing at a speech server
// and optionally switches the default agent to them. It returns the provider ids.
func (s *Server) applySpeechProviders(p speechProviders) (asrID, ttsID int64, err error) {
	asrModel := p.ASRModel
	if asrModel == "" {
		asrModel = p.ASREngine
	}
	ttsModel := p.TTSModel
	if ttsModel == "" {
		ttsModel = p.TTSEngine
	}
	voice := "default"
	if p.TTSEngine == "qwen3" {
		voice = "Vivian"
		if strings.Contains(strings.ToLower(p.TTSModel), "base") {
			voice = ""
		}
	}
	upsert := func(id int64, kind, name string, cfg map[string]any) (int64, error) {
		pr := &store.Provider{Kind: kind, Name: name, Type: "openai", Config: cfg}
		if id != 0 {
			if old, err := s.store.GetProvider(id); err == nil && old.Kind == kind {
				pr.ID = old.ID
				pr.Name = old.Name
			}
		}
		if err := s.store.SaveProvider(pr); err != nil {
			return 0, err
		}
		return pr.ID, nil
	}
	asrID, err = upsert(p.ASRID, "asr", p.ASRName, map[string]any{
		"base_url": p.URL, "api_key": p.Key, "model": asrModel, "language": "auto",
	})
	if err != nil {
		return 0, 0, err
	}
	ttsID, err = upsert(p.TTSID, "tts", p.TTSName, map[string]any{
		"base_url": p.URL, "api_key": p.Key, "model": ttsModel, "voice": voice,
		"response_format": "pcm", "sample_rate": 24000,
	})
	if err != nil {
		return 0, 0, err
	}
	if p.ApplyToDefaultAgent {
		a, err := s.store.DefaultAgent()
		if err != nil {
			return 0, 0, err
		}
		if a.ASRID != asrID || a.TTSID != ttsID {
			a.ASRID, a.TTSID, a.Voice = asrID, ttsID, ""
			if err := s.store.SaveAgent(a); err != nil {
				return 0, 0, err
			}
		}
	}
	return asrID, ttsID, nil
}
