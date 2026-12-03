// 侧栏会话时间分组纯函数（今天 / 近 7 天 / 更早）。
// 兼容后端 ISO/时间戳字符串与演示/相对时间中文文案（"刚刚" / "5 分钟前" / "昨天" / "3 天前" / "上周"）。
import type { SessionMeta } from "./types";

export type SessionTimeBucket = "today" | "week" | "earlier";

export interface SessionTimeGroup {
  key: SessionTimeBucket;
  label: string;
  sessions: SessionMeta[];
}

const BUCKET_LABELS: Record<SessionTimeBucket, string> = {
  today: "今天",
  week: "近 7 天",
  earlier: "更早",
};

const DAY_MS = 86_400_000;

export function classifySessionTime(updatedAt: string | undefined, now: Date = new Date()): SessionTimeBucket {
  const s = (updatedAt ?? "").trim();
  if (!s) return "today";

  // 中文相对时间文案 & 当天 HH:MM 短时间
  if (s === "刚刚" || s === "今天" || /^\d{1,2}:\d{2}$/.test(s) || /^\d+\s*(秒|分钟|小时)前$/.test(s)) return "today";
  if (s === "昨天" || s === "前天") return "week";
  const daysMatch = /^(\d+)\s*天前$/.exec(s);
  if (daysMatch) {
    const d = Number(daysMatch[1]);
    return d < 7 ? "week" : "earlier";
  }
  if (/^(上周|\d+\s*(周|个月|月|年)前)$/.test(s)) return "earlier";

  // ISO / RFC3339 / YYYY-MM-DD HH:MM:SS
  let parsed = Date.parse(s);
  if (Number.isNaN(parsed) && /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}/.test(s)) {
    parsed = Date.parse(s.replace(" ", "T"));
  }
  // MM-DD 短日期（今年）
  if (Number.isNaN(parsed)) {
    const md = /^(\d{1,2})-(\d{1,2})$/.exec(s);
    if (md) {
      parsed = new Date(now.getFullYear(), Number(md[1]) - 1, Number(md[2])).getTime();
    }
  }
  if (Number.isNaN(parsed)) return "earlier";

  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (parsed >= todayStart) return "today";
  if (parsed >= todayStart - 6 * DAY_MS) return "week";
  return "earlier";
}

export function groupSessionsByTime(sessions: readonly SessionMeta[], now: Date = new Date()): SessionTimeGroup[] {
  const buckets: Record<SessionTimeBucket, SessionMeta[]> = {
    today: [],
    week: [],
    earlier: [],
  };
  for (const s of sessions) {
    buckets[classifySessionTime(s.updatedAt, now)].push(s);
  }
  const order: SessionTimeBucket[] = ["today", "week", "earlier"];
  return order
    .filter((k) => buckets[k].length > 0)
    .map((key) => ({ key, label: BUCKET_LABELS[key], sessions: buckets[key] }));
}
