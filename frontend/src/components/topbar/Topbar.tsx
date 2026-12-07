import { memo, useState } from "react";
import type { AgentSource } from "../../shared/types";
import type { AppMode } from "../../shared/app-mode";
import { useConnections } from "../../shared/connections";
import { ConnectionManager } from "../connections/ConnectionManager";
import { JobsBadge, type MergeEntry } from "../jobs";
import { AppModeSwitch } from "./AppModeSwitch";

/** 窗口标题栏：左 = 图标 + LxCode + 连接指示器（点击管理连接）；
 *  右 = 窗口控制（最小化/最大化/关闭）。
 *  拖拽区 = CSS -webkit-app-region: drag（global.css 的 .topbar/.win-btn）；
 *  窗口控制经 Electron preload 桥 __LX__（浏览器模式无桥，按钮无害空操作）。
 *  memo（2026-12 渲染性能 Top1）：props（taskTitle 字符串/source/connected 布尔）
 *  在流式 delta 期间全部不变——AppBody 每帧重渲染时顶栏整棵子树跳过。 */
export const Topbar = memo(function Topbar({
  taskTitle,
  source,
  connected,
  merge,
  mode,
  onModeChange,
  jobsSignal = 0,
  outlineOpen,
  outlineCount = 0,
  onToggleOutline,
  onOpenRemoteControl,
}: {
  taskTitle: string;
  source: AgentSource;
  connected: boolean;
  /** 「合并请求」入口的数据（App 按当前会话算好传入；无当前会话时不渲染入口）。 */
  merge?: MergeEntry;
  /** 顶层应用模式（助手模式 P2）：mode-switch 渲染在左区（模式是全局导航）。 */
  mode?: AppMode;
  onModeChange?: (mode: AppMode) => void;
  /** 后台任务面板打开信号（A2 斜杠命令 /jobs）：数值变化（>0）即打开。 */
  jobsSignal?: number;
  /** 右侧会话树抽屉开关（仅项目聊天视图传入；默认收起不挤占聊天主画布）。 */
  outlineOpen?: boolean;
  outlineCount?: number;
  onToggleOutline?: () => void;
  /** 从连接管理弹窗一键跳转到「远程桌面控制」。 */
  onOpenRemoteControl?: () => void;
}) {
  const win = (window as unknown as { __LX__?: { minimize: () => void; toggleMaximize: () => void; close: () => void } }).__LX__;
  const ctrl = (fn?: () => void) => () => fn?.();
  const { active, remotes } = useConnections();
  const [mgrOpen, setMgrOpen] = useState(false);
  const activeName = active === "local" ? "本机" : remotes.find((c) => c.id === active)?.name ?? "远程";

  return (
    <header className="topbar">
      <div className="tb-left">
        <img className="brandMark" src="./favicon-32.png" alt="" width={20} height={20} />
        <span className="brandName">LxCode</span>
        {mode && onModeChange && <AppModeSwitch mode={mode} onChange={onModeChange} />}
        <span className="tb-sep" />
        <button
          type="button"
          className="conn-pill"
          data-conn="pill"
          onClick={() => setMgrOpen(true)}
          title="连接管理（本机 / 远程后端）"
          aria-label={`当前连接：${activeName}，打开连接管理`}
        >
          <span className="pulse-dot" data-off={!connected ? "true" : undefined} />
          <span className="conn-pill-name">{activeName}</span>
          <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="m6 9 6 6 6-6" />
          </svg>
        </button>
        {!connected && <span className="conn-off-hint">{source.label}</span>}
      </div>
      <span className="task-title">{taskTitle}</span>
      <div className="tb-right">
        {onToggleOutline && (
          <button
            type="button"
            className={"tb-tree-btn" + (outlineOpen ? " active" : "")}
            aria-expanded={Boolean(outlineOpen)}
            aria-label={outlineOpen ? "收起会话树" : "打开会话树"}
            title={outlineOpen ? "收起会话树" : "打开会话树"}
            onClick={onToggleOutline}
          >
            <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              <rect x="3" y="3" width="18" height="18" rx="2.5" />
              <path d="M15 3v18" />
            </svg>
            <span className="tb-tree-label">会话树</span>
            {outlineCount > 0 && <span className="tb-tree-count mono">{outlineCount}</span>}
          </button>
        )}
        {/* 后台任务的全局入口（跨会话：dev server 在别的会话里起的也看得到、停得掉；
            「合并请求」入口同面板——只对项目会话可用） */}
        <JobsBadge merge={merge} source={source} openSignal={jobsSignal} />
        <button type="button" className="win-btn" onClick={ctrl(win?.minimize)} aria-label="最小化" title="最小化">
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
            <path d="M5 12h14" />
          </svg>
        </button>
        <button type="button" className="win-btn" onClick={ctrl(win?.toggleMaximize)} aria-label="最大化" title="最大化">
          <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round" aria-hidden="true">
            <rect x="4" y="4" width="16" height="16" rx="1.5" />
          </svg>
        </button>
        <button type="button" className="win-btn win-close" onClick={ctrl(win?.close)} aria-label="关闭" title="关闭">
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
            <path d="M18 6 6 18M6 6l12 12" />
          </svg>
        </button>
      </div>
      {mgrOpen && (
        <ConnectionManager
          onClose={() => setMgrOpen(false)}
          connected={connected}
          onOpenRemoteControl={onOpenRemoteControl}
        />
      )}
    </header>
  );
});
