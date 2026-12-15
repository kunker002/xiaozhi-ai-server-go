// Placeholder reply shown while the agent is working on an answer, so a slow
// model or tool call never looks like a dropped message.
import {useEffect, useState} from 'react';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Spinner} from '@astryxdesign/core/Spinner';
import {ChatMessage, ChatMessageBubble} from '@astryxdesign/core/Chat';

/** hearing: audio sent, speech not recognised yet. thinking: waiting for the first words of the reply. */
export type ThinkingPhase = 'hearing' | 'thinking';

function phrase(phase: ThinkingPhase, seconds: number) {
  if (phase === 'hearing') return seconds < 4 ? '正在听' : '还在识别，请稍等';
  if (seconds < 4) return '正在思考';
  if (seconds < 10) return '还在想，请稍等';
  if (seconds < 20) return '问题有点复杂，马上就好';
  return '仍在处理，感谢耐心等待';
}

export function ThinkingMessage({phase, name}: {phase: ThinkingPhase; name: string}) {
  const [ticks, setTicks] = useState(0);

  // Restart the clock when a new phase begins.
  useEffect(() => {
    setTicks(0);
    const t = window.setInterval(() => setTicks(n => n + 1), 400);
    return () => window.clearInterval(t);
  }, [phase]);

  const seconds = Math.floor((ticks * 400) / 1000);
  const dots = '.'.repeat((ticks % 3) + 1);

  return (
    <ChatMessage sender="assistant" name={name}>
      <ChatMessageBubble>
        <HStack gap={2} vAlign="center">
          <Spinner size="sm" shade="subtle" aria-label={`${name}${phase === 'hearing' ? '正在听' : '正在思考'}`} />
          <Text color="secondary">
            {phrase(phase, seconds)}
            {dots}
            {seconds >= 4 ? ` ${seconds} 秒` : ''}
          </Text>
        </HStack>
      </ChatMessageBubble>
    </ChatMessage>
  );
}
