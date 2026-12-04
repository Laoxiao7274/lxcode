// 连续同文件 read_file 折叠行：收合为一行 `读文件 · <路径>（N 段：L1-800, L801-1600）`，
// 点击展开后逐段查看每个 ToolBlock 原文。
import { memo, useMemo, useState } from "react";
import { clip, elide, formatReadRange, parseReadFileArgs } from "../helpers";
import type { ReadToolBlock } from "./read-group";
import { ToolBlock } from "./ToolBlock";

export const ReadGroupBlock = memo(function ReadGroupBlock({
  path,
  blocks,
  replayed,
  "data-uid": dataUid,
}: {
  path: string;
  blocks: ReadToolBlock[];
  replayed?: boolean;
  "data-uid"?: number;
}) {
  const [open, setOpen] = useState(false);
  const running = blocks.some((b) => b.result === undefined);
  const hasError = !running && blocks.some((b) => b.isError);

  const summary = useMemo(() => {
    const ranges = blocks
      .map((b) => {
        const meta = parseReadFileArgs(b.arguments);
        return meta ? formatReadRange(meta.offset, meta.limit) : "";
      })
      .filter(Boolean);
    const rangeText = ranges.length > 0 ? `：${clip(ranges.join(", "), 36)}` : "";
    return `${elide(path, 52)}（${blocks.length} 段${rangeText}）`;
  }, [blocks, path]);

  return (
    <div
      className={
        "trow trow-read-group" +
        (running ? " trow-running" : "") +
        (hasError ? " trow-error" : "") +
        (open ? " trow-open" : "")
      }
      data-uid={dataUid}
      data-read-group={blocks.length}
    >
      <div
        className="trow-row"
        role="button"
        tabIndex={0}
        aria-expanded={open}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(e) => {
          if (e.key === "Enter" || e.key === " ") {
            e.preventDefault();
            setOpen((o) => !o);
          }
        }}
      >
        <span className="trow-leading" aria-hidden>
          {running || hasError ? (
            <span className={"sdot" + (running ? " run" : " err")} />
          ) : (
            <>
              <svg className="trow-icon" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round">
                <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8Z" />
                <path d="M14 2v6h6" />
                <path d="M8 13h8" />
                <path d="M8 17h6" />
              </svg>
              <svg className="trow-chev" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
                <path d="m6 9 6 6 6-6" />
              </svg>
            </>
          )}
        </span>
        <span className="trow-title">读文件</span>
        <span className="trow-sep" aria-hidden />
        <span className={"trow-summary" + (hasError ? " err" : "")} title={path}>
          {running ? `${elide(path, 44)}（读取中 · ${blocks.length} 段）` : summary}
        </span>
      </div>
      {open && (
        <div className="trow-group-children">
          {blocks.map((block) => (
            <ToolBlock key={block.uid} block={block} replayed={replayed} data-uid={block.uid} />
          ))}
        </div>
      )}
    </div>
  );
});
