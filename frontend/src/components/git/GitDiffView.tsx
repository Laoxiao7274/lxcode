// 统一的只读 Unified Diff 视图：双行号列（旧行号 | 新行号）、+N / -M 摘要、一键复制。
// 供「变更」页工作区差异与「历史」页单次提交文件差异共用。
import { useEffect, useMemo, useState } from "react";
import type { AgentSource } from "../../shared/types";
import { countDiffLines, parseUnifiedDiff } from "./git-model";

export function GitDiffPanel({
  source,
  projectId,
  path,
  commit,
  staged,
  binary,
  emptyHint = "从左侧选择一个文件查看差异。",
}: {
  source: AgentSource;
  projectId: string;
  path?: string;
  commit?: string;
  staged?: boolean;
  binary?: boolean;
  emptyHint?: string;
}) {
  const [diff, setDiff] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState("");
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    setDiff("");
    setError("");
    setCopied(false);
    if (!path || !projectId || binary) return;
    let alive = true;
    setLoading(true);
    source.gitDiff(projectId, path, commit)
      .then((text) => { if (alive) setDiff(text); })
      .catch((e) => { if (alive) setError(e instanceof Error ? e.message : String(e)); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [source, projectId, path, commit, binary]);

  const parsed = useMemo(() => parseUnifiedDiff(diff), [diff]);
  const counts = useMemo(() => countDiffLines(diff), [diff]);

  const handleCopy = () => {
    if (!diff || !navigator.clipboard) return;
    void navigator.clipboard.writeText(diff).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1600);
    });
  };

  return (
    <section className="git-panel git-diff-panel" aria-label="差异预览">
      <div className="git-panel-head git-diff-head">
        <div className="git-diff-title-wrap">
          <div className="git-diff-title-row">
            <h2>{path ? path.split("/").pop() : "差异预览"}</h2>
            {staged && <span className="git-staged-pill">已暂存</span>}
            {commit && <code className="git-commit-chip">{commit.slice(0, 7)}</code>}
          </div>
          <p title={path ?? ""}>{path ?? "选择一个文件查看差异"}</p>
        </div>
        <div className="git-diff-head-actions">
          {path && (counts.additions > 0 || counts.deletions > 0) && (
            <span className="git-diff-summary">
              <i>+{counts.additions}</i>
              <b>−{counts.deletions}</b>
            </span>
          )}
          {diff && (
            <button type="button" className="git-mini-btn" onClick={handleCopy}>
              {copied ? "已复制" : "复制 Diff"}
            </button>
          )}
        </div>
      </div>

      {!path ? (
        <div className="git-diff-empty">{emptyHint}</div>
      ) : binary ? (
        <div className="git-diff-empty">二进制文件，无法以文本差异展示。</div>
      ) : loading ? (
        <div className="git-diff-empty" data-git="diff-loading">正在读取差异…</div>
      ) : error ? (
        <div className="git-diff-empty git-error" role="alert">{error}</div>
      ) : parsed.length > 0 ? (
        <div className="git-diff-content" role="region" aria-label={`${path} 的差异`}>
          {parsed.map((line, index) => (
            <div key={index} className={`git-diff-line ${line.kind}`}>
              <span className="git-diff-ln" aria-hidden>{line.oldLine ?? ""}</span>
              <span className="git-diff-ln" aria-hidden>{line.newLine ?? ""}</span>
              <span className="git-diff-code">{line.text || " "}</span>
            </div>
          ))}
        </div>
      ) : (
        <div className="git-diff-empty">该文件没有文本差异。</div>
      )}
    </section>
  );
}
