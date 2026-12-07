// 桌面端远控域（screen.* JSON-RPC + WS 二进制 H.264 帧）。
import type {
  ScreenInputParams,
  ScreenMonitorsResult,
  ScreenSource,
  ScreenState,
} from "../../shared/types";
import type { WsConnection } from "./connection";

export class ScreenDomain implements ScreenSource {
  private readonly stateListeners = new Set<(state: ScreenState) => void>();

  constructor(private readonly conn: WsConnection) {
    this.conn.onEventSideEffect((method, params) => {
      if (method !== "screen.changed") return;
      const st = (params ?? { active: false }) as ScreenState;
      for (const fn of this.stateListeners) fn(st);
    });
  }

  async monitors(): Promise<ScreenMonitorsResult> {
    const r = (await this.conn.call("screen.monitors")) as ScreenMonitorsResult | null;
    return {
      monitors: Array.isArray(r?.monitors) ? r.monitors : [],
      shell_online: Boolean(r?.shell_online),
    };
  }

  async state(): Promise<ScreenState> {
    const r = (await this.conn.call("screen.state")) as ScreenState | null;
    return r ?? { active: false };
  }

  async start(params: { monitor?: number; quality?: string; fps?: number }): Promise<ScreenState> {
    const body: Record<string, unknown> = {};
    if (params.monitor !== undefined) body.monitor = params.monitor;
    if (params.quality) body.quality = params.quality;
    if (params.fps !== undefined) body.fps = params.fps;
    const r = (await this.conn.call("screen.start", body)) as ScreenState | null;
    return r ?? { active: false };
  }

  async stop(): Promise<ScreenState> {
    const r = (await this.conn.call("screen.stop")) as ScreenState | null;
    return r ?? { active: false };
  }

  async sendInput(params: ScreenInputParams): Promise<void> {
    // 高频光标移动走无回执 JSON-RPC 通知，避免 pending map 堆积与 RTT 抖动；
    // 点击、按键、滚轮等离散事件走 call，让控制未开启等错误能立刻反馈给用户。
    if (params.type === "move") {
      this.conn.notify("screen.input", params);
      return;
    }
    await this.conn.call("screen.input", params);
  }

  onStateChanged(listener: (state: ScreenState) => void): () => void {
    this.stateListeners.add(listener);
    return () => {
      this.stateListeners.delete(listener);
    };
  }

  onBinaryFrame(listener: (buf: ArrayBuffer) => void): () => void {
    return this.conn.onBinaryFrame(listener);
  }

  connected(): boolean {
    return this.conn.isConnected;
  }
}
