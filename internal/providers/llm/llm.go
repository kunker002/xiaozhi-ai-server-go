// Package llm provides chat completion providers. Any OpenAI-compatible API works:
// OpenAI, DeepSeek, Qwen (DashScope), Zhipu GLM, Doubao (Ark), Moonshot, Ollama, etc.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// ReasoningContent is the thinking text of a reasoning model (DeepSeek, Kimi, Qwen).
	// Within one turn it must be sent back with the assistant's tool calls, or those APIs reject the request.
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string     `json:"tool_call_id,omitempty"`
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

type Function struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

// Delta is one streamed chunk. Content deltas arrive as they are produced; ToolCalls
// is set once, on the final delta, when the model asked for tools.
type Delta struct {
	Content   string
	Reasoning string
	ToolCalls []ToolCall
	Err       error
}

type Provider interface {
	Stream(ctx context.Context, msgs []Message, tools []Tool) <-chan Delta
}

func New(typ string, cfg map[string]any) (Provider, error) {
	switch typ {
	case "openai", "":
		return NewOpenAI(cfg)
	default:
		return nil, fmt.Errorf("unknown llm type %q", typ)
	}
}

type OpenAI struct {
	BaseURL     string
	APIKey      string
	Model       string
	Temperature *float64
	MaxTokens   int
	Client      *http.Client
}

func str(cfg map[string]any, k string) string {
	if v, ok := cfg[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func NewOpenAI(cfg map[string]any) (*OpenAI, error) {
	o := &OpenAI{
		BaseURL: strings.TrimRight(str(cfg, "base_url"), "/"),
		APIKey:  str(cfg, "api_key"),
		Model:   str(cfg, "model"),
		Client:  &http.Client{Timeout: 120 * time.Second},
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://api.openai.com/v1"
	}
	if o.Model == "" {
		return nil, fmt.Errorf("llm: model is required")
	}
	if v, ok := cfg["temperature"].(float64); ok {
		o.Temperature = &v
	}
	if v, ok := cfg["max_tokens"].(float64); ok {
		o.MaxTokens = int(v)
	} else if v, ok := cfg["max_tokens"].(int); ok {
		o.MaxTokens = v
	}
	return o, nil
}

func (o *OpenAI) Stream(ctx context.Context, msgs []Message, tools []Tool) <-chan Delta {
	ch := make(chan Delta, 32)
	go func() {
		defer close(ch)
		if err := o.stream(ctx, msgs, tools, ch); err != nil {
			select {
			case ch <- Delta{Err: err}:
			case <-ctx.Done():
			}
		}
	}()
	return ch
}

func (o *OpenAI) stream(ctx context.Context, msgs []Message, tools []Tool, ch chan<- Delta) error {
	body := map[string]any{"model": o.Model, "messages": msgs, "stream": true}
	if len(tools) > 0 {
		body["tools"] = tools
	}
	if o.Temperature != nil {
		body["temperature"] = *o.Temperature
	}
	if o.MaxTokens > 0 {
		body["max_tokens"] = o.MaxTokens
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.BaseURL+"/chat/completions", bytes.NewReader(data))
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
		return fmt.Errorf("llm http %d: %s", resp.StatusCode, b)
	}

	type chunk struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
		} `json:"choices"`
	}
	calls := map[int]*ToolCall{}
	order := []int{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var c chunk
		if err := json.Unmarshal([]byte(payload), &c); err != nil {
			continue
		}
		for _, choice := range c.Choices {
			if choice.Delta.Content != "" || choice.Delta.ReasoningContent != "" {
				select {
				case ch <- Delta{Content: choice.Delta.Content, Reasoning: choice.Delta.ReasoningContent}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			for _, tc := range choice.Delta.ToolCalls {
				call, ok := calls[tc.Index]
				if !ok {
					call = &ToolCall{Type: "function"}
					calls[tc.Index] = call
					order = append(order, tc.Index)
				}
				if tc.ID != "" {
					call.ID = tc.ID
				}
				if tc.Function.Name != "" {
					call.Function.Name += tc.Function.Name
				}
				call.Function.Arguments += tc.Function.Arguments
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(order) > 0 {
		out := make([]ToolCall, 0, len(order))
		for i, idx := range order {
			c := calls[idx]
			if c.ID == "" {
				c.ID = fmt.Sprintf("call_%d", i)
			}
			if c.Function.Arguments == "" {
				c.Function.Arguments = "{}"
			}
			out = append(out, *c)
		}
		select {
		case ch <- Delta{ToolCalls: out}:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
