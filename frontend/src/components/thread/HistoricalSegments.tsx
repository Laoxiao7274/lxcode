// 会话内历史对话段折叠条（/clear 分段按需懒加载）：主域 Thread 与助手域 AssistantPage 共用。
// 历史段默认折叠成轻量卡片（标题 + 轮数 + 可选交接摘要），点击才按 [start_seq, end_seq]
// 向后端懒加载该段消息并就地展开；支持右侧会话树/穿透搜索直接展开并滚动定位到目标 seq。
import { memo, useCallback, useEffect, useRef, useState } from "react";
import type { ThreadBlock } from "../../shared/blocks";
import { historyBlocks } from "../../shared/history";
import type { ChatSegmentResult, SegmentInfo } from "../../shared/types";
import { Block, ReadGroupBlock, DispatchGroupBlock, groupThreadBlocks } from "./blocks";

export interface SegmentRevealTarget {
  startSeq: number;
  seq: number;
  nonce: number;
}

export const HistoricalSegments = memo(function HistoricalSegments({
  sessionId,
  segments,
  loadSegment,
  revealTarget,
  onOpenChild,
}: {
  sessionId: string;
  segments?: SegmentInfo[];
  loadSegment?: (sessionId: string, startSeq: number, endSeq: number) => Promise<ChatSegmentResult>;
  revealTarget?: SegmentRevealTarget | null;
  onOpenChild?: (sessionId: string) => void;
}) {
  const historical = (segments ?? []).filter((s) => !s.active);
  const [expanded, setExpanded] = useState<Record<number, boolean>>({});
  const [loading, setLoading] = useState<Record<number, boolean>>({});
  const [errors, setErrors] = useState<Record<number, string>>({});
  const [cache, setCache] = useState<Record<number, ThreadBlock[]>>({});
  const rootRef = useRef<HTMLDivElement>(null);

  // 切会话时重置折叠态与段缓存（sidRef 同步更新，用于异步 loadSegment 回包防串会话）
  const sidRef = useRef(sessionId);
  sidRef.current = sessionId;
  const prevSidRef = useRef(sessionId);
  useEffect(() => {
    if (prevSidRef.current !== sessionId) {
      prevSidRef.current = sessionId;
      setExpanded({});
      setLoading({});
      setErrors({});
      setCache({});
    }
  }, [sessionId]);

  const ensureLoaded = useCallback(async (seg: SegmentInfo) => {
    if (!loadSegment || !sessionId) return;
    if (cache[seg.start_seq]) return;
    const reqSid = sessionId;
    setLoading((prev) => ({ ...prev, [seg.start_seq]: true }));
    setErrors((prev) => {
      if (!prev[seg.start_seq]) return prev;
      const next = { ...prev };
      delete next[seg.start_seq];
      return next;
    });
    try {
      const res = await loadSegment(reqSid, seg.start_seq, seg.end_seq);
      // 异步返回前已切到别的会话：丢弃旧会话历史段，绝不污染新会话的 cache[start_seq]
      if (sidRef.current !== reqSid) return;
      const blocks = historyBlocks({
        sessionId: reqSid,
        messages: res.messages,
        checkpoints: res.checkpoints,
        busy: false,
        pending: null,
      });
      setCache((prev) => ({ ...prev, [seg.start_seq]: blocks }));
    } catch (e) {
      if (sidRef.current !== reqSid) return;
      setErrors((prev) => ({ ...prev, [seg.start_seq]: e instanceof Error ? e.message : String(e) }));
    } finally {
      if (sidRef.current !== reqSid) return;
      setLoading((prev) => {
        if (!prev[seg.start_seq]) return prev;
        const next = { ...prev };
        delete next[seg.start_seq];
        return next;
      });
    }
  }, [cache, loadSegment, sessionId]);

  const toggle = useCallback((seg: SegmentInfo) => {
    const nextOpen = !expanded[seg.start_seq];
    setExpanded((prev) => ({ ...prev, [seg.start_seq]: nextOpen }));
    if (nextOpen && !cache[seg.start_seq]) {
      void ensureLoaded(seg);
    }
  }, [expanded, cache, ensureLoaded]);

  // 外部定位（来自右侧会话树历史段点击或穿透搜索命中）：自动展开对应历史段并滚到目标 seq
  const handledNonceRef = useRef<number>(0);
  useEffect(() => {
    if (!revealTarget || revealTarget.nonce === handledNonceRef.current) return;
    const seg = historical.find((s) => s.start_seq === revealTarget.startSeq);
    if (!seg) return;
    if (!expanded[seg.start_seq]) {
      setExpanded((prev) => ({ ...prev, [seg.start_seq]: true }));
    }
    if (!cache[seg.start_seq]) {
      if (!loading[seg.start_seq]) void ensureLoaded(seg);
      return;
    }
    handledNonceRef.current = revealTarget.nonce;
    requestAnimationFrame(() => {
      const container = rootRef.current;
      if (!container) return;
      const targetEl = (revealTarget.seq > 0
        ? container.querySelector<HTMLElement>(`[data-seg-seq="${revealTarget.seq}"]`)
        : null)
        ?? container.querySelector<HTMLElement>(`[data-seg-start="${seg.start_seq}"]`);
      if (!targetEl) return;
      targetEl.scrollIntoView({ block: "center" });
      targetEl.classList.add("outline-target");
      window.setTimeout(() => targetEl.classList.remove("outline-target"), 1200);
    });
  }, [revealTarget, historical, expanded, cache, loading, ensureLoaded]);

  if (historical.length === 0) return null;

  return (
    <div className="seg-history" ref={rootRef} aria-label="历史对话段">
      {historical.map((seg) => {
        const isOpen = Boolean(expanded[seg.start_seq]);
        const isLoading = Boolean(loading[seg.start_seq]);
        const err = errors[seg.start_seq];
        const blocks = cache[seg.start_seq];
        return (
          <div key={seg.start_seq} className={"seg-card" + (isOpen ? " open" : "")} data-seg-start={seg.start_seq}>
            <button
              type="button"
              className="seg-card-head"
              aria-expanded={isOpen}
              onClick={() => toggle(seg)}
            >
              <svg className="seg-chevron" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="m9 18 6-6-6-6" />
              </svg>
              <span className="seg-badge">历史段 #{seg.index + 1}</span>
              <span className="seg-title">{seg.title || "早期对话"}</span>
              <span className="seg-turns mono">{seg.turns} 轮</span>
            </button>
            {seg.handoff && (
              <div className="seg-handoff" title={seg.handoff}>
                <span className="seg-handoff-tag">交接</span>
                <span className="seg-handoff-text">{seg.handoff}</span>
              </div>
            )}
            {isOpen && (
              <div className="seg-card-body">
                {isLoading && <div className="seg-note">正在加载该段历史…</div>}
                {err && (
                  <div className="seg-note err">
                    <span>加载失败：{err}</span>
                    <button type="button" className="seg-retry" onClick={() => { void ensureLoaded(seg); }}>重试</button>
                  </div>
                )}
                {!isLoading && !err && blocks && blocks.length === 0 && (
                  <div className="seg-note">该段没有可展示的消息</div>
                )}
                {!isLoading && !err && blocks && groupThreadBlocks(blocks).map((item) =>
                  item.kind === "readGroup" ? (
                    <ReadGroupBlock key={`rg-${item.key}`} path={item.path} blocks={item.blocks} replayed data-uid={item.key} />
                  ) : item.kind === "dispatchGroup" ? (
                    <DispatchGroupBlock key={`dg-${item.key}`} blocks={item.blocks} onConfirm={() => {}} onOpenChild={onOpenChild} data-uid={item.key} />
                  ) : (
                    <div key={item.block.uid} data-seg-seq={item.block.kind === "user" && typeof item.block.seq === "number" ? item.block.seq : undefined}>
                      <Block block={item.block} onConfirm={() => {}} readOnly allowCopy replayed onOpenChild={onOpenChild} />
                    </div>
                  ),
                )}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
});
