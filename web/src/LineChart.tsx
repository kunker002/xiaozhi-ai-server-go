import {useMemo, useState} from 'react';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import type {N} from './api';

/** Categorical series colors in fixed order: a series keeps its slot whatever else is shown. */
export const SERIES_COLORS = [
  'var(--color-data-categorical-blue)',
  'var(--color-data-categorical-orange)',
  'var(--color-data-categorical-teal)',
  'var(--color-data-categorical-purple)',
  'var(--color-data-categorical-pink)',
  'var(--color-data-categorical-green)',
  'var(--color-data-categorical-red)',
  'var(--color-data-categorical-brown)',
];

export type Series = {key: string; label: string; color: string; values: N[]};

const W = 640;
const H = 180;
const PAD = {l: 44, r: 12, t: 10, b: 24};

function clock(t: number, long: boolean) {
  const d = new Date(t * 1000);
  const hm = d.toLocaleTimeString('zh-CN', {hour: '2-digit', minute: '2-digit', hour12: false});
  return long ? `${d.getMonth() + 1}/${d.getDate()} ${hm}` : hm;
}

function niceMax(v: number) {
  if (v <= 0) return 1;
  const p = Math.pow(10, Math.floor(Math.log10(v)));
  for (const m of [1, 2, 2.5, 5, 10]) if (m * p >= v) return m * p;
  return 10 * p;
}

/**
 * A small time-series line chart in SVG: one y scale, recessive grid, lines that break where a
 * sample is missing, and a crosshair whose values show in the readout above the plot.
 */
export function LineChart({
  t,
  step,
  from,
  to,
  series,
  max,
  format,
  emptyLabel = '暂无数据',
}: {
  t: number[];
  step: number;
  from: number;
  to: number;
  series: Series[];
  /** fixed top of the y axis (e.g. 100 for percentages); otherwise from the data */
  max?: number;
  format: (v: number) => string;
  emptyLabel?: string;
}) {
  const [hover, setHover] = useState<number | null>(null);
  const long = to - from > 36 * 3600;
  const top = useMemo(() => {
    if (max) return max;
    let m = 0;
    for (const s of series) for (const v of s.values) if (v != null && v > m) m = v;
    return niceMax(m * 1.1);
  }, [series, max]);

  const x = (v: number) => PAD.l + ((v - from) / Math.max(to - from, 1)) * (W - PAD.l - PAD.r);
  const y = (v: number) => PAD.t + (1 - Math.min(v, top) / top) * (H - PAD.t - PAD.b);

  const paths = series.map(s => {
    let d = '';
    let prev = -Infinity;
    s.values.forEach((v, i) => {
      if (v == null) {
        prev = -Infinity;
        return;
      }
      const gap = t[i] - prev > step * 2.5;
      d += `${gap ? 'M' : 'L'}${x(t[i]).toFixed(1)},${y(v).toFixed(1)}`;
      prev = t[i];
    });
    return d;
  });
  // single samples would not show as a line
  const dots = series.flatMap((s, si) =>
    s.values.flatMap((v, i) => {
      if (v == null) return [];
      const lone = (i === 0 || s.values[i - 1] == null || t[i] - t[i - 1] > step * 2.5) &&
        (i === s.values.length - 1 || s.values[i + 1] == null || t[i + 1] - t[i] > step * 2.5);
      return lone ? [{si, cx: x(t[i]), cy: y(v)}] : [];
    }),
  );

  const hasData = series.some(s => s.values.some(v => v != null));
  const onMove = (e: React.MouseEvent<SVGSVGElement>) => {
    if (!t.length) return;
    const r = e.currentTarget.getBoundingClientRect();
    const px = ((e.clientX - r.left) / r.width) * W;
    let best = 0;
    for (let i = 1; i < t.length; i++) if (Math.abs(x(t[i]) - px) < Math.abs(x(t[best]) - px)) best = i;
    setHover(Math.abs(x(t[best]) - px) < 40 ? best : null);
  };

  const ticks = [0, 0.5, 1].map(f => top * f);
  const xticks = [from, (from + to) / 2, to];

  return (
    <VStack gap={2}>
      <HStack gap={4} wrap="wrap" vAlign="center">
        {hover != null && (
          <Text type="supporting" color="secondary" hasTabularNumbers>
            {clock(t[hover], true)}
          </Text>
        )}
        {series.map(s => {
          const v = hover != null ? s.values[hover] : null;
          return (
            <HStack key={s.key} gap={1} vAlign="center">
              <svg width="10" height="10" aria-hidden="true">
                <rect width="10" height="10" rx="2" fill={s.color} />
              </svg>
              <Text type="supporting" hasTabularNumbers>
                {s.label}
                {hover != null && `：${v == null ? '-' : format(v)}`}
              </Text>
            </HStack>
          );
        })}
      </HStack>
      <svg
        viewBox={`0 0 ${W} ${H}`}
        width="100%"
        role="img"
        aria-label={series.map(s => s.label).join('、')}
        onMouseMove={onMove}
        onMouseLeave={() => setHover(null)}
        style={{display: 'block', overflow: 'visible'}}>
        {ticks.map(v => (
          <g key={v}>
            <line x1={PAD.l} x2={W - PAD.r} y1={y(v)} y2={y(v)} stroke="var(--color-border)" strokeWidth={1} />
            <text x={PAD.l - 6} y={y(v) + 4} textAnchor="end" fontSize={11} fill="var(--color-text-secondary)">
              {format(v)}
            </text>
          </g>
        ))}
        {xticks.map((v, i) => (
          <text
            key={i}
            x={x(v)}
            y={H - 6}
            textAnchor={i === 0 ? 'start' : i === 2 ? 'end' : 'middle'}
            fontSize={11}
            fill="var(--color-text-secondary)">
            {clock(v, long)}
          </text>
        ))}
        {!hasData && (
          <text x={(W + PAD.l) / 2} y={H / 2} textAnchor="middle" fontSize={12} fill="var(--color-text-secondary)">
            {emptyLabel}
          </text>
        )}
        {paths.map((d, i) => (
          <path
            key={series[i].key}
            d={d}
            fill="none"
            stroke={series[i].color}
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
          />
        ))}
        {dots.map((p, i) => (
          <circle key={i} cx={p.cx} cy={p.cy} r={3} fill={series[p.si].color} />
        ))}
        {hover != null && (
          <g>
            <line
              x1={x(t[hover])}
              x2={x(t[hover])}
              y1={PAD.t}
              y2={H - PAD.b}
              stroke="var(--color-border-emphasized)"
              strokeWidth={1}
            />
            {series.map(s => {
              const v = s.values[hover];
              return v == null ? null : (
                <circle
                  key={s.key}
                  cx={x(t[hover])}
                  cy={y(v)}
                  r={4}
                  fill={s.color}
                  stroke="var(--color-background-card)"
                  strokeWidth={2}
                />
              );
            })}
          </g>
        )}
      </svg>
    </VStack>
  );
}
