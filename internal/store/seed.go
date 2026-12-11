package store

import "github.com/kunker002/xiaozhi-ai-server-go/internal/config"

// Seed writes the providers and agent from config on first start (empty database).
func Seed(s *Store, seed config.SeedConfig) error {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM providers`).Scan(&n); err != nil || n > 0 {
		return err
	}
	ids := map[string]int64{}
	for _, sp := range seed.Providers {
		p := &Provider{Kind: sp.Kind, Name: sp.Name, Type: sp.Type, Config: sp.Config}
		if err := s.SaveProvider(p); err != nil {
			return err
		}
		ids[sp.Name] = p.ID
	}
	if seed.Agent.Name == "" {
		return nil
	}
	a := &Agent{
		Name: seed.Agent.Name, SystemPrompt: seed.Agent.SystemPrompt,
		ASRID: ids[seed.Agent.ASR], LLMID: ids[seed.Agent.LLM], TTSID: ids[seed.Agent.TTS],
		Voice: seed.Agent.Voice, MaxHistory: 20, IsDefault: true,
	}
	return s.SaveAgent(a)
}
