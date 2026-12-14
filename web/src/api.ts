// Thin client for the manager API.

export type Kind = 'asr' | 'llm' | 'tts';

export type Provider = {
  id: number;
  kind: Kind;
  name: string;
  type: string;
  config: Record<string, unknown>;
  created_at: string;
}

export type Agent = {
  id: number;
  name: string;
  system_prompt: string;
  asr_id: number;
  llm_id: number;
  tts_id: number;
  voice: string;
  max_history: number;
  is_default: boolean;
  created_at: string;
}

export type Device = {
  device_id: string;
  client_id: string;
  alias: string;
  board: string;
  app_version: string;
  agent_id: number;
  last_seen: string;
  created_at: string;
  online: boolean;
}

export type SessionInfo = {
  session_id: string;
  device_id: string;
  client_id: string;
  agent_id: number;
  agent_name: string;
  remote_addr: string;
  audio_format: string;
  state: string;
  connected_at: string;
  last_active: string;
  device_tools: number;
}

export type Message = {
  id: number;
  device_id: string;
  agent_id: number;
  session_id: string;
  role: 'user' | 'assistant' | 'card';
  content: string;
  created_at: string;
}

export type Stats = {
  online: number;
  totals: {devices: number; agents: number; providers: number; messages: number; messages_today: number};
  daily: {date: string; count: number}[];
  websocket: string;
  ota: string;
  auth_enabled: boolean;
}

export type MCPTransport = 'stdio' | 'sse' | 'http';

export type MCPToolInfo = {
  name: string;
  description: string;
  exposed: string;
}

export type MCPServer = {
  id: number;
  name: string;
  transport: MCPTransport;
  command?: string;
  args?: string[];
  env?: Record<string, string>;
  url?: string;
  headers?: Record<string, string>;
  tools?: string[];
  enabled: boolean;
  created_at: string;
  status: {
    state: 'disabled' | 'connecting' | 'connected' | 'error';
    error?: string;
    connected_at?: string;
    tools: MCPToolInfo[];
  };
}

export type TestClient = {
  device_id: string;
  client_id: string;
  token: string;
  websocket: string;
}

export type User = {
  id: number;
  username: string;
  nickname: string;
  agent_id: number;
  enabled: boolean;
  online: boolean;
  last_login: string;
  created_at: string;
}

export type UserInput = Partial<Pick<User, 'id' | 'username' | 'nickname' | 'agent_id' | 'enabled'>> & {password?: string};

const TOKEN_KEY = 'xiaozhi.token';
const USER_TOKEN_KEY = 'xiaozhi.user_token';

export function getToken(): string | null {
  return localStorage.getItem(TOKEN_KEY);
}

export function setToken(token: string | null) {
  if (token) localStorage.setItem(TOKEN_KEY, token);
  else localStorage.removeItem(TOKEN_KEY);
}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

let onUnauthorized: () => void = () => {};
export function setUnauthorizedHandler(fn: () => void) {
  onUnauthorized = fn;
}

export function getUserToken(): string | null {
  return localStorage.getItem(USER_TOKEN_KEY);
}

export function setUserToken(token: string | null) {
  if (token) localStorage.setItem(USER_TOKEN_KEY, token);
  else localStorage.removeItem(USER_TOKEN_KEY);
}

let onUserUnauthorized: () => void = () => {};
export function setUserUnauthorizedHandler(fn: () => void) {
  onUserUnauthorized = fn;
}

function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  return send<T>(method, path, body, getToken(), () => {
    if (path === '/api/login') return;
    setToken(null);
    onUnauthorized();
  });
}

function userRequest<T>(method: string, path: string, body?: unknown): Promise<T> {
  return send<T>(method, path, body, getUserToken(), () => {
    if (path === '/api/user/login') return;
    setUserToken(null);
    onUserUnauthorized();
  });
}

async function send<T>(
  method: string,
  path: string,
  body: unknown,
  token: string | null,
  unauthorized: () => void,
): Promise<T> {
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await fetch(path, {method, headers, body: body === undefined ? undefined : JSON.stringify(body)});
  if (res.status === 401) unauthorized();
  if (!res.ok) {
    let msg = res.statusText;
    try {
      msg = (await res.json()).error ?? msg;
    } catch {
      /* not JSON */
    }
    throw new ApiError(res.status, msg);
  }
  if (res.status === 204) return undefined as T;
  return res.json();
}

export type KaggleSettings = {
  username: string;
  api_key: string;
  ngrok_token: string;
  ngrok_domain: string;
  kernel_slug: string;
  asr_engine: string;
  asr_model: string;
  tts_engine: string;
  tts_model: string;
  model_dtype: string;
  max_hours: number;
  apply_to_default_agent: boolean;
  service_key?: string;
  asr_provider_id?: number;
  tts_provider_id?: number;
}

export type KagglePhase = 'idle' | 'pushing' | 'queued' | 'starting' | 'running' | 'stopping' | 'stopped' | 'error';

export type KaggleState = {
  phase: KagglePhase;
  message?: string;
  kernel_url?: string;
  version?: number;
  public_url?: string;
  started_at?: string;
  ready_at?: string;
  updated_at?: string;
  kaggle_status?: string;
  log_error?: string;
}

export type KaggleQuota = {used_hours: number; total_hours: number; refresh_time?: string}

export type KaggleView = {
  settings: KaggleSettings;
  state: KaggleState;
  logs: string[] | null;
  quota?: KaggleQuota;
  quota_error?: string;
}

export type SSHSpeechSettings = {
  host: string;
  port: number;
  user: string;
  auth_type: 'password' | 'key';
  password: string;
  private_key: string;
  passphrase: string;
  host_key?: string;
  ngrok_token: string;
  ngrok_domain: string;
  dir: string;
  python: string;
  service_port: number;
  gpus: string;
  hf_endpoint: string;
  pip_index_url: string;
  asr_engine: string;
  asr_model: string;
  tts_engine: string;
  tts_model: string;
  model_dtype: string;
  max_hours: number;
  apply_to_default_agent: boolean;
};

export type SSHSpeechState = {
  phase: KagglePhase;
  message?: string;
  host?: string;
  public_url?: string;
  started_at?: string;
  ready_at?: string;
  updated_at?: string;
};

export type SSHSpeechView = {settings: SSHSpeechSettings; state: SSHSpeechState; logs: string[]};

export type SSHTestResult = {ok: boolean; error?: string; info?: string; host_key?: string; host_key_changed?: boolean};

export type N = number | null;

export type MetricSample = {
  t: number;
  run: string;
  stage: 'setup' | 'running';
  host: {
    cpu: N; ncpu: number; load1: number; mem_used: number; mem_total: number; swap_used: number;
    disk_used: number; disk_total: number; net_rx: number; net_tx: number;
  };
  gpus: {index: string; name: string; util: N; mem_used: N; mem_total: N; temp: N; power: N}[] | null;
  procs: Record<string, {
    engine: string; model: string; gpu: string; pid: number; n: number; rss: number; cpu: N;
    gpu_mem: N; gpu_util: N; gpu_src: '' | 'process' | 'card';
  }> | null;
};

export type ModelSeries = {
  key: string; role: string; engine: string; model: string; gpu: string;
  cpu: N[]; rss: N[]; gpu_mem: N[]; gpu_util: N[];
  summary: {
    samples: number; seconds: number; first: number; last: number;
    cpu_avg: N; cpu_max: N; rss_avg: N; rss_max: N; gpu_mem_avg: N; gpu_mem_max: N; gpu_util_avg: N; gpu_util_max: N;
  };
};

export type MetricsView = {
  host: string; from: number; to: number; step: number; latest: MetricSample | null; live: boolean;
  t: number[]; cpu: N[]; mem: N[]; disk: N[];
  gpus: {index: string; name: string; mem_total: number; util: N[]; mem: N[]}[];
  models: ModelSeries[]; samples: number; interval: number;
};

export type MetricsRange = '1h' | '6h' | '24h' | '7d' | '30d';

export const api = {
  login: (username: string, password: string) =>
    request<{token: string; username: string}>('POST', '/api/login', {username, password}),
  stats: () => request<Stats>('GET', '/api/stats'),
  providers: (kind?: Kind) => request<Provider[]>('GET', `/api/providers${kind ? `?kind=${kind}` : ''}`),
  saveProvider: (p: Partial<Provider>) =>
    p.id ? request<Provider>('PUT', `/api/providers/${p.id}`, p) : request<Provider>('POST', '/api/providers', p),
  deleteProvider: (id: number) => request<void>('DELETE', `/api/providers/${id}`),
  testProvider: (id: number) =>
    request<{ok: boolean; result?: string; error?: string; took_ms: number}>('POST', '/api/test-connection', {id}),
  agents: () => request<Agent[]>('GET', '/api/agents'),
  saveAgent: (a: Partial<Agent>) =>
    a.id ? request<Agent>('PUT', `/api/agents/${a.id}`, a) : request<Agent>('POST', '/api/agents', a),
  deleteAgent: (id: number) => request<void>('DELETE', `/api/agents/${id}`),
  devices: () => request<Device[]>('GET', '/api/devices'),
  updateDevice: (id: string, alias: string, agent_id: number) =>
    request<void>('PUT', `/api/devices/${encodeURIComponent(id)}`, {alias, agent_id}),
  deleteDevice: (id: string) => request<void>('DELETE', `/api/devices/${encodeURIComponent(id)}`),
  sessions: () => request<SessionInfo[]>('GET', '/api/sessions'),
  kickSession: (id: string) => request<void>('DELETE', `/api/sessions/${id}`),
  messages: (deviceId: string, before = 0, limit = 100) =>
    request<Message[]>(
      'GET',
      `/api/messages?device_id=${encodeURIComponent(deviceId)}&before=${before}&limit=${limit}`,
    ),
  clearMessages: (deviceId: string) =>
    request<void>('DELETE', `/api/messages?device_id=${encodeURIComponent(deviceId)}`),
  mcpServers: () => request<MCPServer[]>('GET', '/api/mcp-servers'),
  saveMCPServer: (m: Partial<MCPServer>) =>
    m.id ? request<MCPServer>('PUT', `/api/mcp-servers/${m.id}`, m) : request<MCPServer>('POST', '/api/mcp-servers', m),
  deleteMCPServer: (id: number) => request<void>('DELETE', `/api/mcp-servers/${id}`),
  reconnectMCPServer: (id: number) => request<void>('POST', `/api/mcp-servers/${id}/reconnect`),
  testMCPServer: (m: Partial<MCPServer>) =>
    request<{ok: boolean; tools?: MCPToolInfo[]; error?: string; took_ms: number}>('POST', '/api/mcp-servers/test', m),
  kaggle: () => request<KaggleView>('GET', '/api/kaggle'),
  saveKaggle: (s: KaggleSettings) => request<KaggleSettings>('PUT', '/api/kaggle', s),
  testKaggle: (s: KaggleSettings) =>
    request<{ok: boolean; error?: string; quota?: KaggleQuota}>('POST', '/api/kaggle/test', s),
  startKaggle: () => request<KaggleState>('POST', '/api/kaggle/start'),
  stopKaggle: () => request<KaggleState>('POST', '/api/kaggle/stop'),
  resetKaggle: () => request<KaggleState>('POST', '/api/kaggle/reset'),
  sshSpeech: () => request<SSHSpeechView>('GET', '/api/ssh-speech'),
  saveSSHSpeech: (s: SSHSpeechSettings) => request<SSHSpeechSettings>('PUT', '/api/ssh-speech', s),
  testSSHSpeech: (s: SSHSpeechSettings, trustNewHostKey = false) =>
    request<SSHTestResult>('POST', '/api/ssh-speech/test', {...s, trust_new_host_key: trustNewHostKey}),
  startSSHSpeech: () => request<SSHSpeechState>('POST', '/api/ssh-speech/start'),
  stopSSHSpeech: () => request<SSHSpeechState>('POST', '/api/ssh-speech/stop'),
  resetSSHSpeech: () => request<SSHSpeechState>('POST', '/api/ssh-speech/reset'),
  sshMetrics: (range: MetricsRange) => request<MetricsView>('GET', `/api/ssh-speech/metrics?range=${range}`),
  clearSSHMetrics: () => request<{ok: boolean}>('DELETE', '/api/ssh-speech/metrics'),
  importMCPServers: (config: unknown) => request<{imported: number}>('POST', '/api/mcp-servers/import', config),
  testClient: (deviceId: string) =>
    request<TestClient>('GET', `/api/test-client?device_id=${encodeURIComponent(deviceId)}`),
  users: () => request<User[]>('GET', '/api/users'),
  saveUser: (u: UserInput) =>
    u.id ? request<User>('PUT', `/api/users/${u.id}`, u) : request<User>('POST', '/api/users', u),
  deleteUser: (id: number) => request<void>('DELETE', `/api/users/${id}`),
  refreshTool: (tool: string, args: unknown) => request<{result: unknown}>('POST', '/api/tool-refresh', {tool, args}),
  mediaSign: (urls: string[]) => request<{urls: Record<string, string>}>('POST', '/api/media-sign', {urls}),
};

/** API for app users on the phone talk page. */
export const userApi = {
  login: (username: string, password: string) =>
    userRequest<{token: string; user: User}>('POST', '/api/user/login', {username, password}),
  me: () => userRequest<{user: User; agent_name: string}>('GET', '/api/user/me'),
  changePassword: (old_password: string, new_password: string) =>
    userRequest<void>('POST', '/api/user/password', {old_password, new_password}),
  voiceClient: () => userRequest<TestClient>('GET', '/api/user/voice-client'),
  messages: (before = 0, limit = 50) => userRequest<Message[]>('GET', `/api/user/messages?before=${before}&limit=${limit}`),
  clearMessages: () => userRequest<void>('DELETE', '/api/user/messages'),
  refreshTool: (tool: string, args: unknown) =>
    userRequest<{result: unknown}>('POST', '/api/user/tool-refresh', {tool, args}),
  mediaSign: (urls: string[]) => userRequest<{urls: Record<string, string>}>('POST', '/api/user/media-sign', {urls}),
};

export function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return '-';
  return d.toLocaleString('zh-CN', {hour12: false});
}

export function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
