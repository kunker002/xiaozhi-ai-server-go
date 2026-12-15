// Package session implements the xiaozhi WebSocket protocol for one device connection:
// hello negotiation, listen/abort control, audio in -> VAD -> ASR -> LLM (+tools) -> TTS -> audio out.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"

	"github.com/kunker002/xiaozhi-ai-server-go/internal/audio"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/providers/llm"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/store"
	"github.com/kunker002/xiaozhi-ai-server-go/internal/vad"
)

const asrRate = 16000

// Params describe a new connection.
type Params struct {
	DeviceID        string
	ClientID        string
	ProtocolVersion int
	RemoteAddr      string
}

type Session struct {
	m        *Manager
	log      *slog.Logger
	ws       *websocket.Conn
	wmu      sync.Mutex
	id       string
	deviceID string
	clientID string
	remote   string
	version  int

	ctx    context.Context
	cancel context.CancelFunc

	p *pipeline

	// Negotiated audio parameters.
	inFormat   string
	inRate     int
	outFormat  string
	outRate    int
	frameMs    int
	dec        *audio.OpusDecoder
	vad        *vad.Detector
	helloDone  bool
	mcp        *deviceMCP
	features   map[string]any
	audioStamp uint32

	mu          sync.Mutex
	listening   bool
	mode        string
	speaking    bool
	inSpeech    bool
	utter       []int16
	preroll     []int16
	turnCancel  context.CancelFunc
	turnDone    chan struct{}
	dialogue    []llm.Message
	connectedAt time.Time
	lastActive  time.Time
	closeAfter  bool
}

// Serve runs a session until the connection closes.
func (m *Manager) Serve(ws *websocket.Conn, p Params) {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Session{
		m: m, ws: ws, id: uuid.NewString(), deviceID: p.DeviceID, clientID: p.ClientID,
		remote: p.RemoteAddr, version: p.ProtocolVersion, ctx: ctx, cancel: cancel,
		inFormat: "opus", inRate: 16000, outFormat: "opus",
		outRate: m.cfg.Audio.OutputSampleRate, frameMs: m.cfg.Audio.FrameDuration,
		mode: "auto", connectedAt: time.Now(), lastActive: time.Now(),
	}
	s.log = m.log.With("device", p.DeviceID, "session", s.id[:8])
	s.vad = vad.New(m.cfg.VAD.Threshold, m.cfg.VAD.MinSilenceMs, m.cfg.VAD.MinSpeechMs, asrRate)
	defer ws.Close()
	defer cancel()

	if err := m.store.TouchDevice(p.DeviceID, p.ClientID, "", ""); err != nil {
		s.log.Warn("register device", "err", err)
	}
	pl, err := m.resolve(p.DeviceID)
	if err != nil {
		s.log.Error("resolve agent", "err", err)
		s.sendJSON(map[string]any{"type": "alert", "status": "error", "message": err.Error()})
		return
	}
	s.p = pl
	s.loadHistory()

	m.add(s)
	defer m.remove(s)
	s.log.Info("device connected", "remote", p.RemoteAddr, "agent", pl.agent.Name, "protocol", p.ProtocolVersion)
	go s.idleWatch()

	for {
		typ, data, err := ws.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) && ctx.Err() == nil {
				s.log.Debug("read", "err", err)
			}
			break
		}
		switch typ {
		case websocket.TextMessage:
			s.handleText(data)
		case websocket.BinaryMessage:
			s.handleAudio(data)
		}
	}
	s.abortTurn()
	s.log.Info("device disconnected")
}

// Close ends the session.
func (s *Session) Close() {
	s.cancel()
	s.wmu.Lock()
	s.ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "bye"), time.Now().Add(time.Second))
	s.wmu.Unlock()
	s.ws.Close()
}

func (s *Session) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := "idle"
	switch {
	case s.speaking:
		state = "speaking"
	case s.listening:
		state = "listening"
	}
	n := 0
	if s.mcp != nil {
		s.mcp.mu.Lock()
		n = len(s.mcp.tools)
		s.mcp.mu.Unlock()
	}
	return Info{
		SessionID: s.id, DeviceID: s.deviceID, ClientID: s.clientID, AgentID: s.p.agent.ID, AgentName: s.p.agent.Name,
		RemoteAddr: s.remote, AudioFormat: s.inFormat, State: state, ConnectedAt: s.connectedAt, LastActive: s.lastActive,
		DeviceTools: n,
	}
}

func (s *Session) touch() {
	s.mu.Lock()
	s.lastActive = time.Now()
	s.mu.Unlock()
}

func (s *Session) idleWatch() {
	timeout := time.Duration(s.m.cfg.Chat.IdleTimeoutSeconds) * time.Second
	if timeout <= 0 {
		return
	}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.mu.Lock()
			idle := !s.speaking && time.Since(s.lastActive) > timeout
			s.mu.Unlock()
			if idle {
				s.log.Info("closing idle session")
				s.Close()
				return
			}
		}
	}
}

// ---- outgoing ----

func (s *Session) sendJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.ws.WriteMessage(websocket.TextMessage, data)
}

func (s *Session) sendBinary(b []byte) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	s.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return s.ws.WriteMessage(websocket.BinaryMessage, b)
}

func (s *Session) msg(typ string, kv ...any) map[string]any {
	m := map[string]any{"type": typ, "session_id": s.id}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	return m
}

func (s *Session) sendTTSState(state, text string) {
	m := s.msg("tts", "state", state)
	if text != "" {
		m["text"] = text
	}
	s.sendJSON(m)
}

// ---- incoming text ----

func (s *Session) handleText(data []byte) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		s.log.Debug("bad json", "data", string(data))
		return
	}
	switch head.Type {
	case "hello":
		s.handleHello(data)
	case "listen":
		s.handleListen(data)
	case "abort":
		s.abortTurn()
		s.sendTTSState("stop", "")
	case "mcp":
		var m struct {
			Payload json.RawMessage `json:"payload"`
		}
		if json.Unmarshal(data, &m) == nil && s.mcp != nil {
			s.mcp.Handle(m.Payload)
		}
	case "ping":
		s.sendJSON(s.msg("pong"))
	case "iot":
		// Legacy IoT descriptors are superseded by MCP; acknowledge silently.
	default:
		s.log.Debug("unhandled message", "type", head.Type)
	}
}

func (s *Session) handleHello(data []byte) {
	var h struct {
		Version     int            `json:"version"`
		Features    map[string]any `json:"features"`
		AudioParams *struct {
			Format        string `json:"format"`
			SampleRate    int    `json:"sample_rate"`
			Channels      int    `json:"channels"`
			FrameDuration int    `json:"frame_duration"`
		} `json:"audio_params"`
	}
	json.Unmarshal(data, &h)
	if h.AudioParams != nil {
		if strings.EqualFold(h.AudioParams.Format, "pcm") {
			s.inFormat, s.outFormat = "pcm", "pcm"
		}
		if h.AudioParams.SampleRate > 0 {
			s.inRate = h.AudioParams.SampleRate
		}
	}
	if s.inFormat == "opus" {
		dec, err := audio.NewOpusDecoder(s.inRate)
		if err != nil {
			s.log.Error("opus decoder", "err", err)
			return
		}
		s.dec = dec
	}
	s.features = h.Features
	s.helloDone = true
	s.sendJSON(map[string]any{
		"type": "hello", "version": max(h.Version, 1), "transport": "websocket", "session_id": s.id,
		"audio_params": map[string]any{"format": s.outFormat, "sample_rate": s.outRate, "channels": 1, "frame_duration": s.frameMs},
	})
	if v, _ := h.Features["mcp"].(bool); v {
		s.mcp = newDeviceMCP(func(payload any) error { return s.sendJSON(s.msg("mcp", "payload", payload)) })
		go s.mcp.Init(s.ctx)
	}
}

func (s *Session) handleListen(data []byte) {
	var l struct {
		State string `json:"state"`
		Mode  string `json:"mode"`
		Text  string `json:"text"`
	}
	json.Unmarshal(data, &l)
	s.touch()
	switch l.State {
	case "start":
		s.mu.Lock()
		if l.Mode != "" {
			s.mode = l.Mode
		}
		s.listening = true
		s.inSpeech = false
		s.utter = nil
		s.vad.Reset()
		s.mu.Unlock()
	case "stop":
		s.mu.Lock()
		s.listening = false
		pcm := s.utter
		s.utter = nil
		s.inSpeech = false
		manual := s.mode == "manual"
		s.mu.Unlock()
		if manual && len(pcm) > asrRate/5 {
			go s.recognize(pcm)
		}
	case "detect":
		text := strings.TrimSpace(l.Text)
		if text == "" {
			return
		}
		norm := NormalizeCommand(text)
		if slices.ContainsFunc(s.m.cfg.Chat.WakeupWords, func(w string) bool { return NormalizeCommand(w) == norm }) {
			if g := s.m.cfg.Chat.Greeting; g != "" {
				s.startTurn(turnRequest{speakOnly: g})
			}
			return
		}
		s.startTurn(turnRequest{text: text})
	}
}

// ---- incoming audio ----

func (s *Session) handleAudio(data []byte) {
	payload := audio.UnwrapBinary(s.version, data)
	if len(payload) == 0 {
		return
	}
	var pcm []int16
	if s.inFormat == "pcm" {
		pcm = audio.BytesToPCM(payload)
	} else {
		if s.dec == nil {
			dec, err := audio.NewOpusDecoder(s.inRate)
			if err != nil {
				return
			}
			s.dec = dec
		}
		var err error
		if pcm, err = s.dec.Decode(payload); err != nil {
			return
		}
	}
	pcm = audio.Resample(pcm, s.inRate, asrRate)

	s.mu.Lock()
	mode, listening, speaking := s.mode, s.listening, s.speaking
	if !listening && mode != "realtime" {
		s.mu.Unlock()
		return
	}
	if mode == "manual" {
		if len(s.utter) < asrRate*60 {
			s.utter = append(s.utter, pcm...)
		}
		s.mu.Unlock()
		return
	}
	if speaking && mode != "realtime" {
		// Half-duplex: ignore echo of our own speech.
		s.mu.Unlock()
		return
	}
	ev := s.vad.Feed(pcm)
	var done []int16
	switch {
	case ev == vad.SpeechStart:
		s.inSpeech = true
		s.utter = append(append([]int16(nil), s.preroll...), pcm...)
		s.lastActive = time.Now()
	case s.inSpeech:
		s.utter = append(s.utter, pcm...)
		if ev == vad.SpeechEnd || len(s.utter) > asrRate*30 || !s.vad.Speaking() {
			s.inSpeech = false
			if ev == vad.SpeechEnd || len(s.utter) > asrRate*30 {
				done = s.utter
			}
			s.utter = nil
			if ev != vad.SpeechEnd {
				s.vad.Reset()
			}
		}
	}
	// Keep 300ms of audio before speech onset.
	s.preroll = append(s.preroll, pcm...)
	if keep := asrRate * 3 / 10; len(s.preroll) > keep {
		s.preroll = s.preroll[len(s.preroll)-keep:]
	}
	s.mu.Unlock()

	if ev == vad.SpeechStart && speaking && mode == "realtime" {
		// Barge-in: the user started talking over us.
		s.abortTurn()
		s.sendTTSState("stop", "")
	}
	if done != nil {
		go s.recognize(done)
	}
}

func (s *Session) recognize(pcm []int16) {
	if s.p.asr == nil {
		s.log.Warn("no ASR provider configured for agent")
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	start := time.Now()
	text, err := s.p.asr.Transcribe(ctx, pcm, asrRate)
	if err != nil {
		s.log.Error("asr", "err", err)
		return
	}
	text = strings.TrimSpace(text)
	s.log.Info("asr", "text", text, "audio_ms", len(pcm)*1000/asrRate, "took", time.Since(start).Round(time.Millisecond))
	if CleanForSpeech(text) == "" {
		return
	}
	s.touch()
	s.startTurn(turnRequest{text: text})
}

// ---- turns ----

type turnRequest struct {
	text      string // user utterance for the LLM
	speakOnly string // fixed reply, skips the LLM
}

func (s *Session) startTurn(req turnRequest) {
	s.mu.Lock()
	if s.turnCancel != nil {
		s.turnCancel()
	}
	prev := s.turnDone
	ctx, cancel := context.WithCancel(s.ctx)
	done := make(chan struct{})
	s.turnCancel, s.turnDone = cancel, done
	s.speaking = true
	s.listening = false
	s.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()
		if prev != nil {
			<-prev
		}
		s.runTurn(ctx, req)
	}()
}

func (s *Session) abortTurn() {
	s.mu.Lock()
	if s.turnCancel != nil {
		s.turnCancel()
		s.turnCancel = nil
	}
	s.speaking = false
	s.mu.Unlock()
}

func (s *Session) runTurn(ctx context.Context, req turnRequest) {
	if req.text != "" {
		s.sendJSON(s.msg("stt", "text", req.text))
	}
	s.sendTTSState("start", "")

	sentences := make(chan string, 64)
	spoke := make(chan struct{})
	go func() {
		defer close(spoke)
		s.speakLoop(ctx, sentences)
	}()
	push := func(t string) {
		select {
		case sentences <- t:
		case <-ctx.Done():
		}
	}

	if req.speakOnly != "" {
		push(req.speakOnly)
	} else {
		s.chat(ctx, req.text, push)
	}
	close(sentences)
	<-spoke

	if ctx.Err() != nil {
		return
	}
	s.sendTTSState("stop", "")
	s.mu.Lock()
	s.speaking = false
	s.lastActive = time.Now()
	closeAfter := s.closeAfter
	s.mu.Unlock()
	if closeAfter {
		time.Sleep(300 * time.Millisecond)
		s.Close()
	}
}

func (s *Session) chat(ctx context.Context, text string, push func(string)) {
	norm := NormalizeCommand(text)
	for _, w := range s.m.cfg.Chat.ExitWords {
		if norm == NormalizeCommand(w) {
			s.mu.Lock()
			s.closeAfter = true
			s.mu.Unlock()
			push("好的，再见，期待下次和你聊天！")
			return
		}
	}

	s.saveMessage("user", text)
	s.dialogue = append(s.dialogue, llm.Message{Role: "user", Content: text})

	msgs := append([]llm.Message{{Role: "system", Content: s.systemPrompt()}}, s.dialogue...)
	tools := builtinTools()
	if s.mcp != nil {
		tools = append(tools, s.mcp.Tools()...)
	}
	tools = appendExternalTools(tools, s.m.mcp.Tools())

	emotionSent := false
	var reply strings.Builder
	turnStart := len(msgs)
	nudged := false
	usedTools := false
	for round := 0; round <= s.m.cfg.Chat.MaxToolRounds; round++ {
		if round == s.m.cfg.Chat.MaxToolRounds {
			tools = nil // force a final answer
		}
		splitter := NewSplitter()
		var roundText, reasoning strings.Builder
		var calls []llm.ToolCall
		var streamErr error
		for d := range s.p.llm.Stream(ctx, msgs, tools) {
			if d.Err != nil {
				streamErr = d.Err
				break
			}
			reasoning.WriteString(d.Reasoning)
			if d.Content != "" {
				roundText.WriteString(d.Content)
				if !emotionSent {
					if emoji, emo, ok := DetectEmotion(roundText.String()); ok {
						s.sendJSON(s.msg("llm", "text", emoji, "emotion", emo))
						emotionSent = true
					}
				}
				for _, sent := range splitter.Push(d.Content) {
					if !emotionSent {
						s.sendJSON(s.msg("llm", "text", "😊", "emotion", "happy"))
						emotionSent = true
					}
					push(sent)
				}
			}
			if len(d.ToolCalls) > 0 {
				calls = d.ToolCalls
			}
		}
		if ctx.Err() != nil {
			return
		}
		if streamErr != nil {
			s.log.Error("llm", "round", round, "err", streamErr)
			if rest := splitter.Flush(); rest != "" {
				push(rest)
			}
			// Never go silent after "let me check": say that it failed.
			fallback := "抱歉，我现在有点忙，请稍后再试。"
			if round > 0 || reply.Len() > 0 || roundText.Len() > 0 {
				fallback = "抱歉，刚才查询出了点问题，没拿到结果，你可以再问我一次。"
			}
			push(fallback)
			reply.WriteString(roundText.String())
			reply.WriteString(fallback)
			break
		}
		if rest := splitter.Flush(); rest != "" {
			push(rest)
		}
		reply.WriteString(roundText.String())
		if len(calls) > 0 && tools == nil {
			// Out of tool rounds and the model still wants tools: don't run them, since
			// no round is left to speak the result.
			s.log.Warn("llm asked for tools after the last round", "calls", len(calls))
			calls = nil
		}
		if len(calls) == 0 {
			// The model said it would check or act ("稍等，我查一下") but called no tool:
			// tell it once to actually call the tool, instead of ending the turn on a promise.
			// Only before any tool ran: after a tool started a task, "正在执行，稍等" is a real status,
			// and pushing again could repeat an action (a second takeoff, an early return).
			if !nudged && !usedTools && len(tools) > 0 && PromisesAction(roundText.String()) {
				nudged = true
				s.log.Info("llm promised an action without a tool call, nudging", "text", truncate(roundText.String(), 80))
				msgs = append(msgs,
					llm.Message{Role: "assistant", Content: roundText.String()},
					llm.Message{Role: "user", Content: nudgeText},
				)
				continue
			}
			// Tools ran but the model then said nothing (or ran out of rounds): never end in silence.
			if usedTools && strings.TrimSpace(roundText.String()) == "" {
				fallback := "工具已经调用了，但我没整理好结果，你可以再问我一次。"
				if round == s.m.cfg.Chat.MaxToolRounds {
					fallback = "这件事步骤有点多，我先做到这里，你可以再告诉我下一步要做什么。"
				}
				push(fallback)
				reply.WriteString(fallback)
			}
			break
		}
		usedTools = true
		msgs = append(msgs, llm.Message{Role: "assistant", Content: roundText.String(), ReasoningContent: reasoning.String(), ToolCalls: calls})
		for _, c := range calls {
			result, err := s.execTool(ctx, c)
			if err != nil {
				result = "error: " + err.Error()
			} else {
				s.emitToolCard(c.Function.Name, c.Function.Arguments, result)
			}
			s.log.Info("tool call", "name", c.Function.Name, "args", c.Function.Arguments, "result", truncate(result, 200))
			msgs = append(msgs, llm.Message{Role: "tool", ToolCallID: c.ID, Content: result})
		}
		if ctx.Err() != nil {
			return
		}
	}
	// Keep this turn's tool calls and results in the dialogue, so later turns see that
	// checks were really made (and with what result), not only the spoken text.
	for _, m := range msgs[turnStart:] {
		switch {
		case m.Role == "user" && m.Content == nudgeText:
			continue
		case m.Role == "assistant" && len(m.ToolCalls) == 0:
			continue // the spoken text is stored once below
		case m.Role == "tool":
			m.Content = truncate(m.Content, 1500)
		}
		// reasoning_content stays on tool-call messages: Kimi's thinking models reject a history
		// without it, and DeepSeek ignores it on earlier turns.
		s.dialogue = append(s.dialogue, m)
	}
	if out := strings.TrimSpace(reply.String()); out != "" {
		s.dialogue = append(s.dialogue, llm.Message{Role: "assistant", Content: out})
		s.saveMessage("assistant", out)
	}
	s.dialogue = trimDialogue(s.dialogue, s.p.agent.MaxHistory)
}

// nudgeText is sent when the model promised to check or act but called no tool.
const nudgeText = "（系统提示：你刚才说要去查询或执行操作，但并没有调用任何工具。请现在直接调用相应的工具，拿到真实结果后再简短回答用户；如果确实没有合适的工具，就直接如实告诉用户做不到。不要再说“稍等”。）"

// trimDialogue keeps at most limit messages and starts the history at a user message,
// so a tool result is never left without the assistant tool call it answers.
func trimDialogue(d []llm.Message, limit int) []llm.Message {
	if limit > 0 && len(d) > limit {
		d = d[len(d)-limit:]
	}
	for len(d) > 0 && d[0].Role != "user" {
		d = d[1:]
	}
	return d
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (s *Session) systemPrompt() string {
	now := time.Now()
	weekdays := []string{"日", "一", "二", "三", "四", "五", "六"}
	p := s.p.agent.SystemPrompt
	p = strings.ReplaceAll(p, "{{current_time}}", now.Format("2006-01-02 15:04"))
	p = strings.ReplaceAll(p, "{{device_id}}", s.deviceID)
	return p + fmt.Sprintf("\n\n当前时间：%s 星期%s。你的回答会被转成语音播放，请使用口语化的简短回答，不要使用 Markdown、列表或表情以外的特殊符号。"+
		"需要查询状态或执行操作时，请在这一次回复里直接调用工具，不要只说“稍等”“我查一下”就结束；拿到工具结果后再按真实结果回答，没调用工具就不要说已经在执行或已经完成。",
		now.Format("2006年01月02日 15:04"), weekdays[now.Weekday()])
}

func (s *Session) loadHistory() {
	limit := s.p.agent.MaxHistory
	if limit <= 0 {
		return
	}
	// Fetch extra rows: tool cards are stored alongside but are not part of the dialogue.
	msgs, err := s.m.store.ListMessages(s.deviceID, 0, limit*2)
	if err != nil {
		return
	}
	for _, m := range msgs {
		if m.AgentID == s.p.agent.ID && (m.Role == "user" || m.Role == "assistant") {
			s.dialogue = append(s.dialogue, llm.Message{Role: m.Role, Content: m.Content})
		}
	}
	// A conversation must not start with an assistant turn.
	s.dialogue = trimDialogue(s.dialogue, limit)
}

func (s *Session) saveMessage(role, content string) {
	if err := s.m.store.AddMessage(&store.Message{DeviceID: s.deviceID, AgentID: s.p.agent.ID, SessionID: s.id, Role: role, Content: content}); err != nil {
		s.log.Warn("save message", "err", err)
	}
}

// ---- tools ----

func builtinTools() []llm.Tool {
	empty := map[string]any{"type": "object", "properties": map[string]any{}}
	return []llm.Tool{
		{Type: "function", Function: llm.Function{Name: "get_current_time", Description: "获取当前的日期、时间和星期", Parameters: empty}},
		{Type: "function", Function: llm.Function{Name: "end_conversation", Description: "当用户明确想结束对话、说再见或让你退下时调用，本轮回复说完后断开连接", Parameters: empty}},
	}
}

func (s *Session) execTool(ctx context.Context, c llm.ToolCall) (string, error) {
	switch c.Function.Name {
	case "get_current_time":
		now := time.Now()
		weekdays := []string{"日", "一", "二", "三", "四", "五", "六"}
		return fmt.Sprintf("%s 星期%s", now.Format("2006-01-02 15:04:05"), weekdays[now.Weekday()]), nil
	case "end_conversation":
		s.mu.Lock()
		s.closeAfter = true
		s.mu.Unlock()
		return "对话将在你说完这句话后结束，请简短道别。", nil
	}
	if s.mcp != nil && s.mcp.Has(c.Function.Name) {
		return s.mcp.CallTool(ctx, c.Function.Name, c.Function.Arguments)
	}
	if s.m.mcp.Has(c.Function.Name) {
		return s.m.mcp.CallTool(ctx, c.Function.Name, c.Function.Arguments)
	}
	return "", errors.New("unknown tool " + c.Function.Name)
}

// ---- speech output ----

// ttsChunk is one step of synthesized speech: a passage start, audio, or a passage end.
type ttsChunk struct {
	text       string
	start, end bool
	pcm        []int16
}

// synthesize turns passages into audio chunks at the output sample rate, as fast as the TTS allows.
func (s *Session) synthesize(ctx context.Context, in <-chan string, out chan<- ttsChunk) {
	defer close(out)
	put := func(c ttsChunk) error {
		select {
		case out <- c:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for text := range in {
		if ctx.Err() != nil {
			continue // drain
		}
		if put(ttsChunk{text: text, start: true}) != nil || s.p.tts == nil {
			continue
		}
		start := time.Now()
		srcRate := s.p.tts.SampleRate()
		err := s.p.tts.Synthesize(ctx, text, s.p.agent.Voice, func(pcm []int16) error {
			if len(pcm) == 0 {
				return nil
			}
			return put(ttsChunk{pcm: audio.Resample(pcm, srcRate, s.outRate)})
		})
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("tts", "err", err, "text", text)
			}
			continue
		}
		s.log.Debug("tts", "text", text, "took", time.Since(start).Round(time.Millisecond))
		put(ttsChunk{text: text, end: true})
	}
}

// speakLoop synthesizes each passage and streams it to the device in real time.
func (s *Session) speakLoop(ctx context.Context, in <-chan string) {
	var enc *audio.OpusEncoder
	if s.outFormat == "opus" {
		var err error
		if enc, err = audio.NewOpusEncoder(s.outRate, s.frameMs); err != nil {
			s.log.Error("opus encoder", "err", err)
		}
	}
	frameDur := time.Duration(s.frameMs) * time.Millisecond
	frameSamples := s.outRate * s.frameMs / 1000
	preBuffer := 5 * frameDur
	var playEnd time.Time
	var pcmCarry []int16

	sendFrame := func(b []byte) error {
		now := time.Now()
		if playEnd.Before(now) {
			playEnd = now
		}
		if wait := playEnd.Sub(now) - preBuffer; wait > 0 {
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s.audioStamp += uint32(s.frameMs)
		if err := s.sendBinary(audio.WrapBinary(s.version, b, s.audioStamp)); err != nil {
			return err
		}
		playEnd = playEnd.Add(frameDur)
		return nil
	}
	emit := func(pcm []int16, final bool) error {
		if enc != nil {
			frames, err := enc.Encode(pcm)
			if final && err == nil {
				var tail [][]byte
				tail, err = enc.Flush()
				frames = append(frames, tail...)
			}
			if err != nil {
				return err
			}
			for _, f := range frames {
				if err := sendFrame(f); err != nil {
					return err
				}
			}
			return nil
		}
		// PCM mode: send whole frames of raw little-endian samples.
		pcmCarry = append(pcmCarry, pcm...)
		for len(pcmCarry) >= frameSamples || (final && len(pcmCarry) > 0) {
			n := min(frameSamples, len(pcmCarry))
			if err := sendFrame(audio.PCMToBytes(pcmCarry[:n])); err != nil {
				return err
			}
			pcmCarry = pcmCarry[n:]
		}
		return nil
	}

	// Synthesis runs ahead of playback: while one passage is being streamed in
	// real time, the next ones are already being synthesized, so there is no
	// silent gap waiting for the TTS between passages.
	chunks := make(chan ttsChunk, 4096)
	go s.synthesize(ctx, in, chunks)

	broken := false
	for c := range chunks {
		if ctx.Err() != nil || broken {
			continue // drain
		}
		var err error
		switch {
		case c.start:
			s.sendTTSState("sentence_start", c.text)
		case c.pcm != nil:
			err = emit(c.pcm, false)
		case c.end:
			s.sendTTSState("sentence_end", c.text)
		}
		if err != nil {
			if ctx.Err() == nil {
				s.log.Error("send audio", "err", err)
			}
			broken = true
		}
	}
	// Passages are joined without padding; only the very end flushes the last partial frame.
	if ctx.Err() == nil && !broken {
		if err := emit(nil, true); err != nil {
			s.log.Error("send audio", "err", err)
		}
	}
	// Wait until the device has (approximately) played everything before "stop".
	if wait := time.Until(playEnd); wait > 0 && ctx.Err() == nil {
		select {
		case <-time.After(wait):
		case <-ctx.Done():
		}
	}
}
