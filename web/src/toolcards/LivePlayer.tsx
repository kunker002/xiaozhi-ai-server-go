// Plays a live stream in the page: FLV with mpegts.js, HLS with hls.js (or natively on
// iPhone / Safari). Both libraries load only when a stream is opened.
import {useEffect, useMemo, useRef, useState} from 'react';
import {VStack} from '@astryxdesign/core/VStack';
import {HStack} from '@astryxdesign/core/HStack';
import {Text} from '@astryxdesign/core/Text';
import {Banner} from '@astryxdesign/core/Banner';
import {Button} from '@astryxdesign/core/Button';
import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';

type Kind = 'flv' | 'hls';

function nativeHLS() {
  return document.createElement('video').canPlayType('application/vnd.apple.mpegurl') !== '';
}

function hasMSE() {
  const w = window as unknown as {MediaSource?: unknown; ManagedMediaSource?: unknown};
  return !!(w.MediaSource || w.ManagedMediaSource);
}

/** HTTP-FLV first (lowest latency); HLS only when there is no FLV URL or the browser cannot play FLV. */
function preferred(urls: Record<string, string>): Kind | '' {
  if (urls.flv && hasMSE()) return 'flv';
  if (urls.hls) return 'hls';
  if (urls.flv) return 'flv';
  return '';
}

export function LivePlayer({urls}: {urls: Record<string, string>}) {
  const playable = useMemo(() => (['flv', 'hls'] as Kind[]).filter(k => urls[k]), [urls]);
  const [kind, setKind] = useState<Kind | ''>(() => preferred(urls));
  const [err, setErr] = useState('');
  const [retry, setRetry] = useState(0);
  const ref = useRef<HTMLVideoElement>(null);
  const url = kind ? urls[kind] : '';
  const mixed = location.protocol === 'https:' && url.startsWith('http:');

  useEffect(() => {
    const video = ref.current;
    if (!video || !url) return;
    setErr('');
    let disposed = false;
    let cleanup = () => {};
    const fail = (m: string) => !disposed && setErr(m);
    (async () => {
      if (kind === 'flv') {
        const mpegts = (await import('mpegts.js')).default;
        if (disposed) return;
        if (!mpegts.isSupported()) {
          // No Media Source Extensions (older iPhones): fall back to HLS when there is one.
          if (urls.hls) return setKind('hls');
          return fail('当前浏览器不支持 FLV 播放');
        }
        const p = mpegts.createPlayer(
          {type: 'flv', isLive: true, url},
          {enableStashBuffer: false, liveBufferLatencyChasing: true, lazyLoad: false},
        );
        p.attachMediaElement(video);
        p.load();
        p.on(mpegts.Events.ERROR, (t: string, d: string) => fail(`${t}: ${d}`));
        Promise.resolve(p.play()).catch(() => {});
        cleanup = () => p.destroy();
        return;
      }
      if (nativeHLS()) {
        video.src = url;
        video.onerror = () => fail('HLS 播放失败');
        video.play().catch(() => {});
        cleanup = () => {
          video.removeAttribute('src');
          video.load();
        };
        return;
      }
      const Hls = (await import('hls.js')).default;
      if (disposed) return;
      if (!Hls.isSupported()) return fail('当前浏览器不支持 HLS 播放');
      const h = new Hls({lowLatencyMode: true, liveDurationInfinity: true});
      h.loadSource(url);
      h.attachMedia(video);
      h.on(Hls.Events.ERROR, (_e, d) => d.fatal && fail(d.details));
      video.play().catch(() => {});
      cleanup = () => h.destroy();
    })().catch(e => fail(String(e)));
    return () => {
      disposed = true;
      cleanup();
    };
  }, [kind, url, retry, urls.hls]);

  if (!playable.length) {
    return (
      <VStack gap={2}>
        <Banner status="info" title="这个直播没有 FLV / HLS 播放地址，浏览器内无法直接播放" />
        {Object.entries(urls).map(([k, v]) => (
          <Text key={k} type="supporting" color="secondary">
            {`${k.toUpperCase()}：${v}`}
          </Text>
        ))}
      </VStack>
    );
  }

  return (
    <VStack gap={2}>
      <video
        ref={ref}
        controls
        muted
        autoPlay
        playsInline
        style={{
          width: '100%',
          aspectRatio: '16 / 9',
          background: 'var(--color-background-inverted)',
          borderRadius: 'var(--radius-md)',
          objectFit: 'contain',
        }}
      />
      <HStack gap={2} vAlign="center" hAlign="between" wrap="wrap">
        {playable.length > 1 ? (
          <SegmentedControl label="播放协议" value={kind} onChange={v => setKind(v as Kind)} size="sm">
            {playable.map(k => (
              <SegmentedControlItem key={k} value={k} label={k.toUpperCase()} />
            ))}
          </SegmentedControl>
        ) : (
          <Text type="supporting" color="secondary">
            {kind.toUpperCase()}
          </Text>
        )}
        <Button label="重新连接" size="sm" variant="ghost" onClick={() => setRetry(r => r + 1)} />
      </HStack>
      {mixed && (
        <Banner
          status="warning"
          title="播放地址是 http，当前页面是 https，浏览器可能会拦截"
          description="请在机场平台「直播推流」里把播放地址模板改成 https（例如经反向代理），手机上才能正常播放。"
        />
      )}
      {err && (
        <Banner
          status="error"
          title="直播播放失败"
          description={`${err}。请确认飞行器已开始推流、播放地址在这台手机或电脑上可以访问。`}
        />
      )}
    </VStack>
  );
}
