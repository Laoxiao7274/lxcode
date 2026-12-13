import { useState } from "react";
import type { SessionGoal } from "../../shared/types";

export interface GoalBannerProps {
  goal?: SessionGoal | null;
  busy?: boolean;
  onAction?: (action: "pause" | "resume" | "complete" | "clear") => void;
}

const STATUS_LABEL: Record<SessionGoal["status"], string> = {
  active: "目标进行中",
  paused: "目标已暂停",
  achieved: "目标已达成",
  blocked: "目标已阻塞",
};

const MILESTONE_MARK: Record<string, string> = {
  done: "✓",
  in_progress: "▸",
  skipped: "–",
  pending: "○",
};

/** 顶部可折叠长任务目标横幅（与消息压缩正交，固定锚定会话 Objective 与阶段进度）。 */
export function GoalBanner({ goal, busy, onAction }: GoalBannerProps) {
  const [expanded, setExpanded] = useState(false);

  if (!goal || !goal.objective) return null;

  const milestones = goal.milestones ?? [];
  const doneCount = milestones.filter((m) => m.status === "done").length;
  const progressText = milestones.length > 0 ? `${doneCount}/${milestones.length}` : "";
  const phase = goal.current_phase > 0 ? `第 ${goal.current_phase} 阶段` : "";

  return (
    <div className={`goal-banner goal-banner--${goal.status}`} role="region" aria-label="长任务目标状态">
      <div className="goal-banner-head">
        <button
          type="button"
          className="goal-banner-toggle"
          onClick={() => setExpanded((v) => !v)}
          aria-expanded={expanded}
          title={expanded ? "收起目标详情" : "展开目标详情"}
        >
          <span className={`goal-status-pill goal-status-pill--${goal.status}`}>
            {STATUS_LABEL[goal.status] ?? goal.status}
          </span>
          <span className="goal-objective" title={goal.objective}>
            {goal.objective}
          </span>
          {(phase || progressText || goal.reset_count > 0) && (
            <span className="goal-meta">
              {[phase, progressText ? `里程碑 ${progressText}` : "", goal.reset_count > 0 ? `换鲜 ${goal.reset_count} 次` : ""]
                .filter(Boolean)
                .join(" · ")}
            </span>
          )}
          <span className="goal-chevron" aria-hidden="true">{expanded ? "▾" : "▸"}</span>
        </button>

        {onAction && (
          <div className="goal-actions">
            {goal.status === "active" && (
              <button
                type="button"
                className="goal-act-btn"
                onClick={() => onAction("pause")}
                disabled={busy}
                title="暂停自动分段与推进"
              >
                暂停
              </button>
            )}
            {(goal.status === "paused" || goal.status === "blocked") && (
              <button
                type="button"
                className="goal-act-btn goal-act-btn--primary"
                onClick={() => onAction("resume")}
                disabled={busy}
                title="恢复目标推进"
              >
                恢复
              </button>
            )}
            {goal.status !== "achieved" && (
              <button
                type="button"
                className="goal-act-btn"
                onClick={() => onAction("complete")}
                disabled={busy}
                title="标记目标已完成"
              >
                完成
              </button>
            )}
            <button
              type="button"
              className="goal-act-btn"
              onClick={() => onAction("clear")}
              disabled={busy}
              title="关闭并清除当前目标锚点"
            >
              关闭
            </button>
          </div>
        )}
      </div>

      {expanded && (
        <div className="goal-banner-body">
          {goal.blocked_reason && (
            <div className="goal-detail-row goal-detail-row--warn">
              <span className="goal-detail-key">阻塞原因</span>
              <span className="goal-detail-val">{goal.blocked_reason}</span>
            </div>
          )}
          {goal.acceptance && (
            <div className="goal-detail-row">
              <span className="goal-detail-key">验收标准</span>
              <span className="goal-detail-val">{goal.acceptance}</span>
            </div>
          )}
          {goal.constraints && goal.constraints.length > 0 && (
            <div className="goal-detail-row">
              <span className="goal-detail-key">硬约束</span>
              <ul className="goal-criteria-list">
                {goal.constraints.map((c, idx) => (
                  <li key={idx}>{c}</li>
                ))}
              </ul>
            </div>
          )}
          {goal.last_handoff && (
            <div className="goal-detail-row">
              <span className="goal-detail-key">最近交接</span>
              <span className="goal-detail-val">{goal.last_handoff}</span>
            </div>
          )}
          {milestones.length > 0 && (
            <div className="goal-detail-row">
              <span className="goal-detail-key">里程碑</span>
              <ul className="goal-milestones">
                {milestones.map((m) => (
                  <li key={m.id} className={`goal-ms goal-ms--${m.status}`}>
                    <span className="goal-ms-mark" aria-hidden="true">{MILESTONE_MARK[m.status] ?? "○"}</span>
                    <span className="goal-ms-title">{m.title}</span>
                    {m.summary && <span className="goal-ms-note">— {m.summary}</span>}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
