import {useCallback, useEffect, useState} from 'react';
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Table, type TableColumn} from '@astryxdesign/core/Table';
import {Button} from '@astryxdesign/core/Button';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {MetadataList, MetadataListItem} from '@astryxdesign/core/MetadataList';
import {Code} from '@astryxdesign/core/Code';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, formatTime, type SessionInfo, type Stats} from '../api';
import {Page} from '../Page';

const STATE_LABEL: Record<string, {label: string; variant: 'success' | 'accent' | 'neutral'}> = {
  speaking: {label: '说话中', variant: 'accent'},
  listening: {label: '聆听中', variant: 'success'},
  idle: {label: '空闲', variant: 'neutral'},
};

function StatCard({label, value, hint}: {label: string; value: number | string; hint: string}) {
  return (
    <Card>
      <VStack gap={2}>
        <Heading level={4} accessibilityLevel={3}>
          {label}
        </Heading>
        <Heading level={2} accessibilityLevel={4}>
          {value}
        </Heading>
        <Text type="supporting" color="secondary">
          {hint}
        </Text>
      </VStack>
    </Card>
  );
}

export function DashboardPage() {
  const [stats, setStats] = useState<Stats | null>(null);
  const [sessions, setSessions] = useState<SessionInfo[]>([]);
  const toast = useToast();

  const load = useCallback(async () => {
    try {
      const [s, list] = await Promise.all([api.stats(), api.sessions()]);
      setStats(s);
      setSessions(list);
    } catch (e) {
      toast({body: errorMessage(e), type: 'error', uniqueID: 'dashboard-load'});
    }
  }, [toast]);

  useEffect(() => {
    load();
    const t = setInterval(load, 5000);
    return () => clearInterval(t);
  }, [load]);

  const kick = async (s: SessionInfo) => {
    try {
      await api.kickSession(s.session_id);
      toast({body: `已断开 ${s.device_id}`});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  };

  const columns: TableColumn<SessionInfo>[] = [
    {
      key: 'device_id',
      header: '设备',
      renderCell: s => (
        <VStack gap={0.5}>
          <Text weight="medium">{s.device_id}</Text>
          <Text type="supporting" color="secondary">
            {s.remote_addr}
          </Text>
        </VStack>
      ),
    },
    {key: 'agent_name', header: '智能体'},
    {
      key: 'state',
      header: '状态',
      renderCell: s => {
        const st = STATE_LABEL[s.state] ?? STATE_LABEL.idle;
        return (
          <HStack gap={2} vAlign="center">
            <StatusDot variant={st.variant} label={st.label} isPulsing={s.state !== 'idle'} />
            <Text>{st.label}</Text>
          </HStack>
        );
      },
    },
    {
      key: 'audio_format',
      header: '音频',
      renderCell: s => <Badge label={s.audio_format.toUpperCase()} />,
    },
    {key: 'device_tools', header: '设备工具', renderCell: s => <Text hasTabularNumbers>{s.device_tools}</Text>},
    {key: 'connected_at', header: '连接时间', renderCell: s => formatTime(s.connected_at)},
    {
      key: 'actions',
      header: '',
      align: 'end',
      renderCell: s => <Button label="断开" size="sm" variant="ghost" onClick={() => kick(s)} />,
    },
  ];

  const maxDaily = Math.max(1, ...(stats?.daily.map(d => d.count) ?? [1]));

  return (
    <Page title="概览" description="服务运行状态与在线设备" actions={<Button label="刷新" onClick={load} />}>
      <Grid columns={{minWidth: 200, max: 4, repeat: 'fit'}} gap={4}>
        <StatCard label="在线设备" value={stats?.online ?? '-'} hint="当前保持连接的会话" />
        <StatCard label="已注册设备" value={stats?.totals.devices ?? '-'} hint="通过 OTA 或连接自动注册" />
        <StatCard label="今日对话" value={stats?.totals.messages_today ?? '-'} hint="用户与智能体消息条数" />
        <StatCard label="智能体" value={stats?.totals.agents ?? '-'} hint={`${stats?.totals.providers ?? 0} 个模型配置`} />
      </Grid>

      <Grid columns={{minWidth: 320, max: 2, repeat: 'fit'}} gap={4} align="start">
        <Card>
          <VStack gap={4}>
            <Heading level={4} accessibilityLevel={3}>
              设备接入
            </Heading>
            <MetadataList>
              <MetadataListItem label="OTA 地址">
                <Code>{stats?.ota ?? '-'}</Code>
              </MetadataListItem>
              <MetadataListItem label="WebSocket">
                <Code>{stats?.websocket ?? '-'}</Code>
              </MetadataListItem>
              <MetadataListItem label="设备鉴权">
                <Badge
                  label={stats?.auth_enabled ? '已开启' : '未开启'}
                  variant={stats?.auth_enabled ? 'success' : 'warning'}
                />
              </MetadataListItem>
            </MetadataList>
            <Text type="supporting" color="secondary">
              在固件的 OTA 地址中填写上面的 OTA 地址，设备启动时会自动获取 WebSocket 地址。
            </Text>
          </VStack>
        </Card>
        <Card>
          <VStack gap={3}>
            <Heading level={4} accessibilityLevel={3}>
              近 7 天对话量
            </Heading>
            {stats?.daily.map(d => (
              <HStack key={d.date} gap={3} vAlign="center">
                <Text type="supporting" color="secondary" hasTabularNumbers textWrap="nowrap">
                  {d.date}
                </Text>
                <VStack gap={0} width="100%">
                  <ProgressBar label={`${d.date} 对话量`} isLabelHidden value={d.count} max={maxDaily} />
                </VStack>
                <Text type="supporting" hasTabularNumbers>
                  {d.count}
                </Text>
              </HStack>
            ))}
          </VStack>
        </Card>
      </Grid>

      <Card>
        <VStack gap={4}>
          <Heading level={4} accessibilityLevel={3}>
            在线会话
          </Heading>
          <Table<SessionInfo>
            data={sessions}
            columns={columns}
            idKey="session_id"
            density="compact"
            hasHover
            emptyState={
              <EmptyState
                title="暂无在线设备"
                description="设备连接后会出现在这里，也可以在「在线测试」中用浏览器模拟一台设备。"
                isCompact
              />
            }
          />
        </VStack>
      </Card>
    </Page>
  );
}
