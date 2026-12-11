import {useCallback, useEffect, useState} from 'react';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Table, type TableColumn} from '@astryxdesign/core/Table';
import {Button} from '@astryxdesign/core/Button';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Layout, LayoutContent, LayoutFooter} from '@astryxdesign/core/Layout';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Selector} from '@astryxdesign/core/Selector';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, formatTime, type Agent, type Device} from '../api';
import {Page} from '../Page';

function DeviceDialog({
  device,
  agents,
  onClose,
  onSaved,
}: {
  device: Device;
  agents: Agent[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const [alias, setAlias] = useState(device.alias);
  const [agentId, setAgentId] = useState(String(device.agent_id));
  const [saving, setSaving] = useState(false);
  const toast = useToast();

  const save = async () => {
    setSaving(true);
    try {
      await api.updateDevice(device.device_id, alias, Number(agentId));
      onSaved();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={480}>
      <Layout
        header={<DialogHeader title="编辑设备" subtitle={device.device_id} onOpenChange={() => onClose()} />}
        content={
          <LayoutContent>
            <VStack gap={4}>
              <TextInput label="备注名" value={alias} onChange={setAlias} placeholder="例如：客厅小智" />
              <Selector
                label="绑定智能体"
                description="设备下次连接时生效"
                options={[{value: '0', label: '默认智能体'}, ...agents.map(a => ({value: String(a.id), label: a.name}))]}
                value={agentId}
                onChange={setAgentId}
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

export function DevicesPage() {
  const [devices, setDevices] = useState<Device[]>([]);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [editing, setEditing] = useState<Device | null>(null);
  const [deleting, setDeleting] = useState<Device | null>(null);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      const [d, a] = await Promise.all([api.devices(), api.agents()]);
      setDevices(d);
      setAgents(a);
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  }, [toast]);
  useEffect(() => {
    load();
    const t = setInterval(load, 10000);
    return () => clearInterval(t);
  }, [load]);

  const remove = async () => {
    if (!deleting) return;
    try {
      await api.deleteDevice(deleting.device_id);
      toast({body: '已删除'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setDeleting(null);
  };

  const agentName = (id: number) => (id ? agents.find(a => a.id === id)?.name ?? '已删除' : '默认');

  const columns: TableColumn<Device>[] = [
    {
      key: 'device_id',
      header: '设备',
      renderCell: d => (
        <HStack gap={2} vAlign="center">
          <StatusDot variant={d.online ? 'success' : 'neutral'} label={d.online ? '在线' : '离线'} />
          <VStack gap={0.5}>
            <Text weight="medium">{d.alias || d.device_id}</Text>
            {d.alias && (
              <Text type="supporting" color="secondary">
                {d.device_id}
              </Text>
            )}
          </VStack>
        </HStack>
      ),
    },
    {key: 'board', header: '板型', renderCell: d => d.board || '-'},
    {key: 'app_version', header: '固件版本', renderCell: d => d.app_version || '-'},
    {key: 'agent_id', header: '智能体', renderCell: d => agentName(d.agent_id)},
    {key: 'last_seen', header: '最近活跃', renderCell: d => formatTime(d.last_seen)},
    {
      key: 'actions',
      header: '',
      align: 'end',
      renderCell: d => (
        <HStack gap={1} hAlign="end">
          <Button label="记录" size="sm" variant="ghost" href={`/history?device=${encodeURIComponent(d.device_id)}`} />
          <Button label="编辑" size="sm" variant="ghost" onClick={() => setEditing(d)} />
          <Button label="删除" size="sm" variant="ghost" onClick={() => setDeleting(d)} />
        </HStack>
      ),
    },
  ];

  return (
    <Page title="设备管理" description="设备在请求 OTA 或首次连接时自动注册" actions={<Button label="刷新" onClick={load} />}>
      <Card>
        <Table<Device>
          data={devices}
          columns={columns}
          idKey="device_id"
          hasHover
          emptyState={
            <EmptyState title="还没有设备" description="把固件的 OTA 地址指向本服务，设备启动后会出现在这里" isCompact />
          }
        />
      </Card>
      {editing && (
        <DeviceDialog
          device={editing}
          agents={agents}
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
        title="删除设备"
        description={`确定删除 ${deleting?.device_id ?? ''} 吗？设备再次连接时会重新注册。`}
        actionLabel="删除"
        cancelLabel="取消"
        onAction={remove}
      />
    </Page>
  );
}
