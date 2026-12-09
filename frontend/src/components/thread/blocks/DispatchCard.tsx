// 主 Agent 调度子 Agent 的极简时间线行（agent_dispatch 的渲染形态）：
// 去重卡片外壳、无阴影、无粗边框，以 2px 左侧轻轨道 + 单行活动条融入对话流；
// 连续多路派发通过相邻选择器自动收束成组，整行可点直接进入子会话临时视图。
//
// 例外（保留）：
//   ① 待裁决的确认卡（子 Agent 确认由父会话代理，必须就地可批）；
//   ② 成果文件（子会话 share_file 回流附件，缩进轻挂在行下方）。
import { memo } from "react";
import type { ThreadBlock } from "../../../shared/store";
import { AGENT_COLORS, useAgents } from "../../../shared/agents";
import { useEnterRef } from "../../../shared/anim";
import type { AttachmentMeta } from "../../../shared/attachments";
import { Block } from "./Block";
import { AttachmentCards } from "./AttachmentCard";
import { dispatchErrorTitle, dispatchPrimaryAction, dispatchPrimaryTitle } from "./dispatch-primary";

const UNKNOWN_AGENT = "未知 Agent";

export const DispatchCard = memo(function DispatchCard({ block, onConfirm, onAnswer, onOpenChild, replayed, "data-uid": dataUid }: {
  block: Extract<ThreadBlock, { kind: "dispatch" }>;
  replayed?: boolean;
  onConfirm: (id: string, allow: boolean) => void;
  onAnswer?: (id: string, text: string) => void;
  onOpenChild?: (sessionId: string) => void;
  "data-uid"?: number;
}) {
  const { agents } = useAgents();
  const known = agents.find((a) => a.id === block.agentId);
  const agentName = block.agentName || known?.name || block.agentId || UNKNOWN_AGENT;
  const agentColor = block.agentColor || known?.color || AGENT_COLORS[0];
  const done = block.status === "done";
  const cardRef = useEnterRef<HTMLDivElement>(undefined, undefined, replayed);
  const sessionId = block.sessionId ?? "";

  const todos = block.todos ?? [];
  const todoDone = todos.filter((it) => it.status === "done").length;
  const todoTotal = todos.length;
  const todoFocus = todos.find((it) => it.status === "active")?.content;
  const showTodoBadge = todoTotal > 0;
  const todoUnfinished = todos.filter((it) => it.status !== "done");
  const todoBadgeTitle = todoUnfinished.length > 0
    ? `子会话任务清单：完成 ${todoDone}/${todoTotal}${todoFocus ? `，进行中：${todoFocus}` : ""}——未收敛：${todoUnfinished.map((it) => it.content).join("、")}`
    : `子会话任务清单：完成 ${todoDone}/${todoTotal}${todoFocus ? `，进行中：${todoFocus}` : ""}`;

  const canOpenChild = dispatchPrimaryAction(block, Boolean(onOpenChild)) === "open";
  const primaryTitle = dispatchPrimaryTitle(block, Boolean(onOpenChild));
  const errorReason = done && block.isError ? dispatchErrorTitle(block.result) : null;
  const sessionHint = sessionId ? ` · #${sessionId.slice(0, 8)}` : "";
  const tokenHint = done && block.usageTokens ? ` · ${formatCompactTokens(block.usageTokens)} tok` : "";
  const headTitle = (errorReason ? `失败：${errorReason}` : primaryTitle) + sessionHint + tokenHint;
  const headAria = errorReason ? `子代理失败：${errorReason}` : primaryTitle;
  const confirms = block.subBlocks.filter((b) => b.kind === "confirm" && !b.resolved);

  const row = (
    <>
      {done ? (
        <span
          className="dispatch-dot"
          style={{ background: block.isError ? "var(--danger)" : agentColor }}
          aria-hidden
        />
      ) : (
        <span className="dispatch-spinner mset-spinner" aria-hidden />
      )}
      <span className="dispatch-agent">
        {block.projectName ? `${agentName} · ${block.projectName}` : agentName}
      </span>
      <span className="dispatch-sep" aria-hidden>·</span>
      <span className="dispatch-task" title={block.task}>{clipTask(block.task)}</span>
      {showTodoBadge && (
        <span
          className={"dispatch-todos mono" + (todoDone === todoTotal ? " done" : "")}
          title={todoBadgeTitle}
        >
          {todoDone}/{todoTotal}
        </span>
      )}
      <span className="dispatch-state">
        {done ? (
          block.isError ? (
            <span className="dispatch-error-chip">失败</span>
          ) : (
            <svg
              className="dispatch-check"
              width="12"
              height="12"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.5"
              strokeLinecap="round"
              strokeLinejoin="round"
              aria-label="已完成"
            >
              <path d="M20 6 9 17l-5-5" />
            </svg>
          )
        ) : (
          <span className="dispatch-running-label">执行中</span>
        )}
      </span>
      {canOpenChild && (
        <svg
          className="dispatch-chevron"
          width="11"
          height="11"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2.1"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden
        >
          <path d="m9 18 6-6-6-6" />
        </svg>
      )}
    </>
  );

  return (
    <div
      className="dispatch-card"
      data-uid={dataUid}
      data-done={done ? "true" : undefined}
      data-error={block.isError ? "true" : undefined}
      ref={cardRef}
    >
      {canOpenChild ? (
        <button
          type="button"
          className="dispatch-head"
          data-openable="true"
          onClick={() => onOpenChild?.(sessionId)}
          aria-label={headAria}
          title={headTitle}
        >
          {row}
        </button>
      ) : (
        <div className="dispatch-head" title={headTitle} aria-label={headAria}>{row}</div>
      )}

      {confirms.map((c) => (
        <Block key={c.uid} block={c} onConfirm={onConfirm} onAnswer={onAnswer} />
      ))}

      <DispatchDeliverables atts={block.attachments} />
    </div>
  );
}, (prev, next) =>
  // DispatchCard 不渲染 subStreaming（实时流在子会话页里）；仅 subStreaming 变化时跳过重渲。
  prev.replayed === next.replayed
  && prev.onConfirm === next.onConfirm
  && prev.onAnswer === next.onAnswer
  && prev.onOpenChild === next.onOpenChild
  && prev["data-uid"] === next["data-uid"]
  && prev.block.status === next.block.status
  && prev.block.isError === next.block.isError
  && prev.block.result === next.block.result
  && prev.block.sessionId === next.block.sessionId
  && prev.block.usageTokens === next.block.usageTokens
  && prev.block.agentId === next.block.agentId
  && prev.block.agentName === next.block.agentName
  && prev.block.agentColor === next.block.agentColor
  && prev.block.todos === next.block.todos
  && prev.block.attachments === next.block.attachments
  && prev.block.subBlocks === next.block.subBlocks,
);

function DispatchDeliverables({ atts }: { atts?: AttachmentMeta[] }) {
  if (!atts?.length) return null;
  return (
    <div className="dispatch-deliverables" role="region" aria-label="成果文件">
      <span className="dispatch-deliverables-label">成果文件</span>
      <AttachmentCards atts={atts} />
    </div>
  );
}

function formatCompactTokens(tokens: number): string {
  if (tokens >= 1000) return `${(tokens / 1000).toFixed(1)}k`;
  return `${tokens}`;
}

function clipTask(task: string): string {
  const one = task.replace(/\n+/g, " ").trim();
  const r = [...one];
  if (r.length <= 28) return one;
  return r.slice(0, 28).join("") + "…";
}
