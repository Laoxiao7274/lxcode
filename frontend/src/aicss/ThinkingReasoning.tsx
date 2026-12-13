// @aicss/react 0.1.3 (MIT) vendor 改造：从自动播放演示组件改为受控组件。
// 视觉（CSS module）与折叠/滚动渐隐机制原样保留；数据面改为 props：
// sentences 由调用方（事件流）驱动，phase 由调用方翻转。
import styles from "./ThinkingReasoning.module.css";
import { memo, useEffect, useRef, useState } from "react";
import { formatTokens } from "../shared/turn-stats";

export interface ThinkingReasoningProps {
  /** 思考句列表。流式期间调用方逐步 append，done 后全量展示。 */
  sentences: string[];
  /** thinking = 进行中（shimmer、不可折叠）；done = 折叠成摘要行。 */
  phase: "thinking" | "done";
  /** 思考耗时（毫秒），done 时显示"思考了 N 秒"。 */
  elapsedMs?: number;
  /** 原始思考字符数（可选；用于实时估算已思考 token，及时发现思考失控）。 */
  reasoningChars?: number;
}

// 视口几何参数（句子高度按实际测量，不再用固定公式——中文句子行数不一）。
const MAX_H = 180; // 内容超高后进入滚动视口
const FADE = 16; // 顶部/底部渐隐

// 思考行的前置图标（对齐 DSH 的 ReasoningRow：它给 leading 槽传 IconThinkOutline14）。
// 为什么本地内联而不进 components/icons.tsx：那个文件是**跨组件复用**的小图标；
// 这个只有思考行用（同 aicss 的 TodoList 图标做法），放原处不过度抽象。
// 路径数据取自 DSH 的 IconThinkOutline14（14×14，fill=currentColor，随标签走主题 token）。
const ThinkIcon = () => (
  <svg className={styles.trIcon} viewBox="0 0 14 14" width="14" height="14" fill="none" aria-hidden="true">
    <path d="M7.06431 5.93342C7.68763 5.93342 8.19307 6.43904 8.19322 7.06233C8.19322 7.68573 7.68772 8.19123 7.06431 8.19123C6.44099 8.19113 5.9354 7.68567 5.9354 7.06233C5.93555 6.43911 6.44108 5.93353 7.06431 5.93342Z" fill="currentColor" />
    <path fillRule="evenodd" clipRule="evenodd" d="M8.6815 0.963693C10.1169 0.447019 11.6266 0.374829 12.5633 1.31135C13.5 2.24805 13.4277 3.75776 12.911 5.19319C12.7126 5.74431 12.4386 6.31796 12.0965 6.89729C12.4969 7.54638 12.8141 8.19018 13.036 8.80647C13.5527 10.2419 13.6251 11.7516 12.6883 12.6883C11.7516 13.625 10.242 13.5527 8.8065 13.036C8.19022 12.8141 7.54641 12.4969 6.89732 12.0965C6.31797 12.4386 5.74435 12.7125 5.19322 12.911C3.75777 13.4276 2.2481 13.5 1.31138 12.5633C0.374859 11.6266 0.447049 10.1168 0.963724 8.68147C1.17185 8.10338 1.46321 7.50063 1.82896 6.8924C1.52182 6.35711 1.27235 5.82825 1.08872 5.31819C0.572068 3.88278 0.499714 2.37306 1.43638 1.43635C2.37308 0.499655 3.8828 0.572044 5.31822 1.08869C5.82828 1.27232 6.35715 1.5218 6.89243 1.82893C7.50066 1.46318 8.10341 1.17181 8.6815 0.963693ZM11.3573 8.01154C10.9083 8.62253 10.3901 9.22873 9.80943 9.8094C9.22877 10.3901 8.62255 10.9083 8.01158 11.3572C8.4257 11.5841 8.8287 11.7688 9.21275 11.9071C10.5456 12.3868 11.4246 12.2547 11.8397 11.8397C12.2548 11.4246 12.3869 10.5456 11.9071 9.21272C11.7688 8.82866 11.5841 8.42568 11.3573 8.01154ZM2.56529 8.02912C2.37344 8.39322 2.21495 8.74796 2.09263 9.08772C1.61291 10.4204 1.74512 11.2995 2.16001 11.7147C2.57505 12.1297 3.45415 12.2618 4.78697 11.7821C5.11057 11.6656 5.44786 11.5164 5.7938 11.3367C5.249 10.9223 4.70922 10.4533 4.19029 9.9344C3.57578 9.31987 3.03169 8.67633 2.56529 8.02912ZM6.90708 3.2469C6.24065 3.70479 5.5646 4.26321 4.91392 4.91389C4.26325 5.56456 3.70482 6.24063 3.24693 6.90705C3.72674 7.63325 4.32777 8.37459 5.03892 9.08576C5.64943 9.69627 6.28183 10.2265 6.90806 10.6678C7.59368 10.2025 8.2908 9.63076 8.96079 8.96076C9.6308 8.29075 10.2025 7.59366 10.6678 6.90803C10.2265 6.2818 9.69631 5.6494 9.08579 5.03889C8.37462 4.32773 7.63328 3.72672 6.90708 3.2469ZM11.7147 2.15998C11.2996 1.74509 10.4204 1.61288 9.08775 2.0926C8.74835 2.21479 8.39382 2.37271 8.03013 2.56428C8.67728 3.03065 9.31995 3.5758 9.93443 4.19026C10.4534 4.7092 10.9223 5.24896 11.3368 5.79377C11.5164 5.44785 11.6656 5.11052 11.7821 4.78694C12.2618 3.45416 12.1297 2.57502 11.7147 2.15998ZM4.91197 2.2176C3.57922 1.73788 2.70004 1.86995 2.28501 2.28498C1.87001 2.70003 1.73791 3.5792 2.21763 4.91194C2.31709 5.18822 2.44112 5.47427 2.58677 5.7674C3.01931 5.1887 3.51474 4.6158 4.06529 4.06526C4.61584 3.5147 5.18872 3.01928 5.76743 2.58674C5.47431 2.4411 5.18824 2.31706 4.91197 2.2176Z" fill="currentColor" />
  </svg>
);

// memo（2026-12 渲染性能 Top3）：sentences 由 Block 按 reasoning 字符串 useMemo
// （内容不变 → 数组身份不变）、phase/elapsedMs 低频——正文打字机流式期间该块
// 每帧重渲染，思考行内容没变就该整棵跳过（此前每条 delta 都重渲染一遍句子列表）。
export const ThinkingReasoning = memo(function ThinkingReasoning({ sentences, phase, elapsedMs = 0, reasoningChars }: ThinkingReasoningProps) {
  const done = phase === "done";
  const [open, setOpen] = useState(false);
  const [fade, setFade] = useState({ top: false, bottom: true });
  const [liveSec, setLiveSec] = useState(0);
  const viewportRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (done) {
      setLiveSec(0);
      return;
    }
    const startedAt = Date.now();
    const id = window.setInterval(() => {
      setLiveSec(Math.max(1, Math.floor((Date.now() - startedAt) / 1000)));
    }, 1000);
    return () => window.clearInterval(id);
  }, [done]);

  const expanded = done ? open : true;
  // 内容高度按实际句子测量（中文句子行数不一——原固定公式 40px/句
  // 会裁掉超出两行的内容）。流式期间句子在变，随渲染重测。
  const streamRef = useRef<HTMLDivElement>(null);
  const [contentH, setContentH] = useState(0);
  useEffect(() => {
    const el = streamRef.current;
    if (!el) return;
    // ResizeObserver 在挂载期建一次即可自动监听句子增高：不再随 sentences.length
    // 反复销毁重建并同步读 offsetHeight 触发整文档强制布局。
    const ro = new ResizeObserver((entries) => {
      const h = entries[0]?.contentRect.height ?? el.offsetHeight;
      setContentH(Math.round(h));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const capped = contentH > MAX_H;
  const viewH = capped ? MAX_H : contentH;
  const scrollable = done && open;
  const translate = scrollable ? 0 : capped ? MAX_H - FADE - contentH : 0;

  const showTop = scrollable ? fade.top : capped;
  const showBottom = scrollable ? fade.bottom : capped;
  const mask = capped
    ? `linear-gradient(to bottom, transparent 0, #000 ${showTop ? FADE : 0}px, #000 calc(100% - ${showBottom ? FADE : 0}px), transparent 100%)`
    : "none";

  const onScroll = () => {
    const el = viewportRef.current;
    if (!el) return;
    setFade({
      top: el.scrollTop > 1,
      bottom: el.scrollTop + el.clientHeight < el.scrollHeight - 1,
    });
  };

  const toggle = () => {
    const next = !open;
    if (next) {
      setFade({ top: false, bottom: true });
      if (viewportRef.current) viewportRef.current.scrollTop = 0;
    }
    setOpen(next);
  };

  const hasElapsed = elapsedMs > 0;
  const elapsedS = hasElapsed ? Math.max(1, Math.round(elapsedMs / 1000)) : 0;
  const chars = reasoningChars ?? sentences.reduce((acc, s) => acc + s.length, 0);
  const estTok = chars > 0 ? Math.max(1, Math.round(chars / 2.5)) : 0;
  const tokLabel = formatTokens(estTok);
  const liveMeta = [liveSec > 0 ? `${liveSec}s` : "", tokLabel ? `~${tokLabel} tok` : ""].filter(Boolean).join(" · ");

  return (
    <div className={styles.tr}>
      <button
        type="button"
        className={styles.trHeader + (done ? " " + styles.isClickable : "")}
        aria-expanded={expanded}
        aria-label="展开或折叠思考过程"
        title={tokLabel ? `约 ${tokLabel} 思考 token` : undefined}
        onClick={done ? toggle : undefined}
      >
        <ThinkIcon />
        {done ? (
          <span className={styles.trLabel}>
            {hasElapsed ? (
              <><span className={styles.trVerb}>思考了</span> {elapsedS} 秒</>
            ) : (
              <span className={styles.trVerb}>已思考</span>
            )}
          </span>
        ) : (
          <span className={styles.trLabel + " " + styles.trShimmer}>
            {liveMeta ? `思考中 · ${liveMeta}` : "思考中…"}
          </span>
        )}
        {done && (
          <svg className={styles.trChevron} viewBox="0 0 24 24" width="12" height="12" aria-hidden="true">
            <path d="m4.5 15.75 7.5-7.5 7.5 7.5" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" />
          </svg>
        )}
      </button>

      <div className={styles.trCollapsible + (expanded ? "" : " " + styles.isCollapsed)}>
        <div className={styles.trInner}>
          <div
            ref={viewportRef}
            className={styles.trViewport + (scrollable ? " " + styles.isScroll : "")}
            style={{ height: `${viewH}px`, WebkitMaskImage: mask, maskImage: mask }}
            onScroll={scrollable ? onScroll : undefined}
          >
            <div ref={streamRef} className={styles.trStream} style={{ transform: `translateY(${translate}px)` }}>
              {sentences.map((line, i) => (
                <p key={i} className={styles.trSentence}>{line}</p>
              ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
});
