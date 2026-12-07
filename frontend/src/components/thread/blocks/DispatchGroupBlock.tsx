// 仿 Antigravity 极简子代理触发行 + 悬浮/点击浮层列表：
//   - 常态仅占主时间线里一行无边框极简文字（如「4 个子代理 运行中」/「2 个子代理 已完成」）；
//   - 悬停或点击在上方（贴近视口顶部时自动翻转至下方）弹出精简 Subagents 浮层，逐项展示
//     四点运行指示 / 角色名 + 简短任务名，点选直接进入对应子会话标签；
//   - 待裁决确认卡与 share_file 成果附件保持就地可见，不被折叠隐藏。
import { memo, useEffect, useRef, useState } from "react";
import { AGENT_COLORS, useAgents } from "../../../shared/agents";
import type { AttachmentMeta } from "../../../shared/attachments";
import { Block } from "./Block";
import { AttachmentCards } from "./AttachmentCard";
import { dispatchErrorTitle, dispatchPrimaryAction, dispatchPrimaryTitle } from "./dispatch-primary";
import { summarizeDispatchGroup, type DispatchBlockItem } from "./dispatch-group";

const UNKNOWN_AGENT = "未知 Agent";
const HOVER_CLOSE_DELAY_MS = 160;

function formatCompactTokens(tokens: number): string {
  if (tokens >= 1000) return `${(tokens / 1000).toFixed(1)}k`;
  return `${tokens}`;
}

function clipPopoverTask(task: string): string {
  const one = task.replace(/\n+/g, " ").trim();
  const r = [...one];
  if (r.length <= 26) return one;
  return r.slice(0, 26).join("") + "…";
}

/** Antigravity 风格 2×2 四点运行图标（运行态轻闪烁，极简且高辨识）。 */
function RunningMatrixIcon() {
  return (
    <span className="dispatch-matrix" aria-hidden>
      <span className="dispatch-matrix-dot" />
      <span className="dispatch-matrix-dot" />
      <span className="dispatch-matrix-dot" />
      <span className="dispatch-matrix-dot" />
    </span>
  );
}

export const DispatchGroupBlock = memo(function DispatchGroupBlock({
  blocks,
  onConfirm,
  onAnswer,
  onOpenChild,
  "data-uid": dataUid,
}: {
  blocks: readonly DispatchBlockItem[];
  onConfirm: (id: string, allow: boolean) => void;
  onAnswer?: (id: string, text: string) => void;
  onOpenChild?: (sessionId: string) => void;
  "data-uid"?: number;
}) {
  const { agents } = useAgents();
  const [hovered, setHovered] = useState(false);
  const [pinned, setPinned] = useState(false);
  const [placeBottom, setPlaceBottom] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const closeTimerRef = useRef<number | null>(null);

  const open = hovered || pinned;
  const summary = summarizeDispatchGroup(blocks);

  const clearCloseTimer = () => {
    if (closeTimerRef.current !== null) {
      window.clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  };

  const updatePlacement = () => {
    const rect = rootRef.current?.getBoundingClientRect();
    if (!rect) return;
    setPlaceBottom(rect.top < 220);
  };

  const handleEnter = () => {
    clearCloseTimer();
    updatePlacement();
    setHovered(true);
  };

  const handleLeave = () => {
    clearCloseTimer();
    closeTimerRef.current = window.setTimeout(() => {
      setHovered(false);
      closeTimerRef.current = null;
    }, HOVER_CLOSE_DELAY_MS);
  };

  useEffect(() => () => clearCloseTimer(), []);

  useEffect(() => {
    if (!pinned) return;
    const onDocDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setPinned(false);
        setHovered(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setPinned(false);
        setHovered(false);
      }
    };
    document.addEventListener("mousedown", onDocDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDocDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [pinned]);

  // 就地保留待裁决确认卡与成果文件附件（绝不藏进浮层）
  const pendingConfirms = blocks.flatMap((b) =>
    b.subBlocks.filter((sb) => sb.kind === "confirm" && !sb.resolved),
  );
  const allAttachments: AttachmentMeta[] = blocks.flatMap((b) => b.attachments ?? []);

  return (
    <div
      className="dispatch-group"
      ref={rootRef}
      data-uid={dataUid}
      data-running={summary.running ? "true" : undefined}
      data-error={summary.hasError ? "true" : undefined}
    >
      <div
        className="dispatch-anchor"
        onMouseEnter={handleEnter}
        onMouseLeave={handleLeave}
      >
        <button
          type="button"
          className="dispatch-trigger"
          aria-expanded={open}
          aria-haspopup="menu"
          onClick={() => {
            updatePlacement();
            setPinned((p) => {
              const next = !p;
              if (!next) setHovered(false);
              return next;
            });
          }}
        >
          <span className="dispatch-trigger-lead">{summary.lead}</span>
          <span
            className={
              "dispatch-trigger-accent" +
              (summary.running ? " is-running" : "") +
              (!summary.running && summary.hasError ? " is-error" : "")
            }
          >
            {summary.accent}
          </span>
        </button>

        {open && (
          <div
            className="dispatch-popover"
            role="menu"
            aria-label="子代理列表"
            data-placement={placeBottom ? "bottom" : "top"}
          >
            <div className="dispatch-popover-head">子代理</div>
            <div className="dispatch-popover-list">
              {blocks.map((block) => {
                const known = agents.find((a) => a.id === block.agentId);
                const agentName = block.agentName || known?.name || block.agentId || UNKNOWN_AGENT;
                const agentColor = block.agentColor || known?.color || AGENT_COLORS[0];
                const done = block.status === "done";
                const sessionId = block.sessionId ?? "";
                const canOpen = dispatchPrimaryAction(block, Boolean(onOpenChild)) === "open";
                const primaryTitle = dispatchPrimaryTitle(block, Boolean(onOpenChild));
                const errorReason = done && block.isError ? dispatchErrorTitle(block.result) : null;
                const tokenHint = done && block.usageTokens ? ` · ${formatCompactTokens(block.usageTokens)} tok` : "";
                const sessionHint = sessionId ? ` · #${sessionId.slice(0, 8)}` : "";
                const itemTitle = `${block.task ? block.task + "\n" : ""}${errorReason ? `失败：${errorReason}` : primaryTitle}${sessionHint}${tokenHint}`;
                const todos = block.todos ?? [];
                const todoDone = todos.filter((it) => it.status === "done").length;
                const shortTask = clipPopoverTask(block.task);
                const roleLabel = block.projectName ? `${agentName} · ${block.projectName}` : agentName;
                const displayLabel = shortTask ? `${roleLabel} · ${shortTask}` : roleLabel;

                const content = (
                  <>
                    <span className="dispatch-popover-lead" aria-hidden>
                      {!done ? (
                        <RunningMatrixIcon />
                      ) : block.isError ? (
                        <span className="dispatch-popover-dot is-error" />
                      ) : (
                        <span className="dispatch-popover-dot" style={{ background: agentColor }} />
                      )}
                    </span>
                    <span className="dispatch-popover-label">{displayLabel}</span>
                    {todos.length > 0 && (
                      <span className={"dispatch-todos mono" + (todoDone === todos.length ? " done" : "")}>
                        {todoDone}/{todos.length}
                      </span>
                    )}
                    {done && block.isError && <span className="dispatch-error-chip">失败</span>}
                  </>
                );

                return canOpen ? (
                  <button
                    key={block.uid}
                    type="button"
                    role="menuitem"
                    className="dispatch-popover-item"
                    title={itemTitle}
                    onClick={() => {
                      setPinned(false);
                      setHovered(false);
                      onOpenChild?.(sessionId);
                    }}
                  >
                    {content}
                  </button>
                ) : (
                  <div
                    key={block.uid}
                    role="menuitem"
                    className="dispatch-popover-item is-static"
                    title={itemTitle}
                  >
                    {content}
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>

      {pendingConfirms.map((c) => (
        <Block key={c.uid} block={c} onConfirm={onConfirm} onAnswer={onAnswer} />
      ))}

      {allAttachments.length > 0 && (
        <div className="dispatch-deliverables" role="region" aria-label="成果文件">
          <span className="dispatch-deliverables-label">成果文件</span>
          <AttachmentCards atts={allAttachments} />
        </div>
      )}
    </div>
  );
});
