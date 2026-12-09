// diff 渲染（lx-dsh primitives/DiffBlock 对齐）：
// 四列网格 [旧行号][新行号][符号][内容]，行高 22px；
// 首行 = 文件路径（粗体）；底部统计 footer（+N −M）；
// head-tail 折叠（超 16 行：头 8 + 尾 8 + 展开按钮）。
// 行号：edit 工具无绝对行号——按展示块顺序计数（旧行 N、新行 M 各自连续，
// unified diff 的近似形态）。
import { useEffect, useMemo, useRef, useState } from "react";
import { gsap } from "gsap";
import { motionAllowed } from "../../../shared/motion";

interface Row {
  kind: "ctx" | "del" | "add";
  oldNo?: number;
  newNo?: number;
  text: string;
}

const LCS_CELL_BUDGET = 200_000;

/** 计算行级 unified diff（优先裁剪公共前后缀，中小块用精确 LCS，超大块回落 O(N) 删/增）。 */
function computeLineDiff(oldText: string, newText: string): { rows: Row[]; added: number; removed: number } {
  const oldLines = oldText.split("\n");
  const newLines = newText.split("\n");
  const m = oldLines.length;
  const n = newLines.length;

  let prefix = 0;
  while (prefix < m && prefix < n && oldLines[prefix] === newLines[prefix]) prefix++;
  let suffix = 0;
  while (
    suffix < m - prefix &&
    suffix < n - prefix &&
    oldLines[m - 1 - suffix] === newLines[n - 1 - suffix]
  ) {
    suffix++;
  }

  const rows: Row[] = [];
  let added = 0;
  let removed = 0;
  let oldNo = 1;
  let newNo = 1;

  for (let i = 0; i < prefix; i++) {
    rows.push({ kind: "ctx", oldNo: oldNo++, newNo: newNo++, text: oldLines[i] });
  }

  const midOld = oldLines.slice(prefix, m - suffix);
  const midNew = newLines.slice(prefix, n - suffix);
  const om = midOld.length;
  const nn = midNew.length;

  if (om > 0 && nn > 0 && om * nn <= LCS_CELL_BUDGET) {
    const stride = nn + 1;
    const dp = new Uint32Array((om + 1) * stride);
    for (let i = om - 1; i >= 0; i--) {
      const rowOff = i * stride;
      const nextRowOff = (i + 1) * stride;
      for (let j = nn - 1; j >= 0; j--) {
        if (midOld[i] === midNew[j]) {
          dp[rowOff + j] = dp[nextRowOff + j + 1] + 1;
        } else {
          const down = dp[nextRowOff + j];
          const right = dp[rowOff + j + 1];
          dp[rowOff + j] = down >= right ? down : right;
        }
      }
    }
    let i = 0;
    let j = 0;
    while (i < om && j < nn) {
      if (midOld[i] === midNew[j]) {
        rows.push({ kind: "ctx", oldNo: oldNo++, newNo: newNo++, text: midOld[i] });
        i++;
        j++;
      } else if (dp[(i + 1) * stride + j] >= dp[i * stride + j + 1]) {
        rows.push({ kind: "del", oldNo: oldNo++, text: midOld[i++] });
        removed++;
      } else {
        rows.push({ kind: "add", newNo: newNo++, text: midNew[j++] });
        added++;
      }
    }
    while (i < om) {
      rows.push({ kind: "del", oldNo: oldNo++, text: midOld[i++] });
      removed++;
    }
    while (j < nn) {
      rows.push({ kind: "add", newNo: newNo++, text: midNew[j++] });
      added++;
    }
  } else {
    for (const l of midOld) {
      rows.push({ kind: "del", oldNo: oldNo++, text: l });
      removed++;
    }
    for (const l of midNew) {
      rows.push({ kind: "add", newNo: newNo++, text: l });
      added++;
    }
  }

  for (let i = m - suffix; i < m; i++) {
    rows.push({ kind: "ctx", oldNo: oldNo++, newNo: newNo++, text: oldLines[i] });
  }

  return { rows, added, removed };
}

export function DiffBody({ oldText, newText }: { oldText: string; newText: string }) {
  const rootRef = useRef<HTMLDivElement>(null);
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    const el = rootRef.current;
    if (!el || !motionAllowed()) return;
    const rows = el.querySelectorAll<HTMLElement>(".diff-line");
    gsap.fromTo(rows, { opacity: 0, x: -4 }, { opacity: 1, x: 0, duration: 0.26, ease: "power2.out", stagger: 0.018, clearProps: "transform,opacity" });
  }, []);

  // 行构造：LCS 行级对比（保留未改动上下文行，真实统计 +added / −removed）
  const { rows, added, removed } = useMemo(
    () => computeLineDiff(oldText, newText),
    [oldText, newText],
  );

  const hidden = rows.length - 16;
  const capped = hidden > 0 && !expanded;
  const headLines = Math.ceil(16 / 2);
  const tailLines = 16 - headLines;
  const head = capped ? rows.slice(0, headLines) : rows;
  const tail = capped ? rows.slice(rows.length - tailLines) : [];

  const onCopy = () => {
    if (copied) return;
    const text = rows
      .map((r) => (r.kind === "del" ? "−" : r.kind === "add" ? "+" : " ") + r.text)
      .join("\n");
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1000);
    });
  };

  return (
    <div className="diff-block-card" ref={rootRef}>
      <button type="button" className="diff-copy" onClick={onCopy}>
        {copied ? "已复制" : "复制"}
      </button>
      <div className="diff-body">
        {head.map((row, i) => <DiffLine key={i} row={row} />)}
        {hidden > 0 && (
          <button type="button" className="diff-expand" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {expanded ? "收起" : `展开其余 ${hidden} 行`}
          </button>
        )}
        {tail.map((row, i) => <DiffLine key={"t" + i} row={row} />)}
      </div>
      <div className="diff-footer">
        <span className="stat-add">+{added}</span>{" "}
        <span className="stat-del">−{removed}</span>
      </div>
    </div>
  );
}

function DiffLine({ row }: { row: Row }) {
  const sign = row.kind === "del" ? "−" : row.kind === "add" ? "+" : " ";
  return (
    <div className={"diff-line " + row.kind}>
      <span className="ln">{row.oldNo ?? ""}</span>
      <span className="ln">{row.newNo ?? ""}</span>
      <span className={"sign " + row.kind} aria-hidden>{sign}</span>
      <span className="code">{row.text || " "}</span>
    </div>
  );
}
