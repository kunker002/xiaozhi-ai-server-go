import {useCallback, useEffect, useMemo, useState} from 'react';
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {Table, type TableColumn} from '@astryxdesign/core/Table';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {useToast} from '@astryxdesign/core/Toast';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {useNavigate} from 'react-router-dom';
import {api, errorMessage, type MetricsRange, type MetricsView, type ModelSeries, type N} from '../api';
import {Page} from '../Page';
import {LineChart, SERIES_COLORS, type Series} from '../LineChart';

const RANGES: {value: MetricsRange; label: string}[] = [
  {value: '1h', label: '1 小时'},
  {value: '6h', label: '6 小时'},
  {value: '24h', label: '24 小时'},
  {value: '7d', label: '7 天'},
  {value: '30d', label: '30 天'},
];

const ROLE: Record<string, string> = {asr: '语音识别', tts: '语音合成', gateway: '网关'};

const pct = (v: number) => `${Math.round(v)}%`;
const gb = (mb: number) => (mb >= 1024 ? `${(mb / 1024).toFixed(1)} GB` : `${Math.round(mb)} MB`);
const or = (v: N | undefined, f: (v: number) => string) => (v == null ? '-' : f(v));

function duration(sec: number) {
  if (sec < 60) return `${Math.round(sec)} 秒`;
  const m = Math.round(sec / 60);
  if (m < 60) return `${m} 分钟`;
  const h = Math.floor(m / 60);
  return h < 24 ? `${h} 小时 ${m % 60} 分` : `${Math.floor(h / 24)} 天 ${h % 24} 小时`;
}

function modelLabel(m: Pick<ModelSeries, 'role' | 'engine' | 'model'>) {
  const name = m.model ? m.model.split('/').pop() : m.engine;
  return m.role === 'gateway' ? '网关' : `${ROLE[m.role] ?? m.role} · ${name}`;
}

function Meter({label, value, max, text}: {label: string; value: number; max: number; text: string}) {
  const ratio = max > 0 ? value / max : 0;
  return (
    <VStack gap={1}>
      <HStack hAlign="between">
        <Text type="supporting" color="secondary">
          {label}
        </Text>
        <Text type="supporting" hasTabularNumbers>
          {text}
        </Text>
      </HStack>
      <ProgressBar
        label={label}
        isLabelHidden
        value={Math.min(value, max)}
        max={max || 1}
        variant={ratio > 0.9 ? 'error' : ratio > 0.75 ? 'warning' : 'accent'}
      />
    </VStack>
  );
}

function ChartCard({title, hint, children}: {title: string; hint?: string; children: React.ReactNode}) {
  return (
    <Card>
      <VStack gap={3}>
        <VStack gap={0.5}>
          <Heading level={4} accessibilityLevel={3}>
            {title}
          </Heading>
          {hint && (
            <Text type="supporting" color="secondary">
              {hint}
            </Text>
          )}
        </VStack>
        {children}
      </VStack>
    </Card>
  );
}

export function MonitorPage() {
  const [range, setRange] = useState<MetricsRange>('1h');
  const [view, setView] = useState<MetricsView | null>(null);
  const [clearing, setClearing] = useState(false);
  const toast = useToast();
  const navigate = useNavigate();

  const load = useCallback(async () => {
    try {
      setView(await api.sshMetrics(range));
    } catch (e) {
      toast({body: errorMessage(e), type: 'error', uniqueID: 'monitor-load'});
    }
  }, [range, toast]);

  useEffect(() => {
    load();
    const t = setInterval(load, 10000);
    return () => clearInterval(t);
  }, [load]);

  const clear = async () => {
    setClearing(false);
    try {
      await api.clearSSHMetrics();
      toast({body: '已清除监控记录'});
      load();
    } catch (e) {
      toast({body: errorMessage(e), type: 'error'});
    }
  };

  const v = view;
  const latest = v?.latest;
  const colorOf = useMemo(() => {
    const m = new Map<string, string>();
    v?.models.forEach((s, i) => m.set(s.key, SERIES_COLORS[i % SERIES_COLORS.length]));
    return m;
  }, [v]);
  const modelSeries = (pick: (m: ModelSeries) => N[], skipGateway = false): Series[] =>
    (v?.models ?? [])
      .filter(m => !(skipGateway && m.role === 'gateway'))
      .map(m => ({key: m.key, label: modelLabel(m), color: colorOf.get(m.key)!, values: pick(m)}));
  const chart = (series: Series[], format: (n: number) => string, max?: number) =>
    v && <LineChart t={v.t} step={v.step} from={v.from} to={v.to} series={series} format={format} max={max} />;

  const summaryCols: TableColumn<ModelSeries & Record<string, unknown>>[] = [
    {
      key: 'key',
      header: '模型',
      renderCell: m => (
        <HStack gap={2} vAlign="center">
          <svg width="10" height="10" aria-hidden="true">
            <rect width="10" height="10" rx="2" fill={colorOf.get(m.key)} />
          </svg>
          <VStack gap={0.5}>
            <Text weight="medium">{modelLabel(m)}</Text>
            <Text type="supporting" color="secondary">
              {m.engine}
              {m.gpu && m.role !== 'gateway' ? ` · GPU ${m.gpu}` : ''}
            </Text>
          </VStack>
        </HStack>
      ),
    },
    {key: 'seconds', header: '运行时长', renderCell: m => <Text hasTabularNumbers>{duration(m.summary.seconds)}</Text>},
    {
      key: 'cpu',
      header: 'CPU 平均 / 峰值',
      renderCell: m => <Text hasTabularNumbers>{`${or(m.summary.cpu_avg, pct)} / ${or(m.summary.cpu_max, pct)}`}</Text>,
    },
    {
      key: 'rss',
      header: '内存 平均 / 峰值',
      renderCell: m => <Text hasTabularNumbers>{`${or(m.summary.rss_avg, gb)} / ${or(m.summary.rss_max, gb)}`}</Text>,
    },
    {
      key: 'gpu_mem',
      header: '显存 平均 / 峰值',
      renderCell: m => (
        <Text hasTabularNumbers>{`${or(m.summary.gpu_mem_avg, gb)} / ${or(m.summary.gpu_mem_max, gb)}`}</Text>
      ),
    },
    {
      key: 'gpu_util',
      header: 'GPU 利用率 平均 / 峰值',
      renderCell: m => (
        <Text hasTabularNumbers>{`${or(m.summary.gpu_util_avg, pct)} / ${or(m.summary.gpu_util_max, pct)}`}</Text>
      ),
    },
  ];

  const procs = Object.entries(latest?.procs ?? {}).sort(
    ([a], [b]) => (['asr', 'tts', 'gateway'].indexOf(a) + 9) % 9 - ((['asr', 'tts', 'gateway'].indexOf(b) + 9) % 9),
  );
  const ago = latest ? Math.max(0, Math.round(Date.now() / 1000 - latest.t)) : 0;

  return (
    <Page
      title="服务器监控"
      description="自有服务器语音运行期间，每 10 秒记录一次服务器和每个模型占用的资源，保留 30 天"
      actions={
        <>
          <SegmentedControl label="时间范围" value={range} onChange={r => setRange(r as MetricsRange)} size="sm">
            {RANGES.map(r => (
              <SegmentedControlItem key={r.value} value={r.value} label={r.label} />
            ))}
          </SegmentedControl>
          <Button label="刷新" onClick={load} />
          <Button label="清除记录" variant="ghost" onClick={() => setClearing(true)} isDisabled={!latest} />
        </>
      }>
      {v && !latest ? (
        <Card>
          <EmptyState
            title="还没有监控数据"
            description={`在「自有服务器语音」页面启动服务后，平台会持续记录${v.host ? ` ${v.host} ` : '服务器'}的 CPU、内存、GPU 和每个模型的资源占用。`}
            actions={
              <Button label="去启动语音服务" variant="primary" onClick={() => navigate('/ssh-speech')} />
            }
          />
        </Card>
      ) : (
        latest && (
          <>
            <Card>
              <VStack gap={4}>
                <HStack hAlign="between" vAlign="center" wrap="wrap" gap={2}>
                  <HStack gap={2} vAlign="center">
                    <StatusDot
                      variant={v?.live ? 'success' : 'neutral'}
                      label={v?.live ? '采集中' : '未在采集'}
                      isPulsing={v?.live}
                    />
                    <Heading level={4} accessibilityLevel={2}>
                      {v?.host} 当前状态
                    </Heading>
                  </HStack>
                  <Text type="supporting" color="secondary" hasTabularNumbers>
                    {v?.live
                      ? `${ago} 秒前更新${latest.stage === 'setup' ? '（正在安装或加载模型）' : ''}`
                      : `最后一次记录在 ${new Date(latest.t * 1000).toLocaleString('zh-CN', {hour12: false})}，服务未运行`}
                  </Text>
                </HStack>
                <Grid columns={{minWidth: 220, max: 4, repeat: 'fit'}} gap={4}>
                  <Meter
                    label={`CPU（${latest.host.ncpu} 核，负载 ${latest.host.load1}）`}
                    value={latest.host.cpu ?? 0}
                    max={100}
                    text={or(latest.host.cpu, pct)}
                  />
                  <Meter
                    label="内存"
                    value={latest.host.mem_used}
                    max={latest.host.mem_total}
                    text={`${gb(latest.host.mem_used)} / ${gb(latest.host.mem_total)}`}
                  />
                  <Meter
                    label="磁盘（工作目录）"
                    value={latest.host.disk_used}
                    max={latest.host.disk_total}
                    text={`${latest.host.disk_used} / ${latest.host.disk_total} GB`}
                  />
                  <VStack gap={1}>
                    <Text type="supporting" color="secondary">
                      网络
                    </Text>
                    <Text hasTabularNumbers>
                      {`↓ ${latest.host.net_rx.toFixed(1)} KB/s  ↑ ${latest.host.net_tx.toFixed(1)} KB/s`}
                    </Text>
                  </VStack>
                  {(latest.gpus ?? []).map(g => (
                    <VStack gap={2} key={g.index}>
                      <Meter
                        label={`GPU ${g.index} ${g.name}`}
                        value={g.util ?? 0}
                        max={100}
                        text={or(g.util, pct)}
                      />
                      <Meter
                        label="显存"
                        value={g.mem_used ?? 0}
                        max={g.mem_total ?? 0}
                        text={`${or(g.mem_used, gb)} / ${or(g.mem_total, gb)}`}
                      />
                      <Text type="supporting" color="secondary" hasTabularNumbers>
                        {`温度 ${or(g.temp, n => `${n}°C`)} · 功耗 ${or(g.power, n => `${Math.round(n)} W`)}`}
                      </Text>
                    </VStack>
                  ))}
                </Grid>
                {v?.live && procs.length > 0 && (
                  <Table
                    density="compact"
                    idKey="role"
                    data={procs.map(([role, p]) => ({role, ...p}))}
                    columns={[
                      {key: 'role', header: '进程', renderCell: p => modelLabel(p)},
                      {key: 'gpu', header: 'GPU', renderCell: p => (p.role === 'gateway' ? '-' : p.gpu || '-')},
                      {key: 'cpu', header: 'CPU', renderCell: p => <Text hasTabularNumbers>{or(p.cpu, pct)}</Text>},
                      {key: 'rss', header: '内存', renderCell: p => <Text hasTabularNumbers>{gb(p.rss)}</Text>},
                      {
                        key: 'gpu_mem',
                        header: '显存',
                        renderCell: p => <Text hasTabularNumbers>{or(p.gpu_mem, gb)}</Text>,
                      },
                      {
                        key: 'gpu_util',
                        header: 'GPU 利用率',
                        renderCell: p => (
                          <Text hasTabularNumbers>
                            {or(p.gpu_util, pct)}
                            {p.gpu_src === 'card' ? '（整卡）' : ''}
                          </Text>
                        ),
                      },
                    ]}
                  />
                )}
              </VStack>
            </Card>

            <ChartCard
              title="各模型资源占用汇总"
              hint="所选时间范围内的平均值和峰值；CPU 以单核为 100%，多核并行时会超过 100%">
              <Table
                idKey="key"
                data={(v?.models ?? []) as (ModelSeries & Record<string, unknown>)[]}
                columns={summaryCols}
                emptyState={<EmptyState title="这段时间没有模型在运行" isCompact />}
              />
            </ChartCard>

            <Grid columns={{minWidth: 360, max: 2, repeat: 'fit'}} gap={4}>
              <ChartCard title="服务器 CPU 和内存" hint="占整台服务器的百分比">
                {chart(
                  [
                    {key: 'cpu', label: 'CPU', color: SERIES_COLORS[0], values: v?.cpu ?? []},
                    {key: 'mem', label: '内存', color: SERIES_COLORS[1], values: v?.mem ?? []},
                  ],
                  pct,
                  100,
                )}
              </ChartCard>
              <ChartCard title="GPU 利用率" hint="每张卡的整体利用率">
                {chart(
                  (v?.gpus ?? []).map((g, i) => ({
                    key: g.index,
                    label: `GPU ${g.index}`,
                    color: SERIES_COLORS[i % SERIES_COLORS.length],
                    values: g.util,
                  })),
                  pct,
                  100,
                )}
              </ChartCard>
              <ChartCard title="各模型 CPU" hint="单核为 100%">
                {chart(modelSeries(m => m.cpu), pct)}
              </ChartCard>
              <ChartCard title="各模型内存">{chart(modelSeries(m => m.rss), gb)}</ChartCard>
              <ChartCard title="各模型显存" hint="读不到进程显存时（如容器内），用独占的那张卡的显存代替">
                {chart(modelSeries(m => m.gpu_mem, true), gb)}
              </ChartCard>
              <ChartCard title="各模型 GPU 利用率" hint="两个模型共用一张卡且读不到进程数据时无法区分，显示为空">
                {chart(modelSeries(m => m.gpu_util, true), pct, 100)}
              </ChartCard>
              <ChartCard title="GPU 显存" hint="每张卡已用显存">
                {chart(
                  (v?.gpus ?? []).map((g, i) => ({
                    key: g.index,
                    label: `GPU ${g.index}（共 ${gb(g.mem_total)}）`,
                    color: SERIES_COLORS[i % SERIES_COLORS.length],
                    values: g.mem,
                  })),
                  gb,
                )}
              </ChartCard>
            </Grid>
          </>
        )
      )}
      <AlertDialog
        isOpen={clearing}
        onOpenChange={open => !open && setClearing(false)}
        title="清除监控记录"
        description={`确定清除 ${v?.host ?? ''} 的全部监控记录吗？清除后无法恢复。`}
        actionLabel="清除"
        cancelLabel="取消"
        onAction={clear}
      />
    </Page>
  );
}
