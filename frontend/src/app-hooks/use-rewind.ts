// 用户气泡的编辑/撤回 + 输入框草稿域（审查 M5 前端重构：从 App.tsx 纯移动，
// 语义零改动）。
//
// 职责：草稿注入/记账（draft、drafts、attsDraft）、编辑态（editDraft）、
// 撤回（先本地乐观截断 + 原文乐观回填，失败用后端真相对齐并回滚注入）、
// 发送（编辑态下先撤回再发）、切会话清注入态、发送失败把文本与附件一起回填输入框。
import { useCallback, useEffect, useRef, useState } from "react";
import { beginEdit, canRewind, planRewind, rewindThenRestore, type EditDraft } from "../shared/blocks";
import { clearDraft, draftOf, writeDraft, writeDraftAtts, writeDraftText, type SessionDraft, type SessionDrafts } from "../shared/session-drafts";

/** 草稿落库的防抖窗口（ms）：打字高频写，800ms 静默后发一次（与安卓端同值）。 */
const DRAFT_FLUSH_DELAY_MS = 800;
import type { ThreadBlock } from "../shared/store";
import type { SendAttachments } from "../shared/types";
import type { ComposerAttsDraft, ComposerDraft } from "../components/composer";

/** 注入态（use-rewind 的 draft）：ComposerDraft 之上多一个 `sid` = 注入归属的
 *  会话——App 层按 `draft.sid === currentId` 过滤后再喂给挂载中的 Composer
 *  （守卫在消费时刻，切会话后的陈旧注入自动失配，见 use-rewind.ts 顶部注释）。 */
export type RewindDraft = ComposerDraft & { sid: string };
/** 编辑/撤回/草稿域（AppBody 装配——参数即它持有的闭包依赖，显式化）。 */
export function useRewind({ source, currentId, currentIdRef, reportError, sendWithOptions }: {
  source: import("../shared/types").AgentSource;
  currentId: string;
  /** 草稿记账/失败回填的写入点要落在**正确的会话**上——失败回填可能在用户已切
   *  到别的会话之后到达（ws 异步），按 currentId 闭包写会串会话。 */
  currentIdRef: { current: string };
  reportError: (message: string) => void;
  sendWithOptions: (text: string, atts?: SendAttachments) => void;
}) {
  /** 发送失败的回填态挂载：文本经 injectDraft（记账 + 挂载中的 Composer 一起
   *  落），只剩附件走 attsDraft 通道（文本已在输入框，附件单独装回附件区）。 */
  const [attsDraft, setAttsDraft] = useState<ComposerAttsDraft | null>(null);
  const attsDraftIdRef = useRef(0);

  /** 输入框草稿注入（撤回/编辑把原文放回输入框；atts = 附件一并装回附件区——
   *  队列条目「编辑」与发送失败回填的装回路径）。id 单调递增——同一条消息连续注入两次也要
   *  重新写入（按文本比较的话第二次是 no-op，用户看到"点了没反应"）。
   *
   *  **sid = 注入归属的会话**（调用方在动作发生那一刻捕获，不是回调时刻的
   *  「当前会话」）：记账键恒落 sid；挂载中的 Composer 只在 sid 正是当前会话
   *  时才接收注入——后端应答是异步的，用户可能已经切走，把 A 的撤回文本注进
   *  B 的挂载 Composer（或 B 的记账键）就是跨会话泄漏（用户实测报的问题 1：
   *  撤回 A 里的消息，文本出现在 B 的输入框/时间线里）。
   *
   *  **注入态携带 sid**（RewindDraft）：切会话时新 Composer 的消费 effect 先于
   *  App 父级的清除 effect 跑（React effect 子先于父），陈旧注入若不带归属就
   *  会被新会话的输入框吃掉——守卫必须移到消费时刻（App.tsx 按 draft.sid ===
   *  currentId 过滤），任何切会话后的陈旧注入自动失配。
   *
   *  注入同时落 sid 的草稿记账键（drafts，shared/session-drafts.ts）：挂载中
   *  的那份由 draft prop 即时生效，记账键服务「切走再切回」的还原——两处写的
   *  是同一份语义。 */
  const [draft, setDraft] = useState<RewindDraft | null>(null);
  const draftIdRef = useRef(0);
  /** per-session 草稿记账（照 sendQueues 的模式，独立于 reduce 流——纯 UI 状态）：
   *  键 = session id，值 = 文本 + 暂存附件。切走保留、切回还原、发送清空、失败
   *  回填落原会话键。
   *
   *  **记账走 ref 而不是 state**（2026-12 会话切换优化批 4）：打字是高频写，
   *  每键 setState 会把 App 整树重渲染一遍（流式 delta 每帧的 re-render 再叠
   *  一层）。记账的消费点只有两处——Composer 挂载时的初始还原（key=currentId
   *  重挂载那一刻经 App 的 useMemo 读 ref）与 historyLoaded 的多端预填判定
   *  （本就是读 ref）——两者都不需要「记账变化触发渲染」，ref 化安全。
   *  写入保持**不可变替换**（writeDraft 系列的纯函数语义不变），只是不再 setState。 */
  const draftsRef = useRef<SessionDrafts>({});
  /** 按会话独立的防抖定时器表：B 会话的后台 historyLoaded/onSendFailed/rollback 绝不取消 A 会话挂起的草稿落库。 */
  const draftTimersRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(new Map());
  /** 标记主机切换期间跳过 cleanup flush，避免把旧主机草稿写进新主机。 */
  const skipNextFlushRef = useRef(false);
  /** 立即落库某会话的草稿（撤回注入/回滚这类**终值明确**的写——只取消该 sid 自己的防抖）。 */
  const flushDraftNow = useCallback((sid: string, text: string) => {
    const existing = draftTimersRef.current.get(sid);
    if (existing) {
      clearTimeout(existing);
      draftTimersRef.current.delete(sid);
    }
    if (!sid) return;
    void source.setDraft(sid, text).catch(() => {});
  }, [source]);
  /** 立即清空指定会话草稿（发送瞬间调用：原子取消防抖定时器、清空内存记账并
   *  立即通知后端清空 draft，根治发送后历史回放/切换会话把已发送文本带回输入框的问题）。 */
  const clearSessionDraft = useCallback((sid: string) => {
    if (!sid) return;
    draftsRef.current = clearDraft(draftsRef.current, sid);
    flushDraftNow(sid, "");
  }, [flushDraftNow]);
  const hydrateDraftLocal = useCallback((sid: string, text: string, atts?: SendAttachments) => {
    draftsRef.current = writeDraftAtts(writeDraftText(draftsRef.current, sid, text), sid, atts);
    if (sid === currentIdRef.current) {
      draftIdRef.current += 1;
      setDraft({ sid, id: draftIdRef.current, text, ...(atts ? { atts } : {}) });
    }
  }, [currentIdRef]);
  const injectDraft = useCallback((sid: string, text: string, atts?: SendAttachments) => {
    draftsRef.current = writeDraftAtts(writeDraftText(draftsRef.current, sid, text), sid, atts);
    flushDraftNow(sid, text);
    if (sid === currentIdRef.current) {
      draftIdRef.current += 1;
      setDraft({ sid, id: draftIdRef.current, text, ...(atts ? { atts } : {}) });
    }
  }, [currentIdRef, flushDraftNow]);
  /** 注入草稿的失败回滚（撤回被后端拒绝时把注入的原文撤出输入框）：sid 的记账
   *  键文本清零（附件暂存保留——注入本来就不该动它）；sid 正是当前会话时再清
   *  挂载 Composer 的注入态（清零 = 一条新 id 的空文本注入——Composer 只在 id
   *  变化时应用草稿，同 id no-op）；用户已切走时挂载 Composer 是别的会话的，
   *  只清掉本 hook 持有的注入态，不碰那个会话。 */
  const rollbackDraft = useCallback((sid: string) => {
    draftsRef.current = writeDraftText(draftsRef.current, sid, "");
    // 回滚 = 草稿清零，落库同步清（否则换端会捡回已被撤回注入又撤掉的文本）
    flushDraftNow(sid, "");
    if (sid === currentIdRef.current) {
      draftIdRef.current += 1;
      setDraft({ sid, id: draftIdRef.current, text: "" });
    } else {
      setDraft(null);
    }
  }, [currentIdRef, flushDraftNow]);
  /** Composer 的草稿实时回写 → 当前会话的记账键（按会话独立防抖 800ms 落库）。 */
  const handleDraftChange = useCallback((d: SessionDraft) => {
    const sid = currentIdRef.current;
    if (!sid) return;
    draftsRef.current = writeDraft(draftsRef.current, sid, d);
    const prevTimer = draftTimersRef.current.get(sid);
    if (prevTimer) clearTimeout(prevTimer);
    draftTimersRef.current.set(sid, setTimeout(() => {
      draftTimersRef.current.delete(sid);
      const latest = draftsRef.current[sid];
      void source.setDraft(sid, latest?.text ?? "").catch(() => {});
    }, DRAFT_FLUSH_DELAY_MS));
  }, [currentIdRef, source]);

  /** history 装载预填（chat.history 的 draft 键，多端共享）+ 换主机清草稿记账与挂起定时器。 */
  useEffect(() => {
    return source.subscribe((ev) => {
      if (ev.type === "backendReset") {
        skipNextFlushRef.current = true;
        for (const t of draftTimersRef.current.values()) clearTimeout(t);
        draftTimersRef.current.clear();
        draftsRef.current = {};
        setDraft(null);
        setAttsDraft(null);
        setEditDraft(null);
        return;
      }
      if (ev.type !== "historyLoaded" || ev.history.child || ev.paging) return;
      if ((ev as { space?: string }).space === "assistant") return;
      const text = ev.history.draft;
      if (!text) return;
      const sid = ev.sessionId;
      if ((draftsRef.current[sid]?.text ?? "").length > 0) return; // 内存已有 = 本地权威
      // 服务端下发的草稿只水合到本地，不再回写 setDraft 制造回声或误清别的会话定时器
      hydrateDraftLocal(sid, text);
    });
  }, [source, hydrateDraftLocal]);

  /** 发送失败的回填钩子（store 的 onSendFailed → 文本与附件一起装回输入框）：
   *  文本走 injectDraft（记账键 + 挂载中的 Composer 一起落——sid 归属纪律见上），
   *  附件一并带上（injectDraft 的 atts 通道同一次写入）；无附件时纯文本回填。
   *  busy 拒绝不走这里——ws 层对 busy 拒绝只发 sendRejectedBusy（不发 failed
   *  乐观块），它的消息由 store 的该分支转发送队列，文本不回填（不与入队双动作）。 */
  const onSendFailed = useCallback((sessionId: string, text: string, atts: SendAttachments) => {
    injectDraft(sessionId, text, atts.images.length || atts.files.length ? atts : undefined);
  }, [injectDraft]);

  /** 编辑态：只记锚点与归属 sid，切会话首帧即按 sid 过滤不闪编态。 */
  const [editDraft, setEditDraft] = useState<(EditDraft & { sid: string }) | null>(null);
  /** 最新时间线的引用（撤回要按锚点取原文）。**刻意用 ref 而不是把 state.blocks
   *  写进 handleRewind 的依赖**：依赖它 = 每个流式 delta 都换一次回调身份，而
   *  Block 是 memo 的（onRewind 变了 → 整屏用户气泡每帧重渲染一遍）。 */
  const blocksRef = useRef<ThreadBlock[]>([]);
  /** AppBody 每次渲染同步（保持与原实现相同的更新时机）。 */
  const syncBlocks = useCallback((blocks: ThreadBlock[]) => {
    blocksRef.current = blocks;
  }, []);

  // 撤回：历史立刻清空（由 source 的乐观 rewound 事件驱动归约器截断——两个实现
  // 走同一条路径），**原文乐观回填**（2026-12：点击即注入，不再等后端应答——
  // 应答链上有整段日志折叠统计，大会话 1~2s，用户看到"时间线清了文本迟迟不来"）。
  // 后端拒绝（配对校验）时 rollback 把注入的文本撤出输入框，时间线由 source
  // 已用后端真相对齐（重放历史把被乐观删掉的块拿回来），失败原因说给用户听。
  // 归属 sid 在点击那一刻捕获：应答是异步的，回调时「当前会话」可能已经是
  // 别的会话——不捕获就会把 A 的撤回文本注进 B（跨会话泄漏，问题 1 的根因）。
  const handleRewind = useCallback((block: ThreadBlock) => {
    if (!canRewind(block)) {
      reportError("这条消息来自旧版后端（没有 seq），无法撤回");
      return;
    }
    // 文本取自纯函数给出的撤回计划（与归约器同一份判定）——文本与截断不可能对不上
    const plan = planRewind(blocksRef.current, block.seq);
    if (!plan) {
      reportError("这条消息已经不在当前对话里了（可能已被撤回）");
      return;
    }
    const sid = currentId;
    setEditDraft(null); // 撤回之后没有"编辑中"这回事：历史已经清了，没什么可取消
    rewindThenRestore({
      rewind: () => source.rewind(sid, block.seq),
      text: plan.text,
      sid,
      inject: injectDraft,
      rollback: rollbackDraft,
      report: reportError,
    });
  }, [source, currentId, injectDraft, rollbackDraft, reportError]);

  // 编辑：只把原文放回输入框并进入编辑态——**不动历史**。编辑是"我可能改主意"，
  // 一点就把后面的对话毁掉是不可接受的；真正的撤回推迟到下次发送前。
  const handleEdit = useCallback((block: ThreadBlock) => {
    // busy 不再拦截（2026-12 拍板）：后端 Rewind 现在会自动取消当前轮并等它收尾，
    // 「停止本轮并编辑」是一步完成的合法操作（按钮 title 已说明）。
    const d = beginEdit(block);
    if (!d) {
      reportError("这条消息来自旧版后端（没有 seq），无法编辑");
      return;
    }
    setEditDraft({ ...d, sid: currentId });
    injectDraft(currentId, d.text);
  }, [currentId, injectDraft, reportError]);

  // 取消编辑：退出编辑态。输入框里的文本**留着**（用户可能还想发）——取消只是
  // 撤回"这条是编辑"的语义，下次发送就是一条普通的新消息。
  const handleCancelEdit = useCallback(() => setEditDraft(null), []);

  // 切会话必须退出编辑态：编辑锚点（seq）只在它所属的那个会话里有意义，带着它
  // 切走再发送会去撤回**另一个会话**的那条消息（静默删错历史——比不生效坏得多）。
  // 注入态（draft / attsDraft）同理一并清：它们是「当前会话」的一次性动作，注入
  // 的内容已实时同步进那个会话的草稿记账键，切回来由初始草稿还原。清除与重挂
  // 载的竞态由 draft 自带的 sid 兜底（App 层按 sid 过滤——React effect 子先于
  // 父，新 Composer 的消费 effect 可能先于本清除 effect 跑，这层是双保险）。
  //
  // 同时 flush 旧会话防抖窗口里的草稿（立即落库后再走）：延迟 flush 若跟着新会话
  // 的写点走，旧会话最后 800ms 的打字会落错会话（竞态防线，安卓端同款）。
  // **归属用闭包捕获的 currentId（旧会话）**，不读 currentIdRef：cleanup 在
  // **渲染提交后**执行，而 currentIdRef 的写入在渲染期先行——cleanup 跑时 ref
  // 已经是新会话 id，读它会把旧会话挂起的草稿写成空串发到新会话（多端场景
  // 覆盖掉手机端留的草稿）。闭包里的 currentId 是上一次渲染的值 = 被切走的
  // 旧会话，正是挂起防抖的归属。
  useEffect(() => {
    const prevId = currentId;
    return () => {
      if (skipNextFlushRef.current) {
        skipNextFlushRef.current = false;
        return;
      }
      const timer = draftTimersRef.current.get(prevId);
      if (timer) {
        clearTimeout(timer);
        draftTimersRef.current.delete(prevId);
        const latest = draftsRef.current[prevId];
        void source.setDraft(prevId, latest?.text ?? "").catch(() => {});
      }
    };
  }, [currentId, source]);
  useEffect(() => {
    setEditDraft(null);
    setDraft(null);
    setAttsDraft(null);
  }, [currentId]);

  // 发送：编辑态下**先撤回再发**（这是"编辑"真正生效的时刻）。撤回失败就不发——
  // 历史没清干净就发，新消息会接在被编辑那条的后面，等于改了个寂寞；文本还给
  // 用户重试（Composer 的 submit 已经先清了输入框）。atts 随消息携带（图片批次 B），
  // 撤回失败同样把附件装回输入框。归属 sid 在点击那一刻捕获（撤回/回填都落原
  // 会话——应答异步，「当前会话」在回调里不可信）。
  const handleSend = useCallback((text: string, atts?: SendAttachments) => {
    const editing = editDraft;
    const sid = currentId;
    setEditDraft(null);
    // 发送瞬间原子清草稿 + 取消挂起防抖 + 立刻刷空后端 draft，避免已发送消息残留或回魂
    clearSessionDraft(sid);
    if (!editing) {
      sendWithOptions(text, atts);
      return;
    }
    // busy 兜底（2026-12 拍板后语义变化：后端会自动取消当前轮并收尾，撤回不再
    // 必拒）——但**撤回 + 发送**合在一步时若后端返回 busy（例如取消后又有新一轮
    // 抢先开了），仍如实报错并把文本装回输入框，不静默丢弃编辑。
    void source.rewind(sid, editing.seq)
      .then(() => sendWithOptions(text, atts))
      .catch((e) => {
        reportError(`撤回失败，未发送: ${e instanceof Error ? e.message : String(e)}`);
        injectDraft(sid, text, atts);
      });
  }, [editDraft, source, currentId, clearSessionDraft, sendWithOptions, reportError, injectDraft]);

  return {
    attsDraft,
    draft,
    /** 草稿记账的 ref 镜像（**可变对象**——App 在渲染里读它组 initialDraft）。
     *  记账变化不触发渲染（见 draftsRef 的注释）；App 的 useMemo 按 currentId
     *  读取那一刻的最新值。 */
    draftsRef,
    editDraft,
    injectDraft,
    rollbackDraft,
    clearSessionDraft,
    handleDraftChange,
    onSendFailed,
    syncBlocks,
    handleRewind,
    handleEdit,
    handleCancelEdit,
    handleSend,
  };
}

/** 当前会话的初始草稿（Composer 挂载还原——draftOf 的直通转发）。 */
export function initialDraftOf(drafts: SessionDrafts, currentId: string) {
  return draftOf(drafts, currentId);
}
