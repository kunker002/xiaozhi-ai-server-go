// Phone voice chat for app users: log in, then talk to the agent without a xiaozhi device.
import {useCallback, useEffect, useRef, useState} from 'react';
import {Center} from '@astryxdesign/core/Center';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {TextInput} from '@astryxdesign/core/TextInput';
import {Button} from '@astryxdesign/core/Button';
import {Banner} from '@astryxdesign/core/Banner';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {Layout, LayoutContent, LayoutFooter, LayoutHeader} from '@astryxdesign/core/Layout';
import {DropdownMenu} from '@astryxdesign/core/DropdownMenu';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {useToast} from '@astryxdesign/core/Toast';
import {
  ChatComposer,
  ChatMessage,
  ChatMessageBubble,
  ChatMessageList,
  ChatSystemMessage,
} from '@astryxdesign/core/Chat';
import {errorMessage, getUserToken, setUserToken, setUserUnauthorizedHandler, userApi, type User} from '../api';
import {VoiceClient, type ToolCard, type VoiceEvent} from '../voice';
import {PhoneSensors} from '../sensors';
import {parseStoredCard, ToolCardMessage} from '../toolcards/ToolCardMessage';
import {ThinkingMessage, type ThinkingPhase} from '../ThinkingMessage';

type Line = {id: number; sender: 'user' | 'assistant' | 'system' | 'card'; text: string; card?: ToolCard};
type Mode = 'ptt' | 'handsfree' | 'text';

let nextId = 1;

// Clips are 16 kHz mono; anything under 0.3 s is a mis-tap.
const CLIP_RATE = 16000;
const MIN_CLIP_SAMPLES = CLIP_RATE * 0.3;

export function TalkApp() {
  const [authed, setAuthed] = useState(() => !!getUserToken());
  useEffect(() => setUserUnauthorizedHandler(() => setAuthed(false)), []);
  return authed ? <TalkPage onLogout={() => setAuthed(false)} /> : <TalkLogin onLogin={() => setAuthed(true)} />;
}

function TalkLogin({onLogin}: {onLogin: () => void}) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);

  const submit = async () => {
    setLoading(true);
    setError('');
    try {
      const res = await userApi.login(username.trim(), password);
      setUserToken(res.token);
      onLogin();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Center height="100dvh" padding={4}>
      <Card width={380} maxWidth="100%" padding={6} elevation="med">
        <VStack gap={5}>
          <VStack gap={1}>
            <Heading level={1}>小智语音对讲</Heading>
            <Text color="secondary">登录后用手机直接和小智对话</Text>
          </VStack>
          {error && <Banner status="error" title={error} />}
          <TextInput label="用户名" value={username} onChange={setUsername} autoComplete="username" hasAutoFocus />
          <TextInput
            label="密码"
            type="password"
            value={password}
            onChange={setPassword}
            onEnter={submit}
            autoComplete="current-password"
          />
          <Button label="登录" variant="primary" size="lg" isLoading={loading} onClick={submit} width="100%" />
          <Text type="supporting" color="secondary">
            没有账号？请联系管理员在控制台「用户管理」中创建。
          </Text>
        </VStack>
      </Card>
    </Center>
  );
}

function PasswordDialog({onClose}: {onClose: () => void}) {
  const [oldPw, setOldPw] = useState('');
  const [newPw, setNewPw] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const toast = useToast();

  const save = async () => {
    setSaving(true);
    setError('');
    try {
      await userApi.changePassword(oldPw, newPw);
      toast({body: '密码已修改'});
      onClose();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog isOpen onOpenChange={open => !open && onClose()} purpose="form" width={420}>
      <Layout
        header={<DialogHeader title="修改密码" onOpenChange={() => onClose()} />}
        content={
          <LayoutContent>
            <VStack gap={4}>
              {error && <Banner status="error" title={error} />}
              <TextInput label="原密码" type="password" value={oldPw} onChange={setOldPw} autoComplete="current-password" />
              <TextInput
                label="新密码"
                type="password"
                value={newPw}
                onChange={setNewPw}
                onEnter={save}
                autoComplete="new-password"
                description="至少 6 位"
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

function TalkPage({onLogout}: {onLogout: () => void}) {
  const [user, setUser] = useState<User | null>(null);
  const [agentName, setAgentName] = useState('小智');
  const [status, setStatus] = useState<'closed' | 'connecting' | 'connected'>('closed');
  const [mode, setMode] = useState<Mode>('ptt');
  const [listening, setListening] = useState(false);
  const [holding, setHolding] = useState(false);
  // Read by window listeners, which would otherwise see a stale `holding`.
  const holdingRef = useRef(false);
  // Recorded push-to-talk clip waiting to be reviewed and sent.
  const [clip, setClip] = useState<Int16Array | null>(null);
  const [playing, setPlaying] = useState(false);
  const [sendingClip, setSendingClip] = useState(false);
  const [speaking, setSpeaking] = useState(false);
  const [emotion, setEmotion] = useState('');
  // Shown from the moment a message is sent until the reply's first words arrive.
  const [thinking, setThinking] = useState<ThinkingPhase | null>(null);
  const [lines, setLines] = useState<Line[]>([]);
  const [draft, setDraft] = useState('');
  const [error, setError] = useState('');
  const [changingPw, setChangingPw] = useState(false);
  const [clearing, setClearing] = useState(false);
  const client = useRef<VoiceClient | null>(null);
  const replying = useRef(false);
  const connecting = useRef<Promise<void> | null>(null);
  const [sensors] = useState(() => new PhoneSensors(() => setSensorsOn(sensors.enabled)));
  const [sensorsOn, setSensorsOn] = useState(sensors.enabled);
  const toast = useToast();

  useEffect(() => {
    const onEvent = (e: VoiceEvent) => {
      switch (e.type) {
        case 'status':
          setStatus(e.status);
          if (e.status === 'closed') {
            setListening(false);
            setSpeaking(false);
            setThinking(null);
          }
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
          setEmotion(e.emoji);
          break;
        case 'card':
          setLines(l => [...l, {id: nextId++, sender: 'card', text: '', card: e.card}]);
          break;
        case 'listening':
          setListening(e.isListening);
          break;
      }
    };
    client.current = new VoiceClient(onEvent, sensors);
    return () => client.current?.dispose();
  }, [sensors]);

  // Profile and recent history.
  useEffect(() => {
    userApi
      .me()
      .then(r => {
        setUser(r.user);
        if (r.agent_name) setAgentName(r.agent_name);
      })
      .catch(() => {});
    userApi
      .messages(0, 30)
      .then(list =>
        setLines(
          list.flatMap((m): Line[] => {
            if (m.role === 'user' || m.role === 'assistant') return [{id: nextId++, sender: m.role, text: m.content}];
            const card = m.role === 'card' ? parseStoredCard(m.content) : null;
            return card ? [{id: nextId++, sender: 'card', text: '', card}] : [];
          }),
        ),
      )
      .catch(() => {});
  }, []);

  /** Connects on demand: the server closes idle sessions, so every action reconnects if needed. */
  const ensureConnected = useCallback(async () => {
    const c = client.current!;
    if (c.isConnected) return;
    if (!connecting.current) {
      connecting.current = (async () => {
        try {
          const creds = await userApi.voiceClient();
          await c.connect(creds.device_id, creds.client_id, creds.token);
        } finally {
          connecting.current = null;
        }
      })();
    }
    await connecting.current;
  }, []);

  const run = async (fn: () => Promise<void> | void) => {
    setError('');
    try {
      await fn();
    } catch (e) {
      const msg = errorMessage(e);
      setError(/permission|denied|NotAllowed/i.test(msg) ? '无法使用麦克风，请在浏览器设置中允许本网站访问麦克风' : msg);
    }
  };

  const pressStart = () => {
    if (holdingRef.current) return;
    holdingRef.current = true;
    setHolding(true);
    // End only when the finger actually lifts, wherever it is by then. A finger
    // that drifts makes the browser cancel the pointer (to scroll), so listen on
    // the window for the real release instead of the button's pointerup/cancel.
    const release = (e: Event) => {
      if (e.type === 'touchend' && (e as TouchEvent).touches.length > 0) return;
      window.removeEventListener('pointerup', release);
      window.removeEventListener('touchend', release);
      window.removeEventListener('touchcancel', release);
      pressEnd();
    };
    window.addEventListener('pointerup', release);
    window.addEventListener('touchend', release);
    window.addEventListener('touchcancel', release);
    setClip(null);
    setPlaying(false);
    client.current?.unlockAudio();
    // Connect in the background so sending is quick; recording itself stays on the phone.
    ensureConnected().catch(() => {});
    run(async () => {
      await client.current!.recordStart();
    });
  };
  const pressEnd = () => {
    if (!holdingRef.current) return;
    holdingRef.current = false;
    setHolding(false);
    const pcm = client.current?.recordStop();
    if (!pcm) return;
    if (pcm.length < MIN_CLIP_SAMPLES) {
      setError('说话时间太短，请按住按钮再说一次');
      return;
    }
    setClip(pcm);
  };

  const togglePlay = () => {
    if (!clip) return;
    if (playing) {
      client.current?.stopClip();
      return;
    }
    setPlaying(true);
    client.current?.playClip(clip, () => setPlaying(false));
  };

  const discardClip = () => {
    client.current?.stopClip();
    setClip(null);
  };

  const sendClip = () => {
    if (!clip) return;
    const pcm = clip;
    setSendingClip(true);
    run(async () => {
      try {
        await ensureConnected();
        client.current!.sendClip(pcm);
        setClip(null);
        setThinking('hearing');
      } finally {
        setSendingClip(false);
      }
    });
  };

  const toggleHandsFree = () =>
    run(async () => {
      const c = client.current!;
      if (listening) {
        c.stopMic();
        return;
      }
      c.unlockAudio();
      await ensureConnected();
      await c.startMic();
    });

  const changeMode = (m: string) => {
    client.current?.stopMic();
    discardClip();
    setMode(m as Mode);
  };

  const sendText = (text: string) => {
    const t = text.trim();
    if (!t) return;
    client.current?.unlockAudio();
    setDraft('');
    run(async () => {
      await ensureConnected();
      client.current!.sendText(t);
      setThinking('thinking');
    });
  };

  const abort = () => {
    client.current?.abort();
    setThinking(null);
  };

  const logout = () => {
    client.current?.dispose();
    setUserToken(null);
    onLogout();
  };

  // Runs inside the menu tap: iOS grants orientation and motion only from a tap.
  const toggleSensors = async () => {
    if (sensors.enabled) {
      sensors.disable();
      toast({body: '已关闭位置和姿态共享'});
      return;
    }
    const problems = await sensors.enable();
    if (problems.length) setError(`部分传感器不可用：${problems.join('；')}`);
    else toast({body: `已开启位置和姿态，可以问${agentName}“我在哪”或“我面朝哪个方向”`});
  };

  const clearHistory = async () => {
    setClearing(false);
    await run(async () => {
      await userApi.clearMessages();
      setLines([]);
    });
  };

  const connected = status === 'connected';
  const statusText = holding
    ? '正在录音，松开后可回放'
    : clip
      ? '录好了，可以回放后再发送'
      : thinking
        ? `${agentName}正在思考…`
        : speaking
      ? `${agentName}正在说话…`
      : listening
        ? '正在聆听，说完停顿一下即可'
        : status === 'connecting'
          ? '连接中…'
          : connected
            ? '已连接'
            : '未连接，开始说话时自动连接';

  const header = (
    <LayoutHeader hasDivider padding={3}>
      <HStack hAlign="between" vAlign="center" gap={2}>
        <HStack gap={2} vAlign="center">
          <StatusDot
            variant={connected ? 'success' : status === 'connecting' ? 'warning' : 'neutral'}
            label={connected ? '已连接' : '未连接'}
            isPulsing={status === 'connecting'}
          />
          <VStack gap={0}>
            <Heading level={4} accessibilityLevel={1}>
              {emotion ? `${agentName} ${emotion}` : agentName}
            </Heading>
            <Text type="supporting" color="secondary">
              {sensorsOn ? `${statusText} · 位置和姿态已共享` : statusText}
            </Text>
          </VStack>
        </HStack>
        <DropdownMenu
          button={{label: user?.nickname || user?.username || '我的', variant: 'ghost', size: 'sm'}}
          presentation="adaptive"
          alignment="end"
          items={[
            {label: sensorsOn ? '关闭位置和姿态' : '开启位置和姿态', onClick: toggleSensors},
            {label: '修改密码', onClick: () => setChangingPw(true)},
            {label: '清空聊天记录', onClick: () => setClearing(true)},
            {type: 'divider'},
            {label: '退出登录', variant: 'destructive', onClick: logout},
          ]}
        />
      </HStack>
    </LayoutHeader>
  );

  const controls = (
    <LayoutFooter hasDivider padding={3}>
      <VStack gap={3}>
        {error && <Banner status="error" title={error} />}
        <SegmentedControl label="对话方式" value={mode} onChange={changeMode} layout="fill" size="sm">
          <SegmentedControlItem value="ptt" label="按住说话" />
          <SegmentedControlItem value="handsfree" label="免提对话" />
          <SegmentedControlItem value="text" label="打字" />
        </SegmentedControl>
        {mode === 'ptt' && clip && (
          <VStack gap={2}>
            <Text type="supporting" color="secondary">
              录音 {(clip.length / CLIP_RATE).toFixed(1)} 秒
            </Text>
            <HStack gap={2}>
              <Button label={playing ? '停止' : '回放'} size="lg" width="100%" onClick={togglePlay} />
              <Button label="重录" variant="ghost" size="lg" width="100%" onClick={discardClip} />
              <Button
                label="发送"
                variant="primary"
                size="lg"
                width="100%"
                elevation="low"
                isLoading={sendingClip}
                onClick={sendClip}
              />
            </HStack>
          </VStack>
        )}
        {mode === 'ptt' && !clip && (
          <Button
            label={holding ? '松开 结束录音' : '按住 说话'}
            variant={holding ? 'destructive' : 'primary'}
            size="lg"
            width="100%"
            elevation="low"
            // No scrolling, text selection or iOS callout while the finger is down.
            style={{touchAction: 'none', userSelect: 'none', WebkitUserSelect: 'none', WebkitTouchCallout: 'none'}}
            onPointerDown={e => {
              if (e.pointerType === 'mouse' && e.button !== 0) return;
              e.preventDefault();
              pressStart();
            }}
            onContextMenu={e => e.preventDefault()}
            onKeyDown={e => {
              if ((e.key === ' ' || e.key === 'Enter') && !e.repeat) pressStart();
            }}
            onKeyUp={e => {
              if (e.key === ' ' || e.key === 'Enter') pressEnd();
            }}
          />
        )}
        {mode === 'handsfree' && (
          <Button
            label={listening ? '结束对话' : '开始对话'}
            variant={listening ? 'destructive' : 'primary'}
            size="lg"
            width="100%"
            elevation="low"
            onClick={toggleHandsFree}
          />
        )}
        {mode === 'text' && (
          <ChatComposer
            value={draft}
            onChange={setDraft}
            placeholder={`发消息给${agentName}…`}
            isStopShown={speaking || !!thinking}
            onStop={abort}
            onSubmit={sendText}
          />
        )}
        {mode !== 'text' && (speaking || thinking) && (
          <Button label="打断" variant="ghost" size="sm" width="100%" onClick={abort} />
        )}
        {holding && <Badge label="录音中" variant="error" />}
      </VStack>
    </LayoutFooter>
  );

  return (
    <VStack height="100dvh">
      <Layout
        height="fill"
        contentWidth={720}
        header={header}
        footer={controls}
        content={
          <LayoutContent role="main" padding={3}>
            {lines.length === 0 && !thinking ? (
              <EmptyState
                title={`你好，我是${agentName}`}
                description="按住下方按钮说话，松开后可以先回放，再点发送"
                isCompact
              />
            ) : (
              <ChatMessageList isStreaming={speaking || !!thinking}>
                {lines.map(l =>
                  l.sender === 'system' ? (
                    <ChatSystemMessage key={l.id}>{l.text}</ChatSystemMessage>
                  ) : l.sender === 'card' ? (
                    <ToolCardMessage key={l.id} card={l.card!} refresh={userApi.refreshTool} sign={userApi.mediaSign} name={agentName} />
                  ) : (
                    <ChatMessage key={l.id} sender={l.sender} name={l.sender === 'assistant' ? agentName : undefined}>
                      <ChatMessageBubble>{l.text}</ChatMessageBubble>
                    </ChatMessage>
                  ),
                )}
                {thinking && <ThinkingMessage phase={thinking} name={agentName} />}
              </ChatMessageList>
            )}
          </LayoutContent>
        }
      />
      {changingPw && <PasswordDialog onClose={() => setChangingPw(false)} />}
      <AlertDialog
        isOpen={clearing}
        onOpenChange={open => !open && setClearing(false)}
        title="清空聊天记录"
        description="清空后无法恢复，确定吗？"
        actionLabel="清空"
        cancelLabel="取消"
        onAction={clearHistory}
      />
    </VStack>
  );
}
