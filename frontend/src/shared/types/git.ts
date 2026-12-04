// Git 管理页（git.overview / git.diff / git.commit / git.log 的 wire 形态；全部只读查询）。

/** 主检出的一条未提交/未跟踪变更。kind: modified | added | deleted | untracked。 */
export interface GitChange {
  path: string;
  kind: string;
  staged?: boolean;
}

/** 一条分支：主检出当前分支（current=true）、其他本地分支或遗留会话分支。 */
export interface GitBranchInfo {
  name: string;
  current: boolean;
  ahead: number;
  behind: number;
  last_message?: string;
  last_when?: string;
  /** 遗留会话分支才有（普通本地分支整键缺席）。 */
  session_id?: string;
  session_title?: string;
  archived?: boolean;
  has_worktree?: boolean;
  worktree_path?: string;
  dirty_count?: number;
  merged?: boolean;
}

/** 一条提交（git log 条目；when 为 ISO，相对时间由前端折算）。 */
export interface GitCommitInfo {
  hash: string;
  message: string;
  author: string;
  when: string;
}

/** git.overview 结果：项目主检出的只读快照。 */
export interface GitOverview {
  path: string;
  branch: string;
  dirty: GitChange[];
  branches: GitBranchInfo[];
  commits: GitCommitInfo[];
  has_more_log?: boolean;
}

/** 提交中单个改动文件的统计。 */
export interface GitCommitFile {
  path: string;
  kind: "modified" | "added" | "deleted" | "renamed" | string;
  additions: number;
  deletions: number;
  binary?: boolean;
}

/** git.commit 结果：单条提交的完整元信息与改动文件清单。 */
export interface GitCommitDetail {
  hash: string;
  parents?: string[];
  message: string;
  body?: string;
  author: string;
  email?: string;
  when: string;
  additions: number;
  deletions: number;
  files: GitCommitFile[];
}

/** git.log 结果：分页与关键字检索的提交列表。 */
export interface GitLogResult {
  commits: GitCommitInfo[];
  has_more: boolean;
}
