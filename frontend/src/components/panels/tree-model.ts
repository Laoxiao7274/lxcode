// 会话树面板的纯函数层（**不 import React**——组件与 node:test 共用同一份判定，
// 测试不必拉起渲染层）。
//
// **只展示用户消息**（2026-12 用户拍板）：后端 chat.tree 只回 user 节点，这里
// 把骨架行直接铺成面板行——每条 user 一行、parent_seq 就是树上的父子（后端已算
// 成「树上最近前驱 user」），没有折叠、没有统计折叠、没有过滤档。
//
// 交互语义：
//   - on_path=false 的行是**在另一条分支上**——可见（灰化），单击无副作用
//     （App 的 handleTreeJump 只滚动 on_path 行，绝不改 leaf）；徽标「在分支上」
//     提示它与当前对话无关；
//   - off_path 行**不标 leaf**（「你在这里」只属于当前路径）。
import type { ThreadBlock } from "../../shared/blocks";
import type { ChatTreeResult, SegmentInfo, TreeNode } from "../../shared/types";
import { outlineLabel } from "./outline";

/** 面板要画的一行（= 一条 user 消息）。 */
export interface TreeRow {
  seq: number;
  /** 树上父行的 seq（0 = 树根；后端已按「最近前驱 user」给出）。
   *  **仅数据语义**：面板是平级列表（2026-12 用户拍板），不做缩进/层级渲染。 */
  parentSeq: number;
  kind: "user";
  /** 单行摘要（复用 outlineLabel，与右侧既有面板同一份实现）。 */
  label: string;
  /** 轮次序号（真实 user 消息从 1 起）。 */
  turn?: number;
  /** 跳转锚点 = 自己（user 行本身带 seq 的块）。 */
  userSeq: number;
  /** 树上的直接子行数（>1 = 分支点）。 */
  children: number;
  /** 是否在当前 leaf 路径上（false = 在另一条分支上）。 */
  onPath: boolean;
  /** === 当前 leaf 的 user（「你在这里」）。 */
  isLeaf: boolean;
  /** 该轮可还原的文件改动数（含子会话；0 = 没有，面板不渲染徽标）。 */
  files: number;
  /** 其中来自子会话的改动数（files 的子集）。 */
  childFiles: number;
  /** 该轮无法快照的写（user-only 树上无数据源，恒 0——字段保留兼容）。 */
  external: number;
  /** 畸形数据（父节点缺失/成环）——如实标出，不隐藏节点。 */
  orphan: boolean;
  /** 在另一条分支上（on_path=false 的显示语义，组件按它渲染「在分支上」徽标）。 */
  onBranch: boolean;
  /** 这一轮有正在跑的派发（子任务运行中——2026-12 运行指示；行上补 spinner）。
   *  缺省 false：历史回放的树行不带它（纯导航数据零变化）。 */
  running?: boolean;
  /** 1B 轻量徽标：这一轮派发过的子 Agent 名称清单（去重）。 */
  dispatches?: string[];
  /** 所属对话段编号（0 起，与 segments[].index 对齐）。 */
  segment?: number;
  /** 是否已被上下文压缩折叠（true = 右侧会话树默认折叠成「已压缩 N 轮」）。 */
  compacted?: boolean;
}

/** 树 → 面板行（按 seq 升序 = 时间顺序；后端已保证 parent 恒小于 seq）。
 *
 *  **平级列表（2026-12 用户拍板）**：忽略 parent 深度，按 seq 平铺——分支结构仍在
 *  数据里（parentSeq / onPath），视觉上不表达父子（off_path 行靠灰化 + title 标出）。
 *  畸形数据不炸（与后端同一条纪律）：断链/环/缺父的行仍渲染，orphan 标出、挂 root。 */
export function flattenTree(tree: ChatTreeResult | null | undefined): TreeRow[] {
  if (!tree) return [];
  const nodes = tree.nodes ?? [];

  const bySeq = new Map<number, TreeNode>();
  for (const n of nodes) bySeq.set(n.seq, n);

  /** 树上父行的 seq（0 = 根）：parent 在结果里就是它自己，不在（畸形/截断）钳到根。 */
  const parentOf = new Map<number, number>();
  for (const n of nodes) {
    const p = n.parentSeq;
    parentOf.set(n.seq, p > 0 && bySeq.has(p) ? p : 0);
  }

  const leafUser = tree.leafSeq > 0 && bySeq.get(tree.leafSeq)?.kind === "user" ? tree.leafSeq : 0;
  const rows: TreeRow[] = [];
  for (const n of nodes) {
    rows.push({
      seq: n.seq,
      parentSeq: parentOf.get(n.seq) ?? 0,
      kind: "user",
      label: outlineLabel(n.summary ?? "", 48) || "（空消息）",
      ...(n.turn && n.turn > 0 ? { turn: n.turn } : {}),
      userSeq: n.seq,
      children: n.children ?? 0,
      onPath: n.onPath,
      isLeaf: n.seq === leafUser,
      files: n.files ?? 0,
      childFiles: n.childFiles ?? 0,
      external: 0,
      orphan: n.orphan === true,
      onBranch: !n.onPath,
      ...(n.dispatches?.length ? { dispatches: n.dispatches } : {}),
      ...(n.segment !== undefined ? { segment: n.segment } : {}),
      ...(n.compacted ? { compacted: true } : {}),
    });
  }
  return rows;
}

/** 段内项：要么是一段连续被压缩的轮次折叠块，要么是一条平铺展开的轮次行。 */
export type TreeSectionItem =
  | { kind: "compacted"; key: string; rows: TreeRow[] }
  | { kind: "row"; row: TreeRow };

/** 按对话段分组的会话树结构：历史段（active=false）默认折叠，当前段内连续已压缩轮次折叠。 */
export interface TreeSegmentSection {
  index: number;
  title: string;
  turns: number;
  handoff?: string;
  startSeq: number;
  endSeq: number;
  active: boolean;
  rows: TreeRow[];
  items: TreeSectionItem[];
}

function foldCompactedRuns(rows: TreeRow[], segIndex: number): TreeSectionItem[] {
  const items: TreeSectionItem[] = [];
  let buf: TreeRow[] = [];
  const flush = () => {
    if (buf.length === 0) return;
    items.push({ kind: "compacted", key: `c-${segIndex}-${buf[0].seq}`, rows: buf });
    buf = [];
  };
  for (const r of rows) {
    if (r.compacted) {
      buf.push(r);
    } else {
      flush();
      items.push({ kind: "row", row: r });
    }
  }
  flush();
  return items;
}

/** 把平铺的 TreeRow 按段元数据（segments）分组，并在每段内把连续已压缩轮次折叠为组。 */
export function buildTreeSections(rows: TreeRow[], segments?: SegmentInfo[]): TreeSegmentSection[] {
  if (!segments || segments.length <= 1) {
    const seg = segments?.[0];
    return [{
      index: seg?.index ?? 0,
      title: seg?.title ?? "",
      turns: seg?.turns ?? rows.length,
      ...(seg?.handoff ? { handoff: seg.handoff } : {}),
      startSeq: seg?.start_seq ?? (rows[0]?.seq ?? 0),
      endSeq: seg?.end_seq ?? (rows[rows.length - 1]?.seq ?? 0),
      active: true,
      rows,
      items: foldCompactedRuns(rows, seg?.index ?? 0),
    }];
  }

  const bySeg = new Map<number, TreeRow[]>();
  for (const r of rows) {
    const idx = r.segment ?? 0;
    const list = bySeg.get(idx);
    if (list) list.push(r);
    else bySeg.set(idx, [r]);
  }

  return segments.map((seg) => {
    const segRows = bySeg.get(seg.index) ?? [];
    return {
      index: seg.index,
      title: seg.title || (seg.active ? "当前对话段" : `对话段 ${seg.index + 1}`),
      turns: seg.turns || segRows.length,
      ...(seg.handoff ? { handoff: seg.handoff } : {}),
      startSeq: seg.start_seq,
      endSeq: seg.end_seq,
      active: Boolean(seg.active),
      rows: segRows,
      items: foldCompactedRuns(segRows, seg.index),
    };
  });
}

/** 本地快速过滤：按摘要或子 Agent 名不区分大小写子串匹配。 */
export function filterTreeRows(rows: TreeRow[], query: string): TreeRow[] {
  const q = query.trim().toLowerCase();
  if (!q) return rows;
  return rows.filter((r) =>
    r.label.toLowerCase().includes(q)
    || (r.dispatches?.some((d) => d.toLowerCase().includes(q)) ?? false),
  );
}

/** 截断提示（truncated=true 显示「更早的 N 个节点未加载」）。 */
export function truncationNote(tree: ChatTreeResult | null | undefined): { count: number; text: string } | null {
  if (!tree?.truncated) return null;
  const count = Math.max(0, tree.total - tree.nodes.length);
  // 数字为 0（total 缺失/后端补齐导致节点数等于 total）时**不编一个 0**：
  // 说"还有更早的节点没加载"，不说"还有 0 个"。
  return count > 0
    ? { count, text: `更早的 ${count} 条消息未加载` }
    : { count: 0, text: "更早的消息未加载" };
}

/** 文件徽标：0 时返回 null（**不显示「0 文件」**——零值 = 没有这个事实）。
 *  含子会话时追加「· N 子 Agent」（用户要知道这一轮的文件不全是自己改的）。 */
export function filesBadge(row: Pick<TreeRow, "files" | "childFiles">): string | null {
  if (!row.files || row.files <= 0) return null;
  return row.childFiles && row.childFiles > 0
    ? `${row.files} 文件 · ${row.childFiles} 子 Agent`
    : `${row.files} 文件`;
}

/** 分支标记：直接子行 > 1 时显示「N 分支」。 */
export function branchBadge(row: Pick<TreeRow, "children">): string | null {
  return row.children > 1 ? `${row.children} 分支` : null;
}

/** 「在分支上」徽标：off_path 行常显（这条消息不在当前对话里——点了会切过去）。 */
export function onBranchBadge(row: Pick<TreeRow, "onPath">): string | null {
  return row.onPath ? null : "在分支上";
}

/** seq → 块 uid 的映射（跳转用）。
 *
 *  **只有 kind === "user" 的块带 seq**（dispatch/assistant/tool 块没有）——所以映射
 *  表只收 user 块；树行是 user 节点，它的跳转锚点就是自己。 */
export function userSeqUid(blocks: ThreadBlock[]): Map<number, number> {
  const map = new Map<number, number>();
  for (const b of blocks) {
    if (b.kind === "user" && typeof b.seq === "number") map.set(b.seq, b.uid);
  }
  return map;
}

/** 给树行标注「这一轮有正在跑的派发」（2026-12 运行指示的**纯函数层**——
 *  组件与 node:test 共用同一份判定）。
 *
 *  轮次区间的判定与 turns.ts 同一条规则：一条 user 开一轮，其后到下一条 user
 *  之前的 dispatch 块都归它——但这里不依赖 turns.ts（树行的 seq 与块的 seq 是
 *  两个空间：树行按 seq 排序给出边界，块列表按时间顺序切区间）。对每个 user
 *  seq，检查本轮区间内的 dispatch 块，任一 dispatch id 命中 dispatchBusy=true
 *  即该轮 running。
 *
 *  dispatchBusy 的数据源与既有 busy 同源（dispatchChild 映射 + 子会话 state.busy
 *  ——见 App 的 dispatchBusy），不新增请求。返回**新行数组**（不原处改——
 *  sessionTree.rows 的引用属于缓存语义，React 状态里不可变）。 */
export function markRunningRounds(
  rows: TreeRow[],
  blocks: ThreadBlock[],
  dispatchBusy: Record<string, boolean> | undefined,
): TreeRow[] {
  if (!dispatchBusy || Object.keys(dispatchBusy).length === 0) return rows;
  // user seq 升序（树行本来就是按 seq 升序的）+ 各轮的 dispatch id 集合。
  const userSeqs: number[] = [];
  for (const b of blocks) {
    if (b.kind === "user" && typeof b.seq === "number") userSeqs.push(b.seq);
  }
  if (userSeqs.length === 0) return rows;
  // 每轮区间 [userSeqs[i], userSeqs[i+1])（按下标切，不重不漏）内的 dispatch id。
  const busyByRound = new Map<number, boolean>();
  let round = -1;
  for (const b of blocks) {
    if (b.kind === "user") {
      round++;
      continue;
    }
    if (round < 0 || b.kind !== "dispatch" || b.status === "done") continue;
    if (dispatchBusy[b.id]) busyByRound.set(userSeqs[round], true);
  }
  if (busyByRound.size === 0) return rows;
  return rows.map((row) =>
    busyByRound.get(row.seq) ? { ...row, running: true } : row,
  );
}
