import {useCallback, useEffect, useState} from 'react';
import {useSearchParams} from 'react-router-dom';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {Button} from '@astryxdesign/core/Button';
import {Selector} from '@astryxdesign/core/Selector';
import {ChatMessage, ChatMessageBubble, ChatMessageList, ChatSystemMessage} from '@astryxdesign/core/Chat';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, formatTime, type Device, type Message} from '../api';
import {parseStoredCard, ToolCardMessage} from '../toolcards/ToolCardMessage';
import {Page} from '../Page';

const PAGE = 100;

export function HistoryPage() {
  const [params, setParams] = useSearchParams();
  const deviceId = params.get('device') ?? '';
  const [devices, setDevices] = useState<Device[]>([]);
  const [messages, setMessages] = useState<Message[]>([]);
  const [hasMore, setHasMore] = useState(false);
  const [confirmClear, setConfirmClear] = useState(false);
  const toast = useToast();

  useEffect(() => {
    api.devices().then(setDevices, e => toast({body: errorMessage(e), type: 'error'}));
  }, [toast]);

  const load = useCallback(async () => {
    try {
      const list = await api.messages(deviceId, 0, PAGE);
      setMessages(list);
      setHasMore(list.length === PAGE);
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  }, [deviceId, toast]);
  useEffect(() => {
    load();
  }, [load]);

  const loadOlder = async () => {
    if (!messages.length) return;
    const older = await api.messages(deviceId, messages[0].id, PAGE);
    setMessages([...older, ...messages]);
    setHasMore(older.length === PAGE);
  };

  const clear = async () => {
    try {
      await api.clearMessages(deviceId);
      toast({body: '已清空'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
    setConfirmClear(false);
  };

  // Insert a session divider whenever the session changes.
  const items: React.ReactNode[] = [];
  let lastSession = '';
  for (const m of messages) {
    if (m.session_id !== lastSession) {
      items.push(
        <ChatSystemMessage key={`s-${m.id}`} variant="divider">
          {`${deviceId ? '' : `${m.device_id} · `}${formatTime(m.created_at)}`}
        </ChatSystemMessage>,
      );
      lastSession = m.session_id;
    }
    if (m.role === 'card') {
      const card = parseStoredCard(m.content);
      if (card) items.push(<ToolCardMessage key={m.id} card={card} refresh={api.refreshTool} sign={api.mediaSign} name="小智" />);
      continue;
    }
    items.push(
      <ChatMessage key={m.id} sender={m.role} name={m.role === 'assistant' ? '小智' : undefined}>
        <ChatMessageBubble>{m.content}</ChatMessageBubble>
      </ChatMessage>,
    );
  }

  return (
    <Page
      title="聊天记录"
      description="设备与智能体的对话历史"
      actions={
        <>
          <Selector
            label="设备"
            isLabelHidden
            width={260}
            options={[{value: '', label: '全部设备'}, ...devices.map(d => ({value: d.device_id, label: d.alias || d.device_id}))]}
            value={deviceId}
            onChange={v => setParams(v ? {device: v} : {})}
          />
          {deviceId && <Button label="清空记录" variant="destructive" onClick={() => setConfirmClear(true)} />}
        </>
      }>
      <Card>
        <VStack gap={4}>
          {hasMore && <Button label="加载更早的消息" variant="ghost" onClick={loadOlder} />}
          {messages.length === 0 ? (
            <EmptyState title="暂无对话" description="设备与智能体对话后，记录会出现在这里" isCompact />
          ) : (
            <ChatMessageList align="top">{items}</ChatMessageList>
          )}
        </VStack>
      </Card>
      <AlertDialog
        isOpen={confirmClear}
        onOpenChange={setConfirmClear}
        title="清空聊天记录"
        description="将删除该设备的全部聊天记录，智能体也会忘记之前的对话。"
        actionLabel="清空"
        cancelLabel="取消"
        onAction={clear}
      />
    </Page>
  );
}
