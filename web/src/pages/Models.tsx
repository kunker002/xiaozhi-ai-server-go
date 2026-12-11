import {useCallback, useEffect, useState} from 'react';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Table, type TableColumn} from '@astryxdesign/core/Table';
import {Button} from '@astryxdesign/core/Button';
import {Badge} from '@astryxdesign/core/Badge';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Layout, LayoutContent, LayoutFooter} from '@astryxdesign/core/Layout';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Selector} from '@astryxdesign/core/Selector';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Banner} from '@astryxdesign/core/Banner';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, type Kind, type Provider} from '../api';
import {Page} from '../Page';

export const KIND_LABEL: Record<Kind, string> = {llm: '大语言模型', asr: '语音识别', tts: '语音合成'};
const KIND_BADGE: Record<Kind, 'blue' | 'green' | 'purple'> = {llm: 'blue', asr: 'green', tts: 'purple'};

interface FieldDef {
  key: string;
  label: string;
  placeholder?: string;
  description?: string;
  secret?: boolean;
  number?: boolean;
}

const COMMON: FieldDef[] = [
  {key: 'base_url', label: 'Base URL', placeholder: 'https://api.openai.com/v1', description: 'OpenAI 兼容接口地址'},
  {key: 'api_key', label: 'API Key', secret: true},
];

const FIELDS: Record<Kind, FieldDef[]> = {
  llm: [
    ...COMMON,
    {key: 'model', label: '模型', placeholder: 'deepseek-chat / qwen-plus / gpt-4o-mini'},
    {key: 'temperature', label: 'Temperature', placeholder: '0.7', number: true},
    {key: 'max_tokens', label: '最大输出 Token', placeholder: '500', number: true},
  ],
  asr: [
    ...COMMON,
    {key: 'model', label: '模型', placeholder: 'whisper-1 / FunAudioLLM/SenseVoiceSmall'},
    {key: 'language', label: '语言', placeholder: 'zh（留空自动识别）'},
  ],
  tts: [
    ...COMMON,
    {key: 'model', label: '模型', placeholder: 'gpt-4o-mini-tts / FunAudioLLM/CosyVoice2-0.5B'},
    {key: 'voice', label: '默认音色', placeholder: 'alloy / FunAudioLLM/CosyVoice2-0.5B:anna'},
    {key: 'response_format', label: '返回格式', placeholder: 'pcm', description: 'pcm（流式，推荐）或 wav'},
    {key: 'sample_rate', label: '采样率', placeholder: '24000', number: true, description: '留空时按 24000（OpenAI 固定值）处理，不传给接口'},
    {key: 'speed', label: '语速', placeholder: '1.0', number: true},
  ],
};

const PRESETS: Record<Kind, {label: string; config: Record<string, string>}[]> = {
  llm: [
    {label: 'DeepSeek', config: {base_url: 'https://api.deepseek.com/v1', model: 'deepseek-chat'}},
    {label: '通义千问', config: {base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', model: 'qwen-plus'}},
    {label: '智谱 GLM', config: {base_url: 'https://open.bigmodel.cn/api/paas/v4', model: 'glm-4-flash'}},
    {label: '豆包', config: {base_url: 'https://ark.cn-beijing.volces.com/api/v3', model: ''}},
    {label: 'Ollama', config: {base_url: 'http://localhost:11434/v1', model: 'qwen2.5:7b'}},
    {label: 'OpenAI', config: {base_url: 'https://api.openai.com/v1', model: 'gpt-4o-mini'}},
  ],
  asr: [
    {label: '硅基流动 SenseVoice', config: {base_url: 'https://api.siliconflow.cn/v1', model: 'FunAudioLLM/SenseVoiceSmall'}},
    {label: 'Groq Whisper', config: {base_url: 'https://api.groq.com/openai/v1', model: 'whisper-large-v3-turbo', language: 'zh'}},
    {label: 'OpenAI', config: {base_url: 'https://api.openai.com/v1', model: 'gpt-4o-mini-transcribe'}},
  ],
  tts: [
    {
      label: '硅基流动 CosyVoice2',
      config: {
        base_url: 'https://api.siliconflow.cn/v1',
        model: 'FunAudioLLM/CosyVoice2-0.5B',
        voice: 'FunAudioLLM/CosyVoice2-0.5B:anna',
        response_format: 'pcm',
        sample_rate: '24000',
      },
    },
    {label: 'OpenAI', config: {base_url: 'https://api.openai.com/v1', model: 'gpt-4o-mini-tts', voice: 'alloy', response_format: 'pcm'}},
  ],
};

type Draft = {id?: number; kind: Kind; name: string; config: Record<string, string>};

function toDraft(p: Provider): Draft {
  const config: Record<string, string> = {};
  for (const [k, v] of Object.entries(p.config)) config[k] = v == null ? '' : String(v);
  return {id: p.id, kind: p.kind, name: p.name, config};
}

function fromDraft(d: Draft): Partial<Provider> {
  const config: Record<string, unknown> = {};
  const numeric = new Set(FIELDS[d.kind].filter(f => f.number).map(f => f.key));
  for (const [k, v] of Object.entries(d.config)) {
    if (v === '') continue;
    config[k] = numeric.has(k) && !Number.isNaN(Number(v)) ? Number(v) : v;
  }
  return {id: d.id, kind: d.kind, name: d.name, type: 'openai', config};
}

function ProviderDialog({draft, onClose, onSaved}: {draft: Draft; onClose: () => void; onSaved: () => void}) {
  const [d, setD] = useState<Draft>(draft);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const set = (key: string, value: string) => setD(prev => ({...prev, config: {...prev.config, [key]: value}}));

  const save = async () => {
    setSaving(true);
    setError('');
    try {
      await api.saveProvider(fromDraft(d));
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={560}>
      <Layout
        header={
          <DialogHeader
            title={d.id ? '编辑模型配置' : '新增模型配置'}
            subtitle="所有模型通过 OpenAI 兼容接口接入"
            onOpenChange={() => onClose()}
          />
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              {!d.id && (
                <SegmentedControl
                  label="类型"
                  value={d.kind}
                  onChange={v => setD({kind: v as Kind, name: '', config: {}})}
                  layout="fill">
                  <SegmentedControlItem value="llm" label={KIND_LABEL.llm} />
                  <SegmentedControlItem value="asr" label={KIND_LABEL.asr} />
                  <SegmentedControlItem value="tts" label={KIND_LABEL.tts} />
                </SegmentedControl>
              )}
              {!d.id && (
                <Selector
                  label="快速填充"
                  placeholder="选择常用服务商"
                  options={PRESETS[d.kind].map(p => p.label)}
                  onChange={label => {
                    const preset = PRESETS[d.kind].find(p => p.label === label);
                    if (preset) setD(prev => ({...prev, name: prev.name || preset.label, config: {...preset.config}}));
                  }}
                />
              )}
              <TextInput label="名称" value={d.name} onChange={name => setD(prev => ({...prev, name}))} isRequired />
              {FIELDS[d.kind].map(f => (
                <TextInput
                  key={f.key}
                  label={f.label}
                  type={f.secret ? 'password' : 'text'}
                  value={d.config[f.key] ?? ''}
                  placeholder={f.placeholder}
                  description={f.description}
                  onChange={v => set(f.key, v)}
                  inputMode={f.number ? 'decimal' : undefined}
                />
              ))}
            </VStack>
          </LayoutContent>
        }
        footer={
          <LayoutFooter>
            <HStack gap={2} hAlign="end">
              <Button label="取消" onClick={onClose} />
              <Button label="保存" variant="primary" isLoading={saving} onClick={save} />
            </HStack>
          </LayoutFooter>
        }
      />
    </Dialog>
  );
}

export function ModelsPage() {
  const [list, setList] = useState<Provider[]>([]);
  const [kind, setKind] = useState<'all' | Kind>('all');
  const [editing, setEditing] = useState<Draft | null>(null);
  const [deleting, setDeleting] = useState<Provider | null>(null);
  const [testing, setTesting] = useState<number | null>(null);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      setList(await api.providers());
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  }, [toast]);
  useEffect(() => {
    load();
  }, [load]);

  const test = async (p: Provider) => {
    setTesting(p.id);
    try {
      const r = await api.testProvider(p.id);
      toast(
        r.ok
          ? {body: `${p.name} 正常（${r.took_ms} ms）：${r.result ?? ''}`}
          : {body: `${p.name} 失败：${r.error}`, type: 'error'},
      );
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setTesting(null);
    }
  };

  const remove = async () => {
    if (!deleting) return;
    try {
      await api.deleteProvider(deleting.id);
      toast({body: '已删除'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setDeleting(null);
  };

  const columns: TableColumn<Provider>[] = [
    {
      key: 'name',
      header: '名称',
      renderCell: p => (
        <VStack gap={0.5}>
          <Text weight="medium">{p.name}</Text>
          <Text type="supporting" color="secondary">
            {String(p.config.base_url ?? '')}
          </Text>
        </VStack>
      ),
    },
    {key: 'kind', header: '类型', renderCell: p => <Badge label={KIND_LABEL[p.kind]} variant={KIND_BADGE[p.kind]} />},
    {key: 'model', header: '模型', renderCell: p => <Text>{String(p.config.model ?? '-')}</Text>},
    {
      key: 'actions',
      header: '',
      align: 'end',
      renderCell: p => (
        <HStack gap={1} hAlign="end">
          <Button label="测试" size="sm" variant="ghost" isLoading={testing === p.id} onClick={() => test(p)} />
          <Button label="编辑" size="sm" variant="ghost" onClick={() => setEditing(toDraft(p))} />
          <Button label="删除" size="sm" variant="ghost" onClick={() => setDeleting(p)} />
        </HStack>
      ),
    },
  ];

  const shown = kind === 'all' ? list : list.filter(p => p.kind === kind);

  return (
    <Page
      title="模型配置"
      description="语音识别、大语言模型与语音合成服务，智能体从这里选择使用哪一个"
      actions={
        <Button
          label="新增模型"
          variant="primary"
          onClick={() => setEditing({kind: kind === 'all' ? 'llm' : kind, name: '', config: {}})}
        />
      }>
      <Card>
        <VStack gap={4}>
          <SegmentedControl label="按类型筛选" value={kind} onChange={v => setKind(v as typeof kind)}>
            <SegmentedControlItem value="all" label="全部" />
            <SegmentedControlItem value="llm" label={KIND_LABEL.llm} />
            <SegmentedControlItem value="asr" label={KIND_LABEL.asr} />
            <SegmentedControlItem value="tts" label={KIND_LABEL.tts} />
          </SegmentedControl>
          <Table<Provider>
            data={shown}
            columns={columns}
            idKey="id"
            hasHover
            emptyState={<EmptyState title="还没有模型配置" description="点击「新增模型」添加一个服务" isCompact />}
          />
        </VStack>
      </Card>
      {editing && (
        <ProviderDialog
          draft={editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            toast({body: '已保存'});
            load();
          }}
        />
      )}
      <AlertDialog
        isOpen={!!deleting}
        onOpenChange={open => !open && setDeleting(null)}
        title="删除模型配置"
        description={`确定删除「${deleting?.name ?? ''}」吗？正在被智能体使用的配置无法删除。`}
        actionLabel="删除"
        cancelLabel="取消"
        onAction={remove}
      />
    </Page>
  );
}
