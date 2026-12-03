// 右侧「会话树」面板（1B 轻量信息徽标 + 顶部穿透全文搜索 + 历史段/压缩段折叠）：
//
// 布局与折叠策略：
//   1. 顶部搜索框：即时过滤本地树行，同时 250ms 防抖调 `session.fulltext(q, 50, sessionId)`
//      穿透所有已折叠的历史段与压缩前的原始消息；点击命中项自动定位（当前段滚动，历史段自动展开并定位）。
//   2. 历史对话段（/clear 产生，active=false）：默认折叠为紧凑段卡（标题 + 轮数 + 交接摘要），
//      点击展开该段轮次列表，或点「正文」在主时间线展开阅读。
//   3. 已压缩轮次（compacted=true）：连续区间折叠为「已压缩 N 轮」轻量条，点击展开查看原始轮次。
//   4. 当前活跃上下文里的未压缩轮次：平铺展开，每行附 1B 轻量徽标（文件数 / 派发子 Agent / 分支数 / 运行态）。
import { memo, useEffect, useMemo, useRef, useState } from "react";
import type { FulltextHit, FulltextSource, SegmentInfo } from "../../shared/types";
import {
  branchBadge,
  buildTreeSections,
  filesBadge,
  filterTreeRows,
  type TreeRow,
  type TreeSegmentSection,
} from "./tree-model";

const TREE_SEARCH_DEBOUNCE_MS = 250;

export const SessionTreePanel = memo(function SessionTreePanel({
  rows,
  segments,
  sessionId,
  fulltext,
  activeSeq,
  onJump,
  onJumpSegmentSeq,
  onLoadAll,
  loadedAll,
  truncation,
  loading,
  error,
}: {
  rows: TreeRow[];
  /** 对话段清单（/clear 分段元数据；单段为空或长度 1）。 */
  segments?: SegmentInfo[];
  /** 当前会话 id（穿透全文搜索限定在本会话内）。 */
  sessionId?: string;
  /** 历史全文检索口（session.fulltext；缺席或演示模式退回纯本地过滤）。 */
  fulltext?: FulltextSource;
  /** 当前高亮行的 seq（null = 无高亮）。 */
  activeSeq: number | null;
  /** 单击当前段一行：滚动跳转。 */
  onJump: (row: TreeRow) => void;
  /** 单击历史段行或历史段搜索命中：在主时间线展开该历史段并定位到目标 seq。 */
  onJumpSegmentSeq?: (startSeq: number, seq: number) => void;
  /** 「加载全部」（truncated 时的出口）。 */
  onLoadAll: () => void;
  loadedAll: boolean;
  truncation: { count: number; text: string } | null;
  loading: boolean;
  error: string | null;
}) {
  const listRef = useRef<HTMLDivElement>(null);
  const [query, setQuery] = useState("");
  const [remoteHits, setRemoteHits] = useState<FulltextHit[]>([]);
  const [searching, setSearching] = useState(false);
  /** 历史段展开态（key = segment.index；历史段默认折叠，仅记录用户主动展开的）。 */
  const [expandedSegs, setExpandedSegs] = useState<Record<number, boolean>>({});
  /** 已压缩折块展开态（key = item.key；默认折叠）。 */
  const [expandedCompacted, setExpandedCompacted] = useState<Record<string, boolean>>({});

  // 切会话重置搜索与折叠态
  const prevSidRef = useRef(sessionId);
  useEffect(() => {
    if (prevSidRef.current !== sessionId) {
      prevSidRef.current = sessionId;
      setQuery("");
      setRemoteHits([]);
      setSearching(false);
      setExpandedSegs({});
      setExpandedCompacted({});
    }
  }, [sessionId]);

  // 顶部穿透搜索：本地即刻过滤 + 250ms 防抖调后端单会话全文搜索（穿透压缩与历史段）
  const searchSeqRef = useRef(0);
  useEffect(() => {
    const q = query.trim();
    if (!q || !fulltext || !sessionId) {
      searchSeqRef.current += 1;
      setRemoteHits([]);
      setSearching(false);
      return;
    }
    const token = ++searchSeqRef.current;
    setSearching(true);
    const timer = setTimeout(() => {
      fulltext.searchMessages(q, 50, sessionId).then(
        (res) => {
          if (token !== searchSeqRef.current) return;
          setRemoteHits(res.hits ?? []);
          setSearching(false);
        },
        () => {
          if (token !== searchSeqRef.current) return;
          setRemoteHits([]);
          setSearching(false);
        },
      );
    }, TREE_SEARCH_DEBOUNCE_MS);
    return () => clearTimeout(timer);
  }, [query, fulltext, sessionId]);

  const sections = useMemo(() => buildTreeSections(rows, segments), [rows, segments]);
  const multiSegment = sections.length > 1;
  const trimmedQuery = query.trim();
  const localMatches = useMemo(() => filterTreeRows(rows, trimmedQuery), [rows, trimmedQuery]);

  // 当前行滚进可见区（仅非搜索态）
  useEffect(() => {
    if (activeSeq === null || trimmedQuery) return;
    const el = listRef.current?.querySelector(`[data-seq="${activeSeq}"]`);
    el?.scrollIntoView({ block: "nearest" });
  }, [activeSeq, trimmedQuery]);

  /** 根据 seq 找到所属历史段（若在历史段里，点击应展开该段并定位）。 */
  const findHistoricalSegment = (seq: number): SegmentInfo | undefined => {
    if (!segments || segments.length <= 1) return undefined;
    return segments.find((s) => !s.active && seq >= s.start_seq && (s.end_seq <= 0 || seq <= s.end_seq));
  };

  const handleRowClick = (row: TreeRow, seg?: TreeSegmentSection) => {
    if (seg && !seg.active && onJumpSegmentSeq) {
      onJumpSegmentSeq(seg.startSeq, row.seq);
      return;
    }
    const hist = findHistoricalSegment(row.seq);
    if (hist && onJumpSegmentSeq) {
      onJumpSegmentSeq(hist.start_seq, row.seq);
      return;
    }
    onJump(row);
  };

  const handleSearchHitClick = (hit: FulltextHit) => {
    const seq = hit.seq ?? 0;
    const hist = seq > 0 ? findHistoricalSegment(seq) : undefined;
    if (hist && onJumpSegmentSeq) {
      setExpandedSegs((prev) => ({ ...prev, [hist.index]: true }));
      onJumpSegmentSeq(hist.start_seq, seq);
      return;
    }
    // 当前段命中：找精确或最近前驱 user 行跳转
    const row = rows.find((r) => r.seq === seq)
      ?? [...rows].reverse().find((r) => seq > 0 && r.seq <= seq && r.onPath);
    if (row) onJump(row);
  };

  if (rows.length === 0 && (!segments || segments.length === 0)) {
    const empty = loading ? "正在读取会话树…" : error ?? "还没有发过消息";
    return (
      <div className="stree-panel">
        <div className="turn-empty">{empty}</div>
      </div>
    );
  }

  return (
    <div className="stree-panel">
      {/* 顶部穿透搜索栏 */}
      <div className="stree-search-wrap">
        <div className="stree-search-box">
          <svg className="stree-search-icon" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <circle cx="11" cy="11" r="7" />
            <path d="m20 20-3.5-3.5" />
          </svg>
          <input
            type="text"
            className="stree-search-input"
            value={query}
            placeholder="搜索本会话（含历史段与压缩内容）"
            aria-label="搜索会话消息"
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape" && query) {
                e.stopPropagation();
                setQuery("");
              }
            }}
          />
          {query && (
            <button
              type="button"
              className="stree-search-clear"
              aria-label="清除搜索"
              onClick={() => setQuery("")}
            >
              <svg width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
                <path d="M18 6 6 18M6 6l12 12" />
              </svg>
            </button>
          )}
        </div>
      </div>

      {error && <div className="stree-note stree-note-warn">{error}</div>}

      <div className="stree-list" ref={listRef}>
        {trimmedQuery ? (
          <div className="stree-search-results">
            {localMatches.length > 0 && (
              <div className="stree-search-group">
                <div className="stree-search-group-head">
                  <span>轮次标题命中</span>
                  <span className="mono">{localMatches.length}</span>
                </div>
                {localMatches.map((row) => (
                  <TreeNodeRow
                    key={row.seq}
                    row={row}
                    active={activeSeq === row.seq}
                    onJump={(r) => handleRowClick(r)}
                  />
                ))}
              </div>
            )}

            {fulltext && sessionId && (
              <div className="stree-search-group">
                <div className="stree-search-group-head">
                  <span>全文命中（穿透折叠与压缩）</span>
                  <span className="mono">{searching ? "…" : remoteHits.length}</span>
                </div>
                {remoteHits.map((hit, i) => {
                  const seg = hit.seq ? findHistoricalSegment(hit.seq) : undefined;
                  return (
                    <button
                      key={`${hit.seq ?? hit.index}-${i}`}
                      type="button"
                      className="stree-hit-row"
                      title={hit.content}
                      onClick={() => handleSearchHitClick(hit)}
                    >
                      <div className="stree-hit-meta">
                        <span className={"stree-hit-role" + (hit.role === "user" ? " user" : "")}>
                          {hit.role === "user" ? "你" : hit.role === "assistant" ? "助手" : hit.role}
                        </span>
                        {seg && <span className="stree-hit-seg">历史段 #{seg.index + 1}</span>}
                        {hit.seq ? <span className="stree-hit-seq mono">#{hit.seq}</span> : null}
                      </div>
                      <div className="stree-hit-snippet">
                        <HighlightSnippet text={hit.content} query={trimmedQuery} />
                      </div>
                    </button>
                  );
                })}
                {!searching && remoteHits.length === 0 && localMatches.length === 0 && (
                  <div className="stree-search-empty">没有找到包含「{trimmedQuery}」的消息</div>
                )}
              </div>
            )}

            {(!fulltext || !sessionId) && localMatches.length === 0 && (
              <div className="stree-search-empty">没有匹配的轮次</div>
            )}
          </div>
        ) : (
          <>
            {truncation && (
              <div className="stree-note">
                <span>
                  {truncation.text}
                  {loadedAll && "（超出单次上限）"}
                </span>
                {!loadedAll && (
                  <button type="button" className="stree-loadall" onClick={onLoadAll} disabled={loading}>
                    {loading ? "加载中…" : "加载全部"}
                  </button>
                )}
              </div>
            )}

            {sections.map((sec) => {
              // 历史对话段：默认折叠为段卡，点击展开段内轮次
              if (multiSegment && !sec.active) {
                const isOpen = Boolean(expandedSegs[sec.index]);
                return (
                  <div key={sec.index} className={"stree-seg" + (isOpen ? " open" : "")}>
                    <div className="stree-seg-head">
                      <button
                        type="button"
                        className="stree-seg-toggle"
                        aria-expanded={isOpen}
                        title={sec.handoff ? `${sec.title} · 交接：${sec.handoff}` : sec.title}
                        onClick={() => setExpandedSegs((prev) => ({ ...prev, [sec.index]: !prev[sec.index] }))}
                      >
                        <svg className="stree-seg-chev" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                          <path d="m9 18 6-6-6-6" />
                        </svg>
                        <span className="stree-seg-idx mono">#{sec.index + 1}</span>
                        <span className="stree-seg-title">{sec.title}</span>
                        <span className="stree-seg-turns mono">{sec.turns} 轮</span>
                      </button>
                      {onJumpSegmentSeq && (
                        <button
                          type="button"
                          className="stree-seg-peek"
                          title="在正文区展开查看这一段历史"
                          onClick={() => onJumpSegmentSeq(sec.startSeq, 0)}
                        >
                          正文
                        </button>
                      )}
                    </div>
                    {sec.handoff && !isOpen && (
                      <div className="stree-seg-handoff" title={sec.handoff}>交接：{sec.handoff}</div>
                    )}
                    {isOpen && (
                      <div className="stree-seg-body">
                        <SegmentItems
                          section={sec}
                          activeSeq={activeSeq}
                          expandedCompacted={expandedCompacted}
                          onExpandCompacted={(k) => setExpandedCompacted((prev) => ({ ...prev, [k]: !prev[k] }))}
                          onJump={(row) => handleRowClick(row, sec)}
                        />
                      </div>
                    )}
                  </div>
                );
              }

              // 当前活跃上下文段：平铺展开（若存在历史段则补一条清爽的活跃段分割头）
              return (
                <div key={sec.index} className="stree-active-sec">
                  {multiSegment && (
                    <div className="stree-active-head">
                      <span className="stree-active-dot" aria-hidden />
                      <span className="stree-active-label">当前上下文</span>
                      <span className="stree-active-turns mono">{sec.turns} 轮</span>
                    </div>
                  )}
                  {sec.items.length === 0 ? (
                    <div className="stree-active-empty">新对话段已开启，上下文干净</div>
                  ) : (
                    <SegmentItems
                      section={sec}
                      activeSeq={activeSeq}
                      expandedCompacted={expandedCompacted}
                      onExpandCompacted={(k) => setExpandedCompacted((prev) => ({ ...prev, [k]: !prev[k] }))}
                      onJump={(row) => handleRowClick(row, sec)}
                    />
                  )}
                </div>
              );
            })}
          </>
        )}
      </div>
    </div>
  );
});

function SegmentItems({
  section,
  activeSeq,
  expandedCompacted,
  onExpandCompacted,
  onJump,
}: {
  section: TreeSegmentSection;
  activeSeq: number | null;
  expandedCompacted: Record<string, boolean>;
  onExpandCompacted: (key: string) => void;
  onJump: (row: TreeRow) => void;
}) {
  return (
    <>
      {section.items.map((item) => {
        if (item.kind === "compacted") {
          const isOpen = Boolean(expandedCompacted[item.key]);
          return (
            <div key={item.key} className={"stree-compacted" + (isOpen ? " open" : "")}>
              <button
                type="button"
                className="stree-compacted-toggle"
                aria-expanded={isOpen}
                onClick={() => onExpandCompacted(item.key)}
              >
                <svg className="stree-seg-chev" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                  <path d="m9 18 6-6-6-6" />
                </svg>
                <span className="stree-compacted-label">已压缩 {item.rows.length} 轮</span>
                <span className="stree-compacted-hint">{isOpen ? "收起" : "展开"}</span>
              </button>
              {isOpen && (
                <div className="stree-compacted-body">
                  {item.rows.map((row) => (
                    <TreeNodeRow key={row.seq} row={row} active={activeSeq === row.seq} onJump={onJump} />
                  ))}
                </div>
              )}
            </div>
          );
        }
        return (
          <TreeNodeRow
            key={item.row.seq}
            row={item.row}
            active={activeSeq === item.row.seq}
            onJump={onJump}
          />
        );
      })}
    </>
  );
}

/** 1B 轻量信息徽标轮次行：主行 = 轮次序号 + 标题 + 状态；次行（有信息才渲染）= 文件改动 + 子 Agent 派发 + 分支数。 */
function TreeNodeRow({ row, active, onJump }: {
  row: TreeRow;
  active: boolean;
  onJump: (row: TreeRow) => void;
}) {
  const files = filesBadge(row);
  const branch = branchBadge(row);
  const dispatches = row.dispatches ?? [];
  const running = Boolean(row.running);
  const hasMeta = Boolean(files || dispatches.length > 0 || branch || row.isLeaf || row.orphan);

  return (
    <div
      className="stree-row-wrap"
      data-off-path={row.onPath ? "false" : "true"}
      data-leaf={row.isLeaf ? "true" : "false"}
      data-active={active ? "true" : "false"}
      data-compacted={row.compacted ? "true" : undefined}
      data-kind="user"
      data-seq={row.seq}
    >
      <button
        type="button"
        className="stree-row"
        title={row.onPath
          ? `第 ${row.turn ?? "?"} 轮：${row.label}${running ? "（子任务运行中）" : ""}`
          : `在分支上 · 第 ${row.turn ?? "?"} 轮：${row.label}${running ? "（子任务运行中）" : ""}`}
        onClick={() => onJump(row)}
      >
        <div className="stree-row-top">
          <span className="stree-num">{row.turn ?? "·"}</span>
          <span className="stree-label">{row.label || "（空消息）"}</span>
          {running && <span className="mset-spinner session-spinner" title="这一轮有子任务正在运行" aria-hidden />}
        </div>
        {hasMeta && (
          <div className="stree-row-meta">
            {files && (
              <span className="stree-badge stree-files" title="这一轮的文件改动（含子 Agent）">
                {files}
              </span>
            )}
            {dispatches.slice(0, 2).map((name) => (
              <span key={name} className="stree-badge stree-dispatch" title={`本轮派发子 Agent：${name}`}>
                {name}
              </span>
            ))}
            {dispatches.length > 2 && (
              <span className="stree-badge stree-dispatch" title={dispatches.join("、")}>
                +{dispatches.length - 2}
              </span>
            )}
            {branch && <span className="stree-badge stree-branch">{branch}</span>}
            {row.isLeaf && <span className="stree-badge stree-here">当前</span>}
            {row.orphan && <span className="stree-badge stree-orphan" title="父节点缺失">⚠</span>}
          </div>
        )}
      </button>
    </div>
  );
}

function HighlightSnippet({ text, query }: { text: string; query: string }) {
  const q = query.toLowerCase();
  const idx = q ? text.toLowerCase().indexOf(q) : -1;
  if (idx < 0) return <>{text}</>;
  const start = Math.max(0, idx - 24);
  const end = Math.min(text.length, idx + query.length + 56);
  const prefix = start > 0 ? "…" : "";
  const suffix = end < text.length ? "…" : "";
  const slice = text.slice(start, end);
  const hitAt = idx - start;
  return (
    <>
      {prefix}
      {slice.slice(0, hitAt)}
      <mark className="stree-mark">{slice.slice(hitAt, hitAt + query.length)}</mark>
      {slice.slice(hitAt + query.length)}
      {suffix}
    </>
  );
}
