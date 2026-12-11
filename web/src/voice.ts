// Browser test client for the xiaozhi WebSocket protocol, using raw PCM audio
// (audio_params.format = "pcm") so no Opus codec is needed in the browser.

export type VoiceEvent =
  | {type: 'status'; status: 'connecting' | 'connected' | 'closed'; reason?: string}
  | {type: 'stt'; text: string}
  | {type: 'sentence'; text: string}
  | {type: 'tts'; state: 'start' | 'stop'}
  | {type: 'emotion'; emoji: string; emotion: string}
  | {type: 'listening'; isListening: boolean};

const IN_RATE = 16000;
const FRAME_SAMPLES = (IN_RATE * 60) / 1000;

const WORKLET = `
class Capture extends AudioWorkletProcessor {
  process(inputs) {
    const ch = inputs[0] && inputs[0][0];
    if (ch) this.port.postMessage(ch.slice(0));
    return true;
  }
}
registerProcessor('xz-capture', Capture);
`;

export class VoiceClient {
  private ws: WebSocket | null = null;
  private outRate = 24000;
  private playCtx: AudioContext | null = null;
  private playHead = 0;
  private sources = new Set<AudioBufferSourceNode>();
  private micCtx: AudioContext | null = null;
  private micStream: MediaStream | null = null;
  private pending: number[] = [];
  private micOn = false;
  // Hands-free (server VAD) or push-to-talk.
  private mode: 'auto' | 'manual' = 'auto';
  // Whether captured frames are sent to the server.
  private sending = false;
  private pressed = false;
  private speaking = false;
  private onHello: (() => void) | null = null;
  private onFail: ((reason: string) => void) | null = null;

  constructor(private onEvent: (e: VoiceEvent) => void) {}

  /** Opens the WebSocket; resolves once the server's hello arrives. */
  connect(deviceId: string, clientId: string, token: string): Promise<void> {
    this.close();
    const ready = new Promise<void>((resolve, reject) => {
      this.onHello = resolve;
      this.onFail = reason => reject(new Error(reason || '连接失败'));
    });
    ready.catch(() => {});
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const q = new URLSearchParams({'device-id': deviceId, 'client-id': clientId});
    if (token) q.set('authorization', `Bearer ${token}`);
    const ws = new WebSocket(`${proto}://${location.host}/xiaozhi/v1/?${q}`);
    ws.binaryType = 'arraybuffer';
    this.ws = ws;
    this.onEvent({type: 'status', status: 'connecting'});
    ws.onopen = () => {
      ws.send(
        JSON.stringify({
          type: 'hello',
          version: 1,
          transport: 'websocket',
          features: {},
          audio_params: {format: 'pcm', sample_rate: IN_RATE, channels: 1, frame_duration: 60},
        }),
      );
    };
    ws.onclose = e => {
      if (this.ws !== ws) return;
      this.ws = null;
      this.speaking = false;
      this.stopMic();
      const reason = e.reason || (e.code === 1006 ? '连接被拒绝或中断' : '');
      this.onFail?.(reason);
      this.onHello = this.onFail = null;
      this.onEvent({type: 'status', status: 'closed', reason});
    };
    ws.onmessage = e => {
      if (e.data instanceof ArrayBuffer) {
        this.play(new Int16Array(e.data));
        return;
      }
      const msg = JSON.parse(e.data as string);
      switch (msg.type) {
        case 'hello':
          this.outRate = msg.audio_params?.sample_rate ?? 24000;
          this.onEvent({type: 'status', status: 'connected'});
          this.onHello?.();
          this.onHello = this.onFail = null;
          break;
        case 'stt':
          this.onEvent({type: 'stt', text: msg.text});
          break;
        case 'llm':
          if (msg.emotion) this.onEvent({type: 'emotion', emoji: msg.text, emotion: msg.emotion});
          break;
        case 'tts':
          if (msg.state === 'sentence_start' && msg.text) this.onEvent({type: 'sentence', text: msg.text});
          if (msg.state === 'start') {
            this.speaking = true;
            this.onEvent({type: 'tts', state: 'start'});
          }
          if (msg.state === 'stop') {
            this.speaking = false;
            this.onEvent({type: 'tts', state: 'stop'});
            if (this.micOn && this.mode === 'auto') this.listen();
          }
          break;
      }
    };
    return ready;
  }

  get isConnected() {
    return this.ws?.readyState === WebSocket.OPEN;
  }

  private send(obj: unknown) {
    if (this.isConnected) this.ws!.send(JSON.stringify(obj));
  }

  private listen() {
    this.send({type: 'listen', state: 'start', mode: 'auto'});
    this.sending = true;
    this.onEvent({type: 'listening', isListening: true});
  }

  /** Creates the playback context inside a user gesture so mobile browsers allow sound. */
  unlockAudio() {
    if (!this.playCtx) this.playCtx = new AudioContext();
    if (this.playCtx.state === 'suspended') this.playCtx.resume();
  }

  /** Push-to-talk: start a manual utterance (opens the mic on first use). */
  async pressStart() {
    this.pressed = true;
    this.unlockAudio();
    if (!this.micStream) await this.openMic();
    // Released while the permission prompt was open: nothing to send.
    if (!this.pressed) return;
    this.mode = 'manual';
    this.micOn = true;
    if (this.speaking || this.sources.size > 0) this.abort();
    this.pending = [];
    this.send({type: 'listen', state: 'start', mode: 'manual'});
    this.sending = true;
    this.onEvent({type: 'listening', isListening: true});
  }

  /** Push-to-talk: end the utterance; the server recognizes what was said. */
  pressEnd() {
    this.pressed = false;
    if (!this.sending || this.mode !== 'manual') return;
    this.sending = false;
    if (this.pending.length > 0 && this.isConnected) {
      this.ws!.send(Int16Array.from(this.pending).buffer);
    }
    this.pending = [];
    this.send({type: 'listen', state: 'stop'});
    this.onEvent({type: 'listening', isListening: false});
  }

  sendText(text: string) {
    this.stopPlayback();
    this.send({type: 'listen', state: 'detect', text});
  }

  abort() {
    this.stopPlayback();
    this.send({type: 'abort', reason: 'user_interruption'});
  }

  /** Hands-free: keep listening and let the server detect the end of each sentence. */
  async startMic() {
    if (this.micOn && this.mode === 'auto') return;
    this.unlockAudio();
    if (!this.micStream) await this.openMic();
    this.mode = 'auto';
    this.micOn = true;
    this.listen();
  }

  private async openMic() {
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {channelCount: 1, echoCancellation: true, noiseSuppression: true, autoGainControl: true},
    });
    const ctx = new AudioContext();
    const url = URL.createObjectURL(new Blob([WORKLET], {type: 'application/javascript'}));
    await ctx.audioWorklet.addModule(url);
    URL.revokeObjectURL(url);
    const node = new AudioWorkletNode(ctx, 'xz-capture');
    const ratio = ctx.sampleRate / IN_RATE;
    let pos = 0;
    node.port.onmessage = (e: MessageEvent<Float32Array>) => {
      // Linear-interpolation downsample to 16 kHz, then ship 60 ms frames.
      const input = e.data;
      while (pos < input.length - 1) {
        const i = Math.floor(pos);
        const f = pos - i;
        const v = input[i] * (1 - f) + input[i + 1] * f;
        this.pending.push(Math.max(-1, Math.min(1, v)) * 0x7fff);
        pos += ratio;
      }
      pos -= input.length;
      while (this.pending.length >= FRAME_SAMPLES) {
        const frame = Int16Array.from(this.pending.splice(0, FRAME_SAMPLES));
        if (this.sending && this.isConnected) this.ws!.send(frame.buffer);
      }
      if (!this.sending) this.pending = [];
    };
    ctx.createMediaStreamSource(stream).connect(node);
    this.micCtx = ctx;
    this.micStream = stream;
  }

  stopMic() {
    if (!this.micStream && !this.micOn) return;
    const wasOn = this.micOn;
    this.micOn = false;
    this.sending = false;
    this.micStream?.getTracks().forEach(t => t.stop());
    this.micCtx?.close();
    this.micCtx = null;
    this.micStream = null;
    this.pending = [];
    if (wasOn) {
      this.send({type: 'listen', state: 'stop'});
      this.onEvent({type: 'listening', isListening: false});
    }
  }

  private play(pcm: Int16Array) {
    if (!this.playCtx) this.playCtx = new AudioContext();
    const ctx = this.playCtx;
    if (ctx.state === 'suspended') ctx.resume();
    const buf = ctx.createBuffer(1, pcm.length, this.outRate);
    const ch = buf.getChannelData(0);
    for (let i = 0; i < pcm.length; i++) ch[i] = pcm[i] / 0x8000;
    const src = ctx.createBufferSource();
    src.buffer = buf;
    src.connect(ctx.destination);
    const at = Math.max(ctx.currentTime + 0.05, this.playHead);
    src.start(at);
    this.playHead = at + buf.duration;
    this.sources.add(src);
    src.onended = () => this.sources.delete(src);
  }

  private stopPlayback() {
    this.sources.forEach(s => s.stop());
    this.sources.clear();
    this.playHead = 0;
  }

  close() {
    this.stopMic();
    this.stopPlayback();
    this.speaking = false;
    const ws = this.ws;
    this.ws = null;
    this.onFail?.('已断开');
    this.onHello = this.onFail = null;
    if (ws) {
      ws.close();
      this.onEvent({type: 'status', status: 'closed'});
    }
  }

  /** Closes the connection and releases the microphone and speaker. */
  dispose() {
    this.close();
    this.playCtx?.close();
    this.playCtx = null;
  }
}
