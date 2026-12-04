// Git 管理页的数据映射层与统一 Diff 解析器（纯函数，单测直测）。
import type { GitOverview } from "../../shared/types";

export type GitTab = "changes" | "history" | "branches";
export type GitChangeKind = "modified" | "added" | "deleted" | "untracked" | "renamed";

export interface GitChange {
  path: string;
  kind: GitChangeKind;
  staged?: boolean;
}

export interface GitBranch {
  name: string;
  current: boolean;
  ahead: number;
  behind: number;
  lastMessage?: string;
  lastWhen?: string;
  /** 遗留会话分支才有（普通本地分支缺省）。 */
  sessionId?: string;
  sessionTitle?: string;
  archived?: boolean;
  hasWorktree?: boolean;
  worktreePath?: string;
  dirtyCount?: number;
  merged?: boolean;
}

export interface GitCommit {
  id: string;
  message: string;
  author: string;
  when: string; // ISO（后端给），相对时间由前端折算
}

export interface GitWorktree {
  id: string;
  sessionId: string;
  title: string;
  branch: string;
  /** 工作树目录的真实路径；已释放 = 空串（分支保留、目录不在）。 */
  path: string;
  state: "clean" | "changes" | "released";
  changedFiles: number;
  archived?: boolean;
}

export interface GitWorkbenchState {
  changes: GitChange[];
  branches: GitBranch[];
  commits: GitCommit[];
  hasMoreLog: boolean;
  worktrees: GitWorktree[];
}

export interface ParsedDiffLine {
  kind: "meta" | "hunk" | "add" | "del" | "context";
  oldLine: number | null;
  newLine: number | null;
  text: string;
}

const CHANGE_KINDS: ReadonlySet<string> = new Set(["modified", "added", "deleted", "untracked", "renamed"]);

/** kindOf 把 wire 上的 kind 字符串折成页面的类别枚举（未知值按 modified 兜底）。 */
export function kindOf(raw: string): GitChangeKind {
  return CHANGE_KINDS.has(raw) ? (raw as GitChangeKind) : "modified";
}

/** gitOverviewToState 把 git.overview 结果映射成页面状态（纯函数，测试钉它）。 */
export function gitOverviewToState(overview: GitOverview): GitWorkbenchState {
  const branches: GitBranch[] = overview.branches.map((info) => ({
    name: info.name,
    current: info.current,
    ahead: info.ahead ?? 0,
    behind: info.behind ?? 0,
    lastMessage: info.last_message,
    lastWhen: info.last_when,
    sessionId: info.session_id,
    sessionTitle: info.session_title,
    archived: info.archived,
    hasWorktree: info.has_worktree,
    worktreePath: info.worktree_path,
    dirtyCount: info.dirty_count,
    merged: info.merged,
  }));
  const worktrees: GitWorktree[] = branches
    .filter((branch) => branch.sessionId)
    .map((branch) => ({
      id: branch.sessionId!,
      sessionId: branch.sessionId!,
      title: branch.sessionTitle || "未命名会话",
      branch: branch.name,
      path: branch.worktreePath ?? "",
      state: branch.hasWorktree ? (branch.dirtyCount ? "changes" : "clean") : "released",
      changedFiles: branch.dirtyCount ?? 0,
      archived: branch.archived,
    }));
  return {
    changes: (overview.dirty ?? []).map((change) => ({
      path: change.path,
      kind: kindOf(change.kind),
      staged: change.staged,
    })),
    branches,
    commits: (overview.commits ?? []).map((commit) => ({
      id: commit.hash,
      message: commit.message,
      author: commit.author,
      when: commit.when,
    })),
    hasMoreLog: Boolean(overview.has_more_log),
    worktrees,
  };
}

/** shortHash 把 40 位提交哈希折成 7 位短码。 */
export function shortHash(hash: string): string {
  return hash.length > 7 ? hash.slice(0, 7) : hash;
}

/** countDiffLines 数 diff 文本里的新增/删除行（+/- 前缀；@@ hunk 头与 +++ / --- 文件头不计）。 */
export function countDiffLines(diff: string): { additions: number; deletions: number } {
  let additions = 0;
  let deletions = 0;
  for (const line of diff.split("\n")) {
    if (line.startsWith("+++") || line.startsWith("---") || line.startsWith("@@")) continue;
    if (line.startsWith("+")) additions += 1;
    else if (line.startsWith("-")) deletions += 1;
  }
  return { additions, deletions };
}

const HUNK_RE = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

/** parseUnifiedDiff 解析 unified diff 文本，产出带双行号（旧行号 | 新行号）的渲染行。 */
export function parseUnifiedDiff(diff: string): ParsedDiffLine[] {
  if (!diff) return [];
  const rawLines = diff.split("\n");
  // 去掉末尾因尾换行产生的空串
  if (rawLines.length > 0 && rawLines[rawLines.length - 1] === "") {
    rawLines.pop();
  }
  let oldLn = 0;
  let newLn = 0;
  let inHunk = false;
  const out: ParsedDiffLine[] = [];
  for (const line of rawLines) {
    if (
      line.startsWith("diff --git ") ||
      line.startsWith("index ") ||
      line.startsWith("new file mode") ||
      line.startsWith("deleted file mode") ||
      line.startsWith("old mode") ||
      line.startsWith("new mode") ||
      line.startsWith("similarity index") ||
      line.startsWith("rename from ") ||
      line.startsWith("rename to ") ||
      line.startsWith("+++") ||
      line.startsWith("---") ||
      line.startsWith("Binary files ")
    ) {
      out.push({ kind: "meta", oldLine: null, newLine: null, text: line });
      continue;
    }
    const hm = HUNK_RE.exec(line);
    if (hm) {
      oldLn = Number.parseInt(hm[1], 10);
      newLn = Number.parseInt(hm[2], 10);
      inHunk = true;
      out.push({ kind: "hunk", oldLine: null, newLine: null, text: line });
      continue;
    }
    if (line.startsWith("+")) {
      const ln = inHunk ? newLn++ : (newLn = newLn + 1);
      out.push({ kind: "add", oldLine: null, newLine: ln, text: line });
    } else if (line.startsWith("-")) {
      const ln = inHunk ? oldLn++ : null;
      out.push({ kind: "del", oldLine: ln, newLine: null, text: line });
    } else if (line.startsWith("\\ No newline")) {
      out.push({ kind: "meta", oldLine: null, newLine: null, text: line });
    } else {
      const ol = inHunk ? oldLn++ : null;
      const nl = inHunk ? newLn++ : null;
      out.push({ kind: "context", oldLine: ol, newLine: nl, text: line });
    }
  }
  return out;
}

/** relativeWhen 把 ISO 时间折成简短相对文案（后端只给 ISO，展示层折算）。 */
export function relativeWhen(iso: string): string {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return iso;
  const ms = Date.now() - t;
  const minute = 60_000;
  if (ms < minute) return "刚刚";
  if (ms < 60 * minute) return `${Math.floor(ms / minute)} 分钟前`;
  if (ms < 24 * 60 * minute) return `${Math.floor(ms / (60 * minute))} 小时前`;
  if (ms < 7 * 24 * 60 * minute) return `${Math.floor(ms / (24 * 60 * minute))} 天前`;
  const d = new Date(t);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

/** formatDateTime 把 ISO 时间格式化为精确本地时间（YYYY-MM-DD HH:mm），供提交详情展示。 */
export function formatDateTime(iso: string): string {
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return iso;
  const d = new Date(t);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** 变更类别徽标字母（modified→M / added→A / deleted→D / untracked→U / renamed→R）。 */
export function kindGlyph(kind: GitChangeKind): string {
  switch (kind) {
    case "added": return "A";
    case "deleted": return "D";
    case "untracked": return "U";
    case "renamed": return "R";
    default: return "M";
  }
}
