// 工具行（lx-dsh ui-tool 的 ToolRow/DisclosureRow 逐项对齐）+ 展开体
// TerminalBlock（primitives/TerminalBlock 全量对齐：$ 提示符 + cwd 段名 +
// 状态标签 + 退出码 pill + 复制按钮 + ANSI 颜色输出 + head-tail 折叠）。
// edit 工具走 DiffBody（DSH DiffBlock 同款：双行号列 + footer 统计）。
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ThreadBlock } from "../../../shared/store";
import { gsap } from "gsap";
import { playEnter } from "../../../shared/anim";
import { motionAllowed } from "../../../shared/motion";
import { clip, elide, shortArgs } from "../helpers";
import { DiffBody } from "./DiffBody";
import { TerminalCard } from "./TerminalCard";
import { AttachmentCards } from "./AttachmentCard";
import type { TodoItem } from "../../../shared/types";
import { useJobClock, useJobs } from "../../../shared/jobs-admin";
import { jobWaitArgs, jobWaitConditionLabel } from "../../../shared/jobs";

const TOOL_TITLES: Record<string, string> = {
  read_file: "读文件",
  search: "搜索",
  session_search: "查历史",
  session_fact: "事实账本",
  share_file: "共享文件",
  read_image: "读图片",
  edit: "改文件",
  write_file: "写文件",
  bash: "bash",
  job: "后台任务",
  todo: "任务清单",
  wait: "等待任务",
};

// 工具参数的**块键控解析缓存**（2026-12 会话切换优化批 4）：arguments 字符串
// 不可变（块对象不可突变），按块对象 WeakMap 缓存 JSON.parse 结果——memo(Block)
// 挡掉重渲染，但切会话重挂载仍会逐块重 parse；键 = 块对象，S3 骨架化淘汰 /
// rebuiltGen 重建时块对象被 GC → 缓存随之释放（与 markdown.tsx 同一条纪律）。
// 解析失败按 `{}` 缓存（失败结果也是纯函数——每次 parse 都失败，缓存它避免重复抛）。
type ToolArgs = Partial<{ command: string; cwd: string; path: string; pattern: string; job_id: string; wait: boolean; condition: string; idleMs: number; items: unknown }>;
const toolArgsCache = new WeakMap<ToolBlockArgs, ToolArgs>();
/** ToolBlock 的 block 形状（Extract<ThreadBlock, {kind:"tool"}> 的结构子集——
 *  WeakMap 键只要对象即可，这里只约束真正用到的两个字段）。 */
interface ToolBlockArgs { name: string; arguments: string }
function toolArgs(block: ToolBlockArgs): ToolArgs {
  let hit = toolArgsCache.get(block);
  if (hit === undefined) {
    try {
      const parsed: unknown = JSON.parse(block.arguments);
      hit = parsed && typeof parsed === "object" ? (parsed as ToolArgs) : {};
    } catch {
      hit = {};
    }
    toolArgsCache.set(block, hit);
  }
  return hit;
}

export function ToolBlock({ block, replayed, "data-uid": dataUid }: { block: Extract<ThreadBlock, { kind: "tool" }>; /** 回放帧（换会话）：不播入场动效（见 useEnterRef 的 skip）。 */ replayed?: boolean; "data-uid"?: number }) {
  const rootRef = useRef<HTMLDivElement>(null);
  const [open, setOpen] = useState(false);
  const [bodyMounted, setBodyMounted] = useState(false);
  const bodyRef = useRef<HTMLDivElement>(null);
  const running = block.result === undefined;
  const expandable = !running;
  // 任务缓存（label 反查）：ToolBlock 恒在 JobsProvider 子树里（App 装配），
  // 演示模式同样提供——查不到就回落只显示条件，等待态不受影响。
  const { jobs } = useJobs();

  useEffect(() => {
    // 回放帧不播：切会话的那一帧要尽快画出内容，而 playEnter 要读一遍计算样式
    // （强制布局）并建一个补间——整屏工具行叠起来就是一次长任务。
    if (replayed) return;
    playEnter(rootRef.current);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // 展开/收起（DSH DisclosureRow 同款节奏：开 0.22s power2.out 补高度，
  // 关 0.16s power2.in 压到 0 再卸载 body——收起动画完整可见）。
  // useLayoutEffect：挂载帧前就位起始态，无闪烁。
  useLayoutEffect(() => {
    if (!motionAllowed()) {
      if (!open && bodyMounted) setBodyMounted(false);
      return;
    }
    const el = bodyRef.current;
    if (!el) return;
    if (open) {
      gsap.fromTo(el, { height: 0, opacity: 0 }, {
        height: "auto", opacity: 1, duration: 0.22, ease: "power2.out", overwrite: true,
        onComplete: () => gsap.set(el, { clearProps: "height,opacity,overflow" }),
      });
      gsap.set(el, { overflow: "hidden" });
    } else if (bodyMounted) {
      gsap.to(el, {
        height: 0, opacity: 0, duration: 0.16, ease: "power2.in", overwrite: true,
        onComplete: () => setBodyMounted(false),
      });
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, bodyMounted]);
  useEffect(() => {
    if (open) setBodyMounted(true);
  }, [open]);

  // 工具参数解析只做一次（memo(Block) 挡重渲染；块键控缓存挡切会话重挂载的
  // 重复 parse——见 toolArgs 的注释）
  const args = useMemo(() => toolArgs(block), [block]);
  const argsSummary = clip(shortArgs(block), 72);

  // 等待原语的等待态（job_output wait=true / wait 工具执行中）：显示「⏳ 等待 <条件>… 已等 Xs」。
  // 条件描述是 wait_condition 的人话映射（纯函数 jobWaitConditionLabel——口径与
  // tests/jobs.test.mjs 共用）；label 从任务缓存（args.job_id 反查）补全，查不到
  // 就只显示条件——两处都查不到不该卡住等待态本身。计时只在等待期间跳（挂载起算）。
  const waitInfo = useMemo(() => {
    if (block.name !== "job_output" && block.name !== "wait") return null;
    const w = jobWaitArgs(block.arguments);
    // wait 工具本身就是等待（jobWaitArgs 对它恒回 wait=true——参数里没有 wait 位）
    if (!w.wait) return null;
    return { label: jobWaitConditionLabel(w.condition, w.idleMs), jobId: toolArgs(block).job_id ?? "" };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [block.name, block.arguments]);
  const jobLabel = useMemo(() => {
    if (!waitInfo?.jobId) return "";
    return jobs.find((j) => j.id === waitInfo.jobId)?.label ?? "";
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [waitInfo?.jobId, jobs]);
  const waitedSec = useJobClock(Boolean(waitInfo && running));

  // edit 工具：diff 视图（改动即所见——不再让用户读 JSON 参数）
  const editDiff = useMemo((): { path: string; old_string: string; new_string: string } | null => {
    if (block.name !== "edit" || !block.arguments) return null;
    const a = toolArgs(block) as Partial<{ path: string; old_string: string; new_string: string }>;
    if (!a.path || a.old_string === undefined || a.new_string === undefined) return null;
    return { path: a.path, old_string: a.old_string, new_string: a.new_string };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [block.arguments]);

  // todo 契约批②：todo 调用渲染成**纯摘要行**（拍板⑥——不展开参数）：三态计数
  // + 当前进行项。清单的完整呈现面是计划条（Composer/子会话页），时间线上留一行
  // 状态跳变即可——每次 todo 调用 = 一次进度更新，视觉上「清单出来之后有痕迹」。
  // items 解析放在所有早 return 之前（hooks 规则——React #300：hook 数在
  // share_file 带附件 / edit 参数齐的分支上 13↔14 漂移触发渲染错乱）。
  const todoItems = useMemo((): TodoItem[] => {
    if (block.name !== "todo" || !block.arguments) return [];
    const items = toolArgs(block).items;
    return Array.isArray(items) ? (items as TodoItem[]) : [];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [block.name, block.arguments]);

  // share_file：附件卡是**主体**（共享给用户看的东西），工具行收成一行头 +
  // 卡片——用户不用展开就能看到文件/图片（实时 toolResult 与历史回放同一份元数据）。
  if (block.name === "share_file" && block.attachments?.length) {
    return (
      <div className={"tool-block share-block" + (running ? " trow-running" : "") + (block.isError ? " trow-error" : "")} data-uid={dataUid} ref={rootRef}>
        <div className="diff-file-head">
          <span className="ticon" aria-hidden>
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
              <path d="M13 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9Z" />
              <path d="M13 2v7h7" />
            </svg>
          </span>
          <span className="tname">共享文件</span>
          {running && <span className="tool-open-hint">执行中…</span>}
        </div>
        <AttachmentCards atts={block.attachments} />
      </div>
    );
  }

  if (editDiff && block.name === "edit") {
    return (
      <div className={"tool-block diff-block" + (running ? " trow-running" : "") + (block.isError ? " trow-error" : "")} data-uid={dataUid} ref={rootRef}>
        <div className="diff-file-head">
          <span className="ticon" aria-hidden>
            <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
              <path d="M12 20h9" />
              <path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z" />
            </svg>
          </span>
          <span className="tname" title={editDiff.path}>{elide(editDiff.path, 96)}</span>
          <span className="diff-stats">
            <span className="stat-badge stat-del">−{editDiff.old_string.split("\n").length}</span>
            <span className="stat-badge stat-add">+{editDiff.new_string.split("\n").length}</span>
          </span>
          {running && <span className="tool-open-hint">执行中…</span>}
        </div>
        {!running && block.isError && block.result && (
          <div className="diff-error-banner" role="alert">{block.result.split("\n")[0]}</div>
        )}
        {!running && (
          <DiffBody oldText={editDiff.old_string} newText={editDiff.new_string} />
        )}
      </div>
    );
  }

  const title = TOOL_TITLES[block.name] ?? block.name;
  // 出错：错误输出的首行（DSH 的 errorSummary = firstLine(output)）
  const errorSummary = !running && block.isError ? (block.result ?? "").split("\n")[0] : null;
  // 等待态摘要（job_output + wait 执行中）：「⏳ 等待 <条件>… 已等 Xs」；
  // 任务 label 反查得到时补在条件前（「等 go build」比「等任务完成」更有信息量）。
  const waitingSummary =
    waitInfo && running
      ? `⏳ 等待 ${waitInfo.label}… 已等 ${waitedSec}s${jobLabel ? `（${clip(jobLabel, 40)}）` : ""}`
      : null;
  const summary = errorSummary ?? waitingSummary ?? (running ? "执行中…" : argsSummary);

  // todo 契约批②：todo 调用渲染成**纯摘要行**（拍板⑥——不展开参数）：三态计数
  // + 当前进行项。清单的完整呈现面是计划条（Composer/子会话页），时间线上留一行
  // 状态跳变即可——每次 todo 调用 = 一次进度更新，视觉上「清单出来之后有痕迹」。
  // items 解析放在所有早 return 之前（hooks 规则）。
  const todoDone = todoItems.filter((it) => it.status === "done").length;
  const todoActive = todoItems.filter((it) => it.status === "active").length;
  const todoPending = todoItems.filter((it) => it.status === "pending").length;
  const todoFocus = todoItems.find((it) => it.status === "active")?.content;

  if (block.name === "todo") {
    return (
      <div className={"tool-block todo-row" + (running ? " trow-running" : "") + (block.isError ? " trow-error" : "")} data-uid={dataUid} ref={rootRef}>
        <div className="trow-row" role={expandable ? "button" : undefined} tabIndex={expandable ? 0 : undefined}>
          <span className="trow-leading" aria-hidden>
            {running || block.isError ? (
              <span className={"sdot" + (running ? " run" : " err")} />
            ) : (
              <svg className="trow-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
                <path d="M13 5h8" /><path d="M13 12h8" /><path d="M13 19h8" />
                <path d="m3 17 2 2 4-4" /><path d="m3 7 2 2 4-4" />
              </svg>
            )}
          </span>
          <span className="trow-title">任务清单</span>
          <span className="trow-sep" aria-hidden />
          {block.isError ? (
            <span className="trow-summary err">{errorSummary}</span>
          ) : (
            <span className="trow-summary">
              {todoItems.length === 0
                ? "清单已清空"
                : `✓ ${todoDone} · ▶ ${todoActive} · ○ ${todoPending}${todoFocus ? ` → ${todoFocus}` : ""}`}
            </span>
          )}
        </div>
      </div>
    );
  }

  return (
    <div
      className={"trow" + (running ? " trow-running" : "") + (block.isError ? " trow-error" : "") + (open ? " trow-open" : "")}
      data-uid={dataUid}
      ref={rootRef}
    >
      <div
        className="trow-row"
        role={expandable ? "button" : undefined}
        tabIndex={expandable ? 0 : undefined}
        aria-expanded={expandable ? open : undefined}
        onClick={expandable ? () => setOpen((o) => !o) : undefined}
        onKeyDown={(e) => {
          if (expandable && (e.key === "Enter" || e.key === " ")) {
            e.preventDefault();
            setOpen((o) => !o);
          }
        }}
      >
        {/* leading：运行/出错 = StateDot；空闲 = 图标（hover 淡出换 chevron 提示可展开） */}
        <span className="trow-leading" aria-hidden>
          {running || block.isError ? (
            <span className={"sdot" + (running ? " run" : " err")} />
          ) : (
            <>
              <svg className="trow-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
                <path d="M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z" />
              </svg>
              <svg className="trow-chev" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                <path d="m6 9 6 6 6-6" />
              </svg>
            </>
          )}
        </span>
        <span className="trow-title">{title}</span>
        <span className="trow-sep" aria-hidden />
        <span className={"trow-summary" + (errorSummary ? " err" : "")}>{summary}</span>
      </div>
      {bodyMounted && (
        <div className="trow-body" ref={bodyRef}>
          <TerminalCard
            command={args.command ?? ""}
            cwd={args.cwd}
            toolName={block.name}
            toolArgs={block.arguments}
            output={block.result}
            running={running}
            isError={block.isError}
          />
        </div>
      )}
    </div>
  );
}
