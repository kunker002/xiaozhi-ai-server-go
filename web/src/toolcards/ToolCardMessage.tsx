// A tool result in the conversation (for example from the DJI dock MCP): a small card
// with buttons that open a closable window for the live video, the flight dashboard,
// or the photos, videos and panoramas the drone took.
import {useCallback, useEffect, useMemo, useRef, useState, type SVGProps} from 'react';
import {Card} from '@astryxdesign/core/Card';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Grid} from '@astryxdesign/core/Grid';
import {Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {Banner} from '@astryxdesign/core/Banner';
import {Badge} from '@astryxdesign/core/Badge';
import {Thumbnail} from '@astryxdesign/core/Thumbnail';
import {Lightbox} from '@astryxdesign/core/Lightbox';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {Layout, LayoutContent} from '@astryxdesign/core/Layout';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {ChatMessage} from '@astryxdesign/core/Chat';
import {errorMessage} from '../api';
import type {ToolCard} from '../voice';
import {
  extractCard,
  isEmpty,
  parseResult,
  type CardContent,
  type DeviceInfo,
  type LiveStream,
  type MediaItem,
  type PreflightCheck,
} from './extract';
import {LivePlayer} from './LivePlayer';
import {Panorama} from './Panorama';
import {sampleOf, Telemetry, type Sample} from './Telemetry';

/** Re-runs a read-only MCP tool on the server (the talk page and the console use different endpoints). */
export type RefreshTool = (tool: string, args: unknown) => Promise<{result: unknown}>;

/** Turns http:// media and stream URLs from a card into signed links through the server's proxy. */
export type SignMedia = (urls: string[]) => Promise<{urls: Record<string, string>}>;

const isHTTP = (u: string) => u.startsWith('http://');

/**
 * Loads http:// photos, videos and streams through the server (an https page may not load
 * them, and a phone may not reach the dock's LAN). Returns null until the links are signed;
 * if signing fails the original URLs are used.
 */
function useProxied(content: CardContent, sign: SignMedia | undefined): CardContent | null {
  const urls = useMemo(() => {
    const all = [...content.media.map(m => m.src), ...content.lives.flatMap(l => Object.values(l.urls))];
    return [...new Set(all.filter(isHTTP))];
  }, [content]);
  const [map, setMap] = useState<Record<string, string> | null>(sign && urls.length ? null : {});
  useEffect(() => {
    if (!sign || !urls.length) return;
    let alive = true;
    sign(urls)
      .then(r => alive && setMap(r.urls || {}))
      .catch(() => alive && setMap({}));
    return () => {
      alive = false;
    };
  }, [sign, urls]);
  return useMemo(() => {
    if (!map) return null;
    const to = (u: string) => map[u] ?? u;
    return {
      ...content,
      media: content.media.map(m => ({...m, src: to(m.src)})),
      lives: content.lives.map(l => ({...l, urls: Object.fromEntries(Object.entries(l.urls).map(([k, u]) => [k, to(u)]))})),
    };
  }, [content, map]);
}

type Open = {kind: 'live' | 'dashboard' | 'media'} | null;

function Icon({children, ...p}: SVGProps<SVGSVGElement>) {
  return (
    <svg
      width="16"
      height="16"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...p}>
      {children}
    </svg>
  );
}
const VideoIcon = () => (
  <Icon>
    <rect x="3" y="6" width="13" height="12" rx="2" />
    <path d="M16 10l5-3v10l-5-3z" />
  </Icon>
);
const GaugeIcon = () => (
  <Icon>
    <path d="M4 18a8 8 0 1 1 16 0" />
    <path d="M12 18l4-6" />
  </Icon>
);
const PhotoIcon = () => (
  <Icon>
    <rect x="3" y="5" width="18" height="14" rx="2" />
    <circle cx="9" cy="10" r="1.6" />
    <path d="M21 16l-5-5-8 8" />
  </Icon>
);

const isSmallScreen = () => window.matchMedia('(max-width: 640px)').matches;

function Window({title, subtitle, onClose, children}: {title: string; subtitle?: string; onClose: () => void; children: React.ReactNode}) {
  const small = isSmallScreen();
  return (
    <Dialog
      isOpen
      onOpenChange={open => !open && onClose()}
      variant={small ? 'fullscreen' : 'standard'}
      width="min(1080px, 96vw)"
      maxHeight="94dvh">
      <Layout
        header={<DialogHeader title={title} subtitle={subtitle} onOpenChange={() => onClose()} />}
        content={<LayoutContent padding={small ? 3 : 4}>{children}</LayoutContent>}
      />
    </Dialog>
  );
}

// ---- live telemetry polling ----

type Live = {devices: DeviceInfo[]; preflight: PreflightCheck[]; samples: Sample[]; error: string; updated: number};

/**
 * Keeps the dashboard fresh while its window is open by re-running a read-only tool
 * every two seconds. `sources` are tried in order until one returns telemetry.
 */
function useTelemetry(initial: CardContent, sources: {tool: string; args: unknown}[], refresh: RefreshTool | undefined) {
  const first = sampleOf(initial.devices);
  const [live, setLive] = useState<Live>({
    devices: initial.devices,
    preflight: initial.preflight,
    samples: first ? [first] : [],
    error: '',
    updated: 0,
  });
  const key = JSON.stringify(sources);
  useEffect(() => {
    if (!refresh || !sources.length) return;
    let stopped = false;
    let timer = 0;
    let idx = 0;
    const tick = async () => {
      const src = sources[idx];
      try {
        const r = await refresh(src.tool, src.args);
        const c = extractCard(parseResult(r.result));
        if (!c.devices.length) throw new Error('没有返回设备数据');
        if (stopped) return;
        const s = sampleOf(c.devices);
        setLive(l => ({
          devices: c.devices,
          preflight: c.preflight.length ? c.preflight : l.preflight,
          samples: s ? [...l.samples, s].slice(-150) : l.samples,
          error: '',
          updated: Date.now(),
        }));
      } catch (e) {
        if (stopped) return;
        // Try the next source; give up quietly once all have failed.
        if (idx < sources.length - 1) idx++;
        else setLive(l => ({...l, error: errorMessage(e)}));
      }
      if (!stopped) timer = window.setTimeout(tick, 2000);
    };
    tick();
    return () => {
      stopped = true;
      clearTimeout(timer);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, refresh]);
  return live;
}

function UpdatedNote({live, polling}: {live: Live; polling: boolean}) {
  const [, force] = useState(0);
  useEffect(() => {
    const t = setInterval(() => force(x => x + 1), 1000);
    return () => clearInterval(t);
  }, []);
  if (!polling) {
    return (
      <Text type="supporting" color="secondary">
        这是调用工具时的数据快照
      </Text>
    );
  }
  if (live.error && !live.updated) {
    return <Banner status="warning" title="无法自动刷新仪表盘" description={live.error} />;
  }
  const ago = live.updated ? Math.max(0, Math.round((Date.now() - live.updated) / 1000)) : null;
  return (
    <Text type="supporting" color="secondary">
      {ago == null ? '正在获取实时数据…' : live.error ? `刷新失败：${live.error}` : `实时更新 · ${ago} 秒前`}
    </Text>
  );
}

// ---- windows ----

function DashboardWindow({card, content, refresh, onClose}: {card: ToolCard; content: CardContent; refresh?: RefreshTool; onClose: () => void}) {
  const sources = card.refreshable ? [{tool: card.tool, args: card.args}] : [];
  const live = useTelemetry(content, sources, refresh);
  return (
    <Window title="飞行仪表盘" subtitle={card.title || card.tool} onClose={onClose}>
      <VStack gap={3}>
        <UpdatedNote live={live} polling={!!refresh && sources.length > 0} />
        <Telemetry devices={live.devices} preflight={live.preflight} samples={live.samples} />
      </VStack>
    </Window>
  );
}

function LiveWindow({lives, content, refresh, onClose}: {lives: LiveStream[]; content: CardContent; refresh?: RefreshTool; onClose: () => void}) {
  const [idx, setIdx] = useState(0);
  const stream = lives[Math.min(idx, lives.length - 1)];
  // The dashboard under the video follows the dock (or the aircraft) that is streaming.
  const sources = useMemo(() => {
    const out: {tool: string; args: unknown}[] = [];
    const dock = stream.gatewaySN || stream.sn;
    if (dock) out.push({tool: 'get_flight_status', args: {dock_sn: dock}});
    if (stream.sn) out.push({tool: 'get_device', args: {sn: stream.sn}});
    return out;
  }, [stream]);
  const live = useTelemetry(content, sources, refresh);
  const hasBoard = live.devices.length > 0;
  return (
    <Window title="无人机实时视频" subtitle={stream.title} onClose={onClose}>
      <VStack gap={4}>
        {lives.length > 1 && (
          <SegmentedControl label="直播画面" value={String(idx)} onChange={v => setIdx(Number(v))} size="sm">
            {lives.map((l, i) => (
              <SegmentedControlItem key={l.key} value={String(i)} label={l.title} />
            ))}
          </SegmentedControl>
        )}
        {/* Side by side on a wide screen, video above the dashboard on a phone. */}
        <Grid columns={hasBoard ? {minWidth: 420, max: 2, repeat: 'fit'} : 1} gap={4} align="start">
          <LivePlayer key={stream.key} urls={stream.urls} />
          {hasBoard && (
            <VStack gap={2}>
              <UpdatedNote live={live} polling={!!refresh} />
              <Telemetry devices={live.devices} preflight={[]} samples={live.samples} />
            </VStack>
          )}
        </Grid>
      </VStack>
    </Window>
  );
}

/** Photos with a 2:1 shape are equirectangular panoramas even when the name does not say so. */
function usePanoramas(media: MediaItem[]) {
  const [wide, setWide] = useState<Set<string>>(new Set());
  useEffect(() => {
    let alive = true;
    for (const m of media.slice(0, 60)) {
      if (m.kind !== 'image' || m.panorama) continue;
      const img = new Image();
      img.onload = () => {
        const r = img.naturalWidth / Math.max(img.naturalHeight, 1);
        if (alive && r > 1.9 && r < 2.1) setWide(s => new Set(s).add(m.src));
      };
      img.src = m.src;
    }
    return () => {
      alive = false;
    };
  }, [media]);
  return useCallback((m: MediaItem) => m.panorama || wide.has(m.src), [wide]);
}

function MediaWindow({media, onClose}: {media: MediaItem[]; onClose: () => void}) {
  const isPano = usePanoramas(media);
  const [filter, setFilter] = useState<'all' | 'image' | 'video' | 'pano'>('all');
  const [viewing, setViewing] = useState<number | null>(null);
  const [pano, setPano] = useState<MediaItem | null>(null);
  const flat = media.filter(m => !isPano(m));
  const shown = media.filter(m =>
    filter === 'all' ? true : filter === 'pano' ? isPano(m) : !isPano(m) && m.kind === filter,
  );
  const counts = {
    image: media.filter(m => m.kind === 'image' && !isPano(m)).length,
    video: media.filter(m => m.kind === 'video').length,
    pano: media.filter(isPano).length,
  };
  const open = (m: MediaItem) => {
    if (isPano(m)) setPano(m);
    else setViewing(flat.indexOf(m));
  };
  return (
    <Window title="航拍图片与视频" subtitle={`${media.length} 个文件`} onClose={onClose}>
      <VStack gap={3}>
        <SegmentedControl label="类型" value={filter} onChange={v => setFilter(v as typeof filter)} size="sm">
          <SegmentedControlItem value="all" label={`全部 ${media.length}`} />
          {counts.image > 0 && <SegmentedControlItem value="image" label={`照片 ${counts.image}`} />}
          {counts.video > 0 && <SegmentedControlItem value="video" label={`视频 ${counts.video}`} />}
          {counts.pano > 0 && <SegmentedControlItem value="pano" label={`全景 ${counts.pano}`} />}
        </SegmentedControl>
        <Grid columns={{minWidth: 140, repeat: 'fill'}} gap={3}>
          {shown.map(m => (
            <VStack key={m.key} gap={1}>
              {m.kind === 'video' ? (
                <video
                  src={m.src}
                  preload="metadata"
                  muted
                  playsInline
                  onClick={() => open(m)}
                  aria-label={m.name}
                  style={{
                    width: '100%',
                    aspectRatio: '1',
                    objectFit: 'cover',
                    borderRadius: 'var(--radius-md)',
                    background: 'var(--color-background-inverted)',
                    cursor: 'pointer',
                  }}
                />
              ) : (
                <Thumbnail src={m.src} alt={m.name} label={m.name} onClick={() => open(m)} style={{width: '100%', height: 'auto', aspectRatio: '1'}} />
              )}
              <Text type="supporting" color="secondary" maxLines={1}>
                {m.name}
              </Text>
              {(isPano(m) || m.kind === 'video') && (
                <HStack gap={1}>
                  {isPano(m) && <Badge label="全景" variant="info" />}
                  {m.kind === 'video' && <Badge label="视频" />}
                </HStack>
              )}
            </VStack>
          ))}
        </Grid>
      </VStack>
      <Lightbox
        isOpen={viewing != null}
        onOpenChange={o => !o && setViewing(null)}
        media={flat.map(m => ({src: m.src, alt: m.name, caption: m.name, type: m.kind}))}
        index={viewing ?? 0}
        onIndexChange={setViewing}
        hasZoom
        hasAutoPlay
      />
      {pano && (
        <Window title="全景图" subtitle={pano.name} onClose={() => setPano(null)}>
          <Panorama src={pano.src} />
        </Window>
      )}
    </Window>
  );
}

// ---- the card in the conversation ----

export function ToolCardMessage({
  card,
  refresh,
  sign,
  name,
}: {
  card: ToolCard;
  refresh?: RefreshTool;
  sign?: SignMedia;
  name?: string;
}) {
  const raw = useMemo(() => extractCard(parseResult(card.result)), [card.result]);
  const content = useProxied(raw, sign);
  const [open, setOpen] = useState<Open>(null);
  const close = useRef(() => setOpen(null)).current;
  if (!content || isEmpty(content)) return null;

  const {lives, devices, media} = content;
  const drone = devices.find(d => d.kind === 'drone');
  const lines: string[] = [];
  if (lives.length) lines.push(lives.length > 1 ? `${lives.length} 路直播` : `直播 ${lives[0].title}`);
  if (devices.length) lines.push(drone ? `${drone.name}${typeof drone.summary.mode === 'string' ? ` · ${drone.summary.mode}` : ''}` : devices.map(d => d.name).slice(0, 3).join('、'));
  if (media.length) lines.push(`${media.length} 个航拍文件`);

  return (
    <ChatMessage sender="assistant" name={name}>
      <Card padding={3} variant="muted" maxWidth={420}>
        <VStack gap={2}>
          <VStack gap={0.5}>
            <Text weight="semibold">{card.title || card.tool}</Text>
            <Text type="supporting" color="secondary">
              {lines.join(' · ')}
            </Text>
          </VStack>
          {media.length > 0 && (
            <HStack gap={1} wrap="wrap">
              {media
                .filter(m => m.kind === 'image')
                .slice(0, 4)
                .map(m => (
                  <Thumbnail key={m.key} src={m.src} alt={m.name} label={m.name} onClick={() => setOpen({kind: 'media'})} />
                ))}
            </HStack>
          )}
          <HStack gap={2} wrap="wrap">
            {lives.length > 0 && (
              <Button label="实时视频" icon={<VideoIcon />} variant="primary" size="sm" onClick={() => setOpen({kind: 'live'})} />
            )}
            {devices.length > 0 && (
              <Button label="仪表盘" icon={<GaugeIcon />} size="sm" onClick={() => setOpen({kind: 'dashboard'})} />
            )}
            {media.length > 0 && (
              <Button label="图片与视频" icon={<PhotoIcon />} size="sm" onClick={() => setOpen({kind: 'media'})} />
            )}
          </HStack>
        </VStack>
      </Card>
      {open?.kind === 'live' && <LiveWindow lives={lives} content={content} refresh={refresh} onClose={close} />}
      {open?.kind === 'dashboard' && <DashboardWindow card={card} content={content} refresh={refresh} onClose={close} />}
      {open?.kind === 'media' && <MediaWindow media={media} onClose={close} />}
    </ChatMessage>
  );
}

/** Reads a card stored in the chat history (role "card"). */
export function parseStoredCard(content: string): ToolCard | null {
  try {
    const c = JSON.parse(content);
    return c && c.type === 'tool_card' ? (c as ToolCard) : null;
  } catch {
    return null;
  }
}
