import {useCallback, useEffect, useState} from 'react';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Table, pixel, proportional, type TableColumn} from '@astryxdesign/core/Table';
import {Button} from '@astryxdesign/core/Button';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Layout, LayoutContent, LayoutFooter} from '@astryxdesign/core/Layout';
import {TextInput} from '@astryxdesign/core/TextInput';
import {TextArea} from '@astryxdesign/core/TextArea';
import {Switch} from '@astryxdesign/core/Switch';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Banner} from '@astryxdesign/core/Banner';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, type MCPServer, type MCPToolInfo, type MCPTransport} from '../api';
import {Page} from '../Page';

const TRANSPORT_LABEL: Record<MCPTransport, string> = {stdio: 'stdio 本地进程', sse: 'SSE', http: 'Streamable HTTP'};
const TRANSPORT_BADGE: Record<MCPTransport, 'blue' | 'green' | 'purple'> = {stdio: 'purple', sse: 'blue', http: 'green'};
const STATE: Record<MCPServer['status']['state'], {label: string; dot: 'success' | 'warning' | 'error' | 'neutral'}> = {
  connected: {label: '已连接', dot: 'success'},
  connecting: {label: '连接中', dot: 'warning'},
  error: {label: '连接失败', dot: 'error'},
  disabled: {label: '已停用', dot: 'neutral'},
};

const IMPORT_EXAMPLE = `{
  "mcpServers": {
    "amap": {
      "url": "https://mcp.amap.com/sse?key=你的高德Key"
    },
    "fetch": {
      "command": "uvx",
      "args": ["mcp-server-fetch"]
    }
  }
}`;

type Draft = {
  id?: number;
  name: string;
  transport: MCPTransport;
  command: string;
  args: string;
  env: string;
  url: string;
  headers: string;
  tools: string;
  enabled: boolean;
};

const emptyDraft: Draft = {name: '', transport: 'http', command: '', args: '', env: '', url: '', headers: '', tools: '', enabled: true};

function mapToLines(m: Record<string, string> | undefined, sep: string): string {
  return Object.entries(m ?? {})
    .map(([k, v]) => `${k}${sep}${v}`)
    .join('\n');
}

function linesToMap(text: string, sep: string): Record<string, string> {
  const out: Record<string, string> = {};
  for (const line of text.split('\n')) {
    const i = line.indexOf(sep);
    if (i <= 0) continue;
    out[line.slice(0, i).trim()] = line.slice(i + sep.length).trim();
  }
  return out;
}

function toDraft(m: MCPServer): Draft {
  return {
    id: m.id,
    name: m.name,
    transport: m.transport,
    command: m.command ?? '',
    args: (m.args ?? []).join('\n'),
    env: mapToLines(m.env, '='),
    url: m.url ?? '',
    headers: mapToLines(m.headers, ': '),
    tools: (m.tools ?? []).join(', '),
    enabled: m.enabled,
  };
}

function fromDraft(d: Draft): Partial<MCPServer> {
  const base: Partial<MCPServer> = {
    id: d.id,
    name: d.name,
    transport: d.transport,
    enabled: d.enabled,
    tools: d.tools
      .split(/[,，\s]+/)
      .map(t => t.trim())
      .filter(Boolean),
  };
  if (d.transport === 'stdio') {
    return {
      ...base,
      command: d.command.trim(),
      args: d.args
        .split('\n')
        .map(a => a.trim())
        .filter(Boolean),
      env: linesToMap(d.env, '='),
    };
  }
  return {...base, url: d.url.trim(), headers: linesToMap(d.headers, ':')};
}

function ToolTable({tools}: {tools: MCPToolInfo[]}) {
  const columns: TableColumn<MCPToolInfo>[] = [
    {
      key: 'name',
      header: '工具',
      renderCell: t => (
        <VStack gap={0.5}>
          <Text weight="medium">{t.name}</Text>
          {t.exposed && t.exposed !== t.name && (
            <Text type="supporting" color="secondary">
              大模型调用名：{t.exposed}
            </Text>
          )}
          {!t.exposed && (
            <Text type="supporting" color="secondary">
              未开放
            </Text>
          )}
        </VStack>
      ),
    },
    {key: 'description', header: '说明', renderCell: t => <Text color="secondary">{t.description || '-'}</Text>},
  ];
  return (
    <Table<MCPToolInfo>
      data={tools}
      columns={columns}
      idKey="name"
      emptyState={<EmptyState title="没有工具" isCompact />}
    />
  );
}

function ServerDialog({draft, onClose, onSaved}: {draft: Draft; onClose: () => void; onSaved: () => void}) {
  const [d, setD] = useState<Draft>(draft);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [probe, setProbe] = useState<{ok: boolean; tools?: MCPToolInfo[]; error?: string; took_ms: number} | null>(null);
  const set = (patch: Partial<Draft>) => setD(prev => ({...prev, ...patch}));

  const save = async () => {
    setSaving(true);
    setError('');
    try {
      await api.saveMCPServer(fromDraft(d));
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const test = async () => {
    setTesting(true);
    setError('');
    setProbe(null);
    try {
      setProbe(await api.testMCPServer(fromDraft(d)));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setTesting(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={620}>
      <Layout
        header={
          <DialogHeader
            title={d.id ? '编辑 MCP 服务' : '新增 MCP 服务'}
            subtitle="服务端连接外部 MCP 服务，把它的工具交给大模型调用"
            onOpenChange={() => onClose()}
          />
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              {probe &&
                (probe.ok ? (
                  <Banner status="success" title={`连接成功（${probe.took_ms} ms），共 ${probe.tools?.length ?? 0} 个工具`} />
                ) : (
                  <Banner status="error" title={`连接失败：${probe.error}`} />
                ))}
              {probe?.ok && probe.tools && <ToolTable tools={probe.tools} />}
              <TextInput label="名称" value={d.name} onChange={name => set({name})} isRequired />
              <SegmentedControl
                label="接入方式"
                value={d.transport}
                onChange={v => set({transport: v as MCPTransport})}
                layout="fill">
                <SegmentedControlItem value="http" label={TRANSPORT_LABEL.http} />
                <SegmentedControlItem value="sse" label={TRANSPORT_LABEL.sse} />
                <SegmentedControlItem value="stdio" label={TRANSPORT_LABEL.stdio} />
              </SegmentedControl>
              {d.transport === 'stdio' ? (
                <>
                  <TextInput
                    label="启动命令"
                    value={d.command}
                    placeholder="npx / uvx / python"
                    description="在服务端所在机器上启动，命令需已安装"
                    onChange={command => set({command})}
                    isRequired
                  />
                  <TextArea
                    label="参数"
                    description="每行一个参数"
                    value={d.args}
                    placeholder={'-y\n@modelcontextprotocol/server-filesystem\n/data'}
                    onChange={args => set({args})}
                    rows={3}
                  />
                  <TextArea
                    label="环境变量"
                    description="每行一个，格式 KEY=VALUE"
                    value={d.env}
                    placeholder="API_KEY=xxx"
                    onChange={env => set({env})}
                    rows={2}
                  />
                </>
              ) : (
                <>
                  <TextInput
                    label="URL"
                    value={d.url}
                    placeholder={d.transport === 'sse' ? 'https://example.com/sse' : 'https://example.com/mcp'}
                    onChange={url => set({url})}
                    isRequired
                  />
                  <TextArea
                    label="请求头"
                    description="每行一个，格式 Header: Value，例如 Authorization: Bearer xxx"
                    value={d.headers}
                    onChange={headers => set({headers})}
                    rows={2}
                  />
                </>
              )}
              <TextInput
                label="开放的工具"
                description="用逗号分隔工具名，留空则开放全部工具"
                value={d.tools}
                onChange={tools => set({tools})}
              />
              <Switch label="启用" value={d.enabled} onChange={enabled => set({enabled})} />
            </VStack>
          </LayoutContent>
        }
        footer={
          <LayoutFooter>
            <HStack gap={2} hAlign="between">
              <Button label="测试连接" isLoading={testing} onClick={test} />
              <HStack gap={2}>
                <Button label="取消" onClick={onClose} />
                <Button label="保存" variant="primary" isLoading={saving} onClick={save} />
              </HStack>
            </HStack>
          </LayoutFooter>
        }
      />
    </Dialog>
  );
}

function ImportDialog({onClose, onDone}: {onClose: () => void; onDone: (n: number) => void}) {
  const [text, setText] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const run = async () => {
    setError('');
    let parsed: unknown;
    try {
      parsed = JSON.parse(text);
    } catch {
      setError('不是合法的 JSON');
      return;
    }
    setSaving(true);
    try {
      const r = await api.importMCPServers(parsed);
      onDone(r.imported);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={620}>
      <Layout
        header={
          <DialogHeader
            title="导入 MCP 配置"
            subtitle="粘贴 Claude Desktop、Cursor 或 xiaozhi-esp32-server 使用的 mcpServers JSON"
            onOpenChange={() => onClose()}
          />
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              <TextArea label="配置 JSON" value={text} placeholder={IMPORT_EXAMPLE} onChange={setText} rows={14} />
            </VStack>
          </LayoutContent>
        }
        footer={
          <LayoutFooter>
            <HStack gap={2} hAlign="end">
              <Button label="取消" onClick={onClose} />
              <Button label="导入" variant="primary" isLoading={saving} onClick={run} />
            </HStack>
          </LayoutFooter>
        }
      />
    </Dialog>
  );
}

export function MCPPage() {
  const [list, setList] = useState<MCPServer[]>([]);
  const [editing, setEditing] = useState<Draft | null>(null);
  const [importing, setImporting] = useState(false);
  const [viewing, setViewing] = useState<MCPServer | null>(null);
  const [deleting, setDeleting] = useState<MCPServer | null>(null);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      setList(await api.mcpServers());
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  }, [toast]);
  useEffect(() => {
    load();
  }, [load]);

  // Poll while any server is still connecting.
  const pending = list.some(m => m.status.state === 'connecting');
  useEffect(() => {
    if (!pending) return;
    const t = setInterval(load, 2000);
    return () => clearInterval(t);
  }, [pending, load]);

  const toggle = async (m: MCPServer, enabled: boolean) => {
    try {
      await api.saveMCPServer({...m, enabled});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  };

  const reconnect = async (m: MCPServer) => {
    try {
      await api.reconnectMCPServer(m.id);
      toast({body: `正在重新连接 ${m.name}`});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  };

  const remove = async () => {
    if (!deleting) return;
    try {
      await api.deleteMCPServer(deleting.id);
      toast({body: '已删除'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setDeleting(null);
  };

  const columns: TableColumn<MCPServer>[] = [
    {
      key: 'name',
      header: '名称',
      width: proportional(2),
      renderCell: m => (
        <VStack gap={0.5}>
          <Text weight="medium">{m.name}</Text>
          <Text type="supporting" color="secondary">
            {m.transport === 'stdio' ? [m.command, ...(m.args ?? [])].join(' ') : m.url}
          </Text>
        </VStack>
      ),
    },
    {
      key: 'transport',
      header: '接入方式',
      renderCell: m => <Badge label={TRANSPORT_LABEL[m.transport]} variant={TRANSPORT_BADGE[m.transport]} />,
    },
    {
      key: 'state',
      header: '状态',
      width: proportional(2),
      renderCell: m => (
        <VStack gap={0.5}>
          <HStack gap={2} vAlign="center">
            <StatusDot
              variant={STATE[m.status.state].dot}
              label={STATE[m.status.state].label}
              isPulsing={m.status.state === 'connecting'}
            />
            <Text>{STATE[m.status.state].label}</Text>
          </HStack>
          {m.status.error && (
            <Text type="supporting" color="secondary">
              {m.status.error}
            </Text>
          )}
        </VStack>
      ),
    },
    {
      key: 'tools',
      header: '工具',
      renderCell: m => {
        const open = m.status.tools.filter(t => t.exposed).length;
        return m.status.state === 'connected' ? (
          <Button label={`${open} / ${m.status.tools.length} 个`} size="sm" variant="ghost" onClick={() => setViewing(m)} />
        ) : (
          <Text color="secondary">-</Text>
        );
      },
    },
    {
      key: 'enabled',
      header: '启用',
      width: pixel(80),
      renderCell: m => <Switch label="启用" isLabelHidden size="sm" value={m.enabled} onChange={v => toggle(m, v)} />,
    },
    {
      key: 'actions',
      header: '',
      align: 'end',
      width: pixel(200),
      renderCell: m => (
        <HStack gap={1} hAlign="end">
          {m.enabled && <Button label="重连" size="sm" variant="ghost" onClick={() => reconnect(m)} />}
          <Button label="编辑" size="sm" variant="ghost" onClick={() => setEditing(toDraft(m))} />
          <Button label="删除" size="sm" variant="ghost" onClick={() => setDeleting(m)} />
        </HStack>
      ),
    },
  ];

  return (
    <Page
      title="MCP 服务"
      description="接入外部 MCP 服务（高德地图、搜索、Home Assistant 等），它们的工具会和设备工具一起交给大模型调用，对所有智能体生效"
      actions={
        <>
          <Button label="导入 JSON" onClick={() => setImporting(true)} />
          <Button label="新增 MCP 服务" variant="primary" onClick={() => setEditing({...emptyDraft})} />
        </>
      }>
      <Card>
        <Table<MCPServer>
          data={list}
          columns={columns}
          idKey="id"
          hasHover
          emptyState={
            <EmptyState
              title="还没有接入 MCP 服务"
              description="点击「新增 MCP 服务」，或用「导入 JSON」粘贴已有的 mcpServers 配置"
              isCompact
            />
          }
        />
      </Card>
      {editing && (
        <ServerDialog
          draft={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            toast({body: '已保存，正在连接'});
            load();
          }}
        />
      )}
      {importing && (
        <ImportDialog
          onClose={() => setImporting(false)}
          onDone={n => {
            setImporting(false);
            toast({body: `已导入 ${n} 个 MCP 服务`});
            load();
          }}
        />
      )}
      {viewing && (
        <Dialog isOpen onOpenChange={open => !open && setViewing(null)} width={640}>
          <Layout
            header={
              <DialogHeader
                title={`${viewing.name} 的工具`}
                subtitle="调用名与设备工具重名时，以设备工具为准"
                onOpenChange={() => setViewing(null)}
              />
            }
            content={
              <LayoutContent>
                <ToolTable tools={viewing.status.tools} />
              </LayoutContent>
            }
          />
        </Dialog>
      )}
      <AlertDialog
        isOpen={!!deleting}
        onOpenChange={open => !open && setDeleting(null)}
        title="删除 MCP 服务"
        description={`确定删除「${deleting?.name ?? ''}」吗？`}
        actionLabel="删除"
        cancelLabel="取消"
        onAction={remove}
      />
    </Page>
  );
}
