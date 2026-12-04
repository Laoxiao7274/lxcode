// Git 管理页：项目主检出的只读工作台（git.overview / git.diff / git.commit / git.log）。
import { useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { gsap } from "gsap";
import { motionAllowed } from "../../shared/motion";
import type { AgentSource, GitOverview, ProjectMeta } from "../../shared/types";
import { Button, Select } from "../form";
import { GitDiffPanel } from "./GitDiffView";
import { GitHistoryPanel } from "./GitHistoryPanel";
import {
  gitOverviewToState,
  kindGlyph,
  relativeWhen,
  shortHash,
  type GitBranch,
  type GitChange,
  type GitTab,
  type GitWorkbenchState,
  type GitWorktree,
} from "./git-model";

const EMPTY_STATE: GitWorkbenchState = {
  changes: [],
  branches: [],
  commits: [],
  hasMoreLog: false,
  worktrees: [],
};

const TABS: Array<{ id: GitTab; label: string }> = [
  { id: "changes", label: "变更" },
  { id: "history", label: "历史" },
  { id: "branches", label: "分支" },
];

type ChangeFilter = "all" | "staged" | "unstaged" | "untracked";

export function GitWorkbenchPage({
  source,
  projects,
  projectId,
  onProjectChange,
  onOpenSession,
}: {
  source: AgentSource;
  projects: ProjectMeta[];
  projectId: string;
  onProjectChange: (id: string) => void;
  onOpenSession: (id: string) => void;
}) {
  const project = projects.find((item) => item.id === projectId);
  const [tab, setTab] = useState<GitTab>("changes");
  const [displayedTab, setDisplayedTab] = useState<GitTab>("changes");
  const tabPanelRef = useRef<HTMLDivElement>(null);
  const firstTabDisplay = useRef(true);

  const [overview, setOverview] = useState<GitOverview | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [reloadTick, setReloadTick] = useState(0);
  const [pathCopied, setPathCopied] = useState(false);

  const [changeQuery, setChangeQuery] = useState("");
  const [changeFilter, setChangeFilter] = useState<ChangeFilter>("all");

  useEffect(() => {
    if (!projectId) {
      setOverview(null);
      return;
    }
    let alive = true;
    setLoading(true);
    setError("");
    source.gitOverview(projectId)
      .then((o) => { if (alive) setOverview(o); })
      .catch((e) => { if (alive) { setOverview(null); setError(e instanceof Error ? e.message : String(e)); } })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [source, projectId, reloadTick]);

  const state = useMemo(() => (overview ? gitOverviewToState(overview) : EMPTY_STATE), [overview]);
  const changes = state.changes;
  const branches = state.branches;
  const commits = state.commits;
  const worktrees = state.worktrees;
  const currentBranchInfo = branches.find((branch) => branch.current);
  const currentBranch = currentBranchInfo?.name ?? "—";
  const latestCommit = commits[0];

  const stagedCount = useMemo(() => changes.filter((c) => c.staged).length, [changes]);
  const untrackedCount = useMemo(() => changes.filter((c) => c.kind === "untracked").length, [changes]);

  const filteredChanges = useMemo(() => {
    const q = changeQuery.trim().toLowerCase();
    return changes.filter((c) => {
      if (changeFilter === "staged" && !c.staged) return false;
      if (changeFilter === "unstaged" && (c.staged || c.kind === "untracked")) return false;
      if (changeFilter === "untracked" && c.kind !== "untracked") return false;
      if (q && !c.path.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [changes, changeFilter, changeQuery]);

  const [selectedPath, setSelectedPath] = useState("");
  useEffect(() => {
    if (selectedPath && filteredChanges.some((change) => change.path === selectedPath)) return;
    setSelectedPath(filteredChanges[0]?.path ?? "");
  }, [filteredChanges, selectedPath]);
  const selectedChange = filteredChanges.find((change) => change.path === selectedPath);

  useLayoutEffect(() => {
    if (tab === displayedTab) return;
    const outgoing = tabPanelRef.current;
    if (!outgoing || !motionAllowed()) {
      setDisplayedTab(tab);
      return;
    }
    const context = gsap.context(() => {
      gsap.to(outgoing, {
        opacity: 0,
        y: -4,
        duration: 0.12,
        ease: "power1.in",
        onComplete: () => setDisplayedTab(tab),
      });
    }, outgoing);
    return () => { context.revert(); };
  }, [tab, displayedTab]);

  useLayoutEffect(() => {
    if (firstTabDisplay.current) {
      firstTabDisplay.current = false;
      return;
    }
    const incoming = tabPanelRef.current;
    if (!incoming || !motionAllowed()) return;
    const context = gsap.context(() => {
      gsap.fromTo(incoming, { opacity: 0, y: 5 }, {
        opacity: 1,
        y: 0,
        duration: 0.18,
        ease: "power2.out",
        clearProps: "transform,opacity",
      });
    }, incoming);
    return () => { context.revert(); };
  }, [displayedTab]);

  const copyRepoPath = () => {
    if (!project?.path || !navigator.clipboard) return;
    void navigator.clipboard.writeText(project.path).then(() => {
      setPathCopied(true);
      window.setTimeout(() => setPathCopied(false), 1500);
    });
  };

  const localBranches = useMemo(() => branches.filter((b) => !b.sessionId), [branches]);
  const legacySessionBranches = useMemo(() => branches.filter((b) => Boolean(b.sessionId)), [branches]);

  return (
    <div className="git-page" data-git-page>
      <header className="git-head">
        <div className="git-heading">
          <div className="git-title-row">
            <h1 className="git-title">Git 管理</h1>
            <span className="git-readonly-badge" title="只读工作台：在会话里让 Agent 提交或推送">只读视图</span>
          </div>
          {project && (
            <button
              type="button"
              className="git-project-path-btn"
              title="点击复制仓库路径"
              onClick={copyRepoPath}
            >
              <code>{project.path}</code>
              <span>{pathCopied ? "已复制" : "复制路径"}</span>
            </button>
          )}
        </div>

        <div className="git-head-controls">
          {projects.length > 0 ? (
            <div className="git-project-select" data-git-project-select>
              <Select
                value={project?.id ?? ""}
                onChange={onProjectChange}
                groups={[{ options: projects.map((item) => ({ value: item.id, label: item.name, desc: item.path })) }]}
                placeholder="选择项目"
                ariaLabel="选择 Git 项目"
              />
            </div>
          ) : (
            <span className="git-no-project">暂无项目</span>
          )}
          {project && (
            <button
              type="button"
              className={"git-refresh-btn" + (loading ? " spinning" : "")}
              disabled={loading}
              title="刷新仓库状态"
              aria-label="刷新仓库状态"
              onClick={() => setReloadTick((n) => n + 1)}
            >
              <RefreshGlyph />
              <span>{loading ? "刷新中" : "刷新"}</span>
            </button>
          )}
        </div>
      </header>

      {!project ? (
        <div className="git-empty" data-git="empty">
          <div className="git-empty-icon" aria-hidden>
            <BranchGlyph />
          </div>
          <h2>先添加一个项目仓库</h2>
          <p>从侧栏「项目」旁的 + 注册本地仓库，然后回来查看 Git 工作台。</p>
        </div>
      ) : loading && !overview ? (
        <div className="git-empty" data-git="loading">
          <div className="git-empty-icon" aria-hidden><BranchGlyph /></div>
          <h2>正在读取仓库状态…</h2>
          <p>正在查询工作区变更、提交历史与本地分支。</p>
        </div>
      ) : error ? (
        <div className="git-empty" data-git="error">
          <div className="git-empty-icon" aria-hidden><BranchGlyph /></div>
          <h2>无法读取仓库状态</h2>
          <p className="git-error" role="alert">{error}</p>
          <Button type="button" variant="ghost" onClick={() => setReloadTick((n) => n + 1)}>重试</Button>
        </div>
      ) : (
        <>
          <section className="git-repo-strip" aria-label="仓库概览">
            <div className="git-current-branch">
              <BranchGlyph />
              <strong>{currentBranch}</strong>
              {(currentBranchInfo?.ahead ?? 0) > 0 || (currentBranchInfo?.behind ?? 0) > 0 ? (
                <span className="git-branch-ahead">↑ {currentBranchInfo?.ahead} ↓ {currentBranchInfo?.behind}</span>
              ) : null}
              {latestCommit && (
                <span className="git-latest-pill" title={latestCommit.message}>
                  <code>{shortHash(latestCommit.id)}</code>
                  <span>{latestCommit.message}</span>
                  <em>{relativeWhen(latestCommit.when)}</em>
                </span>
              )}
            </div>
            <div className="git-repo-metrics">
              <span><b>{changes.length}</b> 未提交</span>
              {stagedCount > 0 && <span className="git-metric-staged"><b>{stagedCount}</b> 已暂存</span>}
              <span><b>{localBranches.length}</b> 分支</span>
            </div>
          </section>

          <div className="git-tabs" role="group" aria-label="Git 工作台视图">
            {TABS.map((item) => {
              const count = item.id === "changes"
                ? changes.length
                : item.id === "branches"
                  ? branches.length
                  : 0;
              return (
                <button
                  key={item.id}
                  type="button"
                  className={"git-tab" + (tab === item.id ? " on" : "")}
                  aria-pressed={tab === item.id}
                  onClick={() => setTab(item.id)}
                  data-git-tab={item.id}
                >
                  {item.label}
                  {count > 0 && <span className="git-tab-count">{count}</span>}
                </button>
              );
            })}
          </div>

          <div className="git-tab-panel" ref={tabPanelRef} data-git-tab-panel={displayedTab}>
            {displayedTab === "changes" && (
              <div className="git-changes-layout" data-git="changes">
                <section className="git-panel git-changes-panel" aria-label="文件变更">
                  <div className="git-panel-head">
                    <div>
                      <h2>工作区变更</h2>
                      <p>相对 HEAD 的实时差异（含已暂存与未跟踪）</p>
                    </div>
                    <span className="git-count-pill">{filteredChanges.length}</span>
                  </div>

                  {changes.length > 0 && (
                    <div className="git-filter-stack">
                      <input
                        type="search"
                        className="git-filter-input"
                        value={changeQuery}
                        onChange={(e) => setChangeQuery(e.target.value)}
                        placeholder="按文件路径过滤…"
                        aria-label="过滤变更文件"
                      />
                      {(stagedCount > 0 || untrackedCount > 0) && (
                        <div className="git-filter-chips" role="group" aria-label="按状态筛选">
                          {(
                            [
                              ["all", `全部 ${changes.length}`],
                              ...(stagedCount > 0 ? [["staged", `已暂存 ${stagedCount}`] as const] : []),
                              ["unstaged", `未暂存 ${changes.length - stagedCount - untrackedCount}`],
                              ...(untrackedCount > 0 ? [["untracked", `未跟踪 ${untrackedCount}`] as const] : []),
                            ] as Array<readonly [ChangeFilter, string]>
                          ).map(([id, label]) => (
                            <button
                              key={id}
                              type="button"
                              className={"git-filter-chip" + (changeFilter === id ? " on" : "")}
                              aria-pressed={changeFilter === id}
                              onClick={() => setChangeFilter(id)}
                            >
                              {label}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  )}

                  {changes.length === 0 ? (
                    <div className="git-empty-inline">工作区干净，当前没有未提交改动。</div>
                  ) : filteredChanges.length === 0 ? (
                    <div className="git-empty-inline">没有符合筛选条件的文件。</div>
                  ) : (
                    <div className="git-changes-scroll">
                      <ChangeList changes={filteredChanges} selectedPath={selectedPath} onSelect={setSelectedPath} />
                    </div>
                  )}
                </section>

                <GitDiffPanel
                  source={source}
                  projectId={projectId}
                  path={selectedChange?.path}
                  staged={selectedChange?.staged}
                  emptyHint="从左侧选择一个文件查看它的实时差异。"
                />
              </div>
            )}

            {displayedTab === "history" && (
              <GitHistoryPanel
                source={source}
                projectId={projectId}
                branch={currentBranch}
                initialCommits={commits}
                initialHasMore={state.hasMoreLog}
              />
            )}

            {displayedTab === "branches" && (
              <div className="git-branches-stack" data-git="branches">
                <section className="git-panel git-list-panel" aria-label="本地分支">
                  <div className="git-panel-head">
                    <div>
                      <h2>本地分支</h2>
                      <p>当前检出分支与仓库全部分支（按最近提交排序）</p>
                    </div>
                    <span className="git-count-pill">{localBranches.length}</span>
                  </div>
                  <div className="git-branch-list">
                    {localBranches.map((branch) => (
                      <LocalBranchRow key={branch.name} branch={branch} />
                    ))}
                  </div>
                </section>

                {legacySessionBranches.length > 0 && (
                  <section className="git-panel git-list-panel" aria-label="历史会话分支与工作树">
                    <div className="git-panel-head">
                      <div>
                        <h2>历史会话分支</h2>
                        <p>保留的存量会话分支与工作树（可直达对应会话）</p>
                      </div>
                      <span className="git-count-pill">{legacySessionBranches.length}</span>
                    </div>
                    <div className="git-branch-list">
                      {legacySessionBranches.map((branch) => (
                        <SessionBranchRow key={branch.name} branch={branch} onOpenSession={onOpenSession} />
                      ))}
                    </div>
                    {worktrees.length > 0 && (
                      <div className="git-worktree-list">
                        {worktrees.map((wt) => (
                          <WorktreeCard key={wt.id} worktree={wt} onOpen={() => onOpenSession(wt.sessionId)} />
                        ))}
                      </div>
                    )}
                  </section>
                )}
              </div>
            )}
          </div>
        </>
      )}
    </div>
  );
}

// ---------- 变更列表 ----------

function ChangeList({
  changes,
  selectedPath,
  onSelect,
}: {
  changes: GitChange[];
  selectedPath: string;
  onSelect: (path: string) => void;
}) {
  return (
    <div className="git-change-group">
      {changes.map((change) => (
        <div className={"git-file-row" + (selectedPath === change.path ? " selected" : "")} key={change.path}>
          <button
            type="button"
            className="git-file-select"
            onClick={() => onSelect(change.path)}
            aria-pressed={selectedPath === change.path}
          >
            <span className={`git-file-kind ${change.kind}`} aria-hidden>{kindGlyph(change.kind)}</span>
            <span className="git-file-path" title={change.path}>{change.path}</span>
            {change.staged && <span className="git-staged-pill">暂存</span>}
            <span className="git-file-kind-label">{kindLabel(change.kind)}</span>
          </button>
        </div>
      ))}
    </div>
  );
}

function kindLabel(kind: GitChange["kind"]): string {
  switch (kind) {
    case "added": return "新增";
    case "deleted": return "删除";
    case "untracked": return "未跟踪";
    case "renamed": return "重命名";
    default: return "修改";
  }
}

// ---------- 分支行 ----------

function LocalBranchRow({ branch }: { branch: GitBranch }) {
  return (
    <div className={"git-branch-row" + (branch.current ? " current" : "")} data-git-branch={branch.name}>
      <BranchGlyph />
      <div className="git-branch-copy">
        <div className="git-branch-top">
          <span className="git-branch-name">{branch.name}</span>
          {branch.current && <span className="git-current-badge">当前</span>}
          {!branch.current && branch.merged && <span className="git-merged-badge">已合并</span>}
        </div>
        {branch.lastMessage && (
          <div className="git-branch-last">
            <span>{branch.lastMessage}</span>
            {branch.lastWhen && <em>{relativeWhen(branch.lastWhen)}</em>}
          </div>
        )}
      </div>
      {(branch.ahead > 0 || branch.behind > 0) && (
        <span className="git-branch-sync">↑ {branch.ahead}　↓ {branch.behind}</span>
      )}
    </div>
  );
}

function SessionBranchRow({ branch, onOpenSession }: { branch: GitBranch; onOpenSession: (id: string) => void }) {
  const [expanded, setExpanded] = useState(false);
  const sessionTitle = branch.sessionTitle || "未命名会话";
  return (
    <div className="git-branch-session-wrap">
      <div
        className="git-branch-session-row"
        data-git-session-branch={branch.sessionId}
        role="button"
        tabIndex={0}
        aria-expanded={expanded}
        onClick={() => setExpanded((value) => !value)}
        onKeyDown={(e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); setExpanded((value) => !value); } }}
      >
        <BranchGlyph />
        <div className="git-branch-session-copy">
          <span className="git-branch-name">{branch.name}</span>
          <span className="git-branch-session-title" title={sessionTitle}>
            会话：{sessionTitle}{branch.archived ? "（已归档）" : ""}{branch.merged ? " · 已并入主检出" : ""}
          </span>
        </div>
        <div className="git-branch-session-actions">
          <span className="git-branch-sync">↑ {branch.ahead}　↓ {branch.behind}</span>
          <Button
            variant="ghost"
            className="git-branch-open"
            data-git-branch-session={branch.sessionId}
            aria-label={`打开会话：${sessionTitle}`}
            onClick={(e) => { e.stopPropagation(); onOpenSession(branch.sessionId!); }}
          >
            打开会话
          </Button>
        </div>
      </div>
      {expanded && (
        <div className="git-branch-detail" data-git-branch-detail={branch.sessionId}>
          <span>工作树：{branch.hasWorktree ? "存在" : "无（分支保留）"}</span>
          {branch.hasWorktree && <span>未提交改动：{branch.dirtyCount ?? 0} 个文件</span>}
          <span>已并入主检出：{branch.merged ? "是" : "否"}</span>
        </div>
      )}
    </div>
  );
}

function WorktreeCard({ worktree, onOpen }: { worktree: GitWorktree; onOpen: () => void }) {
  const status = worktree.state === "released"
    ? "已释放（分支保留）"
    : worktree.state === "changes"
      ? `${worktree.changedFiles} 个文件有改动`
      : "干净";
  return (
    <article className="git-worktree-card" data-git-worktree={worktree.sessionId} data-git-worktree-state={worktree.state}>
      <div className="git-worktree-top">
        <strong>{worktree.title}</strong>
        <span className={`git-worktree-state ${worktree.state}`}>{status}</span>
      </div>
      <code className="git-worktree-branch">{worktree.branch}</code>
      {worktree.path
        ? <code className="git-worktree-path" title={worktree.path}>{worktree.path}</code>
        : <code className="git-worktree-path git-worktree-path-empty">工作树目录已释放</code>}
      <div className="git-worktree-foot">
        <span>会话 {worktree.sessionId.slice(-8)}</span>
        <div className="git-worktree-actions">
          <button type="button" onClick={onOpen}>打开会话</button>
        </div>
      </div>
    </article>
  );
}

function BranchGlyph() {
  return (
    <svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="6" cy="6" r="2" />
      <circle cx="18" cy="6" r="2" />
      <circle cx="6" cy="18" r="2" />
      <path d="M6 8v8M18 8a6 6 0 0 1-6 6H8" />
    </svg>
  );
}

function RefreshGlyph() {
  return (
    <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8" />
      <path d="M3 3v5h5" />
      <path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16" />
      <path d="M16 16h5v5" />
    </svg>
  );
}
