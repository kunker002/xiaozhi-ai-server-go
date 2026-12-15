// Phone sensors (location, attitude, compass, motion) exposed to the agent as
// device MCP tools. The browser answers the server's JSON-RPC requests over the
// same WebSocket a xiaozhi device would use ({"type":"mcp","payload":{...}}).
//
// Sharing is off until the user turns it on in the talk page. Turning it on runs
// inside a tap, which iOS requires before it hands out orientation and motion.

type Orientation = {
  alpha: number | null;
  beta: number | null;
  gamma: number | null;
  absolute: boolean;
  heading: number | null;
  headingAccuracy: number | null;
  at: number;
};
type Vec = {x: number | null; y: number | null; z: number | null};
type Motion = {
  acceleration: Vec | null;
  accelerationIncludingGravity: Vec | null;
  rotationRate: {alpha: number | null; beta: number | null; gamma: number | null} | null;
  interval: number;
  at: number;
};

type RPC = {jsonrpc?: string; id?: number | string; method?: string; params?: Record<string, unknown>};

const STORAGE_KEY = 'xz-sensors-enabled';

// iOS Safari only: permission APIs and the compass heading.
type PermissionFn = {requestPermission?: () => Promise<'granted' | 'denied'>};
type IOSOrientationEvent = DeviceOrientationEvent & {webkitCompassHeading?: number; webkitCompassAccuracy?: number};

const round = (v: number | null | undefined, digits = 1) =>
  v == null || Number.isNaN(v) ? null : Math.round(v * 10 ** digits) / 10 ** digits;

const DIRECTIONS = ['北', '东北', '东', '东南', '南', '西南', '西', '西北'];
const directionName = (deg: number) => DIRECTIONS[Math.round(deg / 45) % 8];

const sleep = (ms: number) => new Promise(r => setTimeout(r, ms));

export class PhoneSensors {
  private orientation: Orientation | null = null;
  private motion: Motion | null = null;
  private position: GeolocationPosition | null = null;
  private positionError = '';
  private watchId: number | null = null;
  private listening = false;
  private sawAbsolute = false;
  private _enabled = localStorage.getItem(STORAGE_KEY) === '1';

  constructor(private onChange: () => void = () => {}) {
    if (this._enabled) this.startListeners();
  }

  get enabled() {
    return this._enabled;
  }

  /** Must be called from a tap: iOS asks for orientation and motion access only then. */
  async enable(): Promise<string[]> {
    const problems: string[] = [];
    if (!window.isSecureContext) problems.push('页面不是 https 打开，浏览器不提供位置和姿态数据');
    const ask = (api: PermissionFn | undefined) =>
      api?.requestPermission ? api.requestPermission() : Promise.resolve('granted' as const);
    // Start both requests before any await so they stay inside the tap.
    const results = await Promise.allSettled([
      ask(window.DeviceOrientationEvent as unknown as PermissionFn | undefined),
      ask(window.DeviceMotionEvent as unknown as PermissionFn | undefined),
    ]);
    if (results.some(r => r.status === 'rejected' || r.value !== 'granted')) {
      problems.push('没有获得手机姿态和罗盘权限');
    }
    this._enabled = true;
    localStorage.setItem(STORAGE_KEY, '1');
    this.startListeners();
    // Ask for location now so the prompt appears while the user is looking.
    if ('geolocation' in navigator) {
      try {
        await this.readPosition(10000);
      } catch (e) {
        problems.push(e instanceof Error ? e.message : String(e));
      }
    } else {
      problems.push('浏览器不支持定位');
    }
    this.onChange();
    return problems;
  }

  disable() {
    this._enabled = false;
    localStorage.removeItem(STORAGE_KEY);
    this.stopListeners();
    this.orientation = this.motion = this.position = null;
    this.onChange();
  }

  private onOrientation = (e: DeviceOrientationEvent) => {
    const ios = e as IOSOrientationEvent;
    // Prefer the absolute (north-referenced) stream when the browser has one.
    if (e.type === 'deviceorientationabsolute') this.sawAbsolute = true;
    else if (this.sawAbsolute && ios.webkitCompassHeading == null) return;
    let heading: number | null = null;
    let accuracy: number | null = null;
    if (ios.webkitCompassHeading != null && ios.webkitCompassHeading >= 0) {
      heading = ios.webkitCompassHeading;
      accuracy = ios.webkitCompassAccuracy ?? null;
    } else if ((e.absolute || e.type === 'deviceorientationabsolute') && e.alpha != null) {
      heading = (360 - e.alpha) % 360;
    }
    this.orientation = {
      alpha: e.alpha,
      beta: e.beta,
      gamma: e.gamma,
      absolute: heading != null,
      heading,
      headingAccuracy: accuracy,
      at: Date.now(),
    };
  };

  private onMotion = (e: DeviceMotionEvent) => {
    const vec = (v: DeviceMotionEventAcceleration | null): Vec | null => (v ? {x: v.x, y: v.y, z: v.z} : null);
    this.motion = {
      acceleration: vec(e.acceleration),
      accelerationIncludingGravity: vec(e.accelerationIncludingGravity),
      rotationRate: e.rotationRate
        ? {alpha: e.rotationRate.alpha, beta: e.rotationRate.beta, gamma: e.rotationRate.gamma}
        : null,
      interval: e.interval,
      at: Date.now(),
    };
  };

  private startListeners() {
    if (this.listening) return;
    this.listening = true;
    window.addEventListener('deviceorientationabsolute', this.onOrientation as EventListener);
    window.addEventListener('deviceorientation', this.onOrientation);
    window.addEventListener('devicemotion', this.onMotion);
    if ('geolocation' in navigator && this.watchId == null) {
      this.watchId = navigator.geolocation.watchPosition(
        p => {
          this.position = p;
          this.positionError = '';
        },
        e => (this.positionError = geoError(e)),
        {enableHighAccuracy: true, maximumAge: 5000},
      );
    }
  }

  private stopListeners() {
    this.listening = false;
    window.removeEventListener('deviceorientationabsolute', this.onOrientation as EventListener);
    window.removeEventListener('deviceorientation', this.onOrientation);
    window.removeEventListener('devicemotion', this.onMotion);
    if (this.watchId != null) navigator.geolocation.clearWatch(this.watchId);
    this.watchId = null;
  }

  private readPosition(timeout: number): Promise<GeolocationPosition> {
    if (this.position && Date.now() - this.position.timestamp < 10000) return Promise.resolve(this.position);
    return new Promise((resolve, reject) => {
      navigator.geolocation.getCurrentPosition(
        p => {
          this.position = p;
          resolve(p);
        },
        e => reject(new Error(geoError(e))),
        {enableHighAccuracy: true, timeout, maximumAge: 5000},
      );
    });
  }

  /** Waits briefly for the first reading after the listeners start. */
  private async waitFor<T>(get: () => T | null, ms = 1500): Promise<T | null> {
    for (let t = 0; t < ms; t += 100) {
      const v = get();
      if (v) return v;
      await sleep(100);
    }
    return get();
  }

  private ensureEnabled() {
    if (!this._enabled) {
      throw new Error('用户还没有开启传感器共享。请让用户在对讲页右上角菜单里点「开启位置和姿态」。');
    }
    this.startListeners();
  }

  private async getLocation() {
    this.ensureEnabled();
    if (!window.isSecureContext) throw new Error('页面不是用 https 打开的，浏览器不提供定位');
    if (!('geolocation' in navigator)) throw new Error('浏览器不支持定位');
    const p = await this.readPosition(10000);
    const c = p.coords;
    return {
      latitude: round(c.latitude, 7),
      longitude: round(c.longitude, 7),
      coordinate_system: 'WGS84',
      accuracy_m: round(c.accuracy),
      altitude_m: round(c.altitude),
      altitude_accuracy_m: round(c.altitudeAccuracy),
      course_deg: round(c.heading),
      speed_mps: round(c.speed, 2),
      age_s: round((Date.now() - p.timestamp) / 1000),
    };
  }

  private async getOrientation() {
    this.ensureEnabled();
    const o = await this.waitFor(() => (this.orientation && Date.now() - this.orientation.at < 5000 ? this.orientation : null));
    if (!o) {
      throw new Error(
        '读不到手机姿态。可能手机没有陀螺仪、页面不是 https，或在 iPhone 上没授权；请让用户在菜单里重新点「开启位置和姿态」。',
      );
    }
    const heading = round(o.heading);
    return {
      compass_heading_deg: heading,
      compass_direction: heading == null ? null : directionName(heading),
      compass_accuracy_deg: round(o.headingAccuracy),
      compass_note: heading == null ? '这台手机或浏览器不提供指北的罗盘朝向' : '手机顶部指向的方位，0 为正北，顺时针增加（竖屏时）',
      pitch_deg: round(o.beta),
      roll_deg: round(o.gamma),
      alpha_deg: round(o.alpha),
      attitude_note: 'pitch 为前后倾斜（平放为 0，竖起朝向自己为 90），roll 为左右倾斜（-90 到 90，右侧向下为正）',
      screen_orientation: screen.orientation?.type ?? null,
    };
  }

  private async getMotion() {
    this.ensureEnabled();
    const m = await this.waitFor(() => (this.motion && Date.now() - this.motion.at < 5000 ? this.motion : null));
    if (!m) throw new Error('读不到加速度数据。可能手机不支持、页面不是 https，或在 iPhone 上没授权。');
    const v = (x: Vec | null) => (x ? {x: round(x.x, 2), y: round(x.y, 2), z: round(x.z, 2)} : null);
    const a = m.acceleration;
    const mag = a && a.x != null && a.y != null && a.z != null ? Math.hypot(a.x, a.y, a.z) : null;
    return {
      acceleration_mps2: v(m.acceleration),
      acceleration_with_gravity_mps2: v(m.accelerationIncludingGravity),
      rotation_rate_dps: m.rotationRate
        ? {alpha: round(m.rotationRate.alpha), beta: round(m.rotationRate.beta), gamma: round(m.rotationRate.gamma)}
        : null,
      linear_acceleration_magnitude_mps2: round(mag, 2),
      state: mag == null ? null : mag < 0.3 ? '基本静止' : mag < 2 ? '轻微晃动或走动' : '剧烈运动',
    };
  }

  private tools = [
    {
      name: 'self.phone.get_location',
      description:
        '读取用户手机当前的 GPS 位置：经纬度（WGS84）、精度、海拔、移动方向和速度。用户问“我在哪”、让无人机或设备“飞到/来我这里”、问附近的东西时使用。',
      inputSchema: {type: 'object', properties: {}},
      run: () => this.getLocation(),
    },
    {
      name: 'self.phone.get_orientation',
      description:
        '读取用户手机的姿态和罗盘：手机顶部朝向的方位角（0 为正北）、方向名称、俯仰角和横滚角。用户问“我面朝哪个方向”、“前面是什么”、或要按手机指的方向行动时使用。',
      inputSchema: {type: 'object', properties: {}},
      run: () => this.getOrientation(),
    },
    {
      name: 'self.phone.get_motion',
      description: '读取用户手机的加速度计和陀螺仪数据，判断手机是静止、走动还是在剧烈运动。',
      inputSchema: {type: 'object', properties: {}},
      run: () => this.getMotion(),
    },
  ];

  /** Answers one JSON-RPC message from the server; returns the reply payload, or null for notifications. */
  async handle(msg: RPC): Promise<unknown | null> {
    if (msg.id == null) return null;
    const reply = (result: unknown) => ({jsonrpc: '2.0', id: msg.id, result});
    switch (msg.method) {
      case 'initialize':
        return reply({
          protocolVersion: '2024-11-05',
          capabilities: {tools: {}},
          serverInfo: {name: 'xiaozhi-phone', version: '1.0.0'},
        });
      case 'tools/list':
        return reply({tools: this.tools.map(({name, description, inputSchema}) => ({name, description, inputSchema}))});
      case 'tools/call': {
        const tool = this.tools.find(t => t.name === msg.params?.name);
        if (!tool) return {jsonrpc: '2.0', id: msg.id, error: {code: -32601, message: `未知工具 ${String(msg.params?.name)}`}};
        try {
          const data = await tool.run();
          return reply({content: [{type: 'text', text: JSON.stringify(data)}], isError: false});
        } catch (e) {
          return reply({content: [{type: 'text', text: e instanceof Error ? e.message : String(e)}], isError: true});
        }
      }
      case 'ping':
        return reply({});
      default:
        return {jsonrpc: '2.0', id: msg.id, error: {code: -32601, message: `不支持 ${String(msg.method)}`}};
    }
  }
}

function geoError(e: GeolocationPositionError) {
  switch (e.code) {
    case e.PERMISSION_DENIED:
      return '用户没有允许本网站使用位置，需要在浏览器设置里允许';
    case e.POSITION_UNAVAILABLE:
      return '暂时定不到位置（可能在室内或没开定位服务）';
    case e.TIMEOUT:
      return '定位超时，请到开阔处再试';
    default:
      return e.message || '定位失败';
  }
}
