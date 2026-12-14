// A 360° viewer for equirectangular panoramas (the 2:1 photos a drone stitches):
// drag to look around, pinch or scroll to zoom. Drawn with one WebGL fragment shader,
// so no 3D library is needed. Falls back to a scrollable flat image when the photo
// cannot be used as a texture (no WebGL, or its server does not allow cross-origin use).
import {useEffect, useRef, useState} from 'react';
import {VStack} from '@astryxdesign/core/VStack';
import {Text} from '@astryxdesign/core/Text';
import {Banner} from '@astryxdesign/core/Banner';
import {ScrollableArea} from '@astryxdesign/core/ScrollableArea';

const VERT = `attribute vec2 p; varying vec2 v; void main(){ v = p; gl_Position = vec4(p, 0.0, 1.0); }`;
const FRAG = `precision highp float;
varying vec2 v;
uniform sampler2D tex;
uniform float yaw, pitch, fov, aspect;
const float PI = 3.14159265;
void main(){
  float t = tan(fov * 0.5);
  vec3 d = normalize(vec3(v.x * t * aspect, v.y * t, -1.0));
  float cp = cos(pitch), sp = sin(pitch);
  d = vec3(d.x, d.y * cp + d.z * sp, -d.y * sp + d.z * cp);
  float cy = cos(yaw), sy = sin(yaw);
  d = vec3(d.x * cy - d.z * sy, d.y, d.x * sy + d.z * cy);
  float lon = atan(d.x, -d.z);
  float lat = asin(clamp(d.y, -1.0, 1.0));
  gl_FragColor = texture2D(tex, vec2(lon / (2.0 * PI) + 0.5, 0.5 - lat / PI));
}`;

const fill = {
  width: '100%',
  height: 'min(70dvh, 100%)',
  minHeight: '50dvh',
  borderRadius: 'var(--radius-md)',
  background: 'var(--color-background-inverted)',
} as const;

export function Panorama({src}: {src: string}) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const [flat, setFlat] = useState(false);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    const c = canvas.current;
    if (!c) return;
    const gl = c.getContext('webgl', {antialias: true});
    if (!gl) {
      setFlat(true);
      return;
    }
    const view = {yaw: 0, pitch: 0, fov: 1.6};
    let raf = 0;
    let disposed = false;

    const sh = (type: number, code: string) => {
      const s = gl.createShader(type)!;
      gl.shaderSource(s, code);
      gl.compileShader(s);
      return s;
    };
    const prog = gl.createProgram()!;
    gl.attachShader(prog, sh(gl.VERTEX_SHADER, VERT));
    gl.attachShader(prog, sh(gl.FRAGMENT_SHADER, FRAG));
    gl.linkProgram(prog);
    gl.useProgram(prog);
    gl.bindBuffer(gl.ARRAY_BUFFER, gl.createBuffer());
    gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
    const loc = gl.getAttribLocation(prog, 'p');
    gl.enableVertexAttribArray(loc);
    gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
    const u = (n: string) => gl.getUniformLocation(prog, n);

    const draw = () => {
      raf = 0;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      const w = Math.round(c.clientWidth * dpr);
      const h = Math.round(c.clientHeight * dpr);
      if (c.width !== w || c.height !== h) {
        c.width = w;
        c.height = h;
      }
      gl.viewport(0, 0, w, h);
      gl.uniform1f(u('yaw'), view.yaw);
      gl.uniform1f(u('pitch'), view.pitch);
      gl.uniform1f(u('fov'), view.fov);
      gl.uniform1f(u('aspect'), w / Math.max(h, 1));
      gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
    };
    const redraw = () => {
      if (!raf && !disposed) raf = requestAnimationFrame(draw);
    };

    const img = new Image();
    img.crossOrigin = 'anonymous';
    img.onload = () => {
      if (disposed) return;
      try {
        // A photo too large for the GPU is scaled down first.
        const max = gl.getParameter(gl.MAX_TEXTURE_SIZE) as number;
        let source: TexImageSource = img;
        if (img.naturalWidth > max) {
          const k = max / img.naturalWidth;
          const cv = document.createElement('canvas');
          cv.width = max;
          cv.height = Math.round(img.naturalHeight * k);
          cv.getContext('2d')!.drawImage(img, 0, 0, cv.width, cv.height);
          source = cv;
        }
        gl.bindTexture(gl.TEXTURE_2D, gl.createTexture());
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
        gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
        gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGB, gl.RGB, gl.UNSIGNED_BYTE, source);
        if (gl.getError() !== gl.NO_ERROR) throw new Error('texture');
        setLoading(false);
        redraw();
      } catch {
        setFlat(true);
      }
    };
    img.onerror = () => !disposed && setFlat(true);
    img.src = src;

    // Drag with one pointer, pinch with two.
    const pts = new Map<number, {x: number; y: number}>();
    let pinch = 0;
    const clampPitch = (p: number) => Math.max(-1.5, Math.min(1.5, p));
    const zoom = (f: number) => {
      view.fov = Math.max(0.4, Math.min(2.2, view.fov * f));
      redraw();
    };
    const down = (e: PointerEvent) => {
      c.setPointerCapture(e.pointerId);
      pts.set(e.pointerId, {x: e.clientX, y: e.clientY});
    };
    const move = (e: PointerEvent) => {
      const prev = pts.get(e.pointerId);
      if (!prev) return;
      pts.set(e.pointerId, {x: e.clientX, y: e.clientY});
      if (pts.size === 2) {
        const [a, b] = [...pts.values()];
        const dist = Math.hypot(a.x - b.x, a.y - b.y);
        if (pinch) zoom(pinch / dist);
        pinch = dist;
        return;
      }
      const k = view.fov / c.clientHeight;
      view.yaw -= (e.clientX - prev.x) * k;
      view.pitch = clampPitch(view.pitch + (e.clientY - prev.y) * k);
      redraw();
    };
    const up = (e: PointerEvent) => {
      pts.delete(e.pointerId);
      pinch = 0;
    };
    const wheel = (e: WheelEvent) => {
      e.preventDefault();
      zoom(Math.exp(e.deltaY * 0.001));
    };
    c.addEventListener('pointerdown', down);
    c.addEventListener('pointermove', move);
    c.addEventListener('pointerup', up);
    c.addEventListener('pointercancel', up);
    c.addEventListener('wheel', wheel, {passive: false});
    const ro = new ResizeObserver(redraw);
    ro.observe(c);
    return () => {
      disposed = true;
      if (raf) cancelAnimationFrame(raf);
      ro.disconnect();
      c.removeEventListener('pointerdown', down);
      c.removeEventListener('pointermove', move);
      c.removeEventListener('pointerup', up);
      c.removeEventListener('pointercancel', up);
      c.removeEventListener('wheel', wheel);
      gl.getExtension('WEBGL_lose_context')?.loseContext();
    };
  }, [src]);

  if (flat) {
    return (
      <VStack gap={2}>
        <Banner
          status="info"
          title="无法以 360° 方式打开，已按平面图显示，可左右滑动查看"
          description="要用 360° 查看，图片所在的存储需要允许跨域访问（CORS）。"
        />
        <ScrollableArea axis="inline" label="全景图" width="100%">
          <img src={src} alt="全景图" style={{height: '60dvh', width: 'auto', maxWidth: 'none', display: 'block'}} />
        </ScrollableArea>
      </VStack>
    );
  }
  return (
    <VStack gap={1}>
      <canvas ref={canvas} style={{...fill, touchAction: 'none', cursor: 'grab'}} />
      <Text type="supporting" color="secondary">
        {loading ? '正在加载全景图…' : '拖动查看四周，双指或滚轮缩放'}
      </Text>
    </VStack>
  );
}
