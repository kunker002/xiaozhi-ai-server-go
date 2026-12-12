import {useCallback, useEffect, useState} from 'react';
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {MetadataList, MetadataListItem} from '@astryxdesign/core/MetadataList';
import {Code} from '@astryxdesign/core/Code';
import {TextInput} from '@astryxdesign/core/TextInput';
import {TextArea} from '@astryxdesign/core/TextArea';
import {NumberInput} from '@astryxdesign/core/NumberInput';
import {Selector} from '@astryxdesign/core/Selector';
import {Switch} from '@astryxdesign/core/Switch';
import {Banner} from '@astryxdesign/core/Banner';
import {useToast} from '@astryxdesign/core/Toast';
import {
  api,
  errorMessage,
  formatTime,
  type KagglePhase,
  type SSHSpeechSettings,
  type SSHSpeechView,
  type SSHTestResult,
} from '../api';
import {Page} from '../Page';
import {ASR_MODEL_HINT, ASR_OPTIONS, PHASE, TTS_MODEL_HINT, TTS_OPTIONS} from './Kaggle';

const EMPTY: SSHSpeechSettings = {
  host: '',
  port: 22,
  user: 'root',
  auth_type: 'password',
  password: '',
  private_key: '',
  passphrase: '',
  ngrok_token: '',
  ngrok_domain: '',
  dir: '~/xiaozhi-speech',
  python: 'python3',
  service_port: 18000,
  gpus: '',
  hf_endpoint: '',
  pip_index_url: '',
  asr_engine: 'sensevoice',
  asr_model: '',
  tts_engine: 'cosyvoice',
  tts_model: '',
  model_dtype: 'float16',
  max_hours: 0,
  apply_to_default_agent: true,
};

const ACTIVE: KagglePhase[] = ['pushing', 'starting', 'running', 'stopping'];
const PHASE_LABEL: Partial<Record<KagglePhase, string>> = {pushing: '上传中'};

const dateOrDash = (t?: string) => (t && !t.startsWith('0001') ? formatTime(t) : '-');

export function SSHSpeechPage() {
  const [view, setView] = useState<SSHSpeechView | null>(null);
  const [s, setS] = useState<SSHSpeechSettings>(EMPTY);
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState<'' | 'save' | 'test' | 'start' | 'stop'>('');
  const [probe, setProbe] = useState<SSHTestResult | null>(null);
  const toast = useToast();

  const load = useCallback(
    async (resetForm: boolean) => {
      try {
        const v = await api.sshSpeech();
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

  const set = (patch: Partial<SSHSpeechSettings>) => {
    setS(prev => ({...prev, ...patch}));
    setDirty(true);
  };

  const run = async (kind: typeof busy, fn: () => Promise<void>) => {
    setBusy(kind);
    try {
      await fn();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    } finally {
      setBusy('');
    }
  };

  const save = async () => {
    let ok = false;
    await run('save', async () => {
      const saved = await api.saveSSHSpeech(s);
      setS({...EMPTY, ...saved});
      setDirty(false);
      ok = true;
    });
    return ok;
  };

  const test = (trust = false) =>
    run('test', async () => {
      const r = await api.testSSHSpeech(s, trust);
      setProbe(r);
      if (r.ok) {
        toast({body: '连接成功'});
        await load(false);
      }
    });

  const start = async () => {
    if (dirty && !(await save())) return;
    await run('start', async () => {
      await api.startSSHSpeech();
      toast({body: '已在服务器上启动，正在安装和加载模型'});
    });
    load(false);
  };

  const stop = async () => {
    await run('stop', async () => {
      await api.stopSSHSpeech();
      toast({body: '已停止'});
    });
    load(false);
  };

  const reset = async () => {
    await run('', async () => {
      await api.resetSSHSpeech();
      toast({body: '已重置'});
    });
    load(false);
  };

  const st = view?.state;
  const logs = view?.logs ?? [];
  const label = PHASE_LABEL[phase] ?? PHASE[phase].label;

  return (
    <Page
      title="自有服务器语音服务"
      description="通过 SSH 在你自己的 GPU 服务器上安装并运行开源语音识别和语音合成模型，用 ngrok 把服务接入本平台"
      actions={
        <>
          {phase !== 'idle' && (
            <Button
              label="重置状态"
              variant="ghost"
              tooltip="清除平台上记录的运行状态，不会停止服务器上的进程"
              onClick={reset}
            />
          )}
          <Button
            label="停止"
            isLoading={busy === 'stop'}
            onClick={stop}
            isDisabled={phase === 'stopping'}
            tooltip="登录服务器停止语音服务（即使平台显示未运行也会去检查并停止）"
          />
          {!active && <Button label="启动" variant="primary" isLoading={busy === 'start'} onClick={start} />}
        </>
      }>
      <Grid columns={{minWidth: 320, max: 2, repeat: 'fit'}} gap={4} align="start">
        <Card>
          <VStack gap={4}>
            <HStack hAlign="between" vAlign="center">
              <Heading level={2}>运行状态</Heading>
              <HStack gap={2} vAlign="center">
                <StatusDot variant={PHASE[phase].dot} label={label} />
                <Text weight="medium">{label}</Text>
              </HStack>
            </HStack>
            {st?.message && (
              <Banner status={phase === 'error' ? 'error' : phase === 'running' ? 'success' : 'info'} title={st.message} />
            )}
            <MetadataList>
              <MetadataListItem label="服务器">
                <Text>{st?.host || s.host || '-'}</Text>
              </MetadataListItem>
              <MetadataListItem label="服务地址">
                {st?.public_url ? <Code>{st.public_url}</Code> : <Text color="secondary">启动后自动获取</Text>}
              </MetadataListItem>
              <MetadataListItem label="启动时间">
                <Text>{dateOrDash(st?.started_at)}</Text>
              </MetadataListItem>
              <MetadataListItem label="就绪时间">
                <Text>{dateOrDash(st?.ready_at)}</Text>
              </MetadataListItem>
              <MetadataListItem label="服务器指纹">
                {view?.settings.host_key ? (
                  <Code>{view.settings.host_key}</Code>
                ) : (
                  <Text color="secondary">第一次连接时记录</Text>
                )}
              </MetadataListItem>
            </MetadataList>
            <Text type="supporting" color="secondary">
              启动成功后会自动创建或更新「自有服务器语音识别」「自有服务器语音合成」两个模型配置。所有文件（虚拟环境、模型、日志）都放在工作目录里，第二次启动会复用已安装的依赖和模型。服务器需要 NVIDIA 显卡和驱动、Python 3.9 以上、git，并能访问 PyPI、Hugging Face 和 GitHub。
            </Text>
          </VStack>
        </Card>

        <Card>
          <VStack gap={4}>
            <Heading level={2}>服务器</Heading>
            <Grid columns={{minWidth: 200, max: 2, repeat: 'fit'}} gap={3}>
              <TextInput label="地址" description="IP 或域名" value={s.host} onChange={host => set({host})} isRequired />
              <NumberInput label="SSH 端口" value={s.port} min={1} max={65535} onChange={port => set({port})} />
              <TextInput label="用户名" value={s.user} onChange={user => set({user})} />
              <Selector
                label="登录方式"
                options={[
                  {value: 'password', label: '密码'},
                  {value: 'key', label: '私钥'},
                ]}
                value={s.auth_type}
                onChange={auth_type => set({auth_type: auth_type as SSHSpeechSettings['auth_type']})}
              />
              {s.auth_type === 'password' ? (
                <TextInput
                  label="密码"
                  type="password"
                  value={s.password}
                  onChange={password => set({password})}
                  isRequired
                />
              ) : (
                <TextInput
                  label="私钥密码"
                  type="password"
                  description="私钥没有密码就留空"
                  value={s.passphrase}
                  onChange={passphrase => set({passphrase})}
                />
              )}
            </Grid>
            {s.auth_type === 'key' && (
              <TextArea
                label="私钥"
                description="粘贴 OpenSSH 或 PEM 格式的私钥（-----BEGIN ... PRIVATE KEY-----）"
                value={s.private_key}
                rows={4}
                onChange={private_key => set({private_key})}
              />
            )}
            {probe?.ok && probe.info && <Banner status="success" title="连接成功" description={probe.info} />}
            {probe && !probe.ok && (
              <Banner
                status="error"
                title={probe.error ?? '连接失败'}
                endContent={
                  probe.host_key_changed ? (
                    <Button label="信任新指纹" size="sm" onClick={() => test(true)} />
                  ) : undefined
                }
              />
            )}
            <Grid columns={{minWidth: 200, max: 2, repeat: 'fit'}} gap={3}>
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
              <TextInput
                label="工作目录"
                description="虚拟环境和模型放这里，需要 20 GB 左右空间"
                value={s.dir}
                onChange={dir => set({dir})}
              />
              <TextInput
                label="Python"
                description="装有 CUDA 版 PyTorch 的解释器可以省去下载，例如 /root/miniconda3/bin/python"
                value={s.python}
                onChange={python => set({python})}
              />
              <NumberInput
                label="服务端口"
                description="网关用这个端口，识别和合成用后面两个，只监听本机"
                value={s.service_port}
                min={1024}
                max={65533}
                onChange={service_port => set({service_port})}
              />
              <TextInput
                label="使用的 GPU"
                description="例如 0 或 0,1，留空用全部；两张卡时识别和合成各用一张"
                value={s.gpus}
                onChange={gpus => set({gpus})}
              />
              <TextInput
                label="Hugging Face 镜像"
                description="国内服务器可填 https://hf-mirror.com"
                value={s.hf_endpoint}
                onChange={hf_endpoint => set({hf_endpoint})}
              />
              <TextInput
                label="pip 镜像"
                description="可选，例如 https://pypi.tuna.tsinghua.edu.cn/simple"
                value={s.pip_index_url}
                onChange={pip_index_url => set({pip_index_url})}
              />
            </Grid>
          </VStack>
        </Card>
      </Grid>

      <Card>
        <VStack gap={4}>
          <Heading level={2}>模型</Heading>
          <Grid columns={{minWidth: 220, max: 3, repeat: 'fit'}} gap={3}>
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
              label="Qwen3 模型精度"
              description="30/40 系、A10、A100 等可用 bfloat16；T4、V100 用 float16"
              options={[
                {value: 'float16', label: 'float16'},
                {value: 'bfloat16', label: 'bfloat16'},
                {value: 'float32', label: 'float32（最稳，最慢）'},
              ]}
              value={s.model_dtype}
              onChange={model_dtype => set({model_dtype})}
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
            <NumberInput
              label="最长运行小时数"
              description="0 表示一直运行，直到点停止"
              value={s.max_hours}
              min={0}
              step={0.5}
              onChange={max_hours => set({max_hours})}
            />
          </Grid>
          <Switch
            label="启动成功后，默认智能体改用这台服务器的语音识别和语音合成"
            value={s.apply_to_default_agent}
            onChange={apply_to_default_agent => set({apply_to_default_agent})}
          />
          <HStack gap={2} hAlign="end">
            <Button label="测试 SSH 连接" isLoading={busy === 'test'} onClick={() => test(false)} />
            <Button label="保存" variant="primary" isLoading={busy === 'save'} onClick={save} isDisabled={!dirty} />
          </HStack>
        </VStack>
      </Card>

      <Card>
        <VStack gap={3}>
          <HStack hAlign="between" vAlign="center">
            <Heading level={2}>运行日志</Heading>
            <Button label="刷新" size="sm" variant="ghost" onClick={() => load(false)} />
          </HStack>
          <TextArea
            label="launcher.log 最后 200 行"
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
