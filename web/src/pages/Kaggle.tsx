import {useCallback, useEffect, useState} from 'react';
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {MetadataList, MetadataListItem} from '@astryxdesign/core/MetadataList';
import {Code} from '@astryxdesign/core/Code';
import {TextInput} from '@astryxdesign/core/TextInput';
import {TextArea} from '@astryxdesign/core/TextArea';
import {NumberInput} from '@astryxdesign/core/NumberInput';
import {Selector} from '@astryxdesign/core/Selector';
import {Switch} from '@astryxdesign/core/Switch';
import {Banner} from '@astryxdesign/core/Banner';
import {Link} from '@astryxdesign/core/Link';
import {useToast} from '@astryxdesign/core/Toast';
import {api, errorMessage, formatTime, type KagglePhase, type KaggleSettings, type KaggleView} from '../api';
import {Page} from '../Page';

export const PHASE: Record<KagglePhase, {label: string; dot: 'success' | 'warning' | 'error' | 'neutral'}> = {
  idle: {label: '未启动', dot: 'neutral'},
  pushing: {label: '上传中', dot: 'warning'},
  queued: {label: '排队中', dot: 'warning'},
  starting: {label: '启动中', dot: 'warning'},
  running: {label: '运行中', dot: 'success'},
  stopping: {label: '停止中', dot: 'warning'},
  stopped: {label: '已停止', dot: 'neutral'},
  error: {label: '出错', dot: 'error'},
};

export const ASR_OPTIONS = [
  {value: 'sensevoice', label: 'SenseVoice（最快，中/粤/英/日/韩）'},
  {value: 'qwen3', label: 'Qwen3-ASR（30 种语言、22 种方言）'},
  {value: 'firered', label: 'FireRedASR2（普通话最准，带标点）'},
  {value: 'whisper', label: 'Whisper large-v3-turbo（多语言）'},
];
export const TTS_OPTIONS = [
  {value: 'cosyvoice', label: 'CosyVoice（真流式，首包快）'},
  {value: 'qwen3', label: 'Qwen3-TTS（9 个内置音色，支持语气指令）'},
];
export const ASR_MODEL_HINT: Record<string, string> = {
  sensevoice: '默认 FunAudioLLM/SenseVoiceSmall',
  qwen3: '默认 Qwen/Qwen3-ASR-1.7B，想更快可填 Qwen/Qwen3-ASR-0.6B',
  firered: '默认 FireRedTeam/FireRedASR2-AED',
  whisper: '默认 large-v3-turbo',
};
export const TTS_MODEL_HINT: Record<string, string> = {
  cosyvoice: '默认 FunAudioLLM/CosyVoice2-0.5B，也可填 FunAudioLLM/Fun-CosyVoice3-0.5B-2512',
  qwen3: '默认 Qwen/Qwen3-TTS-12Hz-1.7B-CustomVoice，想更快可填 0.6B-CustomVoice',
};

const EMPTY: KaggleSettings = {
  username: '',
  api_key: '',
  ngrok_token: '',
  ngrok_domain: '',
  kernel_slug: 'xiaozhi-speech',
  asr_engine: 'sensevoice',
  asr_model: '',
  tts_engine: 'cosyvoice',
  tts_model: '',
  model_dtype: 'float16',
  max_hours: 11.5,
  apply_to_default_agent: true,
};

const ACTIVE: KagglePhase[] = ['pushing', 'queued', 'starting', 'running', 'stopping'];

export function KagglePage() {
  const [view, setView] = useState<KaggleView | null>(null);
  const [s, setS] = useState<KaggleSettings>(EMPTY);
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState<'' | 'save' | 'test' | 'start' | 'stop'>('');
  const toast = useToast();

  const load = useCallback(
    async (resetForm: boolean) => {
      try {
        const v = await api.kaggle();
        setView(v);
        if (resetForm) {
          setS({...EMPTY, ...v.settings});
          setDirty(false);
        }
      } catch (e) {
        toast({body: errorMessage(e), type: 'error'});
      }
    },
    [toast],
  );
  useEffect(() => {
    load(true);
  }, [load]);

  const phase = view?.state.phase ?? 'idle';
  const active = ACTIVE.includes(phase);
  useEffect(() => {
    if (!active) return;
    const t = setInterval(() => load(false), 5000);
    return () => clearInterval(t);
  }, [active, load]);

  const set = (patch: Partial<KaggleSettings>) => {
    setS(prev => ({...prev, ...patch}));
    setDirty(true);
  };

  const save = async () => {
    setBusy('save');
    try {
      const saved = await api.saveKaggle(s);
      setS({...EMPTY, ...saved});
      setDirty(false);
      toast({body: '已保存'});
      await load(false);
      return true;
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
      return false;
    } finally {
      setBusy('');
    }
  };

  const test = async () => {
    setBusy('test');
    try {
      const r = await api.testKaggle(s);
      if (r.ok && r.quota) {
        toast({body: `连接成功，本周 GPU 已用 ${r.quota.used_hours.toFixed(1)} / ${r.quota.total_hours.toFixed(0)} 小时`});
      } else {
        toast({body: r.error ?? '连接失败', type: 'error'});
      }
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setBusy('');
    }
  };

  const start = async () => {
    if (dirty && !(await save())) return;
    setBusy('start');
    try {
      await api.startKaggle();
      toast({body: '已提交到 Kaggle，正在等待分配 GPU'});
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setBusy('');
      load(false);
    }
  };

  const stop = async () => {
    setBusy('stop');
    try {
      await api.stopKaggle();
      toast({body: '已发送停止请求'});
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setBusy('');
      load(false);
    }
  };

  const reset = async () => {
    try {
      await api.resetKaggle();
      toast({body: '已重置，可以重新启动'});
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      load(false);
    }
  };

  const st = view?.state;
  const quota = view?.quota;
  const logs = view?.logs ?? [];

  return (
    <Page
      title="Kaggle 语音服务"
      description="用 Kaggle 每周免费的 GPU 额度运行开源语音识别和语音合成模型，通过 ngrok 接入本服务"
      actions={
        <>
          {active && st?.kernel_url && (
            <Button
              label="在 Kaggle 上停止"
              variant="ghost"
              onClick={() => window.open(st.kernel_url, '_blank', 'noopener')}
            />
          )}
          {phase !== 'idle' && (
            <Button
              label="重置状态"
              variant="ghost"
              tooltip="清除平台上记录的运行状态（例如 notebook 已在 Kaggle 上删除或停止）。不会停止 Kaggle 上的运行。"
              onClick={reset}
            />
          )}
          {active ? (
            <Button label="停止" isLoading={busy === 'stop'} onClick={stop} isDisabled={phase === 'stopping'} />
          ) : (
            <Button label="启动" variant="primary" isLoading={busy === 'start'} onClick={start} />
          )}
        </>
      }>
      <Grid columns={{minWidth: 320, max: 2, repeat: 'fit'}} gap={4} align="start">
        <Card>
          <VStack gap={4}>
            <HStack hAlign="between" vAlign="center">
              <Heading level={2}>运行状态</Heading>
              <HStack gap={2} vAlign="center">
                <StatusDot variant={PHASE[phase].dot} label={PHASE[phase].label} />
                <Text weight="medium">{PHASE[phase].label}</Text>
              </HStack>
            </HStack>
            {st?.log_error && <Banner status="warning" title={st.log_error} />}
            {st?.message && (
              <Banner status={phase === 'error' ? 'error' : phase === 'running' ? 'success' : 'info'} title={st.message} />
            )}
            <MetadataList>
              <MetadataListItem label="服务地址">
                {st?.public_url ? <Code>{st.public_url}</Code> : <Text color="secondary">启动后自动获取</Text>}
              </MetadataListItem>
              <MetadataListItem label="Kaggle notebook">
                {st?.kernel_url ? (
                  <Link href={st.kernel_url} target="_blank">
                    {`${s.kernel_slug}${st.version ? ` 第 ${st.version} 版` : ''}`}
                  </Link>
                ) : (
                  <Text color="secondary">尚未上传</Text>
                )}
              </MetadataListItem>
              <MetadataListItem label="启动时间">
                <Text>{st?.started_at && !st.started_at.startsWith('0001') ? formatTime(st.started_at) : '-'}</Text>
              </MetadataListItem>
              <MetadataListItem label="就绪时间">
                <Text>{st?.ready_at && !st.ready_at.startsWith('0001') ? formatTime(st.ready_at) : '-'}</Text>
              </MetadataListItem>
            </MetadataList>
            <VStack gap={1}>
              <HStack hAlign="between">
                <Text weight="medium">本周 GPU 额度</Text>
                <Text type="supporting" hasTabularNumbers>
                  {quota ? `${quota.used_hours.toFixed(1)} / ${quota.total_hours.toFixed(0)} 小时` : '-'}
                </Text>
              </HStack>
              {quota && (
                <ProgressBar label="本周 GPU 额度" isLabelHidden value={quota.used_hours} max={quota.total_hours || 30} />
              )}
              {view?.quota_error && <Text type="supporting" color="secondary">{view.quota_error}</Text>}
            </VStack>
            <Text type="supporting" color="secondary">
              启动成功后会自动创建或更新「Kaggle 语音识别」「Kaggle 语音合成」两个模型配置。notebook 连上 ngrok 后（启动约 1 分钟内）即可随时点「停止」释放 GPU；还在排队时请点「在 Kaggle 上停止」，在 Kaggle 页面点 Cancel run。填写 ngrok 固定域名可以更早拿到服务地址。
            </Text>
          </VStack>
        </Card>

        <Card>
          <VStack gap={4}>
            <Heading level={2}>配置</Heading>
            <Grid columns={{minWidth: 200, max: 2, repeat: 'fit'}} gap={3}>
              <TextInput
                label="Kaggle 用户名"
                value={s.username}
                onChange={username => set({username})}
                isRequired
              />
              <TextInput
                label="Kaggle API Key"
                type="password"
                description="Kaggle → Settings → API → Create New Token"
                value={s.api_key}
                onChange={api_key => set({api_key})}
                isRequired
              />
              <TextInput
                label="ngrok Authtoken"
                type="password"
                description="ngrok 后台 → Your Authtoken"
                value={s.ngrok_token}
                onChange={ngrok_token => set({ngrok_token})}
                isRequired
              />
              <TextInput
                label="ngrok 固定域名"
                description="可选，例如 xxx.ngrok-free.app"
                value={s.ngrok_domain}
                onChange={ngrok_domain => set({ngrok_domain})}
              />
            </Grid>
            <Grid columns={{minWidth: 200, max: 2, repeat: 'fit'}} gap={3}>
              <Selector
                label="语音识别"
                options={ASR_OPTIONS}
                value={s.asr_engine}
                onChange={asr_engine => set({asr_engine, asr_model: ''})}
              />
              <TextInput
                label="识别模型"
                description={ASR_MODEL_HINT[s.asr_engine]}
                value={s.asr_model}
                onChange={asr_model => set({asr_model})}
              />
              <Selector
                label="语音合成"
                options={TTS_OPTIONS}
                value={s.tts_engine}
                onChange={tts_engine => set({tts_engine, tts_model: ''})}
              />
              <TextInput
                label="合成模型"
                description={TTS_MODEL_HINT[s.tts_engine]}
                value={s.tts_model}
                onChange={tts_model => set({tts_model})}
              />
              <Selector
                label="Qwen3 模型精度"
                description="T4 不支持 bfloat16；合成出噪音时改用 float32"
                options={[
                  {value: 'float16', label: 'float16（更快）'},
                  {value: 'float32', label: 'float32（更稳）'},
                ]}
                value={s.model_dtype}
                onChange={model_dtype => set({model_dtype})}
              />
              <NumberInput
                label="最长运行小时数"
                description="到时自动停止，最多 12 小时"
                value={s.max_hours}
                min={0.5}
                max={12}
                step={0.5}
                onChange={max_hours => set({max_hours})}
              />
            </Grid>
            <Switch
              label="启动成功后，默认智能体改用 Kaggle 的语音识别和语音合成"
              value={s.apply_to_default_agent}
              onChange={apply_to_default_agent => set({apply_to_default_agent})}
            />
            <HStack gap={2} hAlign="end">
              <Button label="测试 Kaggle 连接" isLoading={busy === 'test'} onClick={test} />
              <Button label="保存" variant="primary" isLoading={busy === 'save'} onClick={save} isDisabled={!dirty} />
            </HStack>
          </VStack>
        </Card>
      </Grid>

      <Card>
        <VStack gap={3}>
          <HStack hAlign="between" vAlign="center">
            <Heading level={2}>运行日志</Heading>
            <Button label="刷新" size="sm" variant="ghost" onClick={() => load(false)} />
          </HStack>
          <TextArea
            label="最近的 notebook 输出"
            isLabelHidden
            value={logs.length ? logs.join('\n') : '暂无日志'}
            rows={14}
            isReadOnly
            onChange={() => {}}
          />
        </VStack>
      </Card>
    </Page>
  );
}
