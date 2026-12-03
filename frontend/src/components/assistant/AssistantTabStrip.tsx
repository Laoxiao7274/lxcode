// 助手模式的会话标签条（2026-12 方案 B：助手侧多标签，多会话并存、保活切换）。
//
// **轻量自绘**（不复用 TabBar——主域标签条带工作区页签/视图态一整套，
// 助手域只要「会话标签 + 关闭」）：形态对齐主域 .tab 药丸语言，但**类名独立**
//（.asst-tab*），样式只进 assistant-mode.css 且只用 --asst-* 容器级 token
//（选中态 --asst-accent-soft 助手紫 wash）——不动 :root。
//
// 规则全部在 shared/session-tabs.ts 纯函数（seed/append/visible/prune/fallback，
// 零改动复用——session-tabs.test.mjs 钉住），本组件只管渲染：点击 = onSelect
//（AssistantWorkspace 的 handleSelect：append 标签 + 切 active + 清子会话/二级
// 视图），× = onClose（关标签语义在 AssistantWorkspace 收口：非当前只摘标签，
// 当前标签回退最近打开的——绝不新建会话，session-tab 回退语义同主域）。
//
// **溢出动效（2026-12 对齐主域，用户拍板补齐）**：useStripOverflow /
// useActiveTabVisible 从 TabBar 抽到 shared/tab-strip.ts 共用一份——
// 滚轮横截 + data-overflow 渐隐 + 活动标签 scrollIntoView。渐隐样式在
// assistant-mode.css（读 .asst-tabstrip[data-overflow]，16px 与主域同参数）。
import { memo } from "react";
import { useActiveTabVisible, useStripOverflow } from "../../shared/tab-strip";

export interface AssistantTabItem {
  id: string;
  title: string;
  /** 该会话正在生成（标签上的 spinner 与主域同款 mset-spinner）。 */
  busy: boolean;
}

export const AssistantTabStrip = memo(function AssistantTabStrip({
  tabs,
  activeId,
  onSelect,
  onClose,
  onCloseOthers,
}: {
  /** 可见标签（AssistantWorkspace 用 visibleSessionTabs 算——剔除归档/已关闭）。 */
  tabs: AssistantTabItem[];
  /** 当前活跃标签（= sessionId；中性态 "" = 无高亮）。 */
  activeId: string;
  onSelect: (id: string) => void;
  onClose: (id: string) => void;
  onCloseOthers?: () => void;
}) {
  const [stripRef, overflow] = useStripOverflow<HTMLDivElement>();
  // 活动标签滚进可视区（主域 useActiveTabVisible 同一份实现）：tabs.length 进
  // 依赖——标签是渲染后才挂 DOM 的，只盯 activeKey 首屏那次滚动会被跳过。
  useActiveTabVisible(stripRef, activeId, tabs.length);
  if (tabs.length === 0) return null;
  return (
    <div
      className="asst-tabstrip"
      role="tablist"
      aria-label="助手会话标签"
      data-tabs={String(tabs.length)}
      ref={stripRef}
      data-overflow={overflow}
    >
      {tabs.map((tab) => {
        const on = tab.id === activeId;
        return (
          <div
            key={tab.id}
            className={"asst-tab" + (on ? " on" : "")}
            role="tab"
            aria-selected={on}
            title={tab.title}
            onMouseDown={(e) => { if (e.button === 1 && tabs.length > 1) e.preventDefault(); }}
            onAuxClick={(e) => {
              if (e.button === 1 && tabs.length > 1) {
                e.preventDefault();
                onClose(tab.id);
              }
            }}
          >
            <button
              type="button"
              className="asst-tab-main"
              onClick={() => onSelect(tab.id)}
            >
              {tab.busy && <span className="mset-spinner asst-tab-spinner" aria-hidden />}
              <span className="asst-tab-title">{tab.title}</span>
            </button>
            <button
              type="button"
              className="asst-tab-close"
              onClick={() => onClose(tab.id)}
              aria-label={`关闭标签「${tab.title}」`}
              title="关闭标签（会话保留在侧栏）"
            >
              <svg width="9" height="9" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true">
                <path d="M18 6 6 18M6 6l12 12" />
              </svg>
            </button>
          </div>
        );
      })}
      {tabs.length >= 2 && onCloseOthers && (
        <button
          type="button"
          className="asst-tab-close-others"
          onClick={onCloseOthers}
          aria-label="关闭其他标签"
          title="关闭其他标签（保留当前，后台运行不受影响）"
        >
          关闭其他
        </button>
      )}
    </div>
  );
});
