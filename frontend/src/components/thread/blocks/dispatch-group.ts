// 连续 dispatch 块归并纯函数与触发行文案计算（仿 Antigravity 极简子代理交互）：
// 时间线里连续的 1~N 个子代理派发收合为一条无边框极简文字触发行（如「4 个子代理 运行中」），
// 悬停或点击后在上方弹出精简浮层列表逐项查看/打开子会话，避免主对话被多张卡片打断。
import type { ThreadBlock } from "../../../shared/store";
import { groupReadFileBlocks, type GroupedThreadItem } from "./read-group";

export type DispatchBlockItem = Extract<ThreadBlock, { kind: "dispatch" }>;

export type ThreadRenderItem =
  | GroupedThreadItem
  | { kind: "dispatchGroup"; key: number; blocks: DispatchBlockItem[] };

/** 先沿用既有的连续同文件 read_file 归并，再把连续的 dispatch 块归并为 dispatchGroup。 */
export function groupThreadBlocks(blocks: readonly ThreadBlock[]): ThreadRenderItem[] {
  const afterRead = groupReadFileBlocks(blocks);
  const out: ThreadRenderItem[] = [];
  let i = 0;
  while (i < afterRead.length) {
    const cur = afterRead[i];
    if (cur.kind !== "block" || cur.block.kind !== "dispatch") {
      out.push(cur);
      i += 1;
      continue;
    }
    const run: DispatchBlockItem[] = [cur.block];
    let j = i + 1;
    while (j < afterRead.length) {
      const next = afterRead[j];
      if (next.kind !== "block" || next.block.kind !== "dispatch") break;
      run.push(next.block);
      j += 1;
    }
    out.push({ kind: "dispatchGroup", key: run[0].uid, blocks: run });
    i = j;
  }
  return out;
}

export interface DispatchGroupSummary {
  lead: string;
  accent: string;
  running: boolean;
  hasError: boolean;
  total: number;
  runningCount: number;
  failedCount: number;
}

/** 构造触发行极简文案（例：「4 个子代理」+「运行中」/「已完成」/「1 个失败」）。 */
export function summarizeDispatchGroup(blocks: readonly DispatchBlockItem[]): DispatchGroupSummary {
  const total = blocks.length;
  let runningCount = 0;
  let failedCount = 0;
  for (const b of blocks) {
    if (b.status !== "done") runningCount += 1;
    else if (b.isError) failedCount += 1;
  }
  if (runningCount > 0) {
    const lead = runningCount === total ? `${total} 个子代理` : `${runningCount}/${total} 个子代理`;
    return { lead, accent: "运行中", running: true, hasError: failedCount > 0, total, runningCount, failedCount };
  }
  if (failedCount > 0) {
    return {
      lead: `${total} 个子代理`,
      accent: failedCount === total ? "失败" : `${failedCount} 个失败`,
      running: false,
      hasError: true,
      total,
      runningCount: 0,
      failedCount,
    };
  }
  return { lead: `${total} 个子代理`, accent: "已完成", running: false, hasError: false, total, runningCount: 0, failedCount: 0 };
}
