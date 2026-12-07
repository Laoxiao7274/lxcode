// 系统提示条（notice）的前缀 → 标签表：一条 **user 角色**消息只要以某个前缀开头，
// 就不是用户说的话——渲染成提示条而不是用户气泡。
//
// 为什么需要这张表：这类消息（后台任务通告 / 重复调用提醒）在历史与实时流里都是
// **真实 user 角色消息**（模型必须把它当用户回合才会回应，这是后端的硬约束），所以
// 前端**只能按文本前缀识别**，不能按角色判断。判定原先写死在 jobs.ts（只有通告一种），
// 每加一类就要再抄一遍 startsWith + slice，漏一处就有一类消息变成用户气泡——用户会
// 看到一句自己没说过的话挂在自己的气泡里（以为会话被串了）。表化之后新增一类只加一行。
//
// 与 mcp-status.ts 同款：纯函数才能被 node:test 直接钉住，组件不重复实现判定。
import { JOB_NOTICE_PREFIX, REPEAT_NOTICE_PREFIX } from "./jobs";

/** 「系统通告」前缀：与 Go 侧 agent.SystemNoticePrefix 逐字一致（含尾空格）。
 *  刻意不放进 jobs.ts：它与后台任务无关（jobs.ts 的常量只服务后台任务通告），
 *  单独导出供对照测试钉住逐字一致。必须在 NOTICE_KINDS 之前声明（const 初始化
 *  顺序——表项引用它，放后面就是 TDZ ReferenceError）。 */
export const SYSTEM_NOTICE_PREFIX = "[系统通告] ";

/** 提示条种类表：prefix 与 Go 侧常量**逐字一致**（含尾空格）。
 *
 *  **顺序敏感**：匹配取**第一个**命中的前缀，所以前缀之间若有包含关系（如将来
 *  「[重复调用提醒] 」与「[重复调用提醒-硬] 」），更长/更具体的必须排在前面——
 *  否则短前缀会先把长前缀的消息吞掉，标签张冠李戴。
 *
 *  **hidden = 对用户隐藏**（2026-10-10）：这条通告是写给**模型**的注记（如「用户
 *  中断了这次生成」——模型必须知道上一轮为什么半途而废），不是给用户看的界面
 *  元素——渲染层对它**不产生任何块**（实时 reduce 与回放 history 两处一致）。
 *  不带 hidden 的种类照旧渲染成提示条。
 *
 *  2026-12 用户拍板：后台任务通告也归入 hidden。用户原话「后台任务怎么还会展示到
 *  对话界面」——它是写给模型的唤醒注记（模型必须知道任务结束了、去读输出），不是
 *  对话内容；任务状态本来就有自己的界面（顶栏 Jobs 面板，来自
 *  job.started/settled 事件），通告条在对话时间线里是重复呈现。模型侧语义不动：
 *  它照常作为 user 角色消息入历史与上下文。 */
export const NOTICE_KINDS: Array<{ prefix: string; label: string; hidden?: boolean }> = [
  { prefix: JOB_NOTICE_PREFIX, label: "后台任务通告", hidden: true },
  { prefix: REPEAT_NOTICE_PREFIX, label: "重复调用提醒" },
  { prefix: SYSTEM_NOTICE_PREFIX, label: "系统通告", hidden: true },
];

/** 按表顺序找命中的种类（找不到 = null）。 */
function matchKind(text: string): { prefix: string; label: string; hidden?: boolean } | null {
  for (const kind of NOTICE_KINDS) {
    if (text.startsWith(kind.prefix)) return kind;
  }
  return null;
}

/** 提示条标签（渲染层显示在前缀位置）；没命中任何前缀 = null（普通用户消息）。 */
export function noticeLabel(text: string): string | null {
  return matchKind(text)?.label ?? null;
}

/** 提示条正文（去掉前缀 + trim——前缀由渲染层作为标签单独显示）；
 *  没命中 = 原样返回（调用方可以把它当普通文本直接用）。 */
export function noticeBody(text: string): string {
  const kind = matchKind(text);
  return kind ? text.slice(kind.prefix.length).trim() : text;
}

/** 兼容 0.4.10/0.4.11 曾短暂落库过的未带 [系统通告] 前缀的内部注记，确保老会话回放也不露成用户气泡。 */
const LEGACY_HIDDEN_PREFIXES = ["[系统事实账本]", "[系统优雅交接]"];

/** 是否「对用户隐藏」的系统注记（hidden: true 的种类）：渲染层对它不产生任何块
 *  ——模型侧照常入历史，用户界面上当它不存在。没命中任何前缀 = false。 */
export function isHiddenNotice(text: string): boolean {
  if (matchKind(text)?.hidden === true) return true;
  return LEGACY_HIDDEN_PREFIXES.some((p) => text.startsWith(p));
}
