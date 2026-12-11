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
  role: 'user' | 'assistant';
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

const TOKEN_KEY = 'xiaozhi.token';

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

async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  const token = getToken();
  if (token) headers.Authorization = `Bearer ${token}`;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  const res = await fetch(path, {method, headers, body: body === undefined ? undefined : JSON.stringify(body)});
  if (res.status === 401 && path !== '/api/login') {
    setToken(null);
    onUnauthorized();
  }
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
  importMCPServers: (config: unknown) => request<{imported: number}>('POST', '/api/mcp-servers/import', config),
  testClient: (deviceId: string) =>
    request<TestClient>('GET', `/api/test-client?device_id=${encodeURIComponent(deviceId)}`),
};

export function formatTime(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime()) || d.getFullYear() < 2000) return '-';
  return d.toLocaleString('zh-CN', {hour12: false});
}

export function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
