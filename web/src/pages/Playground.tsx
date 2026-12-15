import {useEffect, useRef, useState} from 'react';
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Banner} from '@astryxdesign/core/Banner';
import {
  ChatComposer,
  ChatLayout,
  ChatMessage,
  ChatMessageBubble,
  ChatMessageList,
  ChatSystemMessage,
} from '@astryxdesign/core/Chat';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {api, errorMessage} from '../api';
import {VoiceClient, type ToolCard, type VoiceEvent} from '../voice';
import {ToolCardMessage} from '../toolcards/ToolCardMessage';
import {ThinkingMessage, type ThinkingPhase} from '../ThinkingMessage';
import {Page} from '../Page';

type Line = {id: number; sender: 'user' | 'assistant' | 'system' | 'card'; text: string; card?: ToolCard};

let nextId = 1;

export function PlaygroundPage() {
  const [deviceId, setDeviceId] = useState('web-test');
  const [status, setStatus] = useState<'closed' | 'connecting' | 'connected'>('closed');
  const [error, setError] = useState('');
  const [micOn, setMicOn] = useState(false);
  const [speaking, setSpeaking] = useState(false);
  const [emotion, setEmotion] = useState('');
  const [thinking, setThinking] = useState<ThinkingPhase | null>(null);
  const [lines, setLines] = useState<Line[]>([]);
  const [draft, setDraft] = useState('');
  const client = useRef<VoiceClient | null>(null);
  const replying = useRef(false);

  useEffect(() => {
    const onEvent = (e: VoiceEvent) => {
      switch (e.type) {
        case 'status':
          setStatus(e.status);
          if (e.status === 'closed') {
            setMicOn(false);
            setSpeaking(false);
            setThinking(null);
            setLines(l => [...l, {id: nextId++, sender: 'system', text: `连接已断开${e.reason ? `：${e.reason}` : ''}`}]);
          }
          if (e.status === 'connected') setLines(l => [...l, {id: nextId++, sender: 'system', text: '已连接'}]);
          break;
        case 'stt':
          replying.current = false;
          setThinking('thinking');
          setLines(l => [...l, {id: nextId++, sender: 'user', text: e.text}]);
          break;
        case 'sentence':
          setThinking(null);
          setLines(l => {
            const last = l[l.length - 1];
            if (replying.current && last?.sender === 'assistant') {
              return [...l.slice(0, -1), {...last, text: last.text + e.text}];
            }
            replying.current = true;
            return [...l, {id: nextId++, sender: 'assistant', text: e.text}];
          });
          break;
        case 'tts':
          setSpeaking(e.state === 'start');
          if (e.state === 'stop') {
            replying.current = false;
            setThinking(null);
          }
          break;
        case 'emotion':
          setEmotion(`${e.emoji} ${e.emotion}`);
          break;
        case 'listening':
          setMicOn(e.isListening);
          break;
        case 'card':
          setLines(l => [...l, {id: nextId++, sender: 'card', text: '', card: e.card}]);
          break;
      }
    };
    client.current = new VoiceClient(onEvent);
    return () => client.current?.close();
  }, []);

  const connect = async () => {
    setError('');
    try {
      const creds = await api.testClient(deviceId);
      client.current?.connect(creds.device_id, creds.client_id, creds.token);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const toggleMic = async () => {
    setError('');
    try {
      if (micOn) client.current?.stopMic();
      else await client.current?.startMic();
    } catch (e) {
      setError(`无法打开麦克风：${errorMessage(e)}`);
    }
  };

  const connected = status === 'connected';

  return (
    <Page title="在线测试" description="在浏览器里模拟一台设备，用语音或文字和智能体对话">
      <Grid columns={{minWidth: 300, max: 2, repeat: 'fit'}} gap={4} align="start">
        <Card>
          <VStack gap={4}>
            <Heading level={4} accessibilityLevel={2}>
              连接
            </Heading>
            {error && <Banner status="error" title={error} />}
            <TextInput
              label="设备 ID"
              description="测试设备会出现在设备列表中，可以为它绑定不同的智能体"
              value={deviceId}
              onChange={setDeviceId}
              isDisabled={status !== 'closed'}
            />
            <HStack gap={2} vAlign="center">
              <StatusDot
                variant={connected ? 'success' : status === 'connecting' ? 'warning' : 'neutral'}
                label={connected ? '已连接' : status === 'connecting' ? '连接中' : '未连接'}
                isPulsing={status === 'connecting'}
              />
              <Text>{connected ? '已连接' : status === 'connecting' ? '连接中…' : '未连接'}</Text>
              {speaking && <Badge label="正在说话" variant="info" />}
              {micOn && !speaking && <Badge label="正在聆听" variant="success" />}
              {emotion && <Badge label={emotion} />}
            </HStack>
            <HStack gap={2} wrap="wrap">
              {status === 'closed' ? (
                <Button label="连接" variant="primary" onClick={connect} />
              ) : (
                <Button label="断开" onClick={() => client.current?.close()} />
              )}
              <Button
                label={micOn ? '关闭麦克风' : '打开麦克风'}
                icon={undefined}
                variant={micOn ? 'destructive' : 'secondary'}
                isDisabled={!connected}
                onClick={toggleMic}
              />
              <Button label="打断" variant="ghost" isDisabled={!connected || !(speaking || thinking)} onClick={() => {
                client.current?.abort();
                setThinking(null);
              }} />
              <Button label="清空" variant="ghost" onClick={() => setLines([])} />
            </HStack>
            <Text type="supporting" color="secondary">
              打开麦克风后直接说话，停顿约一秒后自动识别；也可以在右侧输入文字。说「再见」会结束对话。
            </Text>
          </VStack>
        </Card>
        <Card padding={0} height="calc(100dvh - 160px)" minHeight={420}>
          <VStack height="100%">
          <ChatLayout
            composer={
              <ChatComposer
                value={draft}
                onChange={setDraft}
                placeholder={connected ? '输入文字发送给智能体…' : '请先连接'}
                isDisabled={!connected}
                isStopShown={speaking || !!thinking}
                onStop={() => {
                  client.current?.abort();
                  setThinking(null);
                }}
                onSubmit={text => {
                  const t = text.trim();
                  if (!t) return;
                  client.current?.sendText(t);
                  setThinking('thinking');
                  setDraft('');
                }}
              />
            }
            emptyState={<EmptyState title="开始对话" description="连接后说话或输入文字" isCompact />}>
            {(lines.length > 0 || thinking) && (
              <ChatMessageList isStreaming={speaking || !!thinking}>
                {lines.map(l =>
                  l.sender === 'system' ? (
                    <ChatSystemMessage key={l.id}>{l.text}</ChatSystemMessage>
                  ) : l.sender === 'card' ? (
                    <ToolCardMessage key={l.id} card={l.card!} refresh={api.refreshTool} sign={api.mediaSign} name="小智" />
                  ) : (
                    <ChatMessage key={l.id} sender={l.sender} name={l.sender === 'assistant' ? '小智' : undefined}>
                      <ChatMessageBubble>{l.text}</ChatMessageBubble>
                    </ChatMessage>
                  ),
                )}
                {thinking && <ThinkingMessage phase={thinking} name="小智" />}
              </ChatMessageList>
            )}
          </ChatLayout>
          </VStack>
        </Card>
      </Grid>
    </Page>
  );
}
