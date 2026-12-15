// 工作区导航域（审查 M5 前端重构：从 App.tsx 纯移动，语义零改动）。
//
// 页签状态 + **真实浏览器历史**（History API；2026-10-07 二轮重写）+ 页签/视图
// 回调 + 三块伴随的 UI 态（settingsOpen / filter / gitProjectId）。
//
// 一轮的教训：硬件侧键（和 Alt+←/→）在 Chromium 里由**浏览器进程**处理——不派发
// 给页面（页面收不到 button 3/4 的 mousedown），直接导航 WebContents 自己的历史栈
//（electron#22202；CDP 合成事件走另一条管线，所以页面监听方案在真机必然失效）。
// pushState 推的条目就在那个栈里（electron#22269 佐证）。所以「跟网页一样」的
// 唯一实现：每次切页 pushState 一个条目，popstate 时把视图读回来——浏览器历史
// 就是我们的栈，侧键/Alt+方向/浏览器后退全部原生生效。
import { useCallback, useEffect, useRef, useState } from "react";
import {
  astChildSession,
  childTabSession,
  closeWorkspacePage,
  createWorkspaceTabs,
  focusAstChildView,
  focusChatTab,
  focusChildView,
  focusHistoryView,
  focusWorkspacePage,
  focusWorkspaceTab,
  isWorkspacePage,
  type WorkspacePage,
  type WorkspaceTab,
  type WorkspaceTabsState,
  type WorkspaceView,
} from "../shared/workspace-tabs";
import { LOOSE } from "../components/sidebar";
import { openProject as openProjectEntry } from "../shared/project-entry";
import { readLastProject, writeLastProject } from "../shared/sidebar-persist";
import type { AgentSource, SessionMeta } from "../shared/types";

export function useWorkspaceNav({ source, currentId }: { source: AgentSource; /** 当前会话 id（App 渲染值——openProject 的幂等判定用，App 侧保证传入的就是最新值）。 */ currentId: string }) {
  /** 工作区页签与会话标签分开；未关闭的工作区页面保持挂载以保留表单/视图状态。 */
  const [workspaceState, setWorkspaceState] = useState(createWorkspaceTabs);
  const workspaceStateRef = useRef(workspaceState);
  workspaceStateRef.current = workspaceState;
  const view = workspaceState.active;

  const [settingsOpen, setSettingsOpen] = useState(false);
  const settingsOpenRef = useRef(settingsOpen);
  settingsOpenRef.current = settingsOpen;
  /** 对话范围（项目 id / ""=未分组）——App 持有：侧栏过滤、「新对话」归属、
   *  空态项目标签三处共用。用户拍板：**恒有范围**（启动即「未分组」，点项目行
   *  切换且不可取消——没有「全部」视图）。
   *  持久化（sidebar-persist.ts）：初始值从 localStorage 恢复（"" = 未分组，
   *  也算一次有效记忆）；每次切换落盘。恢复值不校验项目还存在——启动时项目
   *  列表没回来无法校验，Sidebar 的「项目被移除 → 回未分组」effect 收口（项目
   *  真被删了启动后第一次渲染就会退回 LOOSE，落盘也随之更新）。 */
  const [filter, setFilterState] = useState<string>(readLastProject());
  const setFilter = useCallback((f: string) => {
    setFilterState(f);
    writeLastProject(f);
  }, []);
  /** Git 工作台当前聚焦的项目 id（侧栏「Git 管理」打开时选中）。 */
  const [gitProjectId, setGitProjectId] = useState("");

  // 换后端/主机时清掉旧主机的子会话临时视图与 Git 项目焦点，避免跨主机残留。
  useEffect(() => source.subscribe((ev) => {
    if (ev.type !== "backendReset") return;
    setGitProjectId("");
    setWorkspaceState((cur) => (cur.active === "chat" && cur.tabs.length === 0 ? cur : createWorkspaceTabs()));
  }), [source]);

  /** 最后写进浏览器历史的那个视图：popstate 是异步事实，用它区分「UI 导航要 push」
   *  与「历史条目已是它」（同页重复聚焦不该堆出重复条目）。 */
  const pushedViewRef = useRef<WorkspaceView>("chat");

  /** 工作区导航的唯一收口：换状态 + 把落点写进真实浏览器历史（侧键可退回的依据）。 */
  const pushWorkspace = useCallback((next: WorkspaceTabsState) => {
    workspaceStateRef.current = next;
    setWorkspaceState(next);
    if (next.active !== pushedViewRef.current) {
      pushedViewRef.current = next.active;
      try {
        window.history.pushState({ lxView: next.active }, "");
      } catch {
        // app:// 自定义协议或极端环境下 pushState 可能被拒——退化为无历史（侧键无效），
        // 应用功能不受影响。不能让导航历史炸掉一次 UI 导航。
      }
    }
  }, []);

  // 初始条目打上标记；popstate = 用户按了侧键/Alt+方向/浏览器后退——把条目落回工作区
  //（state 为 null = 退到了首条 → 回聊天）。后退到子会话临时视图的条目是**有意**的：
  // 浏览器后退到一页就是把它恢复出来（focusHistoryView → focusChildView）。
  useEffect(() => {
    try {
      window.history.replaceState({ lxView: pushedViewRef.current }, "");
    } catch { /* 同上：没有历史就没有侧键，应用照常 */ }
    const onPop = (e: PopStateEvent) => {
      // 守卫（2026-12 侧键修复）：条目无 lxView 键 = 不是项目域写的（历史里还有
      // 首屏前的裸条目 / 别的域写的条目）——不动项目域 state。原先把 undefined
      // 回落成 "chat"，侧键/浏览器后退退到这种条目会触发隐藏分支上的视图重置。
      if (!e.state || typeof e.state.lxView === "undefined") return;
      const target = e.state.lxView as WorkspaceView;
      const cur = workspaceStateRef.current;
      if (cur.active === target) return;
      const next = focusHistoryView(cur, target);
      workspaceStateRef.current = next;
      setWorkspaceState(next);
      pushedViewRef.current = target;
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  const openWorkspace = useCallback((page: WorkspacePage) => {
    pushWorkspace(focusWorkspacePage(workspaceStateRef.current, page));
  }, [pushWorkspace]);
  // 关闭的工作区标签：固定页签（agents/catalog/git）同一套语义（子会话临时视图不进
  // 标签栏，不经过这里——返回走 backToChat）
  const closeWorkspace = useCallback((tab: WorkspaceTab): WorkspaceView => {
    const next = closeWorkspacePage(workspaceStateRef.current, tab);
    pushWorkspace(next);
    return next.active;
  }, [pushWorkspace]);
  /** 标签栏点击一个工作区标签（固定页签；子会话不进标签栏——临时视图由
   *  openChildView 打开，不经过这里）。 */
  const openWorkspaceTab = useCallback((tab: WorkspaceTab) => {
    if (isWorkspacePage(tab)) {
      openWorkspace(tab);
      return;
    }
    pushWorkspace(focusWorkspaceTab(workspaceStateRef.current, tab));
  }, [openWorkspace, pushWorkspace]);
  /** 卡上的「打开子会话」→ 打开**临时视图**（focusChildView 只切 active、不进 tabs：
   *  标签栏不再出现子会话，重复打开同一个子会话回到同一个视图）。 */
  const openChildView = useCallback((sessionId: string) => {
    pushWorkspace(focusChildView(workspaceStateRef.current, sessionId));
  }, [pushWorkspace]);
  /** 项目模式侧栏「来自助手」行 → 助手子会话**临时视图**（2026-12 方案 A：
   *  与 openChildView 同语义——留在项目模式、不切助手模式、不进 tabs，
   *  pushState 进浏览器历史（侧键/后退可退回）。渲染与裁决在 App 的 astchild
   *  分支收口（走助手域口，不串主域 chat.confirm）。 */
  const openAstChildView = useCallback((sessionId: string) => {
    pushWorkspace(focusAstChildView(workspaceStateRef.current, sessionId));
  }, [pushWorkspace]);
  const openAgents = useCallback(() => openWorkspace("agents"), [openWorkspace]);
  const openCatalog = useCallback(() => openWorkspace("catalog"), [openWorkspace]);
  const openGit = useCallback(() => {
    const projects = source.projects();
    setGitProjectId((current) => current || (filter && projects.some((project) => project.id === filter) ? filter : projects[0]?.id ?? ""));
    openWorkspace("git");
  }, [filter, openWorkspace, source]);
  const openRemote = useCallback(() => openWorkspace("remote"), [openWorkspace]);
  const backToChat = useCallback(() => {
    pushWorkspace(focusChatTab(workspaceStateRef.current));
  }, [pushWorkspace]);
  const focusSession = useCallback((id: string) => {
    setFilter(source.sessions().find((session) => session.id === id)?.workspace ?? LOOSE);
    void source.resumeSession(id);
    backToChat();
  }, [source, backToChat]);
  /** 点侧栏项目行/未分组行：过滤到该项目 + 当前标签页切到该项目最上面的会话。
   *  判定与边界（无会话不切 / 已是第一条无操作 / 连点幂等）在 shared/project-entry.ts；
   *  切换复用 focusSession 的既有链路（resumeSession + backToChat）——过滤已由
   *  project-entry 的 openProject 完成，这里直接用 resume + backToChat 收口。
   *  currentId 经参数进（App 侧每渲染喂最新值，本回调依赖它——身份随切会话变化
   *  没关系：Sidebar 的 memo 击穿由 App 传入的 props 稳定性保证，见 App 注释）。 */
  const openProject = useCallback((workspace: string, list: readonly SessionMeta[]) => {
    openProjectEntry({
      workspace,
      list,
      currentId,
      setFilter,
      resumeSession: (id) => { void source.resumeSession(id); },
      onOpenChat: backToChat,
    });
  }, [source, currentId, setFilter, backToChat]);
  // 侧栏「设置」入口（内联箭头会击穿 Sidebar memo——useCallback 固定身份）。
  const openSettings = useCallback(() => setSettingsOpen(true), []);

  return {
    view, workspaceState, setWorkspaceState, workspaceStateRef, settingsOpen, setSettingsOpen, filter, setFilter, gitProjectId, setGitProjectId,
    openWorkspace, closeWorkspace, openWorkspaceTab, openChildView, openAstChildView,
    openAgents, openCatalog, openGit, openRemote, backToChat, focusSession, openProject, openSettings,
  };
}

// childTabSession 从 workspace-tabs 再导出（App 判子会话临时视图用）——
// 仅为保持 App.tsx 原有的单一 import 面；不新增语义。
export { childTabSession, astChildSession };
