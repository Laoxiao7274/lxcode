// 桌面端 H.264 WebCodecs 解码与 Canvas 渲染器。
// 帧格式严格对齐 internal/protocol/screen.go：13 字节大端 FrameHeader + Annex B H.264 AU。

export const FRAME_HEADER_SIZE = 13;
export const FRAME_VERSION_1 = 1;
export const FRAME_FLAG_KEYFRAME = 0x01;
export const FRAME_FLAG_STOP = 0x02;

export interface ParsedScreenFrame {
  version: number;
  flags: number;
  isKeyframe: boolean;
  isStop: boolean;
  payloadLength: number;
  timestampMs: number;
  payload: Uint8Array;
  stopReason?: string;
}

/** 解析单个 13 字节 FrameHeader + 载荷；非法或截断返回 null。 */
export function parseFrameHeader(buf: ArrayBuffer | Uint8Array): ParsedScreenFrame | null {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  if (bytes.byteLength < FRAME_HEADER_SIZE) return null;
  const version = bytes[0];
  if (version !== FRAME_VERSION_1) return null;
  const flags = bytes[1];
  const payloadLength = (bytes[2] << 16) | (bytes[3] << 8) | bytes[4];
  if (bytes.byteLength < FRAME_HEADER_SIZE + payloadLength) return null;

  // 64 位大端毫秒时间戳（JS 安全整数范围覆盖 >28 万年毫秒值）
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const hi = view.getUint32(5, false);
  const lo = view.getUint32(9, false);
  const timestampMs = hi * 4294967296 + lo;

  const payload = bytes.subarray(FRAME_HEADER_SIZE, FRAME_HEADER_SIZE + payloadLength);
  const isKeyframe = (flags & FRAME_FLAG_KEYFRAME) !== 0;
  const isStop = (flags & FRAME_FLAG_STOP) !== 0;
  let stopReason: string | undefined;
  if (isStop && payload.byteLength > 0) {
    stopReason = new TextDecoder().decode(payload);
  }
  return { version, flags, isKeyframe, isStop, payloadLength, timestampMs, payload, stopReason };
}

export interface AnnexBNal {
  type: number;
  /** 含起始码（00 00 01 或 00 00 00 01）的完整切片。 */
  withStartCode: Uint8Array;
  /** 不含起始码的 NAL 载荷（首字节为 NAL header）。 */
  body: Uint8Array;
}

/** 扫描 Annex B 字节流中的全部 NAL 单元。 */
export function splitAnnexBNals(data: Uint8Array): AnnexBNal[] {
  const starts: { startCodeOffset: number; bodyOffset: number }[] = [];
  const n = data.byteLength;
  let i = 0;
  while (i + 2 < n) {
    if (data[i] === 0 && data[i + 1] === 0) {
      if (data[i + 2] === 1) {
        starts.push({ startCodeOffset: i, bodyOffset: i + 3 });
        i += 3;
        continue;
      }
      if (i + 3 < n && data[i + 2] === 0 && data[i + 3] === 1) {
        starts.push({ startCodeOffset: i, bodyOffset: i + 4 });
        i += 4;
        continue;
      }
    }
    i++;
  }
  const out: AnnexBNal[] = [];
  for (let idx = 0; idx < starts.length; idx++) {
    const cur = starts[idx];
    const end = idx + 1 < starts.length ? starts[idx + 1].startCodeOffset : n;
    if (cur.bodyOffset >= end) continue;
    const body = data.subarray(cur.bodyOffset, end);
    out.push({
      type: body[0] & 0x1f,
      withStartCode: data.subarray(cur.startCodeOffset, end),
      body,
    });
  }
  return out;
}

/** 从 Annex B 数据提取 SPS (type=7)、PPS (type=8) 以及是否含 IDR (type=5)。 */
export function extractSpsPps(data: Uint8Array): {
  sps: Uint8Array | null;
  pps: Uint8Array | null;
  hasIdr: boolean;
} {
  let sps: Uint8Array | null = null;
  let pps: Uint8Array | null = null;
  let hasIdr = false;
  for (const nal of splitAnnexBNals(data)) {
    if (nal.type === 7 && !sps) sps = nal.body;
    else if (nal.type === 8 && !pps) pps = nal.body;
    else if (nal.type === 5) hasIdr = true;
  }
  return { sps, pps, hasIdr };
}

/** 由 SPS body（含 NAL header 首字节）构造 WebCodecs `avc1.PPCCLL` 编解码器字符串。 */
export function spsToCodecString(sps: Uint8Array): string {
  if (sps.byteLength < 4) return "avc1.42e01f";
  const hex = (v: number) => v.toString(16).padStart(2, "0");
  return `avc1.${hex(sps[1])}${hex(sps[2])}${hex(sps[3])}`;
}

function bytesEqual(a: Uint8Array | null, b: Uint8Array | null): boolean {
  if (!a || !b || a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function concatWithAnnexBPrefix(parts: Uint8Array[]): Uint8Array {
  let total = 0;
  for (const p of parts) total += p.byteLength;
  const out = new Uint8Array(total);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.byteLength;
  }
  return out;
}

export interface DecoderCallbacks {
  onFrameRendered?: (width: number, height: number) => void;
  onStopFrame?: (reason: string) => void;
  onError?: (message: string) => void;
}

/**
 * WebCodecs Annex B H.264 解码器：
 * - 不传 `description`，Chromium WebCodecs 直接接收 Annex B 流（与 Go/Shell 零重打包对齐）；
 * - 维护 KeyframeGate（配置前/出错后丢弃非关键帧，等下一个 IDR+SPS/PPS）；
 * - SPS 变化（切显示器/切清晰度）时自动重新配置解码器；
 * - 硬件解码失败自动回落软件解码；
 * - 每次 output 回调内 try/finally 立即 `frame.close()`，绝不泄漏 GPU 帧缓冲。
 */
export class RemoteVideoDecoder {
  private decoder: VideoDecoder | null = null;
  private canvas: HTMLCanvasElement | null = null;
  private ctx: CanvasRenderingContext2D | null = null;
  private lastSps: Uint8Array | null = null;
  private lastPps: Uint8Array | null = null;
  private lastSpsWithStart: Uint8Array | null = null;
  private lastPpsWithStart: Uint8Array | null = null;
  private configuredCodec = "";
  private preferSoftware = false;
  private waitingKeyframe = true;
  private lastPtsUs = -1;
  private disposed = false;

  constructor(private readonly callbacks: DecoderCallbacks = {}) {}

  static isSupported(): boolean {
    return typeof VideoDecoder !== "undefined" && typeof EncodedVideoChunk !== "undefined";
  }

  attachCanvas(canvas: HTMLCanvasElement | null): void {
    this.canvas = canvas;
    this.ctx = canvas ? canvas.getContext("2d", { alpha: false }) : null;
  }

  /** 重置解码状态（停止/切屏/重连时调用），清空等待门以便下一个关键帧立即首帧出图。 */
  reset(clearCanvas = false): void {
    this.waitingKeyframe = true;
    this.lastPtsUs = -1;
    this.configuredCodec = "";
    this.lastSps = null;
    this.lastPps = null;
    this.lastSpsWithStart = null;
    this.lastPpsWithStart = null;
    this.closeDecoder();
    if (clearCanvas && this.canvas && this.ctx) {
      this.ctx.fillStyle = "#090b0f";
      this.ctx.fillRect(0, 0, this.canvas.width, this.canvas.height);
    }
  }

  dispose(): void {
    this.disposed = true;
    this.closeDecoder();
    this.canvas = null;
    this.ctx = null;
  }

  /** 喂入一帧 WS 二进制消息。 */
  pushBinary(buf: ArrayBuffer): void {
    if (this.disposed) return;
    const frame = parseFrameHeader(buf);
    if (!frame) return;
    if (frame.isStop) {
      this.waitingKeyframe = true;
      this.callbacks.onStopFrame?.(frame.stopReason ?? "");
      return;
    }
    if (frame.payload.byteLength === 0) return;

    const nals = splitAnnexBNals(frame.payload);
    let frameSps: Uint8Array | null = null;
    let frameSpsFull: Uint8Array | null = null;
    let framePps: Uint8Array | null = null;
    let framePpsFull: Uint8Array | null = null;
    let hasIdr = false;
    let hasNonConfigSlice = false;

    for (const nal of nals) {
      if (nal.type === 7) {
        frameSps = nal.body;
        frameSpsFull = nal.withStartCode;
      } else if (nal.type === 8) {
        framePps = nal.body;
        framePpsFull = nal.withStartCode;
      } else if (nal.type === 5) {
        hasIdr = true;
        hasNonConfigSlice = true;
      } else if (nal.type >= 1 && nal.type <= 4) {
        hasNonConfigSlice = true;
      }
    }

    const spsChanged = frameSps !== null && !bytesEqual(frameSps, this.lastSps);
    if (frameSps) {
      this.lastSps = new Uint8Array(frameSps);
      this.lastSpsWithStart = frameSpsFull ? new Uint8Array(frameSpsFull) : null;
    }
    if (framePps) {
      this.lastPps = new Uint8Array(framePps);
      this.lastPpsWithStart = framePpsFull ? new Uint8Array(framePpsFull) : null;
    }

    // 仅含 SPS/PPS 的参数包缓存后等待紧随其后的 IDR
    if (!hasNonConfigSlice) return;

    const isKey = frame.isKeyframe || hasIdr;
    if (this.waitingKeyframe && !isKey) {
      return;
    }

    // 首次配置或 SPS 参数变化时（切显示器/清晰度）重新配置解码器
    if (!this.decoder || this.decoder.state === "closed" || spsChanged) {
      if (!isKey) {
        this.waitingKeyframe = true;
        return;
      }
      const codec = this.lastSps ? spsToCodecString(this.lastSps) : "avc1.42e01f";
      if (!this.ensureConfigured(codec)) {
        return;
      }
    }

    if (!this.decoder || this.decoder.state !== "configured") return;

    // 轻度背压保护：解码队列堆积时跳过非关键帧，保持桌面操控低延迟
    if (!isKey && this.decoder.decodeQueueSize > 8) {
      return;
    }

    // 若关键帧未自带 SPS/PPS，从缓存补齐到帧前
    let chunkData = frame.payload;
    if (isKey && !frameSps && this.lastSpsWithStart && this.lastPpsWithStart) {
      chunkData = concatWithAnnexBPrefix([
        this.lastSpsWithStart,
        this.lastPpsWithStart,
        frame.payload,
      ]);
    }

    // 严格单调递增的微秒时间戳（规避重连/切屏时钟回退）
    const rawUs = Math.max(0, Math.round(frame.timestampMs * 1000));
    const tsUs = rawUs > this.lastPtsUs ? rawUs : this.lastPtsUs + 1;
    this.lastPtsUs = tsUs;

    try {
      const chunk = new EncodedVideoChunk({
        type: isKey ? "key" : "delta",
        timestamp: tsUs,
        data: chunkData,
      });
      this.decoder.decode(chunk);
      if (isKey) this.waitingKeyframe = false;
    } catch (err) {
      this.handleDecoderFailure(err instanceof Error ? err.message : String(err));
    }
  }

  private ensureConfigured(codec: string): boolean {
    if (!RemoteVideoDecoder.isSupported()) {
      this.callbacks.onError?.("当前运行环境不支持 WebCodecs H.264 硬件解码");
      return false;
    }
    this.closeDecoder();
    try {
      const dec = new VideoDecoder({
        output: (videoFrame) => {
          this.renderFrame(videoFrame);
        },
        error: (err) => {
          this.handleDecoderFailure(err?.message ?? "视频解码异常");
        },
      });
      dec.configure({
        codec,
        hardwareAcceleration: this.preferSoftware ? "prefer-software" : "prefer-hardware",
        optimizeForLatency: true,
      });
      this.decoder = dec;
      this.configuredCodec = codec;
      return true;
    } catch (err) {
      this.handleDecoderFailure(err instanceof Error ? err.message : String(err));
      return false;
    }
  }

  private handleDecoderFailure(message: string): void {
    this.closeDecoder();
    this.waitingKeyframe = true;
    if (!this.preferSoftware) {
      // 硬解失败自动回落软解，等下一关键帧恢复
      this.preferSoftware = true;
      return;
    }
    this.callbacks.onError?.(`视频解码失败: ${message}`);
  }

  private renderFrame(videoFrame: VideoFrame): void {
    try {
      if (this.disposed || !this.canvas || !this.ctx) return;
      const w = videoFrame.displayWidth || videoFrame.codedWidth;
      const h = videoFrame.displayHeight || videoFrame.codedHeight;
      if (w > 0 && h > 0) {
        if (this.canvas.width !== w || this.canvas.height !== h) {
          this.canvas.width = w;
          this.canvas.height = h;
        }
        this.ctx.drawImage(videoFrame, 0, 0, w, h);
        this.callbacks.onFrameRendered?.(w, h);
      }
    } finally {
      videoFrame.close();
    }
  }

  private closeDecoder(): void {
    const dec = this.decoder;
    this.decoder = null;
    if (!dec) return;
    try {
      if (dec.state !== "closed") dec.close();
    } catch {
      // ignore close errors
    }
  }

  get codec(): string {
    return this.configuredCodec;
  }
}
