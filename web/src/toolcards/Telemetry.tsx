// Drone / dock dashboard drawn from device telemetry summaries (dji-dock-mcp's DeviceView.summary).
import {Grid} from '@astryxdesign/core/Grid';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Heading} from '@astryxdesign/core/Heading';
import {Text} from '@astryxdesign/core/Text';
import {Badge} from '@astryxdesign/core/Badge';
import {StatusDot} from '@astryxdesign/core/StatusDot';
import {ProgressBar} from '@astryxdesign/core/ProgressBar';
import {MetadataList, MetadataListItem} from '@astryxdesign/core/MetadataList';
import {LineChart, SERIES_COLORS} from '../LineChart';
import type {DeviceInfo, PreflightCheck} from './extract';

type Obj = Record<string, unknown>;

const num = (v: unknown): number | null => (typeof v === 'number' && Number.isFinite(v) ? v : null);
const fixed = (v: unknown, digits = 1, unit = '') => {
  const n = num(v);
  return n == null ? '-' : `${n.toFixed(digits)}${unit}`;
};

function duration(sec: unknown) {
  const n = num(sec);
  if (n == null) return '-';
  const m = Math.floor(n / 60);
  return m >= 60 ? `${Math.floor(m / 60)} 时 ${m % 60} 分` : `${m} 分 ${Math.round(n % 60)} 秒`;
}

const RAIN = ['无雨', '小雨', '中雨', '大雨'];
const DIRS = ['北', '东北', '东', '东南', '南', '西南', '西', '西北'];

function heading(v: unknown) {
  const n = num(v);
  if (n == null) return '-';
  const deg = ((n % 360) + 360) % 360;
  return `${DIRS[Math.round(deg / 45) % 8]} ${deg.toFixed(0)}°`;
}

/** One big number on the dashboard. */
function Stat({label, value, hint}: {label: string; value: string; hint?: string}) {
  return (
    <Card padding={3} variant="muted">
      <VStack gap={0.5}>
        <Text type="supporting" color="secondary">
          {label}
        </Text>
        <Heading level={3} accessibilityLevel={4}>
          {value}
        </Heading>
        {hint && (
          <Text type="supporting" color="secondary">
            {hint}
          </Text>
        )}
      </VStack>
    </Card>
  );
}

/** A compass needle for the aircraft heading. */
function Compass({deg}: {deg: number}) {
  return (
    <svg width="72" height="72" viewBox="-36 -36 72 72" role="img" aria-label={`航向 ${deg.toFixed(0)}°`}>
      <circle r="33" fill="none" stroke="var(--color-border)" strokeWidth="2" />
      <text y="-21" textAnchor="middle" fontSize="10" fill="var(--color-text-secondary)">
        N
      </text>
      <g transform={`rotate(${deg})`}>
        <path d="M0,-26 L7,8 L0,3 L-7,8 Z" fill="var(--color-data-categorical-red)" />
      </g>
    </svg>
  );
}

function DroneBoard({d}: {d: DeviceInfo}) {
  const s = d.summary;
  const battery = num(s.battery_percent);
  const head = num(s.attitude_head);
  return (
    <VStack gap={3}>
      <DeviceHeader d={d} />
      {battery != null && (
        <ProgressBar
          label="电量"
          value={battery}
          hasValueLabel
          variant={battery < 25 ? 'error' : battery < 50 ? 'warning' : 'success'}
        />
      )}
      <Grid columns={{minWidth: 150, repeat: 'fill'}} gap={2}>
        <Stat label="相对高度" value={fixed(s.elevation, 1, ' m')} hint={`海拔 ${fixed(s.height, 1, ' m')}`} />
        <Stat label="水平速度" value={fixed(s.horizontal_speed, 1, ' m/s')} />
        <Stat label="垂直速度" value={fixed(s.vertical_speed, 1, ' m/s')} />
        <Stat label="距返航点" value={fixed(s.home_distance, 0, ' m')} />
        <Stat label="剩余飞行" value={duration(s.remain_flight_time)} />
        <Stat label="风速" value={fixed(s.wind_speed, 1, ' m/s')} />
      </Grid>
      <HStack gap={4} vAlign="center" wrap="wrap">
        {head != null && <Compass deg={head} />}
        <MetadataList>
          <MetadataListItem label="航向">{heading(s.attitude_head)}</MetadataListItem>
          <MetadataListItem label="位置">{position(s)}</MetadataListItem>
          <MetadataListItem label="累计飞行">{duration(s.total_flight_time)}</MetadataListItem>
        </MetadataList>
      </HStack>
    </VStack>
  );
}

function position(s: Obj) {
  const lat = num(s.latitude);
  const lng = num(s.longitude);
  return lat == null || lng == null || (lat === 0 && lng === 0) ? '-' : `${lat.toFixed(6)}, ${lng.toFixed(6)}`;
}

function DockBoard({d}: {d: DeviceInfo}) {
  const s = d.summary;
  const net = (s.network_state ?? {}) as Obj;
  const charge = (s.drone_charge_state ?? {}) as Obj;
  const inDock = num(s.drone_in_dock);
  return (
    <VStack gap={3}>
      <DeviceHeader d={d} />
      <Grid columns={{minWidth: 150, repeat: 'fill'}} gap={2}>
        <Stat label="舱盖" value={String(s.cover ?? '-')} />
        <Stat label="飞行器" value={inDock == null ? '-' : inDock ? '在舱' : '不在舱'} />
        <Stat label="环境温度" value={fixed(s.environment_temperature, 1, ' ℃')} hint={`舱内 ${fixed(s.temperature, 1, ' ℃')}`} />
        <Stat label="风速" value={fixed(s.wind_speed, 1, ' m/s')} />
        <Stat label="降雨" value={num(s.rainfall) != null ? RAIN[num(s.rainfall)!] ?? '-' : '-'} />
        <Stat label="湿度" value={fixed(s.humidity, 0, ' %')} />
      </Grid>
      <MetadataList>
        {num(charge.capacity_percent) != null && inDock === 1 && (
          <MetadataListItem label="飞行器电量">
            {`${num(charge.capacity_percent)}%${num(charge.state) === 1 ? '（充电中）' : ''}`}
          </MetadataListItem>
        )}
        {num(net.quality) != null && <MetadataListItem label="网络质量">{`${num(net.quality)} / 5`}</MetadataListItem>}
        <MetadataListItem label="位置">{position(s)}</MetadataListItem>
      </MetadataList>
    </VStack>
  );
}

function DeviceHeader({d}: {d: DeviceInfo}) {
  const mode = typeof d.summary.mode === 'string' ? d.summary.mode : '';
  return (
    <HStack gap={2} vAlign="center" wrap="wrap">
      {d.online !== undefined && (
        <StatusDot variant={d.online ? 'success' : 'neutral'} label={d.online ? '在线' : '离线'} isPulsing={d.online} />
      )}
      <Heading level={4} accessibilityLevel={3}>
        {d.name}
      </Heading>
      {d.model && (
        <Text type="supporting" color="secondary">
          {d.model}
        </Text>
      )}
      {mode && <Badge label={mode} variant={d.kind === 'drone' ? 'info' : 'neutral'} />}
    </HStack>
  );
}

function OtherBoard({d}: {d: DeviceInfo}) {
  return (
    <VStack gap={3}>
      <DeviceHeader d={d} />
      <MetadataList columns="multi">
        {Object.entries(d.summary)
          .filter(([, v]) => typeof v !== 'object')
          .map(([k, v]) => (
            <MetadataListItem key={k} label={k}>
              {String(v)}
            </MetadataListItem>
          ))}
      </MetadataList>
    </VStack>
  );
}

export type Sample = {t: number; height: number | null; speed: number | null};

/** Every device's board, the pre-flight checks, and the trend of polled samples. */
export function Telemetry({
  devices,
  preflight,
  samples,
}: {
  devices: DeviceInfo[];
  preflight: PreflightCheck[];
  samples: Sample[];
}) {
  // The aircraft first: it is what people watch.
  const sorted = [...devices].sort((a, b) => Number(b.kind === 'drone') - Number(a.kind === 'drone'));
  const checks = preflight.filter(c => !c.skip);
  return (
    <VStack gap={4}>
      {sorted.map(d =>
        d.kind === 'drone' ? (
          <DroneBoard key={d.sn} d={d} />
        ) : d.kind === 'dock' ? (
          <DockBoard key={d.sn} d={d} />
        ) : (
          <OtherBoard key={d.sn} d={d} />
        ),
      )}
      {samples.length > 1 && (
        <VStack gap={1}>
          <Text type="supporting" color="secondary">
            高度与速度（弹窗打开期间每 2 秒刷新）
          </Text>
          <LineChart
            t={samples.map(s => s.t)}
            step={2}
            from={samples[0].t}
            to={samples[samples.length - 1].t}
            series={[
              {key: 'h', label: '相对高度 m', color: SERIES_COLORS[0], values: samples.map(s => s.height)},
              {key: 'v', label: '水平速度 m/s', color: SERIES_COLORS[1], values: samples.map(s => s.speed)},
            ]}
            format={v => v.toFixed(1)}
          />
        </VStack>
      )}
      {checks.length > 0 && (
        <MetadataList title="起飞前检查" columns="multi">
          {checks.map(c => (
            <MetadataListItem key={c.name} label={c.name}>
              <HStack gap={1} vAlign="center">
                <Badge label={c.ok ? '通过' : '未通过'} variant={c.ok ? 'success' : 'error'} />
                {c.detail && (
                  <Text type="supporting" color="secondary">
                    {c.detail}
                  </Text>
                )}
              </HStack>
            </MetadataListItem>
          ))}
        </MetadataList>
      )}
    </VStack>
  );
}

/** The aircraft's height and speed from a set of devices, for the trend chart. */
export function sampleOf(devices: DeviceInfo[]): Sample | null {
  const drone = devices.find(d => d.kind === 'drone');
  if (!drone) return null;
  return {t: Date.now() / 1000, height: num(drone.summary.elevation), speed: num(drone.summary.horizontal_speed)};
}
