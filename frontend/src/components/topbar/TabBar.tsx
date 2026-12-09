// 顶部标签栏：左侧工作区标签（聊天固定 + Agent/拓展/远程访问 可关闭页签），右侧会话标签
// （主会话标签 + 新建按钮）。
// **子会话不在标签栏**（2026-12 用户拍板）：点主时间线的派发卡打开的是**临时视图**
// （focusChildView 只切 active、不进 tabs），页头有「返回主会话」按钮；返回后视图消失，
// 标签栏长度始终不变。临时视图活跃时主会话标签进**视图态**（.viewing：↳ 子会话标题 +
// 描边角标，区别于普通激活态；点击 = 返回主会话），同屏仍只有一个高亮语义。
// 会话标签顺序语义对齐浏览器：**打开顺序固定**——点标签只切焦点，绝不重排；
// 新会话/从侧栏点进来的会话追加到右侧，容量满丢最老的。
// 每个会话标签是独立并发 Session；切焦点不取消后台轮次。关闭会话标签只隐藏标签，
// 会话本体仍留在侧栏并在刷新时恢复。
import { memo, useEffect, useLayoutEffect, useRef, useState } from "react";
import { gsap } from "gsap";
import { motionAllowed } from "../../shared/motion";
import { useActiveTabVisible, useStripOverflow, restoreTabStrip, writeTabClosed, writeTabOrder } from "../../shared/tab-strip";
import {
  SESSION_TAB_LIMIT,
  appendSessionTab,
  closeOtherSessionTabs,
  pruneSessionTabs,
  seedSessionTabs,
  sessionTabFallback,
  visibleSessionTabs,
} from "../../shared/session-tabs";
import type { AgentSource } from "../../shared/types";
import {
  childTabSession,
  isWorkspacePage,
  sessionTabAction,
  type ParentTabChildView,
  type WorkspacePage,
  type WorkspaceTab,
  type WorkspaceView,
} from "../../shared/workspace-tabs";

const WORKSPACE_LABELS: Record<WorkspacePage, string> = {
  agents: "Agent",
  catalog: "拓展",
  git: "Git",
  remote: "远程访问",
};

// useActiveTabVisible / useStripOverflow 抽在 shared/tab-strip.ts（2026-12
// 助手标签条对齐主域时共用——同一份实现，两条 strip + 助手 strip 三处消费）。

export const TabBar = memo(function TabBar({
  source,
  currentId,
  busyBySession,
  onNewChat,
  onFocusSession,
  workspaceTabs,
  activeWorkspaceView,
  childView,
  onFocusChat,
  onFocusWorkspaceTab,
  onCloseWorkspaceTab,
}: {
  source: AgentSource;
  currentId: string;
  busyBySession: Record<string, boolean>;
  onNewChat: () => void;
  onFocusSession: (id: string) => void;
  /** 可关闭的工作区标签：固定页签（子会话临时视图不进这里——见 focusChildView）。 */
  workspaceTabs: WorkspaceTab[];
  activeWorkspaceView: WorkspaceView;
  /** 临时视图叠加中父会话标签的呈现信息（不活跃 = null，主标签保持普通态）。
   *  App 用 parentTabChildView + childTabTitleOf 算（与视图页头同一份标题）。 */
  childView: ParentTabChildView | null;
  onFocusChat: () => void;
  onFocusWorkspaceTab: (tab: WorkspaceTab) => void;
  onCloseWorkspaceTab: (tab: WorkspaceTab) => WorkspaceView;
}) {
  const sessions = source.sessions();
  // 项目表：主会话标签的 hover 提示要带项目名（workspace 存的是项目 id）。
  const projects = source.projects();
  const projectNameOf = (workspace?: string) =>
    workspace ? projects.find((p) => p.id === workspace)?.name : undefined;
  // 打开顺序（标签 id 列表）；closed = 用户关掉的（纯 UI 态，刷新恢复）
  const [order, setOrder] = useState<string[]>([]);
  const [closed, setClosed] = useState<Set<string>>(new Set());
  // 关掉当前标签后"焦点要去的那个"：resumeSession 是一个 WS 往返（项目会话还要先校验
  // 工作树），这期间 store 里的 currentId 还没动。标签条是用户刚操作的地方，不能在这段
  // 时间里一个高亮都没有（实测：标签 12ms 就消失了，但高亮要等 229ms 才落下来，
  // 中间整条标签栏没有"你在哪"的指示）。所以这里先记下目的地，currentId 追上后清掉。
  const [pendingFocus, setPendingFocus] = useState("");
  const seededRef = useRef(false);

  // 首次拿到会话列表铺开标签：后端序是最近在前 → 反转成「新的在右」
  //（浏览器里后开的标签在右边）。只铺一次——之后顺序由用户操作决定。
  // **持久化恢复**（2026-12 两域一致原则）：有 localStorage 记忆时优先恢复
  // （order/closed 已与真实会话列表取交集——归档/删除的会话不复活）；无记忆
  // 才走 seed 原路径。恢复后活跃会话若不在 order 里，下面的 appendSessionTab
  // effect 会把它补进最右。
  const busyRef = useRef(busyBySession);
  busyRef.current = busyBySession;

  useEffect(() => {
    if (seededRef.current || sessions.length === 0) return;
    seededRef.current = true;
    const restored = restoreTabStrip("main", sessions);
    if (restored) {
      setOrder(restored.order);
      setClosed(new Set(restored.closed));
    } else {
      setOrder(seedSessionTabs(sessions, SESSION_TAB_LIMIT, currentId));
    }
  }, [sessions, currentId]);

  // 标签条状态落 localStorage（两域一致原则）：order/closed 每次变化即写。
  // 空数组 = 清除键（writeTabOrder/writeTabClosed 内处理）。
  useEffect(() => { writeTabOrder("main", order); }, [order]);
  useEffect(() => { writeTabClosed("main", [...closed]); }, [closed]);

  // 切到不在标签条里的会话（侧栏点进来 / 新建）→ 追加到右侧。
  // 已在列表里则不动（点标签不重排——浏览器语义）。运行中会话受保护不被挤出。
  useEffect(() => {
    if (!currentId) return;
    const protectedIds = new Set(
      Object.entries(busyRef.current)
        .filter(([, busy]) => busy)
        .map(([id]) => id),
    );
    setOrder((prev) => appendSessionTab(prev, currentId, SESSION_TAB_LIMIT, protectedIds));
  }, [currentId]);

  // 焦点回到一个被关过的会话（从侧栏点进来）→ 该标签重新出现。
  // 关闭只是标签条上的 UI 状态，不是"这个会话不许再开"。
  useEffect(() => {
    if (!currentId) return;
    setClosed((prev) => {
      if (!prev.has(currentId)) return prev;
      const next = new Set(prev);
      next.delete(currentId);
      return next;
    });
  }, [currentId]);

  // 死标签不占容量：归档/关闭后从 order 剔掉，否则它们会顶掉下次追加时的活标签。
  // prune 在无变化时返回同一个数组引用，所以不会引起重渲染循环。
  useEffect(() => {
    setOrder((prev) => pruneSessionTabs(prev, sessions, closed, currentId));
  }, [sessions, closed, currentId]);

  // currentId 追上目的地 → 交还高亮（目的地在焦点移过去之前可能已被用户关掉，也要清）
  useEffect(() => {
    if (!pendingFocus) return;
    if (pendingFocus === currentId || closed.has(pendingFocus)) setPendingFocus("");
  }, [pendingFocus, currentId, closed]);

  // 渲染集合：按打开顺序，剔除已归档/已关闭的（当前会话恒显示）
  const tabIds = visibleSessionTabs(order, sessions, closed, currentId);
  const tabs = tabIds.map((id) => ({ id, meta: sessions.find((s) => s.id === id) }));
  // 工作区标签只含固定页签（子会话临时视图不进 tabs——focusChildView 只切 active）。
  // isWorkspacePage 过滤是防御：坏键不渲染成空白页签。
  const pages = workspaceTabs.filter(isWorkspacePage);
  // 高亮：目的地优先——关标签后立刻指出"接下来是哪个"，不必等历史读回来。
  // 子会话**临时视图**活跃时主会话标签不进普通激活态（高亮互斥），而是进**视图态**
  // （.viewing：↳ 子标题 + info 描边角标，见下方渲染）——用户一眼看出「正在看这个
  // 会话的子会话」，点击它 = 返回主会话。点主会话标签走 sessionTabAction → onFocusChat。
  const childActive = childTabSession(activeWorkspaceView) !== null;
  const activeId = childActive
    ? ""
    : pendingFocus && tabIds.includes(pendingFocus)
      ? pendingFocus
      : currentId;

  // 两条 strip 各自的溢出渐隐方向与滚轮横向滚（共用一份 hook）
  const [workspaceStripRef, workspaceOverflow] = useStripOverflow<HTMLElement>();
  const [sessionStripRef, sessionOverflow] = useStripOverflow<HTMLDivElement>();
  // 活动标签滚进可视区：焦点变化（工作区视图 / 会话）时各来一次。
  // 工作区那条的计数含固定「聊天」页签（+1），否则首屏铺开时那次滚动会被跳过。
  useActiveTabVisible(workspaceStripRef, activeWorkspaceView, pages.length + 1);
  useActiveTabVisible(sessionStripRef, activeId, tabIds.length);

  // 关闭 = 从标签条隐藏（会话本体留在侧栏，刷新仍在）。
  // 关掉**当前**标签时把焦点让给最近打开的另一个标签——**绝不新建会话**：
  // 原来这里调 onNewChat()，那会真的在后端建一个会话，于是"关一个冒一个"，
  // 而新会话又被追加进 order 顶掉最老的标签，看起来就是"关掉新会话，
  // 别的标签也一起没了"。只剩一个标签时没有可让的对象，就保持现状（关不掉）。
  const close = (id: string) => {
    setClosed((prev) => new Set(prev).add(id));
    if (id !== currentId) return;
    const fallback = sessionTabFallback(tabIds, id);
    if (!fallback) return;
    setPendingFocus(fallback); // 先把高亮挪过去，内容随后到（历史读回来才切焦点）
    onFocusSession(fallback);
  };

  /** 关闭除当前活跃标签外的全部会话标签（纯 UI 整理，不取消后台运行）。 */
  const closeOthers = () => {
    const keep = new Set<string>(activeId ? [activeId] : currentId ? [currentId] : tabIds.slice(-1));
    const toClose = closeOtherSessionTabs(tabIds, keep);
    if (toClose.length === 0) return;
    setClosed((prev) => {
      const next = new Set(prev);
      for (const id of toClose) next.add(id);
      return next;
    });
  };

  // 工作区的「聊天」固定保留；会话区即使为空也保留「+」按钮，保证标签栏高度稳定。

  return (
    <div className="tabbar" data-tabs={String(tabs.length)} data-workspace-tabs={String(pages.length + 1)}>
      <nav className="workspace-tab-strip" aria-label="工作区标签" ref={workspaceStripRef} data-overflow={workspaceOverflow}>
        <div className={"tab workspace-tab" + (activeWorkspaceView === "chat" ? " on" : "")} data-workspace-tab="chat">
          <button
            type="button"
            className="tab-main workspace-tab-main"
            aria-current={activeWorkspaceView === "chat" ? "page" : undefined}
            onClick={onFocusChat}
          >
            <span className="tab-title">聊天</span>
          </button>
        </div>
        {pages.map((tab) => (
          <WorkspaceTabView
            key={tab}
            tab={tab}
            title={WORKSPACE_LABELS[tab]}
            active={activeWorkspaceView === tab}
            onFocus={onFocusWorkspaceTab}
            onClose={onCloseWorkspaceTab}
          />
        ))}
      </nav>
      <span className="tabbar-divider" aria-hidden="true" />
      <div className="tab-strip session-tab-strip" role="group" aria-label="会话标签" ref={sessionStripRef} data-overflow={sessionOverflow}>
        {tabs.map(({ id, meta }) => {
          const on = id === activeId;
          const busy = Boolean(busyBySession[id]);
          const title = meta?.title || "新对话";
          // 临时视图叠加态：只落在**父会话**（currentId）的标签上——视图打开期间
          // currentId 恒为父（focusChildView 不改 currentId），别的会话标签不受影响。
          const viewing = childView !== null && id === currentId;
          const action = sessionTabAction(viewing, on);
          // hover 提示带项目名（workspace 存项目 id）：`<项目名> · <会话标题>`；
          // 未分组会话没有项目名，就只有标题（不许伪装成有归属）。
          const projectName = projectNameOf(meta?.workspace);
          const hint = projectName ? `${projectName} · ${title}` : title;
          const viewHint = viewing ? `${hint} ↳ 正在查看子会话：${childView.title}` : hint;
          return (
            <div
              key={id}
              className={"tab" + (on ? " on" : "") + (viewing ? " viewing" : "")}
              data-cg="tab"
              data-busy={busy ? "true" : undefined}
              data-child-view={viewing ? "true" : undefined}
              title={viewHint}
              onMouseDown={(e) => { if (e.button === 1 && tabs.length > 1) e.preventDefault(); }}
              onAuxClick={(e) => {
                if (e.button === 1 && tabs.length > 1) {
                  e.preventDefault();
                  close(id);
                }
              }}
            >
              <button
                type="button"
                className="tab-main"
                aria-current={on ? "page" : undefined}
                aria-label={`${viewHint}${busy ? "（生成中）" : ""}`}
                onClick={() => {
                  if (action === "back") onFocusChat(); // 返回主会话 = 关闭临时视图
                  else if (action === "focus") onFocusSession(id);
                }}
              >
                {busy && <span className="mset-spinner tab-spinner" aria-hidden />}
                <span className="tab-title">{title}</span>
                {/* 视图态角标：↳ + 子会话标题（Agent 名 · 任务摘要，App 与视图页头同一份）。
                    过长由 CSS 截断省略——标签有 max-width，不许撑破标签条。 */}
                {viewing && (
                  <>
                    <span className="tab-child-crumb" aria-hidden>↳</span>
                    <span className="tab-child-title">{childView.title}</span>
                  </>
                )}
              </button>
              {/* 最后一个标签不显示关闭按钮：关掉它没有可回退的标签，而这个应用
                  的对话区恒需要一条当前会话（不能靠新建来"补位"——那正是原来的缺陷）。
                  会话本体仍在侧栏，要清理会话请用侧栏的归档。 */}
              {tabs.length > 1 && (
                <button
                  type="button"
                  className="tab-close"
                  onClick={() => close(id)}
                  aria-label={`关闭标签「${title}」`}
                  title="关闭标签（会话保留在侧栏）"
                >
                  <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
                    <path d="M18 6 6 18M6 6l12 12" />
                  </svg>
                </button>
              )}
            </div>
          );
        })}
        {/* 子会话不进标签栏（2026-12 用户拍板）：点主时间线的派发卡打开的是
            **临时视图**（focusChildView 只切 active、不进 tabs），页头带
            「返回主会话」；返回后视图消失，这里永远不给子会话长标签。 */}
        <button type="button" className="tab-new" onClick={onNewChat} aria-label="新对话" title="新对话">
          <svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" aria-hidden="true">
            <path d="M12 5v14M5 12h14" />
          </svg>
        </button>
        {tabs.length >= 2 && (
          <button
            type="button"
            className="tab-close-others"
            onClick={closeOthers}
            aria-label="关闭其他标签"
            title="关闭其他标签（保留当前，后台运行不受影响）"
          >
            关闭其他
          </button>
        )}
      </div>
    </div>
  );
});

/** 一个可关闭的工作区标签（固定页签：关闭动画、焦点回落只有一份）。 */
function WorkspaceTabView({
  tab,
  title,
  active,
  onFocus,
  onClose,
}: {
  tab: WorkspaceTab;
  /** 显示标题（固定页签来自 WORKSPACE_LABELS）。 */
  title: string;
  active: boolean;
  onFocus: (tab: WorkspaceTab) => void;
  onClose: (tab: WorkspaceTab) => WorkspaceView;
}) {
  const tabRef = useRef<HTMLDivElement>(null);
  const closeTweenRef = useRef<gsap.core.Tween | null>(null);
  const closingRef = useRef(false);
  const [closing, setClosing] = useState(false);

  useLayoutEffect(() => {
    const element = tabRef.current;
    if (!element || !motionAllowed()) return;
    const context = gsap.context(() => {
      gsap.fromTo(element, { opacity: 0, y: 5, scale: 0.97 }, {
        opacity: 1,
        y: 0,
        scale: 1,
        duration: 0.2,
        ease: "power2.out",
        clearProps: "transform,opacity",
      });
    }, element);
    return () => { context.revert(); };
  }, []);

  useEffect(() => {
    return () => { closeTweenRef.current?.kill(); };
  }, []);

  const finishClose = () => {
    const fallback = onClose(tab);
    window.setTimeout(() => {
      document.querySelector<HTMLButtonElement>(`[data-workspace-tab="${fallback}"] .workspace-tab-main`)?.focus();
    }, 0);
  };

  const close = () => {
    if (closingRef.current) return;
    closingRef.current = true;
    setClosing(true);
    const element = tabRef.current;
    if (!element || !motionAllowed()) {
      finishClose();
      return;
    }
    closeTweenRef.current = gsap.to(element, {
      opacity: 0,
      y: -4,
      scale: 0.96,
      duration: 0.14,
      ease: "power1.in",
      onComplete: finishClose,
    });
  };

  return (
    <div
      ref={tabRef}
      className={"tab workspace-tab" + (active ? " on" : "")}
      data-workspace-tab={tab}
      onMouseDown={(e) => { if (e.button === 1) e.preventDefault(); }}
      onAuxClick={(e) => {
        if (e.button === 1) {
          e.preventDefault();
          close();
        }
      }}
    >
      <button
        type="button"
        className="tab-main workspace-tab-main"
        disabled={closing}
        aria-current={active ? "page" : undefined}
        onClick={() => onFocus(tab)}
      >
        <span className="tab-title">{title}</span>
      </button>
      <button
        type="button"
        className="tab-close"
        disabled={closing}
        onClick={close}
        aria-label={`关闭工作区标签「${title}」`}
        title={`关闭${title}工作区标签`}
      >
        <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
          <path d="M18 6 6 18M6 6l12 12" />
        </svg>
      </button>
    </div>
  );
}
