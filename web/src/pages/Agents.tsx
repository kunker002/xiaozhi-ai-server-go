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
import {TextArea} from '@astryxdesign/core/TextArea';
import {NumberInput} from '@astryxdesign/core/NumberInput';
import {Selector} from '@astryxdesign/core/Selector';
import {Switch} from '@astryxdesign/core/Switch';
import {Grid} from '@astryxdesign/core/Grid';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Banner} from '@astryxdesign/core/Banner';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, type Agent, type Kind, type Provider} from '../api';
import {Page} from '../Page';

const DEFAULT_PROMPT = `你是小智，一个温柔体贴、说话简洁的语音助手。
请用口语化的方式回答，每次回答不超过三句话。`;

const NONE = '0';

function AgentDialog({
  agent,
  providers,
  onClose,
  onSaved,
}: {
  agent: Partial<Agent>;
  providers: Provider[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [a, setA] = useState<Partial<Agent>>(agent);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const options = (kind: Kind, optional: boolean) => [
    ...(optional ? [{value: NONE, label: '不使用'}] : []),
    ...providers.filter(p => p.kind === kind).map(p => ({value: String(p.id), label: p.name})),
  ];

  const save = async () => {
    setSaving(true);
    setError('');
    try {
      await api.saveAgent(a);
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={640}>
      <Layout
        header={
          <DialogHeader
            title={a.id ? '编辑智能体' : '新建智能体'}
            subtitle="角色设定与使用的模型"
            onOpenChange={() => onClose()}
          />
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              <TextInput label="名称" value={a.name ?? ''} onChange={name => setA({...a, name})} isRequired />
              <TextArea
                label="角色设定（系统提示词）"
                description="可使用 {{current_time}}、{{device_id}} 占位符"
                value={a.system_prompt ?? ''}
                onChange={system_prompt => setA({...a, system_prompt})}
                rows={6}
              />
              <Grid columns={{minWidth: 180, max: 3, repeat: 'fit'}} gap={3}>
                <Selector
                  label="大语言模型"
                  isRequired
                  options={options('llm', false)}
                  value={a.llm_id ? String(a.llm_id) : undefined}
                  onChange={v => setA({...a, llm_id: Number(v)})}
                />
                <Selector
                  label="语音识别"
                  options={options('asr', true)}
                  value={String(a.asr_id ?? 0)}
                  onChange={v => setA({...a, asr_id: Number(v)})}
                />
                <Selector
                  label="语音合成"
                  options={options('tts', true)}
                  value={String(a.tts_id ?? 0)}
                  onChange={v => setA({...a, tts_id: Number(v)})}
                />
              </Grid>
              <Grid columns={{minWidth: 200, max: 2, repeat: 'fit'}} gap={3}>
                <TextInput
                  label="音色"
                  description="留空使用语音合成配置中的默认音色"
                  value={a.voice ?? ''}
                  onChange={voice => setA({...a, voice})}
                />
                <NumberInput
                  label="记忆条数"
                  description="携带最近多少条历史消息"
                  value={a.max_history ?? 20}
                  min={0}
                  max={200}
                  isIntegerOnly
                  onChange={max_history => setA({...a, max_history})}
                />
              </Grid>
              <Switch
                label="设为默认智能体"
                description="未绑定智能体的设备使用默认智能体"
                value={!!a.is_default}
                onChange={is_default => setA({...a, is_default})}
              />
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

export function AgentsPage() {
  const [agents, setAgents] = useState<Agent[]>([]);
  const [providers, setProviders] = useState<Provider[]>([]);
  const [editing, setEditing] = useState<Partial<Agent> | null>(null);
  const [deleting, setDeleting] = useState<Agent | null>(null);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      const [a, p] = await Promise.all([api.agents(), api.providers()]);
      setAgents(a);
      setProviders(p);
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  }, [toast]);
  useEffect(() => {
    load();
  }, [load]);

  const providerName = (id: number) => providers.find(p => p.id === id)?.name ?? '-';

  const remove = async () => {
    if (!deleting) return;
    try {
      await api.deleteAgent(deleting.id);
      toast({body: '已删除'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setDeleting(null);
  };

  const columns: TableColumn<Agent>[] = [
    {
      key: 'name',
      header: '智能体',
      renderCell: a => (
        <VStack gap={0.5}>
          <HStack gap={2} vAlign="center">
            <Text weight="medium">{a.name}</Text>
            {a.is_default && <Badge label="默认" variant="info" />}
          </HStack>
          <Text type="supporting" color="secondary" maxLines={1}>
            {a.system_prompt}
          </Text>
        </VStack>
      ),
    },
    {key: 'llm_id', header: '大语言模型', renderCell: a => providerName(a.llm_id)},
    {key: 'asr_id', header: '语音识别', renderCell: a => providerName(a.asr_id)},
    {key: 'tts_id', header: '语音合成', renderCell: a => providerName(a.tts_id)},
    {
      key: 'actions',
      header: '',
      align: 'end',
      renderCell: a => (
        <HStack gap={1} hAlign="end">
          <Button label="编辑" size="sm" variant="ghost" onClick={() => setEditing(a)} />
          <Button label="删除" size="sm" variant="ghost" onClick={() => setDeleting(a)} />
        </HStack>
      ),
    },
  ];

  return (
    <Page
      title="智能体"
      description="定义角色设定，并组合语音识别、大语言模型和语音合成"
      actions={
        <Button
          label="新建智能体"
          variant="primary"
          onClick={() =>
            setEditing({
              name: '',
              system_prompt: DEFAULT_PROMPT,
              max_history: 20,
              llm_id: providers.find(p => p.kind === 'llm')?.id,
              asr_id: providers.find(p => p.kind === 'asr')?.id ?? 0,
              tts_id: providers.find(p => p.kind === 'tts')?.id ?? 0,
              is_default: agents.length === 0,
            })
          }
        />
      }>
      <Card>
        <Table<Agent>
          data={agents}
          columns={columns}
          idKey="id"
          hasHover
          emptyState={<EmptyState title="还没有智能体" description="先添加模型配置，再新建一个智能体" isCompact />}
        />
      </Card>
      {editing && (
        <AgentDialog
          agent={editing}
          providers={providers}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            toast({body: '已保存，新连接的设备将使用新配置'});
            load();
          }}
        />
      )}
      <AlertDialog
        isOpen={!!deleting}
        onOpenChange={open => !open && setDeleting(null)}
        title="删除智能体"
        description={`确定删除「${deleting?.name ?? ''}」吗？绑定它的设备将改用默认智能体。`}
        actionLabel="删除"
        cancelLabel="取消"
        onAction={remove}
      />
    </Page>
  );
}
