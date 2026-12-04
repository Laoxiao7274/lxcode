// 对话块的纯工具函数（参数摘要/终端首行还原/截断）。

/** 截断显示（超出加省略号）。 */
export function clip(s: string, max: number): string {
  if (s.length <= max) return s;
  return s.slice(0, max) + "…";
}

/** 中间省略（保末段）：文件路径用——CSS ellipsis 截尾会把文件名截掉，这里
 *  优先把**末段（文件名）完整保留**在省略号之后，前缀截短；文件名本身就超
 *  预算（或无分隔符）时退回对称中间省略。 */
export function elide(s: string, max: number): string {
  if (s.length <= max) return s;
  const sep = Math.max(s.lastIndexOf("\\"), s.lastIndexOf("/"));
  const base = sep >= 0 ? s.slice(sep + 1) : "";
  if (base && base.length + 2 <= max) {
    return s.slice(0, max - base.length - 1) + "…" + base;
  }
  // 兜底：对称中间省略。tail 为 0 时不能用 slice(-0)——它返回整串（JS 边界）。
  const keep = Math.max(0, max - 1);
  const head = Math.ceil(keep / 2);
  const tail = keep - head;
  return s.slice(0, head) + "…" + (tail ? s.slice(-tail) : "");
}

export interface ReadFileArgsMeta {
  path: string;
  offset?: number;
  limit?: number;
}

/** 解析 read_file 工具参数，提取路径与可选的行号范围（offset / limit）。 */
export function parseReadFileArgs(argsStr: string): ReadFileArgsMeta | null {
  try {
    const a = JSON.parse(argsStr);
    if (!a || typeof a !== "object" || typeof a.path !== "string" || !a.path.trim()) return null;
    const offset = typeof a.offset === "number" && a.offset > 0 ? Math.floor(a.offset) : undefined;
    const limit = typeof a.limit === "number" && a.limit > 0 ? Math.floor(a.limit) : undefined;
    return { path: a.path.trim(), offset, limit };
  } catch {
    return null;
  }
}

/** 将 read_file 的 offset/limit 格式化为紧凑行号标签（如 L1-800 / L601-1200 / L801+）。 */
export function formatReadRange(offset?: number, limit?: number): string {
  if (offset !== undefined && limit !== undefined) {
    return `L${offset}-${offset + limit - 1}`;
  }
  if (offset !== undefined && offset > 1) {
    return `L${offset}+`;
  }
  if (limit !== undefined) {
    return `L1-${limit}`;
  }
  return "";
}

/** 工具头部的参数摘要（bash 显示命令，read_file 带行号区间，别的显示 path/pattern 等首字段）。 */
export function shortArgs(block: { name: string; arguments: string }): string {
  try {
    const a = JSON.parse(block.arguments);
    if (block.name === "job") {
      const act = a.action ?? "list";
      return a.job_id ? `${act} ${a.job_id}` : String(act);
    }
    if (block.name === "read_file") {
      const meta = parseReadFileArgs(block.arguments);
      if (meta) {
        const range = formatReadRange(meta.offset, meta.limit);
        return range ? `${meta.path} · ${range}` : meta.path;
      }
    }
    const first = a.command ?? a.path ?? a.pattern ?? a.cwd ?? "";
    return String(first);
  } catch {
    return block.arguments;
  }
}

/** 终端块首行：还原"看起来像命令"的那一行（bash 原样，read_file 拼成 cat + 行号区间）。 */
export function prettyCmdline(name: string, args: string): string {
  try {
    const a = JSON.parse(args);
    switch (name) {
      case "bash":
        return a.command ?? "";
      case "job":
        return a.job_id ? `job ${a.action ?? "status"} ${a.job_id}` : `job ${a.action ?? "list"}`;
      case "read_file": {
        const meta = parseReadFileArgs(args);
        const range = meta ? formatReadRange(meta.offset, meta.limit) : "";
        return range ? `cat ${meta!.path} (${range})` : "cat " + (a.path ?? "");
      }
      case "search":
        return "grep " + (a.pattern ?? "") + " " + (a.path ?? ".");
      case "write_file":
        return "write " + (a.path ?? "");
      case "edit":
        return "edit " + (a.path ?? "");
      default:
        return name;
    }
  } catch {
    return name;
  }
}

/** 确认卡的命令文本。 */
export function prettyCommand(req: { arguments: string }): string {
  try {
    const a = JSON.parse(req.arguments);
    return a.command ?? req.arguments;
  } catch {
    return req.arguments;
  }
}

/** 确认卡的工作目录（无则不显示）。 */
export function prettyCwd(req: { arguments: string }): string | undefined {
  try {
    const a = JSON.parse(req.arguments);
    return a.cwd;
  } catch {
    return undefined;
  }
}
