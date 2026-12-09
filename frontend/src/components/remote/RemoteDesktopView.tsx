// 桌面端远程桌面控制视图：WebCodecs H.264 硬解播放 + 完整 PC 键鼠控制 +
// 显示器/画质/帧率切换 + 全屏 + 常用 PC 快捷组合键 + 实时状态 HUD。
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type {
  ScreenInputParams,
  ScreenMonitor,
  ScreenSource,
  ScreenState,
} from "../../shared/types";
import { Button } from "../form";
import { RemoteVideoDecoder } from "./webcodecs-decoder";
import {
  clientToNormalized,
  mapKeyboardEventToInput,
  mouseButtonName,
  QUICK_SHORTCUTS,
} from "./remote-input";

const QUALITY_OPTIONS = [
  { value: "low", label: "流畅 1.5M" },
  { value: "medium", label: "均衡 3M" },
  { value: "high", label: "高清 6M" },
  { value: "ultra", label: "无损 QP" },
] as const;

const FPS_OPTIONS = [30, 60, 120] as const;

/** 光标移动节流间隔（~60Hz），兼顾顺滑与带宽。 */
const MOVE_THROTTLE_MS = 16;

interface RemoteDesktopViewProps {
  screen: ScreenSource;
  hostName: string;
  hostAddr: string;
  /** 远程主机进入页面时自动发起投屏连接（默认 true）；本机自测可设为 false。 */
  autoStart?: boolean;
  /** 顶部左侧可选的返回/切换主机按钮。 */
  onBack?: () => void;
  backLabel?: string;
}

export function RemoteDesktopView({
  screen,
  hostName,
  hostAddr,
  autoStart = true,
  onBack,
  backLabel,
}: RemoteDesktopViewProps) {
  const stageRef = useRef<HTMLDivElement | null>(null);
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const decoderRef = useRef<RemoteVideoDecoder | null>(null);

  const [monitors, setMonitors] = useState<ScreenMonitor[]>([]);
  const [shellOnline, setShellOnline] = useState<boolean | null>(null);
  const [monitorId, setMonitorId] = useState<number>(0);
  const [quality, setQuality] = useState<string>("high");
  const [fps, setFps] = useState<number>(60);
  const [fitMode, setFitMode] = useState<"contain" | "cover">("contain");
  const [controlEnabled, setControlEnabled] = useState(true);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [isFullscreen, setIsFullscreen] = useState(false);

  const [screenState, setScreenState] = useState<ScreenState>({ active: false });
  const [phase, setPhase] = useState<"idle" | "connecting" | "streaming" | "error">("idle");
  const [errorMsg, setErrorMsg] = useState("");
  const [controlHint, setControlHint] = useState("");
  const [videoSize, setVideoSize] = useState<{ width: number; height: number }>({ width: 0, height: 0 });
  const [liveFps, setLiveFps] = useState(0);
  const [keyboardFocused, setKeyboardFocused] = useState(false);

  // 高频回调读取最新值用 ref，避免事件监听器频繁重绑
  const videoSizeRef = useRef(videoSize);
  videoSizeRef.current = videoSize;
  const monitorIdRef = useRef(monitorId);
  monitorIdRef.current = monitorId;
  const fitModeRef = useRef(fitMode);
  fitModeRef.current = fitMode;
  const controlEnabledRef = useRef(controlEnabled);
  controlEnabledRef.current = controlEnabled;
  const phaseRef = useRef(phase);
  phaseRef.current = phase;
  const startedByMeRef = useRef(false);
  const lastMoveAtRef = useRef(0);
  const canvasRectRef = useRef<DOMRect | null>(null);
  const fpsFramesRef = useRef(0);
  const fpsWindowStartRef = useRef(performance.now());
  const hintTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const showHint = useCallback((msg: string) => {
    setControlHint(msg);
    if (hintTimerRef.current) clearTimeout(hintTimerRef.current);
    hintTimerRef.current = setTimeout(() => setControlHint(""), 4500);
  }, []);

  useEffect(() => {
    return () => {
      if (hintTimerRef.current) clearTimeout(hintTimerRef.current);
    };
  }, []);

  // 初始化解码器 & 订阅二进制帧与状态广播
  useEffect(() => {
    const decoder = new RemoteVideoDecoder({
      onFrameRendered: (w, h) => {
        if (videoSizeRef.current.width !== w || videoSizeRef.current.height !== h) {
          setVideoSize({ width: w, height: h });
        }
        if (phaseRef.current !== "streaming") {
          setPhase("streaming");
          setErrorMsg("");
        }
        fpsFramesRef.current += 1;
        const now = performance.now();
        const elapsed = now - fpsWindowStartRef.current;
        if (elapsed >= 1000) {
          setLiveFps(Math.round((fpsFramesRef.current * 1000) / elapsed));
          fpsFramesRef.current = 0;
          fpsWindowStartRef.current = now;
        }
      },
      onStopFrame: (reason) => {
        setLiveFps(0);
        if (reason) {
          setPhase("error");
          setErrorMsg(reason);
        } else {
          setPhase("idle");
        }
      },
      onError: (msg) => {
        setPhase("error");
        setErrorMsg(msg);
      },
    });
    decoder.attachCanvas(canvasRef.current);
    decoderRef.current = decoder;

    const offBin = screen.onBinaryFrame((buf) => {
      if (document.hidden) return;
      decoder.pushBinary(buf);
    });
    const onVisibilityChange = () => {
      if (!document.hidden && phaseRef.current === "streaming") {
        // 从后台切回时重置解码参考帧状态，等下一关键帧无缝恢复，不堆后台积压帧
        decoder.reset(false);
      }
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    const offState = screen.onStateChanged((st) => {
      setScreenState(st);
      if (!st.active) {
        startedByMeRef.current = false;
        setLiveFps(0);
        decoder.reset(false);
        if (st.error) {
          setPhase("error");
          setErrorMsg(st.error);
        } else if (phaseRef.current === "streaming" || phaseRef.current === "connecting") {
          setPhase("idle");
        }
      }
    });

    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      offBin();
      offState();
      decoder.dispose();
      decoderRef.current = null;
      // 离开远控页面时主动停止本端发起的投屏，不让远端后台白跑编码
      if (startedByMeRef.current) {
        startedByMeRef.current = false;
        void screen.stop().catch(() => undefined);
      }
    };
  }, [screen]);

  const startStream = useCallback(
    async (opts?: { monitor?: number; quality?: string; fps?: number }) => {
      const m = opts?.monitor ?? monitorIdRef.current;
      const q = opts?.quality ?? quality;
      const f = opts?.fps ?? fps;
      if (!RemoteVideoDecoder.isSupported()) {
        setPhase("error");
        setErrorMsg("当前运行环境不支持 WebCodecs H.264 解码，请在桌面端 Lxcode 中使用。");
        return;
      }
      setErrorMsg("");
      setPhase("connecting");
      setLiveFps(0);
      fpsFramesRef.current = 0;
      fpsWindowStartRef.current = performance.now();
      decoderRef.current?.reset(false);
      try {
        const st = await screen.start({ monitor: m, quality: q, fps: f });
        setScreenState(st);
        startedByMeRef.current = true;
        if (!st.active && st.error) {
          startedByMeRef.current = false;
          setPhase("error");
          setErrorMsg(st.error);
        } else {
          // 自动把键盘焦点落到画面区，点完开始就能直接打字/操作
          stageRef.current?.focus();
        }
      } catch (err) {
        startedByMeRef.current = false;
        setPhase("error");
        setErrorMsg(err instanceof Error ? err.message : String(err));
      }
    },
    [screen, quality, fps],
  );

  const stopStream = useCallback(async () => {
    startedByMeRef.current = false;
    setLiveFps(0);
    decoderRef.current?.reset(true);
    setPhase("idle");
    setErrorMsg("");
    try {
      const st = await screen.stop();
      setScreenState(st);
    } catch (err) {
      showHint(err instanceof Error ? err.message : String(err));
    }
  }, [screen, showHint]);

  // 挂载时拉显示器列表 + 当前状态；远程主机默认自动开始投屏
  useEffect(() => {
    let alive = true;
    void (async () => {
      try {
        const [monRes, stRes] = await Promise.all([screen.monitors(), screen.state()]);
        if (!alive) return;
        setShellOnline(monRes.shell_online);
        setMonitors(monRes.monitors);
        setScreenState(stRes);
        const primary = monRes.monitors.find((m) => m.primary) ?? monRes.monitors[0];
        const initialMonitor = primary ? primary.id : 0;
        setMonitorId(initialMonitor);
        monitorIdRef.current = initialMonitor;

        if (!monRes.shell_online) {
          setPhase("error");
          setErrorMsg("目标电脑的桌面壳未在线，无法采集屏幕（请确认目标电脑已打开 Lxcode 桌面端）。");
          return;
        }
        if (autoStart) {
          void startStream({ monitor: initialMonitor });
        }
      } catch (err) {
        if (!alive) return;
        setPhase("error");
        setErrorMsg(err instanceof Error ? err.message : String(err));
      }
    })();
    return () => {
      alive = false;
    };
    // 仅在 screen 源或主机地址变更时重新初始化
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [screen, hostAddr, autoStart]);

  // 全屏状态同步
  useEffect(() => {
    const onFs = () => setIsFullscreen(Boolean(document.fullscreenElement));
    document.addEventListener("fullscreenchange", onFs);
    return () => document.removeEventListener("fullscreenchange", onFs);
  }, []);

  const toggleFullscreen = useCallback(async () => {
    try {
      if (document.fullscreenElement) {
        await document.exitFullscreen();
      } else {
        await stageRef.current?.parentElement?.requestFullscreen();
      }
    } catch {
      // ignore fullscreen errors
    }
  }, []);

  const sendInput = useCallback(
    (params: ScreenInputParams) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const payload: ScreenInputParams =
        params.monitor === undefined ? { ...params, monitor: monitorIdRef.current } : params;
      void screen.sendInput(payload).catch((err) => {
        const msg = err instanceof Error ? err.message : String(err);
        if (msg.includes("控制未开启")) {
          setControlEnabled(false);
          showHint("目标电脑未开启「允许远程操控」，已切为仅观看模式。");
        } else {
          showHint(msg);
        }
      });
    },
    [screen, showHint],
  );

  // 缓存 canvas 布局矩形，避免 60Hz pointermove 触发同步布局重排
  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const syncRect = () => {
      canvasRectRef.current = canvas.getBoundingClientRect();
    };
    syncRect();
    const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(syncRect) : null;
    ro?.observe(canvas);
    window.addEventListener("resize", syncRect);
    window.addEventListener("scroll", syncRect, true);
    document.addEventListener("fullscreenchange", syncRect);
    return () => {
      ro?.disconnect();
      window.removeEventListener("resize", syncRect);
      window.removeEventListener("scroll", syncRect, true);
      document.removeEventListener("fullscreenchange", syncRect);
    };
  }, []);

  // 鼠标坐标归一化 helper
  const normPos = useCallback((clientX: number, clientY: number) => {
    const canvas = canvasRef.current;
    if (!canvas) return null;
    const rect = canvasRectRef.current ?? canvas.getBoundingClientRect();
    canvasRectRef.current = rect;
    return clientToNormalized(
      clientX,
      clientY,
      rect,
      videoSizeRef.current.width,
      videoSizeRef.current.height,
      fitModeRef.current,
    );
  }, []);

  const handlePointerMove = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const now = performance.now();
      if (now - lastMoveAtRef.current < MOVE_THROTTLE_MS) return;
      lastMoveAtRef.current = now;
      const pos = normPos(e.clientX, e.clientY);
      if (!pos) return;
      sendInput({ type: "move", x: pos.x, y: pos.y });
    },
    [normPos, sendInput],
  );

  const handlePointerDown = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      stageRef.current?.focus();
      setShortcutsOpen(false);
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const btn = mouseButtonName(e.button);
      if (!btn) return;
      const pos = normPos(e.clientX, e.clientY);
      if (!pos) return;
      e.preventDefault();
      e.currentTarget.setPointerCapture?.(e.pointerId);
      sendInput({ type: "down", x: pos.x, y: pos.y, button: btn });
    },
    [normPos, sendInput],
  );

  const handlePointerUp = useCallback(
    (e: React.PointerEvent<HTMLCanvasElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const btn = mouseButtonName(e.button);
      if (!btn) return;
      const pos = normPos(e.clientX, e.clientY);
      if (!pos) return;
      e.preventDefault();
      if (e.currentTarget.hasPointerCapture?.(e.pointerId)) {
        e.currentTarget.releasePointerCapture(e.pointerId);
      }
      sendInput({ type: "up", x: pos.x, y: pos.y, button: btn });
    },
    [normPos, sendInput],
  );

  const handleWheel = useCallback(
    (e: React.WheelEvent<HTMLCanvasElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      e.preventDefault();
      // 滚轮方向与 Windows WHEEL_DELTA 对齐：向下滚（deltaY > 0）→ dy 负值
      const dy = e.deltaY === 0 ? 0 : Math.max(-6, Math.min(6, Math.round(-e.deltaY / 40) || (e.deltaY > 0 ? -1 : 1)));
      const dx = e.deltaX === 0 ? 0 : Math.max(-6, Math.min(6, Math.round(e.deltaX / 40) || (e.deltaX > 0 ? 1 : -1)));
      if (dx === 0 && dy === 0) return;
      sendInput({ type: "scroll", dx, dy });
    },
    [sendInput],
  );

  const handlePaste = useCallback(
    (e: React.ClipboardEvent<HTMLDivElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const text = e.clipboardData?.getData("text/plain");
      if (!text) return;
      e.preventDefault();
      e.stopPropagation();
      sendInput({ type: "char", text });
    },
    [sendInput],
  );

  const handleCompositionEnd = useCallback(
    (e: React.CompositionEvent<HTMLDivElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      const text = e.data;
      if (!text) return;
      sendInput({ type: "char", text });
    },
    [sendInput],
  );

  const handleKeyDown = useCallback(
    (e: React.KeyboardEvent<HTMLDivElement>) => {
      if (!controlEnabledRef.current || phaseRef.current !== "streaming") return;
      // F11 留给全屏切换快捷键
      if (e.key === "F11") {
        e.preventDefault();
        void toggleFullscreen();
        return;
      }
      const mapped = mapKeyboardEventToInput(e.nativeEvent, monitorIdRef.current);
      if (!mapped) return;
      e.preventDefault();
      e.stopPropagation();
      sendInput(mapped);
    },
    [sendInput, toggleFullscreen],
  );

  const handleChangeMonitor = (nextId: number) => {
    setMonitorId(nextId);
    monitorIdRef.current = nextId;
    if (phase === "streaming" || phase === "connecting") {
      void startStream({ monitor: nextId });
    }
  };

  const handleChangeQuality = (nextQ: string) => {
    setQuality(nextQ);
    if (phase === "streaming" || phase === "connecting") {
      void startStream({ quality: nextQ });
    }
  };

  const handleChangeFps = (nextFps: number) => {
    setFps(nextFps);
    if (phase === "streaming" || phase === "connecting") {
      void startStream({ fps: nextFps });
    }
  };

  const statsText = useMemo(() => {
    const parts: string[] = [];
    if (videoSize.width > 0 && videoSize.height > 0) {
      parts.push(`${videoSize.width}×${videoSize.height}`);
    }
    if (liveFps > 0) parts.push(`${liveFps} fps`);
    if (screenState.encoder) parts.push(screenState.encoder);
    if (screenState.fallback_active) parts.push("兼容模式");
    return parts.join(" · ");
  }, [videoSize, liveFps, screenState.encoder, screenState.fallback_active]);

  const statusDotClass =
    phase === "streaming"
      ? "live"
      : phase === "connecting"
        ? "warn"
        : phase === "error"
          ? "err"
          : "";

  return (
    <div className={"rd-shell" + (isFullscreen ? " fullscreen" : "")}>
      <div className="rd-toolbar">
        <div className="rd-toolbar-left">
          {onBack && (
            <Button onClick={onBack} title={backLabel ?? "返回"}>
              ← {backLabel ?? "返回"}
            </Button>
          )}
          <div className="rd-host-badge">
            <span className={"rd-status-dot " + statusDotClass} aria-hidden />
            <span className="rd-host-name" title={hostAddr}>{hostName}</span>
          </div>
          {statsText && <span className="rd-stats mono">{statsText}</span>}
        </div>

        <div className="rd-toolbar-right">
          {monitors.length > 0 && (
            <select
              className="rd-select"
              aria-label="选择显示器"
              value={monitorId}
              onChange={(e) => handleChangeMonitor(Number(e.target.value))}
            >
              {monitors.map((m) => (
                <option key={m.id} value={m.id}>
                  {m.primary ? `主屏 · ${m.name}` : m.name} ({m.width}×{m.height})
                </option>
              ))}
            </select>
          )}

          <select
            className="rd-select"
            aria-label="画面质量"
            value={quality}
            onChange={(e) => handleChangeQuality(e.target.value)}
          >
            {QUALITY_OPTIONS.map((o) => (
              <option key={o.value} value={o.value}>{o.label}</option>
            ))}
          </select>

          <select
            className="rd-select"
            aria-label="帧率"
            value={fps}
            onChange={(e) => handleChangeFps(Number(e.target.value))}
          >
            {FPS_OPTIONS.map((f) => (
              <option key={f} value={f}>{f} fps</option>
            ))}
          </select>

          <button
            type="button"
            className={"rd-chip" + (controlEnabled ? " on" : "")}
            title={controlEnabled ? "已开启键鼠控制（点击切为仅观看）" : "当前仅观看（点击开启键鼠控制）"}
            onClick={() => setControlEnabled((v) => !v)}
          >
            {controlEnabled ? "操控中" : "仅观看"}
          </button>

          <div className="rd-shortcuts-wrap">
            <button
              type="button"
              className={"rd-chip" + (shortcutsOpen ? " on" : "")}
              disabled={phase !== "streaming" || !controlEnabled}
              title="发送常用 PC 组合键"
              onClick={() => setShortcutsOpen((v) => !v)}
            >
              快捷键
            </button>
            {shortcutsOpen && (
              <div className="rd-shortcuts-menu" role="menu">
                {QUICK_SHORTCUTS.map((sc) => (
                  <button
                    key={sc.id}
                    type="button"
                    role="menuitem"
                    title={sc.title}
                    onClick={() => {
                      sendInput(sc.input);
                      setShortcutsOpen(false);
                      stageRef.current?.focus();
                    }}
                  >
                    {sc.label}
                  </button>
                ))}
              </div>
            )}
          </div>

          <button
            type="button"
            className="rd-chip"
            title={fitMode === "contain" ? "当前：完整适配（点击铺满窗口）" : "当前：铺满窗口（点击完整适配）"}
            onClick={() => setFitMode((v) => (v === "contain" ? "cover" : "contain"))}
          >
            {fitMode === "contain" ? "适配" : "铺满"}
          </button>

          <button
            type="button"
            className="rd-chip"
            title={isFullscreen ? "退出全屏" : "全屏显示（F11）"}
            onClick={() => void toggleFullscreen()}
          >
            {isFullscreen ? "退出全屏" : "全屏"}
          </button>

          {phase === "streaming" || phase === "connecting" ? (
            <Button variant="danger" onClick={() => void stopStream()}>
              断开画面
            </Button>
          ) : (
            <Button variant="primary" onClick={() => void startStream()}>
              开始远控
            </Button>
          )}
        </div>
      </div>

      {controlHint && (
        <div className="rd-banner" role="status">
          <span>{controlHint}</span>
          <button type="button" className="rd-banner-close" onClick={() => setControlHint("")}>×</button>
        </div>
      )}

      <div
        ref={stageRef}
        className={"rd-stage" + (keyboardFocused && controlEnabled && phase === "streaming" ? " focused" : "")}
        tabIndex={0}
        aria-label="远程桌面画面区域"
        onFocus={() => setKeyboardFocused(true)}
        onBlur={() => setKeyboardFocused(false)}
        onKeyDown={handleKeyDown}
        onPaste={handlePaste}
        onCompositionEnd={handleCompositionEnd}
        onContextMenu={(e) => e.preventDefault()}
      >
        <canvas
          ref={canvasRef}
          className={"rd-canvas " + fitMode + (controlEnabled && phase === "streaming" ? " controllable" : "")}
          onPointerMove={handlePointerMove}
          onPointerDown={handlePointerDown}
          onPointerUp={handlePointerUp}
          onWheel={handleWheel}
        />

        {phase !== "streaming" && (
          <div className="rd-overlay">
            {phase === "connecting" && (
              <>
                <span className="mset-spinner rd-spinner" aria-hidden />
                <div className="rd-overlay-title">正在建立远程桌面画面…</div>
                <div className="rd-overlay-sub">
                  {hostName} · {QUALITY_OPTIONS.find((q) => q.value === quality)?.label} · {fps} fps
                </div>
              </>
            )}
            {phase === "idle" && (
              <>
                <div className="rd-overlay-title">远程桌面已就绪</div>
                <div className="rd-overlay-sub">
                  {shellOnline === false
                    ? "目标电脑桌面壳未在线"
                    : `目标主机：${hostName}（${hostAddr}）`}
                </div>
                <Button variant="primary" onClick={() => void startStream()}>
                  开始远程桌面控制
                </Button>
              </>
            )}
            {phase === "error" && (
              <>
                <div className="rd-overlay-title">远程桌面未连接</div>
                <div className="rd-overlay-sub rd-overlay-err">{errorMsg || "连接中断"}</div>
                <Button variant="primary" onClick={() => void startStream()}>
                  重试连接
                </Button>
              </>
            )}
          </div>
        )}

        {phase === "streaming" && controlEnabled && !keyboardFocused && (
          <div className="rd-focus-pill" onClick={() => stageRef.current?.focus()}>
            点击画面捕获键盘输入
          </div>
        )}
      </div>
    </div>
  );
}
