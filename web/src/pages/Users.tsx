import {useCallback, useEffect, useState} from 'react';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Table, pixel, type TableColumn} from '@astryxdesign/core/Table';
import {Button} from '@astryxdesign/core/Button';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Layout, LayoutContent, LayoutFooter} from '@astryxdesign/core/Layout';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Selector} from '@astryxdesign/core/Selector';
import {Switch} from '@astryxdesign/core/Switch';
import {Banner} from '@astryxdesign/core/Banner';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, formatTime, type Agent, type User} from '../api';
import {Page} from '../Page';

function UserDialog({
  user,
  agents,
  onClose,
  onSaved,
}: {
  user: User | null;
  agents: Agent[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const isNew = !user;
  const [username, setUsername] = useState(user?.username ?? '');
  const [nickname, setNickname] = useState(user?.nickname ?? '');
  const [password, setPassword] = useState('');
  const [agentId, setAgentId] = useState(String(user?.agent_id ?? 0));
  const [enabled, setEnabled] = useState(user?.enabled ?? true);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const save = async () => {
    setSaving(true);
    setError('');
    try {
      await api.saveUser({
        id: user?.id,
        username: username.trim(),
        nickname: nickname.trim(),
        password: password || undefined,
        agent_id: Number(agentId),
        enabled,
      });
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={480}>
      <Layout
        header={
          <DialogHeader
            title={isNew ? '新建用户' : '编辑用户'}
            subtitle={isNew ? '用户可在手机上登录 /talk 与智能体语音对话' : user.username}
            onOpenChange={() => onClose()}
          />
        }
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              <TextInput label="用户名" value={username} onChange={setUsername} autoComplete="off" isRequired />
              <TextInput label="昵称" value={nickname} onChange={setNickname} placeholder="显示在设备列表和聊天记录里" />
              <TextInput
                label={isNew ? '密码' : '重置密码'}
                type="password"
                value={password}
                onChange={setPassword}
                autoComplete="new-password"
                description={isNew ? '至少 6 位' : '留空则不修改'}
                isRequired={isNew}
              />
              <Selector
                label="智能体"
                description="用户下次连接时生效"
                options={[{value: '0', label: '默认智能体'}, ...agents.map(a => ({value: String(a.id), label: a.name}))]}
                value={agentId}
                onChange={setAgentId}
              />
              <Switch label="启用账号" description="停用后立即断开该用户的对话，且无法再登录" value={enabled} onChange={setEnabled} />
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

export function UsersPage() {
  const [users, setUsers] = useState<User[]>([]);
  const [agents, setAgents] = useState<Agent[]>([]);
  const [editing, setEditing] = useState<User | 'new' | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      const [u, a] = await Promise.all([api.users(), api.agents()]);
      setUsers(u);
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
      await api.deleteUser(deleting.id);
      toast({body: '已删除'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setDeleting(null);
  };

  const agentName = (id: number) => (id ? agents.find(a => a.id === id)?.name ?? '已删除' : '默认');
  const talkURL = `${location.origin}/talk`;

  const columns: TableColumn<User>[] = [
    {
      key: 'username',
      header: '用户',
      renderCell: u => (
        <HStack gap={2} vAlign="center">
          <StatusDot variant={u.online ? 'success' : 'neutral'} label={u.online ? '对话中' : '离线'} />
          <VStack gap={0.5}>
            <Text weight="medium">{u.nickname || u.username}</Text>
            {u.nickname && (
              <Text type="supporting" color="secondary">
                {u.username}
              </Text>
            )}
          </VStack>
        </HStack>
      ),
    },
    {key: 'agent_id', header: '智能体', renderCell: u => agentName(u.agent_id)},
    {
      key: 'enabled',
      header: '状态',
      renderCell: u => <Badge label={u.enabled ? '启用' : '停用'} variant={u.enabled ? 'success' : 'neutral'} />,
    },
    {key: 'last_login', header: '最近登录', renderCell: u => formatTime(u.last_login)},
    {key: 'created_at', header: '创建时间', renderCell: u => formatTime(u.created_at)},
    {
      key: 'actions',
      header: '',
      align: 'end',
      width: pixel(200),
      renderCell: u => (
        <HStack gap={1} hAlign="end">
          <Button label="记录" size="sm" variant="ghost" href={`/history?device=user-${u.id}`} />
          <Button label="编辑" size="sm" variant="ghost" onClick={() => setEditing(u)} />
          <Button label="删除" size="sm" variant="ghost" onClick={() => setDeleting(u)} />
        </HStack>
      ),
    },
  ];

  return (
    <Page
      title="用户管理"
      description={`用户在手机浏览器打开 ${talkURL} 登录后，可以不经过小智硬件直接与智能体语音对讲`}
      actions={
        <>
          <Button label="刷新" onClick={load} />
          <Button label="新建用户" variant="primary" onClick={() => setEditing('new')} />
        </>
      }>
      <Card>
        <Table<User>
          data={users}
          columns={columns}
          idKey="id"
          hasHover
          emptyState={<EmptyState title="还没有用户" description="新建一个用户，然后在手机上打开对讲页面登录" isCompact />}
        />
      </Card>
      {editing && (
        <UserDialog
          user={editing === 'new' ? null : editing}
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
        title="删除用户"
        description={`确定删除用户 ${deleting?.username ?? ''} 吗？该用户的聊天记录也会一并删除。`}
        actionLabel="删除"
        cancelLabel="取消"
        onAction={remove}
      />
    </Page>
  );
}
