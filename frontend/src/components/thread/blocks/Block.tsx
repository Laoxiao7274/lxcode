// 对话渲染块分发器：user 气泡 / assistant 回复 / 工具行 / 确认卡 /
// 任务清单 / 产物卡 / 错误条——各渲染器分文件实现（blocks/ 目录）。
// Block 用 memo：reduce 只给变化的块换新引用，未动的兄弟块跳过协调；
// 配合稳定的 onConfirm（useAgent/App 的 useCallback）生效。
import { memo, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import type { ThreadBlock } from "../../../shared/store";
import type { AgentSource } from "../../../shared/types";
import { canRewind } from "../../../shared/blocks";
import { turnStatParts } from "../../../shared/turn-stats";
import { Button } from "../../form";
import { ThinkingReasoning } from "../../../aicss/ThinkingReasoning";
import { ApprovalCard } from "../../../aicss/ApprovalCard";
import { playEnter } from "../../../shared/anim";
import { useSettings } from "../../../shared/settings";
import { Markdown } from "../../markdown";
import { prettyCommand, prettyCwd } from "../helpers";
import { ToolBlock } from "./ToolBlock";
import { FilesCard } from "./FilesCard";
import { AnswerBody } from "./AnswerBody";
import { DispatchCard } from "./DispatchCard";
import { CompactionCard } from "./CompactionCard";
import { NoticeBar } from "./NoticeBar";
import { TaskBlock } from "./TaskBlock";
import { UserAttachmentSection } from "./AttachmentCard";

/** 没有 seq 的块（老后端 / 更早落库的历史）不能撤回/编辑时的说明——禁用按钮上
 *  的 title。写清楚原因而不是默默点不动：用户至少知道为什么。 */
const NO_SEQ_HINT = "这条消息来自旧版后端（没有 seq），无法定位要回到的位置";

export const Block = memo(
  function Block({ block, onConfirm, onAnswer, replayed, onEdit, onRewind, onOpenChild, readOnly, allowCopy, busy, source, sessionId, "data-uid": dataUid }: {
    block: ThreadBlock;
    /** 数据源（产物卡的 file.reveal 动作载体；缺席 = demo）。 */
    source?: AgentSource;
    /** 产物卡所属会话 id（file.reveal 按它取工作目录做白名单）。 */
    sessionId?: string;
    onConfirm: (id: string, allow: boolean) => void;
    /** ask_user 提问的回答（ask 变体的确认卡用）：文本答案 + 请求 id。
     *  二元确认走 onConfirm；缺省（只读视图没接）时提问卡收不起回答。 */
    onAnswer?: (id: string, text: string) => void;
    replayed?: boolean;
    busy?: boolean;
    /** 块锚点（右侧大纲按 data-uid 精确寻址——不许按文本找元素）。Thread 对每个块
     *  都传，这里落到各渲染器的根元素上：子组件不一定会透传未知 props，所以逐层
     *  显式带下去（宿主元素才会把它写成 DOM 属性）。 */
    "data-uid"?: number;
    /** 用户气泡的撤回/编辑（复制在组件内自足，不必上抛）。回调由 App 用
     *  useCallback 固定身份——每次新建会击穿 memo（见文件末尾的比较器）。 */
    onEdit?: (block: ThreadBlock) => void;
    onRewind?: (block: ThreadBlock) => void;
    /** 把某张卡上的子会话作为独立工作区标签打开（只有 dispatch 卡用）——透传。
     *  子会话的**实时过程**在它自己的标签页里（store 把带 dispatch_id 的子事件同时
     *  归约进子会话自己的 state），卡里只留摘要 + 结论，不再有卡内子时间线。 */
    onOpenChild?: (sessionId: string) => void;
    /** 只读视图（子会话视图用）：**不渲染**用户气泡的动作条。
     *
     *  为什么是"不渲染"而不是"传 undefined 的 onEdit/onRewind"：那会让三个图标照常画出来、
     *  点下去毫无反应（静默失效）——用户以为界面坏了。为什么不在这里禁用+说明：禁用按钮的
     *  title 提示在多数浏览器里根本不弹（禁用的元素不派发鼠标事件），而整页一句只读说明
     *  （ChildSessionPage 顶部）比每条消息重复一遍原因更清楚。 */
    readOnly?: boolean;
    /** 只读视图的**复制豁免**（2026-12 助手域 P1）：readOnly + allowCopy = 动作条
     *  照画但只留复制钮（copyOnly）——助手域没有 rewind 方法，编辑/撤回按钮渲染
     *  出来是 no-op；复制是纯本端动作，保留它的收益（复制挺常用）大于摘除它的
     *  损失。子会话视图不传 allowCopy（保持整条动作条不画——历史契约不变）。 */
    allowCopy?: boolean;
  }) {
  const bubbleRef = useRef<HTMLDivElement>(null);
  const { settings } = useSettings();

  // 用户气泡入场：从 composer 方向的明显回弹（back.out），配合缓动滚底
  // 形成"发送出去"的手感。
  // **必须用 useLayoutEffect**：useEffect 在浏览器绘制之后才跑，gsap 的
  // fromTo 会把已经画出来的气泡再拽回 opacity:0/scale:0.93 重播一遍——帧级
  // 实测（进入会话时）气泡先满不透明度画出一帧，30ms 后跳到 0.26 再淡入，
  // 这就是用户看到的第二下闪。layout effect 在绘制前落 from 态，首帧即起点。
  // **replayed（换会话/冷启动的回放）不播**：那不是"刚发出"，一个历史气泡
  // 弹一下既不表达任何东西，又是每个块一次 gsap 计算样式读取（实测进入项目
  // 会话时这一帧的主线程长任务里 gsap 占大头）。依赖只有 block.kind，所以
  // 这里读到的是**挂载那一刻**的 replayed——正是我们要的语义。
  useLayoutEffect(() => {
    if (block.kind === "user" && !replayed) {
      playEnter(
        bubbleRef.current,
        { y: 14, opacity: 0, scale: 0.93 },
        { y: 0, opacity: 1, scale: 1, duration: 0.5, ease: "back.out(1.8)", transformOrigin: "right bottom", clearProps: "transform" },
      );
    }
  }, [block.kind]);

  // 思考句数组只在 reasoning 字符串真的变了才重切——正文打字机流式阶段
  // 该块每帧都重渲染（块对象每 delta 换新），不锁字符串就每帧 split 一遍
  const reasoningText = block.kind === "assistant" ? block.reasoning : "";
  const sentences = useMemo(
    () => (reasoningText ? reasoningText.split("\n").filter(Boolean) : null),
    [reasoningText],
  );

  switch (block.kind) {
    case "user":
      // 动作条与气泡**并列**（不进流）：.msg.user 是 flex 容器且右对齐，动作条
      // 绝对定位在气泡**上方**（right:0 与气泡右缘对齐）——进流会给每条用户消息
      // 永久多留一行高度，hover 显隐还会顶动下方内容（长会话里整屏位移）。
      // pending（乐观气泡，后端还没回执）：整体调淡 + 尾随「发送中…」指示，
      // 动作条不渲染——消息还没被后端确认，复制/编辑/撤回都无从谈起。
      return (
        <div className="msg user" data-uid={dataUid}>
          {/* 附件区（千问式独立区块）：在气泡**上方、气泡外**——图片统一方格
              网格 + 文件卡行，与下方文字气泡视觉分离（间距、无气泡底）。
              pending（乐观气泡，后端还没回执）不渲染：附件元数据要等回执才到，
              pending 阶段的「带着附件」由气泡内的 bubble-atts 计数 chip 交代。 */}
          {!block.pending && <UserAttachmentSection atts={block.attachments} />}
          <div className={"bubble" + (block.pending ? " bubble-pending" : "")} ref={bubbleRef}>
            {block.atts && (block.atts.images > 0 || block.atts.files > 0) && (
              <span className="bubble-atts">
                {block.atts.images > 0 && <span>[图片]×{block.atts.images}</span>}
                {block.atts.files > 0 && <span>[文件]×{block.atts.files}</span>}
              </span>
            )}
            {block.text}
            {block.pending && (
              <span className="pending-hint">
                <span className="mset-spinner" aria-hidden />
                发送中…
              </span>
            )}
          </div>
          {/* 只读视图（子会话视图）与 pending 气泡都不画动作条：见各自说明。
           *  例外（2026-12 助手域 P1）：readOnly + allowCopy 变体——助手域没有
           *  rewind 方法（刻意精简），编辑/撤回按钮渲染出来是点了没反应的 no-op
           *  （违反 Block 自己的纪律）；该视图传 readOnly + allowCopy：动作条照画，
           *  但编辑/撤回两钮摘除、复制保留（复制是纯本端动作，不依赖任何方法域）。 */}
          {!block.pending && (!readOnly || allowCopy) && (
            <MessageActions block={block} onEdit={onEdit} onRewind={onRewind} busy={busy} copyOnly={readOnly && allowCopy} />
          )}
        </div>
      );

    case "assistant":
      // DSH 形态：无角色标签行（对话流 = user 气泡 + assistant 内容）。
      // 思考链 + 正文 + 轮末统计（模型 · 首字 · 吞吐 · tokens——缺席的项不显示）。
      // 统计行由纯函数算出（口径只有一份，见 shared/turn-stats.ts）：判定埋在 JSX 里
      // 就只能靠人肉点一遍才验得到。
      const stats = turnStatParts(block);
      return (
        <div className="msg" data-uid={dataUid}>
          {settings.showThinking && sentences && (
            <ThinkingReasoning
              sentences={sentences}
              phase={block.streaming ? "thinking" : "done"}
              elapsedMs={block.firstTokenMs || block.durationMs || 0}
              reasoningChars={block.reasoning.length}
            />
          )}
          {block.content === "" ? null : <AnswerBody text={block.content} streaming={block.streaming} block={block} />}
          {!block.streaming && stats.length > 0 ? (
            <div className="usage-line">{stats.join(" · ")}</div>
          ) : null}
        </div>
      );

    case "tool":
      return <ToolBlock block={block} replayed={replayed} data-uid={dataUid} />;

    case "task":
      // 子会话时间线的任务块（主 Agent 派发的任务说明书——不是用户气泡）
      return <TaskBlock block={block} data-uid={dataUid} />;

    case "files":
      return <FilesCard files={block.files} replayed={replayed} source={source} sessionId={sessionId} data-uid={dataUid} />;

    case "dispatch":
      return <DispatchCard block={block} onConfirm={onConfirm} onAnswer={onAnswer} onOpenChild={onOpenChild} replayed={replayed} data-uid={dataUid} />;

    case "compacted":
      return <CompactionCard block={block} data-uid={dataUid} />;

    case "notice":
      return <NoticeBar block={block} data-uid={dataUid} />;

    case "confirm":
      return (
        <ApprovalCard
          // ask 变体：正文就是提问文本（不带 $ 提示符与 cwd——那不是命令）
          command={block.request.kind === "ask" ? block.request.prompt : prettyCommand(block.request)}
          cwd={block.request.kind === "ask" ? undefined : prettyCwd(block.request)}
          request={block.request}
          resolved={block.resolved ?? null}
          resolvedAnswer={block.resolvedAnswer}
          autoFocus={!block.resolved}
          onDecide={(allow) => onConfirm(block.request.id, allow)}
          onAnswer={(text) => onAnswer?.(block.request.id, text)}
          data-uid={dataUid}
        />
      );

    case "error":
      return (
        <div className="error-block" data-uid={dataUid}
          data-aborted={block.aborted ? "true" : undefined}
          data-force={block.force ? "true" : undefined}>
          {block.message}
        </div>
      );
  }
},
  // 比较器**故意不看 replayed**：它只在挂载那一刻有意义（见上面的 layout effect），
  // 而进会话后它就从 true 翻成 false——默认的浅比较会让整屏几十个块为此重渲染一遍
  // （markdown 重解析 + 协调），而这次翻转不表达任何新内容。
  // busy 必须比：它翻转时撤回/编辑按钮的 title 要更新（「撤回并停止本轮」）——
  // 禁用态已不随 busy 变（2026-12 拍板后撤回 busy 时仍可用），但 title 分支要看它。
  (prev, next) =>
    prev.block === next.block &&
    prev.onConfirm === next.onConfirm &&
    prev.onAnswer === next.onAnswer &&
    prev.onEdit === next.onEdit &&
    prev.onRewind === next.onRewind &&
    // onOpenChild 也必须比：App 用 useCallback 固定它的身份，漏比的话一次身份变化
    // （依赖数组变了）就会让整屏块全部重渲染一遍。
    prev.onOpenChild === next.onOpenChild &&
    prev.busy === next.busy &&
    // readOnly 是布尔（只读视图恒定），漏比会让切换视图时留下上一种的渲染结果；
    // allowCopy 同层（readOnly + allowCopy 变体——助手域的复制豁免，见 props 注释）
    prev.readOnly === next.readOnly &&
    prev.allowCopy === next.allowCopy,
);

/** 用户气泡**下方**的三个动作（图标）：复制 / 编辑 / 撤回。
 *
 *  单独一个子组件是为了**在 switch 的分支之外合法地用 useState**——复制的「已复制」
 *  反馈要组件态，而 Block 的 switch 里不能按分支调 hook。
 *
 *  为什么是图标而不是文字：三个动作是**高频、语义固定**的（复制/编辑/撤回各一个约定俗成的
 *  图标），文字按钮在每条消息下面重复三遍"复制 编辑 撤回"，视觉噪音盖过了消息本身。
 *  这是 ChatGPT / Claude 等同类产品的既有做法（复制/重试一类的动作收成一行小图标）。
 *
 *  为什么常驻而不是 hover 才出现：纯 hover 交互对键盘与触屏用户不可达（UI/UX 规范把
 *  "Reliance on hover only" 列为反模式），而 hover 显隐又会顶动下方内容（长会话里整屏位移，
 *  比多占 24px 难看得多）。所以它**在流里常驻、低对比度**，悬停/聚焦时才提亮。
 *
 *  复制走与 DiffBody / TerminalCard 同一套写法（navigator.clipboard 的可选链 + 1.2s 反馈，
 *  不弹 toast）。没有 seq 的块把撤回/编辑**禁用**并给出原因（title）：老后端 + 新前端不许炸
 *  （AGENTS.md §5 坑 11）——复制照常可用。 */
function MessageActions({ block, onEdit, onRewind, busy, copyOnly }: {
  block: ThreadBlock;
  onEdit?: (block: ThreadBlock) => void;
  onRewind?: (block: ThreadBlock) => void;
  /** 会话生成中：撤回/编辑**仍然可用**（后端 Rewind 现在会自动取消当前轮并等它
   *  收尾，2026-12 拍板）——busy 只改 title 措辞，告知点击会发生「停止本轮」。 */
  busy?: boolean;
  /** 只读视图的复制豁免（readOnly + allowCopy 变体）：只画复制钮——编辑/撤回
   *  在该视图没有对应方法域，渲染出来是 no-op（Block.tsx 顶部注释的纪律）。
   *  复制是纯本端动作，保留。 */
  copyOnly?: boolean;
}) {
  const [copied, setCopied] = useState(false);
  const rewindable = canRewind(block);
  const busyNow = busy === true;
  const text = block.kind === "user" ? block.text : "";
  const copy = () => {
    if (copied) return;
    // 可选链会短路整条链：navigator.clipboard 缺席时不会去调 undefined.then
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1200);
    });
  };
  // 图标按钮没有可见文字，无障碍名只能靠 aria-label（UI/UX 规范：图标按钮必须有
  // 可访问名）。title 同时充当鼠标悬停提示。
  return (
    <div className="msg-actions">
      <Button className="msg-action" aria-label={copied ? "已复制" : "复制"} title={copied ? "已复制" : "复制"}
        onClick={copy}>
        {copied ? <IconCheck /> : <IconCopy />}
      </Button>
      {!copyOnly && (
        <Button
          className="msg-action"
          aria-label="编辑"
          disabled={!rewindable}
          title={busyNow
            ? "停止本轮并编辑（当前生成会先被取消）"
            : rewindable ? "编辑这条消息（发送时才会把之后的内容移出当前对话——不会删除，右侧会话树里能切回来）" : NO_SEQ_HINT}
          onClick={() => onEdit?.(block)}
        >
          <IconEdit />
        </Button>
      )}
      {!copyOnly && (
        <Button
          className="msg-action"
          aria-label="回到这里"
          disabled={!rewindable}
          title={busyNow
            ? "撤回并停止本轮（当前生成会先被取消）"
            : rewindable
            // 文案口径（docs/session-tree.md §D.8）：分支化之后「撤回」不再删除任何东西
            // ——之后的消息只是离开当前对话，右侧树面板里随时能切回来。说「撤回」会让
            // 用户以为数据没了（那是最不该被误解的一件事）。
            ? "回到这里：这条及其之后会从当前对话里移开，但**不会删除**——可以在右侧会话树里再切回来；原文回到输入框"
            : NO_SEQ_HINT}
          onClick={() => onRewind?.(block)}
        >
          <IconUndo />
        </Button>
      )}
    </div>
  );
}

/* 内联描边图标（与 Topbar / App 里的窗口按钮同款：零图标库、currentColor 描边）。
 * 尺寸固定 14，线宽 1.8——与 13px 正文的视觉重量相称；换 size 会与套件按钮的
 * 内边距打架（图标是按钮的唯一内容，尺寸即按钮的视觉中心）。 */
const ICON = { width: 14, height: 14, viewBox: "0 0 24 24", fill: "none", stroke: "currentColor", strokeWidth: 1.8, strokeLinecap: "round", strokeLinejoin: "round", "aria-hidden": true } as const;
function IconCopy() {
  return (<svg {...ICON}><rect x="9" y="9" width="13" height="13" rx="2" /><path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" /></svg>);
}
function IconCheck() {
  return (<svg {...ICON}><path d="M20 6 9 17l-5-5" /></svg>);
}
function IconEdit() {
  return (<svg {...ICON}><path d="M12 20h9" /><path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4Z" /></svg>);
}
function IconUndo() {
  return (<svg {...ICON}><path d="M3 7v6h6" /><path d="M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13" /></svg>);
}
