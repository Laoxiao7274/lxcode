// 桌面端远控键鼠输入映射（纯函数，对齐 internal/server/screen.go 与 shell/src/screen-keys.ts）。
import type { ScreenInputParams } from "../../shared/types";

export interface RectLike {
  left: number;
  top: number;
  width: number;
  height: number;
}

/**
 * 将客户端坐标映射到画面归一化坐标 [0, 1]，自动扣除 object-fit: contain 的黑边。
 * cover 模式下按可视区域外推并钳位到 [0, 1]。
 */
export function clientToNormalized(
  clientX: number,
  clientY: number,
  rect: RectLike,
  videoWidth: number,
  videoHeight: number,
  fitMode: "contain" | "cover" = "contain",
): { x: number; y: number } | null {
  if (rect.width <= 0 || rect.height <= 0) return null;
  let drawLeft = rect.left;
  let drawTop = rect.top;
  let drawW = rect.width;
  let drawH = rect.height;

  if (videoWidth > 0 && videoHeight > 0) {
    const containerRatio = rect.width / rect.height;
    const videoRatio = videoWidth / videoHeight;
    if (fitMode === "contain") {
      if (containerRatio > videoRatio) {
        drawH = rect.height;
        drawW = drawH * videoRatio;
        drawLeft = rect.left + (rect.width - drawW) / 2;
      } else {
        drawW = rect.width;
        drawH = drawW / videoRatio;
        drawTop = rect.top + (rect.height - drawH) / 2;
      }
    } else {
      if (containerRatio > videoRatio) {
        drawW = rect.width;
        drawH = drawW / videoRatio;
        drawTop = rect.top + (rect.height - drawH) / 2;
      } else {
        drawH = rect.height;
        drawW = drawH * videoRatio;
        drawLeft = rect.left + (rect.width - drawW) / 2;
      }
    }
  }

  const nx = Math.min(1, Math.max(0, (clientX - drawLeft) / drawW));
  const ny = Math.min(1, Math.max(0, (clientY - drawTop) / drawH));
  return { x: Number(nx.toFixed(5)), y: Number(ny.toFixed(5)) };
}

/** 鼠标按键编号（DOM MouseEvent.button）→ 协议按键名。 */
export function mouseButtonName(button: number): "left" | "middle" | "right" | null {
  if (button === 0) return "left";
  if (button === 1) return "middle";
  if (button === 2) return "right";
  return null;
}

const NAMED_KEY_MAP: Record<string, string> = {
  Backspace: "backspace",
  Tab: "tab",
  Enter: "enter",
  Escape: "esc",
  " ": "space",
  PageUp: "pgup",
  PageDown: "pgdn",
  End: "end",
  Home: "home",
  ArrowLeft: "left",
  ArrowUp: "up",
  ArrowRight: "right",
  ArrowDown: "down",
  Insert: "insert",
  Delete: "delete",
  CapsLock: "capslock",
  AudioVolumeUp: "volumeup",
  AudioVolumeDown: "volumedown",
  AudioVolumeMute: "volumemute",
  MediaTrackNext: "medianext",
  MediaTrackPrevious: "mediaprev",
  MediaPlayPause: "mediaplay",
};

const CODE_CHAR_MAP: Record<string, string> = {
  Minus: "-",
  Equal: "=",
  BracketLeft: "[",
  BracketRight: "]",
  Backslash: "\\",
  Semicolon: ";",
  Quote: "'",
  Backquote: "`",
  Comma: ",",
  Period: ".",
  Slash: "/",
};

export interface KeyEventLike {
  key: string;
  code: string;
  ctrlKey: boolean;
  altKey: boolean;
  shiftKey: boolean;
  metaKey: boolean;
  isComposing?: boolean;
}

/** 是否为纯修饰键本身（单独按下时不发组合键，由其他键或快捷栏触发）。 */
export function isModifierOnlyKey(key: string): boolean {
  return key === "Control" || key === "Alt" || key === "Shift" || key === "Meta" || key === "AltGraph";
}

/**
 * 将浏览器 KeyboardEvent 转换为后端白名单接受的 ScreenInputParams。
 * - 纯修饰键返回 null（不发送）；
 * - 功能键/方向键/带 Ctrl/Alt/Win 的组合键走 `type: "key"` + `modifiers`；
 * - 普通可打印单字符（含中文/标点/Shift 符号）无 Ctrl/Alt/Win 时走 `type: "char"` 保留精确字符。
 */
export function mapKeyboardEventToInput(
  e: KeyEventLike,
  monitor?: number,
): ScreenInputParams | null {
  if (e.isComposing || e.key === "Process" || e.key === "Dead") return null;
  if (isModifierOnlyKey(e.key)) return null;

  const withMonitor = (p: ScreenInputParams): ScreenInputParams =>
    monitor !== undefined ? { ...p, monitor } : p;

  const mods: string[] = [];
  if (e.ctrlKey) mods.push("ctrl");
  if (e.altKey) mods.push("alt");
  if (e.shiftKey) mods.push("shift");
  if (e.metaKey) mods.push("win");

  // 1. 命名特殊键（Enter / Tab / Backspace / 方向键 / Esc / Space 等）
  const named = NAMED_KEY_MAP[e.key];
  if (named) {
    return withMonitor({
      type: "key",
      key: named,
      ...(mods.length > 0 ? { modifiers: mods } : {}),
    });
  }

  // 2. 功能键 F1..F24
  if (/^F([1-9]|1[0-9]|2[0-4])$/.test(e.key)) {
    return withMonitor({
      type: "key",
      key: e.key.toLowerCase(),
      ...(mods.length > 0 ? { modifiers: mods } : {}),
    });
  }

  // 3. 含 Ctrl / Alt / Win 修饰键时，使用键位 code 提取标准 ASCII 键名（避免 Alt/Ctrl 变形）
  if (e.ctrlKey || e.altKey || e.metaKey) {
    let keyName: string | null = null;
    if (/^Key[A-Z]$/.test(e.code)) {
      keyName = e.code.slice(3).toLowerCase();
    } else if (/^Digit[0-9]$/.test(e.code)) {
      keyName = e.code.slice(5);
    } else if (CODE_CHAR_MAP[e.code]) {
      keyName = CODE_CHAR_MAP[e.code];
    } else if ([...e.key].length === 1) {
      keyName = e.key.toLowerCase();
    }
    if (!keyName) return null;
    return withMonitor({
      type: "key",
      key: keyName,
      modifiers: mods,
    });
  }

  // 4. 普通可打印字符（含 Shift 符号、大小写、中文字符）：走 char Unicode 注入最准确
  if ([...e.key].length === 1) {
    return withMonitor({
      type: "char",
      text: e.key,
    });
  }

  return null;
}

/** 常用 PC 远程快捷组合键（解决浏览器/系统拦截 Win、Alt+Tab、Ctrl+Shift+Esc 等）。 */
export interface QuickShortcut {
  id: string;
  label: string;
  title: string;
  input: ScreenInputParams;
}

export const QUICK_SHORTCUTS: QuickShortcut[] = [
  { id: "win", label: "Win", title: "打开远程开始菜单", input: { type: "key", key: "win" } },
  { id: "alt-tab", label: "Alt+Tab", title: "切换远程窗口", input: { type: "key", key: "tab", modifiers: ["alt"] } },
  { id: "taskmgr", label: "任务管理器", title: "Ctrl+Shift+Esc", input: { type: "key", key: "esc", modifiers: ["ctrl", "shift"] } },
  { id: "win-d", label: "显示桌面", title: "Win+D", input: { type: "key", key: "d", modifiers: ["win"] } },
  { id: "copy", label: "Ctrl+C", title: "复制", input: { type: "key", key: "c", modifiers: ["ctrl"] } },
  { id: "paste", label: "Ctrl+V", title: "粘贴", input: { type: "key", key: "v", modifiers: ["ctrl"] } },
  { id: "esc", label: "Esc", title: "发送 Esc", input: { type: "key", key: "esc" } },
];
