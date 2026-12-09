// 完整的流式 markdown 渲染：块级（标题/列表/表格/引用/分割线/代码围栏）
// + 行内（加粗/斜体/删除线/行内代码/链接）。
//
// 流式纪律（用户拍板）：**不等闭合**——逐行解析、到达即渲染：
//   - 表格行到达就渲染（首行暂作表头，分隔线到达后确认对齐）
//   - 代码围栏开着就先渲染已有内容
//   - 未闭合的行内标记（如孤立 **）按原文显示，闭合符到达后自然成型
//   - 任何前缀的渲染结果与最终渲染保持前缀兼容（到达顺序无关）
//
// 性能纪律（对齐 blocks.tsx 的行级 memo）：块组件 memo 在序列化 src 上
// （字符串 primitive 比较），打字期间只有增长的尾块重渲染。
import { memo, useState, type ReactNode } from "react";

// ---------- 描述符（纯数据，测试直接断言） ----------

/** 列表项：level = 缩进级数（2 空格一级）。 */
export interface MdListItem {
  level: number;
  text: string;
}

export type MdBlock =
  | { kind: "heading"; level: number; text: string }
  | { kind: "hr" }
  | { kind: "quote"; lines: string[] }
  | { kind: "list"; ordered: boolean; items: MdListItem[] }
  | { kind: "table"; lines: string[] }
  | { kind: "para"; text: string; gap: boolean };

const RE_HEADING = /^(#{1,6})\s+(.*)$/;
const RE_HR = /^(-{3,}|\*{3,}|_{3,})$/;
const RE_UL = /^(\s*)[-*+]\s+(.*)$/;
const RE_OL = /^(\s*)(\d+)[.)]\s+(.*)$/;
const RE_QUOTE = /^>\s?/;
const isTableRow = (l: string): boolean => l.trimStart().startsWith("|");

/** 块级解析：逐行扫描、连续同类行聚块。空行只产生段距标记（gap）。 */
export function parseBlocks(text: string): MdBlock[] {
  const lines = text.split("\n");
  const out: MdBlock[] = [];
  let gap = false;
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (line.trim() === "") {
      gap = true;
      i++;
      continue;
    }
    const h = RE_HEADING.exec(line);
    if (h) {
      out.push({ kind: "heading", level: h[1].length, text: h[2] });
      i++;
      continue;
    }
    if (RE_HR.test(line.trim())) {
      out.push({ kind: "hr" });
      gap = true; // 分割线是块级边界——后续段落带段距
      i++;
      continue;
    }
    if (RE_QUOTE.test(line)) {
      const ql: string[] = [];
      while (i < lines.length && RE_QUOTE.test(lines[i])) {
        ql.push(lines[i].replace(RE_QUOTE, ""));
        i++;
      }
      out.push({ kind: "quote", lines: ql });
      continue;
    }
    const ul = RE_UL.exec(line);
    const ol = RE_OL.exec(line);
    if (ul || ol) {
      const ordered = !!ol;
      const items: MdListItem[] = [];
      while (i < lines.length) {
        const m = ordered ? RE_OL.exec(lines[i]) : RE_UL.exec(lines[i]);
        if (!m) break; // 异类列表行 / 非列表行 → 开新块
        const indent = Math.floor(m[1].replace(/\t/g, "  ").length / 2);
        items.push({ level: indent, text: ordered ? m[3] : m[2] });
        i++;
      }
      out.push({ kind: "list", ordered, items });
      continue;
    }
    if (isTableRow(line)) {
      const tl: string[] = [];
      while (i < lines.length && lines[i].trim() !== "" && isTableRow(lines[i])) {
        tl.push(lines[i]);
        i++;
      }
      out.push({ kind: "table", lines: tl });
      continue;
    }
    out.push({ kind: "para", text: line, gap });
    gap = false;
    i++;
  }
  return out;
}

// ---------- 表格解析（流式：行到达即渲染） ----------

export interface MdTable {
  header: string[];
  aligns: ("left" | "center" | "right")[];
  body: string[][];
}

/** 单行 → 单元格数组（容忍缺尾竖线——流式截断的常态）。 */
export function splitRow(line: string): string[] {
  let s = line.trim();
  s = s.replace(/^\|/, "").replace(/\|$/, "");
  return s.split("|").map((c) => c.trim());
}

const isSeparatorRow = (cells: string[]): boolean =>
  cells.length > 0 && cells.every((c) => /^:?-{2,}:?$/.test(c));

const alignOf = (cell: string): "left" | "center" | "right" =>
  cell.startsWith(":") && cell.endsWith(":") ? "center" : cell.endsWith(":") ? "right" : "left";

/** 表格结构：首行恒为表头（流式期间暂作——分隔线到达即确认）；
 * 第二行是分隔行则解析对齐并跳过，其余为表体。 */
export function parseTable(lines: string[]): MdTable {
  const rows = lines.map(splitRow);
  const header = rows[0] ?? [];
  let aligns: ("left" | "center" | "right")[] = header.map(() => "left");
  let body: string[][] = rows.slice(1);
  if (rows.length >= 2 && isSeparatorRow(rows[1])) {
    aligns = rows[1].map(alignOf);
    body = rows.slice(2);
  }
  return { header, aligns, body };
}

// ---------- 行内解析（只认闭合对——未闭合按原文，流式安全） ----------

export type MdInline =
  | { t: "text"; v: string }
  | { t: "code"; v: string }
  | { t: "strong"; v: string }
  | { t: "em"; v: string }
  | { t: "del"; v: string }
  | { t: "link"; text: string; url: string };

// 匹配顺序即优先级：代码 > 加粗 > 删除线 > 链接 > 斜体（单星边界收紧
// 防乘号误伤：首尾字符都非空白）
const RE_INLINE =
  /`([^`]+)`|\*\*([^*]+)\*\*|~~([^~]+)~~|\[([^\]]+)\]\(([^)\s]+)\)|\*([^*\s](?:[^*]*[^*\s])?)\*/g;

export function parseInline(text: string): MdInline[] {
  const out: MdInline[] = [];
  let last = 0;
  for (const m of text.matchAll(RE_INLINE)) {
    if (m.index > last) out.push({ t: "text", v: text.slice(last, m.index) });
    if (m[1] !== undefined) out.push({ t: "code", v: m[1] });
    else if (m[2] !== undefined) out.push({ t: "strong", v: m[2] });
    else if (m[3] !== undefined) out.push({ t: "del", v: m[3] });
    else if (m[4] !== undefined) out.push({ t: "link", text: m[4], url: m[5] });
    else out.push({ t: "em", v: m[6] });
    last = m.index + m[0].length;
  }
  if (last < text.length) out.push({ t: "text", v: text.slice(last) });
  return out;
}

/** 行内描述符 → ReactNode（链接渲染为带 URL 提示的文本——渲染层无
 * 导航面，IPC 桥边界只在窗口控制，诚实展示 URL 供复制）。 */
function renderInline(text: string): ReactNode {
  return parseInline(text).map((seg, i) => {
    switch (seg.t) {
      case "code":
        return <code key={i} className="md-code">{seg.v}</code>;
      case "strong":
        return <strong key={i} className="md-strong">{seg.v}</strong>;
      case "em":
        return <em key={i} className="md-em">{seg.v}</em>;
      case "del":
        return <del key={i} className="md-del">{seg.v}</del>;
      case "link":
        return (
          <span key={i} className="md-a" title={seg.url}>
            {seg.text}
          </span>
        );
      default:
        return <span key={i}>{seg.v}</span>;
    }
  });
}

// ---------- 渲染层（块组件 memo 在序列化 src 上——字符串 primitive） ----------

/** 正文入口：``` 围栏先切（围栏内不解析任何语法），其余走块级解析。
 *  keyPrefix：同一段正文切成两段渲染（AnswerBody 的已定稿前缀 + 尾段）时，
 *  两段的段序号会撞 key——前缀用 "c"、尾段用 "t" 区分（单段调用不传，行为不变）。
 *  scope：定型块的缓存键（块对象）——非空时围栏外段走块键控解析缓存
 *  （parseBlocksCached），切来切去零重复解析；流式段不传（现解析）。 */
export const Markdown = memo(function Markdown({ text, keyPrefix = "", scope }: { text: string; keyPrefix?: string; scope?: object }): ReactNode {
  const parts = text.split("```");
  return (
    <>
      {parts.map((part, i) =>
        i % 2 === 1
          ? <CodeSeg key={keyPrefix + i} text={part} />
          : <TextBlocks key={keyPrefix + i} text={part} scope={scope} />,
      )}
    </>
  );
});

/** 代码围栏：去语言行，其余原样（.tool-result 终端风格，样式沿用）。
 *  hover 出现右上角复制按钮（终端卡同款写法：clipboard 可选链 + 短反馈）；
 *  按钮独立 memo 子组件 + stopPropagation，CodeSeg 本体 memo 纪律不变
 *  （text 变化才重渲，按钮显隐由 CSS :hover 承担）。 */
const CodeSeg = memo(function CodeSeg({ text }: { text: string }) {
  const body = text.replace(/^[^\n]*\n/, "");
  return (
    <pre className="tool-result md-seg md-codeseg">
      <CodeCopyButton text={body} />
      {body}
    </pre>
  );
});

const CodeCopyButton = memo(function CodeCopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  const onCopy = () => {
    if (copied) return;
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1200);
    });
  };
  return (
    <button
      type="button"
      className="md-copy"
      aria-label="复制代码"
      onClick={(e) => {
        e.stopPropagation();
        e.preventDefault();
        onCopy();
      }}
      onMouseDown={(e) => e.stopPropagation()}
    >
      {copied ? "已复制" : "复制"}
    </button>
  );
});

// ---------- 定型块解析缓存（2026-12 会话切换优化批 4）----------
//
// 切来切去零重复解析：定型（非流式）assistant 块的 parseBlocks 结果按**块对象**
// 缓存。键用 WeakMap<block, …> 的三条理由：
//   ① 块对象不可变共享（reduce 只给变化的块换新引用）——同一块切走再切回，引用
//     不变 → 二次挂载直接命中，整段 O(块数) 的逐行解析省掉；
//   ② rebuiltGen 全量重建会为每个块造全新对象 → WeakMap 自动失效、新对象重新
//     解析（正确行为：重建意味着历史形状可能变了，旧解析不可信）；
//   ③ S3 骨架化淘汰把 blocks 整表丢弃 → 块对象被 GC，缓存条目随之释放——
//     缓存本身不会变成第二个「只增不删」的泄漏源（这也是不用 string 键 +
//     手动上限 Map 的理由：块身份由 React 渲染树免费维护，无回收纪律要守）。
//
// 缓存按**围栏切段**存放（Markdown 入口先按 ``` 切、奇数段是代码原样渲染不解析，
// 偶数段才是 parseBlocks 的输入）：committed/tail 两段渲染（AnswerBody）把整段
// 正文切在行边界上，与围栏切段不对齐——按整段缓存没法对齐 Markdown 的 split。
// 每块最多缓存「两段渲染 × 围栏段数」个条目，有界。
//
// 注意 memo 边界：命中时返回**同一个 MdBlock[] 引用** → TextBlocks 的浅比较
// memo 恒命中（预解析数组与 text 同源同变，不出现 text 命中/数组漂移的错配）。
const settledParseCache = new WeakMap<object, Map<string, MdBlock[]>>();

/** 定型块的围栏段解析（命中直接返回缓存引用；未命中解析并落缓存）。
 *  block = 块对象（缓存键——不可变共享）；text = 围栏切段文本。
 *  流式块不经过这里（调用方只在 `!streaming` 时传 scope）。 */
export function parseBlocksCached(scope: object, text: string): MdBlock[] {
  let byText = settledParseCache.get(scope);
  if (!byText) {
    byText = new Map();
    settledParseCache.set(scope, byText);
  }
  const hit = byText.get(text);
  if (hit) return hit;
  const blocks = parseBlocks(text);
  byText.set(text, blocks);
  return blocks;
}

const TextBlocks = memo(function TextBlocks({ text, scope }: { text: string; scope?: object }) {
  // 定型块走缓存（命中返回同一引用——本组件 memo 命中 + 子块 memo 全命中）；
  // 无 scope（流式/老调用方）照旧现解析。
  const blocks = scope ? parseBlocksCached(scope, text) : parseBlocks(text);
  return (
    <>
      {blocks.map((b, i) => {
        switch (b.kind) {
          case "heading":
            return <Heading key={i} level={b.level} text={b.text} />;
          case "hr":
            return <div key={i} className="md-hr md-seg" />;
          case "quote":
            return <QuoteBlock key={i} src={b.lines.join("\n")} />;
          case "list":
            return <ListBlock key={i} ordered={b.ordered} src={JSON.stringify(b.items)} />;
          case "table":
            return <TableBlock key={i} src={b.lines.join("\n")} />;
          default:
            return <Line key={i} text={b.text} para={b.gap} />;
        }
      })}
    </>
  );
});

const Heading = memo(function Heading({ level, text }: { level: number; text: string }) {
  return (
    <p className={"md-h md-h" + level + " md-seg"}>{renderInline(text)}</p>
  );
});

const QuoteBlock = memo(function QuoteBlock({ src }: { src: string }) {
  return (
    <blockquote className="md-quote md-seg">
      {src.split("\n").map((l, i) => (
        <p key={i} className="md-quote-line">{renderInline(l)}</p>
      ))}
    </blockquote>
  );
});

const ListBlock = memo(function ListBlock({ ordered, src }: { ordered: boolean; src: string }) {
  const items: MdListItem[] = JSON.parse(src);
  // 原生 ol/ul + li：marker 是行内真实文本（非 aria-hidden、非 flex 并列块），
  // 保证 Chromium 复制时编号与内容在同一文本流里（div+flex 自绘 marker 会把
  // 编号拆成独立块、aria-hidden 内容不进剪贴板）。
  const Tag = ordered ? "ol" : "ul";
  return (
    <Tag className="md-list md-seg">
      {items.map((it, i) => (
        <li key={i} className="md-li" style={{ paddingLeft: it.level * 14 }}>
          <span className="md-li-marker">{ordered ? `${i + 1}.` : "·"}</span>
          <span className="md-li-text">{renderInline(it.text)}</span>
        </li>
      ))}
    </Tag>
  );
});

const TableBlock = memo(function TableBlock({ src }: { src: string }) {
  const { header, aligns, body } = parseTable(src.split("\n"));
  const align = (i: number) => aligns[i] ?? "left";
  return (
    <div className="md-table-wrap md-seg">
      <table className="md-table">
        <thead>
          <tr>
            {header.map((cell, i) => (
              <th key={i} style={{ textAlign: align(i) }}>{renderInline(cell)}</th>
            ))}
          </tr>
        </thead>
        {body.length > 0 && (
          <tbody>
            {body.map((row, r) => (
              <tr key={r}>
                {row.map((cell, i) => (
                  <td key={i} style={{ textAlign: align(i) }}>{renderInline(cell)}</td>
                ))}
              </tr>
            ))}
          </tbody>
        )}
      </table>
    </div>
  );
});

/** 段落行（原有形态不变：pre-wrap 保留段内换行，空行后段距）。 */
const Line = memo(function Line({ text, para }: { text: string; para: boolean }) {
  return (
    <p className={"md-text md-seg" + (para ? " md-para" : "")}>{renderInline(text)}</p>
  );
});
