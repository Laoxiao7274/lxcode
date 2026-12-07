// 投屏域（对齐 internal/protocol/screen.go）。
//
// 桌面端远控（WebCodecs 播放 + 键鼠控制）与安卓 App 共用同一套协议类型；
// 同时 golden.json 的 screen 域样本经 frontend/tests/protocol-golden.test.mjs
// 做键声明校验，后端与前端强制同步。

/** 单个显示器（screen.monitors 的 monitors[] 项；对齐 protocol.ScreenMonitor）。 */
export interface ScreenMonitor {
  id: number;
  name: string;
  primary: boolean;
  width: number;
  height: number;
  attached: boolean;
}

/** 显示器枚举（screen.monitors 应答；对齐 protocol.ScreenMonitorsResult）。 */
export interface ScreenMonitorsResult {
  monitors: ScreenMonitor[];
  shell_online: boolean;
}

/** 投屏状态（screen.start/screen.state 应答与 screen.changed 事件载荷；
 *  对齐 protocol.ScreenState）。除 active 外全部 omitempty——缺席 = 未知/未设，
 *  不发 0 冒充。 */
export interface ScreenState {
  active: boolean;
  monitor?: number;
  quality?: string;
  /** 实际执行帧率（壳上报；0/缺席 = 老壳或未知——按 30 对待）。 */
  fps?: number;
  encoder?: string;
  width?: number;
  height?: number;
  /** 壳侧兼容模式捕获中（主捕获路径失败后的回落；缺席 = 老壳未上报）。 */
  fallback_active?: boolean;
  /** 最近一次失败的人话原因（active=false 时可能非空）。 */
  error?: string;
  receiver?: string;
}

/** 一次输入事件（screen.input 参数；对齐 protocol.ScreenInputParams——
 *  触屏/键鼠语义并集，按 type 取用相应字段）。 */
export interface ScreenInputParams {
  type: string;
  x?: number;
  y?: number;
  button?: string;
  dx?: number;
  dy?: number;
  key?: string;
  modifiers?: string[];
  text?: string;
  monitor?: number;
}

/** 桌面端远控数据源（screen.* JSON-RPC + WS 二进制视频帧）。 */
export interface ScreenSource {
  monitors(): Promise<ScreenMonitorsResult>;
  state(): Promise<ScreenState>;
  start(params: { monitor?: number; quality?: string; fps?: number }): Promise<ScreenState>;
  stop(): Promise<ScreenState>;
  sendInput(params: ScreenInputParams): Promise<void>;
  onStateChanged(listener: (state: ScreenState) => void): () => void;
  onBinaryFrame(listener: (buf: ArrayBuffer) => void): () => void;
  connected(): boolean;
}
