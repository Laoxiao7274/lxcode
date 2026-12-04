// 「提交历史」Master-Detail 面板：
//  - 左侧：关键词/Hash 搜索 + 紧凑时间线列表 + 分页「加载更多」；
//  - 右侧：完整提交详情（标题、正文、完整 Hash 一键复制、作者/时间、改动文件列表 + 增删统计），
//          点选任意文件即在下方展示该文件在此次提交中的双行号 Diff。
import { useCallback, useEffect, useState } from "react";
import type { AgentSource, GitCommitDetail, GitCommitFile } from "../../shared/types";
import { GitDiffPanel } from "./GitDiffView";
import {
  formatDateTime,
  kindGlyph,
  kindOf,
  relativeWhen,
  shortHash,
  type GitCommit,
} from "./git-model";

const LOG_PAGE_SIZE = 30;

export function GitHistoryPanel({
  source,
  projectId,
  branch,
  initialCommits,
  initialHasMore,
}: {
  source: AgentSource;
  projectId: string;
  branch: string;
  initialCommits: GitCommit[];
  initialHasMore: boolean;
}) {
  const [commits, setCommits] = useState<GitCommit[]>(initialCommits);
  const [hasMore, setHasMore] = useState(initialHasMore);
  const [queryInput, setQueryInput] = useState("");
  const [activeQuery, setActiveQuery] = useState("");
  const [listLoading, setListLoading] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [listError, setListError] = useState("");

  const [selectedHash, setSelectedHash] = useState<string>(initialCommits[0]?.id ?? "");
  const [detail, setDetail] = useState<GitCommitDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState("");
  const [selectedFile, setSelectedFile] = useState<GitCommitFile | null>(null);
  const [hashCopied, setHashCopied] = useState(false);

  // 项目切换或手动刷新时，同步 overview 的首页历史
  useEffect(() => {
    setCommits(initialCommits);
    setHasMore(initialHasMore);
    setQueryInput("");
    setActiveQuery("");
    setListError("");
    setSelectedHash((prev) => (prev && initialCommits.some((c) => c.id === prev) ? prev : (initialCommits[0]?.id ?? "")));
  }, [initialCommits, initialHasMore, projectId]);

  // 选中提交变化 → 懒加载 git.commit 完整详情
  useEffect(() => {
    setDetail(null);
    setDetailError("");
    setSelectedFile(null);
    setHashCopied(false);
    if (!selectedHash || !projectId || !source.gitCommit) return;
    let alive = true;
    setDetailLoading(true);
    source.gitCommit(projectId, selectedHash)
      .then((res) => {
        if (!alive) return;
        setDetail(res);
        setSelectedFile(res.files?.[0] ?? null);
      })
      .catch((e) => {
        if (alive) setDetailError(e instanceof Error ? e.message : String(e));
      })
      .finally(() => {
        if (alive) setDetailLoading(false);
      });
    return () => { alive = false; };
  }, [source, projectId, selectedHash]);

  const runSearch = useCallback((q: string) => {
    const trimmed = q.trim();
    setActiveQuery(trimmed);
    setListError("");
    if (!trimmed) {
      setCommits(initialCommits);
      setHasMore(initialHasMore);
      setSelectedHash(initialCommits[0]?.id ?? "");
      return;
    }
    if (!source.gitLog) return;
    setListLoading(true);
    source.gitLog(projectId, { skip: 0, limit: LOG_PAGE_SIZE, query: trimmed })
      .then((res) => {
        const mapped = res.commits.map((c) => ({ id: c.hash, message: c.message, author: c.author, when: c.when }));
        setCommits(mapped);
        setHasMore(res.has_more);
        setSelectedHash(mapped[0]?.id ?? "");
      })
      .catch((e) => setListError(e instanceof Error ? e.message : String(e)))
      .finally(() => setListLoading(false));
  }, [initialCommits, initialHasMore, projectId, source]);

  const loadMore = () => {
    if (!source.gitLog || loadingMore || !hasMore) return;
    setLoadingMore(true);
    setListError("");
    source.gitLog(projectId, { skip: commits.length, limit: LOG_PAGE_SIZE, query: activeQuery || undefined })
      .then((res) => {
        const next = res.commits.map((c) => ({ id: c.hash, message: c.message, author: c.author, when: c.when }));
        setCommits((prev) => {
          const seen = new Set(prev.map((c) => c.id));
          return [...prev, ...next.filter((c) => !seen.has(c.id))];
        });
        setHasMore(res.has_more);
      })
      .catch((e) => setListError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLoadingMore(false));
  };

  const copyHash = (hash: string) => {
    if (!navigator.clipboard) return;
    void navigator.clipboard.writeText(hash).then(() => {
      setHashCopied(true);
      window.setTimeout(() => setHashCopied(false), 1500);
    });
  };

  return (
    <div className="git-history-layout" data-git="history">
      {/* 左侧提交列表 + 搜索 + 分页 */}
      <section className="git-panel git-history-list-panel" aria-label="提交历史">
        <div className="git-panel-head">
          <div>
            <h2>提交历史</h2>
            <p>{branch} · {activeQuery ? `匹配 ${commits.length} 条` : `已加载 ${commits.length} 条`}</p>
          </div>
          <span className="git-count-pill">{commits.length}</span>
        </div>

        {source.gitLog && (
          <form
            className="git-filter-bar"
            onSubmit={(e) => {
              e.preventDefault();
              runSearch(queryInput);
            }}
          >
            <input
              type="search"
              className="git-filter-input"
              value={queryInput}
              onChange={(e) => {
                const v = e.target.value;
                setQueryInput(v);
                if (v === "" && activeQuery) runSearch("");
              }}
              placeholder="搜索提交信息或 Hash（回车）"
              aria-label="搜索提交历史"
            />
            {queryInput && (
              <button type="submit" className="git-mini-btn">搜索</button>
            )}
          </form>
        )}

        {listError && <div className="git-empty-inline git-error" role="alert">{listError}</div>}

        {listLoading ? (
          <div className="git-empty-inline">正在检索历史提交…</div>
        ) : commits.length === 0 ? (
          <div className="git-empty-inline">{activeQuery ? "没有匹配的提交记录。" : "还没有任何提交。"}</div>
        ) : (
          <div className="git-history-scroll">
            <ol className="git-history-list">
              {commits.map((commit, idx) => {
                const active = commit.id === selectedHash;
                return (
                  <li className={"git-history-item" + (active ? " selected" : "")} key={commit.id}>
                    <button
                      type="button"
                      className="git-history-btn"
                      aria-pressed={active}
                      onClick={() => setSelectedHash(commit.id)}
                    >
                      <span className={"git-history-node" + (idx === 0 && !activeQuery ? " head" : "")} aria-hidden />
                      <div className="git-history-body">
                        <strong>{commit.message}</strong>
                        <div className="git-history-meta">
                          <code>{shortHash(commit.id)}</code>
                          <span>{commit.author}</span>
                          <span>{relativeWhen(commit.when)}</span>
                        </div>
                      </div>
                    </button>
                  </li>
                );
              })}
            </ol>
            {hasMore && source.gitLog && (
              <div className="git-load-more">
                <button type="button" className="git-mini-btn" disabled={loadingMore} onClick={loadMore}>
                  {loadingMore ? "加载中…" : "加载更多历史"}
                </button>
              </div>
            )}
          </div>
        )}
      </section>

      {/* 右侧提交详情 + 改动文件 + 单文件 Diff */}
      <div className="git-commit-detail-col">
        <section className="git-panel git-commit-detail-panel" aria-label="提交详情">
          {!selectedHash ? (
            <div className="git-diff-empty">从左侧选择一条提交查看完整说明与改动文件。</div>
          ) : !source.gitCommit ? (
            <div className="git-diff-empty">当前后端不支持提交详情查询。</div>
          ) : detailLoading ? (
            <div className="git-diff-empty" data-git="commit-loading">正在读取提交详情…</div>
          ) : detailError ? (
            <div className="git-diff-empty git-error" role="alert">{detailError}</div>
          ) : detail ? (
            <>
              <div className="git-commit-detail-head">
                <h2 className="git-commit-subject">{detail.message}</h2>
                <div className="git-commit-meta-row">
                  <button
                    type="button"
                    className="git-hash-copy"
                    title="点击复制完整提交 Hash"
                    onClick={() => copyHash(detail.hash)}
                  >
                    <code>{shortHash(detail.hash)}</code>
                    <span>{hashCopied ? "已复制" : "复制"}</span>
                  </button>
                  <span>{detail.author}{detail.email ? ` <${detail.email}>` : ""}</span>
                  <span title={detail.when}>{formatDateTime(detail.when)}</span>
                  <span className="git-diff-summary">
                    <i>+{detail.additions}</i>
                    <b>−{detail.deletions}</b>
                  </span>
                </div>
                {detail.body && (
                  <pre className="git-commit-body">{detail.body}</pre>
                )}
              </div>

              <div className="git-commit-files-head">
                <span>改动文件（{detail.files.length}）</span>
              </div>
              {detail.files.length === 0 ? (
                <div className="git-empty-inline">该提交没有文件改动（可能是空提交或合并节点）。</div>
              ) : (
                <div className="git-commit-files-list">
                  {detail.files.map((file) => {
                    const kind = kindOf(file.kind);
                    const active = selectedFile?.path === file.path;
                    return (
                      <div className={"git-file-row" + (active ? " selected" : "")} key={file.path}>
                        <button
                          type="button"
                          className="git-file-select"
                          aria-pressed={active}
                          onClick={() => setSelectedFile(file)}
                        >
                          <span className={`git-file-kind ${kind}`} aria-hidden>{kindGlyph(kind)}</span>
                          <span className="git-file-path" title={file.path}>{file.path}</span>
                          {file.binary ? (
                            <span className="git-file-kind-label">二进制</span>
                          ) : (
                            <span className="git-diff-summary">
                              {file.additions > 0 && <i>+{file.additions}</i>}
                              {file.deletions > 0 && <b>−{file.deletions}</b>}
                            </span>
                          )}
                        </button>
                      </div>
                    );
                  })}
                </div>
              )}
            </>
          ) : null}
        </section>

        {detail && selectedFile && (
          <GitDiffPanel
            source={source}
            projectId={projectId}
            path={selectedFile.path}
            commit={detail.hash}
            binary={selectedFile.binary}
          />
        )}
      </div>
    </div>
  );
}
