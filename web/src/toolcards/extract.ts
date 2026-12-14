// Picks what a tool card can show out of an MCP tool result: live streams, device
// telemetry and photos/videos. It reads plain JSON shapes rather than one server's
// types, so any MCP that returns play_urls, a device summary or media URLs gets a card;
// the field names follow dji-dock-mcp (DJI Cloud API platform) where it matters.

export type LiveStream = {
  key: string;
  title: string;
  sn: string;
  gatewaySN: string;
  urls: Record<string, string>;
};

export type DeviceInfo = {
  sn: string;
  name: string;
  model: string;
  kind: string;
  online?: boolean;
  summary: Record<string, unknown>;
};

export type PreflightCheck = {name: string; ok: boolean; detail: string; skip?: boolean};

export type MediaItem = {
  key: string;
  src: string;
  name: string;
  kind: 'image' | 'video';
  /** Named as a panorama; a 2:1 photo is also treated as one once its size is known. */
  panorama: boolean;
  time?: number;
};

export type CardContent = {
  lives: LiveStream[];
  devices: DeviceInfo[];
  preflight: PreflightCheck[];
  media: MediaItem[];
};

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj => typeof v === 'object' && v !== null && !Array.isArray(v);
const str = (v: unknown) => (typeof v === 'string' ? v : '');

const IMAGE_EXT = /\.(jpe?g|png|webp|gif)(\?|#|$)/i;
const VIDEO_EXT = /\.(mp4|mov|m4v)(\?|#|$)/i;
const STREAM_EXT = /\.(m3u8|flv)(\?|#|$)/i;
const PANO = /pano|全景|360/i;

function mediaKind(...names: string[]): 'image' | 'video' | null {
  for (const n of names) {
    if (IMAGE_EXT.test(n)) return 'image';
    if (VIDEO_EXT.test(n)) return 'video';
  }
  return null;
}

function isURL(s: string) {
  return /^https?:\/\//i.test(s);
}

export function extractCard(result: unknown): CardContent {
  const out: CardContent = {lives: [], devices: [], preflight: [], media: []};
  const seenLive = new Set<string>();
  const seenDevice = new Set<string>();
  const seenMedia = new Set<string>();

  const addMedia = (m: MediaItem) => {
    if (seenMedia.has(m.src)) return;
    seenMedia.add(m.src);
    out.media.push(m);
  };

  const walk = (v: unknown, depth: number) => {
    if (depth > 8) return;
    if (Array.isArray(v)) {
      v.forEach(x => walk(x, depth + 1));
      return;
    }
    if (typeof v === 'string') {
      if (!isURL(v)) return;
      if (STREAM_EXT.test(v)) {
        if (!seenLive.has(v)) {
          seenLive.add(v);
          const kind = /\.m3u8/i.test(v) ? 'hls' : 'flv';
          out.lives.push({key: v, title: '直播', sn: '', gatewaySN: '', urls: {[kind]: v}});
        }
        return;
      }
      const kind = mediaKind(v);
      if (kind) addMedia({key: v, src: v, name: fileName(v), kind, panorama: PANO.test(fileName(v))});
      return;
    }
    if (!isObj(v)) return;

    // A live stream (start_live, get_live_streams, list_cameras).
    if (isObj(v.play_urls)) {
      const urls: Record<string, string> = {};
      for (const [k, u] of Object.entries(v.play_urls)) if (typeof u === 'string' && u) urls[k] = u;
      const id = str(v.video_id) || Object.values(urls)[0] || '';
      if (Object.keys(urls).length && !seenLive.has(id)) {
        seenLive.add(id);
        Object.values(urls).forEach(u => seenLive.add(u));
        const sn = str(v.sn);
        const cam = str(v.camera_index);
        out.lives.push({
          key: id,
          title: [sn, cam].filter(Boolean).join(' · ') || '直播',
          sn,
          gatewaySN: str(v.gateway_sn),
          urls,
        });
      }
    }

    // A device with telemetry (get_device, list_devices, get_flight_status).
    if (isObj(v.summary) && str(v.sn) && !seenDevice.has(str(v.sn))) {
      seenDevice.add(str(v.sn));
      out.devices.push({
        sn: str(v.sn),
        name: str(v.nickname) || str(v.callsign) || str(v.sn),
        model: str(v.model_name) || str(v.model),
        kind: str(v.kind),
        online: typeof v.online === 'boolean' ? v.online : undefined,
        summary: v.summary,
      });
    }

    if (Array.isArray(v.preflight)) {
      for (const c of v.preflight) {
        if (isObj(c) && str(c.name)) {
          out.preflight.push({name: str(c.name), ok: !!c.ok, detail: str(c.detail), skip: !!c.skip});
        }
      }
    }

    // A media file (list_media): a URL plus a file name that says what it is.
    const url = str(v.url) || str(v.src) || str(v.download_url);
    if (isURL(url)) {
      const name = str(v.name) || str(v.file_name) || fileName(str(v.object_key)) || fileName(url);
      const kind = mediaKind(name, url, str(v.object_key));
      if (kind) {
        const meta = JSON.stringify(v.metadata ?? '');
        addMedia({
          key: url,
          src: url,
          name,
          kind,
          panorama: kind === 'image' && (PANO.test(name) || PANO.test(str(v.path)) || /panorama/i.test(meta)),
          time: typeof v.created_at === 'number' ? v.created_at : undefined,
        });
      }
    }

    for (const [k, x] of Object.entries(v)) {
      if (k === 'play_urls' || k === 'push_url' || k === 'url') continue;
      walk(x, depth + 1);
    }
  };

  walk(result, 0);
  return out;
}

export function fileName(path: string) {
  const clean = path.split(/[?#]/)[0];
  return decodeURIComponent(clean.slice(clean.lastIndexOf('/') + 1));
}

/** Parses a stored card (history) or a card that came over the socket. */
export function parseResult(result: unknown): unknown {
  if (typeof result !== 'string') return result;
  try {
    return JSON.parse(result);
  } catch {
    return result;
  }
}

export function isEmpty(c: CardContent) {
  return !c.lives.length && !c.devices.length && !c.media.length;
}
