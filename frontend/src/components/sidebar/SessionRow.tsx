// 会话行：蓝点 + 标题 + 时间 + hover ⋯ 菜单（重命名/归档）。
// 从 Sidebar 抽出的行渲染器——晚于首屏的行单独入场动画、重命名就地
// 编辑、菜单的 gsap 退场都内聚在这里；Sidebar 只注入回调与状态。
import { memo, useCallback, useRef, useState, type RefCallback } from "react";
import { gsap } from "gsap";
import type { ArchiveOutcome, SessionMeta } from "../../shared/types";
import { motionAllowed } from "../../shared/motion";
import { collapseAway } from "../../shared/anim";
import { IconPencil, IconArchive, IconTrash } from "../icons";

export interface SessionRowProps {
  session: SessionMeta;
  current: boolean;
  busy: boolean;
  renaming: boolean;
  menuOpen: boolean;
  /** 打开菜单 / 关闭菜单（Sidebar 持有 menuFor 单值状态）。 */
  onOpenMenu: (id: string) => void;
  onCloseMenu: () => void;
  /** 进入重命名（空串 = 取消重命名）。 */
  onStartRename: (id: string) => void;
  /** 提交重命名。 */
  onRename: (s: SessionMeta, title: string) => void;
  /** 归档会话。失败必须向上抛——弹窗要显示原因且不关闭。 */
  onArchive: (id: string) => Promise<ArchiveOutcome>;
  /** 永久删除会话（含子会话与历史）。失败必须向上抛——弹窗显示原因且不关闭。 */
  onDelete?: (id: string) => Promise<void>;
  /** 行的 hover 提示（原生 title）。缺省回落会话标题本身；
   *  Sidebar 传「<项目名> · <会话标题>」（未分组会话不传，保持只有标题）。 */
  hint?: string;
  onResume: (id: string) => void;
  /** 行入场 ref 回调（Sidebar 的晚到行浮现动画）。 */
  enterRow: RefCallback<HTMLDivElement>;
}

/** 归档结果的提示文案（弹窗 done 态显示）。 */
function archiveResultText(_outcome: ArchiveOutcome): string {
  return "已归档。";
}

export const SessionRow = memo(function SessionRow({
  session: s,
  current,
  busy,
  renaming,
  menuOpen,
  hint,
  onOpenMenu,
  onCloseMenu,
  onStartRename,
  onRename,
  onArchive,
  onDelete,
  onResume,
  enterRow,
}: SessionRowProps) {
  const menuClosingRef = useRef(false);
  const rowRef = useRef<HTMLDivElement | null>(null);
  // 行 ref 既留给 Sidebar 的入场动画，也留给归档成功后的收起动画——合并成一个
  // 回调，enterRow 的稳定身份不受影响。
  const setRow = useCallback((el: HTMLDivElement | null) => {
    rowRef.current = el;
    enterRow(el);
  }, [enterRow]);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [archiveBusy, setArchiveBusy] = useState(false);
  const [archiveDone, setArchiveDone] = useState(false);
  const [archiveError, setArchiveError] = useState("");
  const [archiveMessage, setArchiveMessage] = useState("");
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteBusy, setDeleteBusy] = useState(false);
  const [deleteError, setDeleteError] = useState("");

  const openDelete = () => {
    setDeleteError("");
    setDeleteOpen(true);
  };

  const closeDelete = () => {
    if (deleteBusy) return;
    setDeleteOpen(false);
    setDeleteError("");
  };

  const confirmDelete = async () => {
    if (!onDelete) return;
    setDeleteBusy(true);
    setDeleteError("");
    try {
      await onDelete(s.id);
      const row = rowRef.current;
      setDeleteOpen(false);
      collapseAway(row, () => undefined);
    } catch (error) {
      setDeleteError(error instanceof Error ? error.message : String(error));
    } finally {
      setDeleteBusy(false);
    }
  };

  const openArchive = () => {
    setArchiveDone(false);
    setArchiveError("");
    setArchiveMessage("");
    setArchiveOpen(true);
  };

  const closeArchive = () => {
    if (archiveBusy) return;
    const row = rowRef.current;
    const archived = archiveDone;
    setArchiveOpen(false);
    setArchiveDone(false);
    setArchiveError("");
    setArchiveMessage("");
    // 归档成功后关弹窗：沿用原有的侧栏收起动画（行随后由列表刷新卸载）。
    if (archived) collapseAway(row, () => undefined);
  };

  const confirmArchive = async () => {
    setArchiveBusy(true);
    setArchiveError("");
    try {
      const outcome = await onArchive(s.id);
      setArchiveDone(true);
      setArchiveMessage(archiveResultText(outcome));
    } catch (error) {
      setArchiveError(error instanceof Error ? error.message : String(error));
    } finally {
      setArchiveBusy(false);
    }
  };

  // 菜单关闭走 gsap 退场再卸载（直接卸载是瞬灭，开合不对称）。
  // 先禁 CSS 入场动画（fill:both 占住样式，gsap 接管不了）。
  const closeMenu = useCallback(() => {
    const menu = document.querySelector<HTMLElement>(`.session-item[data-sid="${s.id}"] .session-menu`);
    if (!menu || !motionAllowed() || menuClosingRef.current) {
      menuClosingRef.current = false;
      onCloseMenu();
      return;
    }
    menuClosingRef.current = true;
    gsap.set(menu, { animation: "none", pointerEvents: "none" });
    gsap.to(menu, {
      opacity: 0, y: -4, scale: 0.96, transformOrigin: "right top", duration: 0.16, ease: "power2.in", overwrite: true,
      onComplete: () => { menuClosingRef.current = false; onCloseMenu(); },
    });
  }, [s.id, onCloseMenu]);

  const dialogOpen = archiveOpen || deleteOpen;

  return (
    <div
      data-sid={s.id}
      ref={setRow}
      className={"session-item" + (current ? " active" : "") + (busy ? " busy" : "")}
      role={dialogOpen ? undefined : "button"}
      tabIndex={renaming || dialogOpen ? -1 : 0}
      aria-current={current ? "page" : undefined}
      aria-label={dialogOpen ? undefined : `${s.title}${busy ? "（正在运行）" : ""}`}
      style={menuOpen ? { zIndex: 30 } : undefined}
      onClick={() => !renaming && onResume(s.id)}
      onKeyDown={(e) => {
        if ((e.key === "Enter" || e.key === " ") && !renaming) {
          e.preventDefault();
          onResume(s.id);
        }
      }}
      title={hint ?? s.title}
    >
      <div className="session-line">
        <span className={"s-dot" + (busy ? " live" : "")} aria-hidden />
        {renaming ? (
          <input
            className="session-rename"
            autoFocus
            defaultValue={s.title}
            aria-label="重命名会话"
            onClick={(e) => e.stopPropagation()}
            onPointerDown={(e) => e.stopPropagation()}
            onBlur={(e) => onRename(s, e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                onRename(s, e.currentTarget.value);
              }
              if (e.key === "Escape") {
                e.preventDefault();
                onStartRename("");
              }
            }}
          />
        ) : (
          <span className="title">{s.title}</span>
        )}
        {/* 运行中加强态：标题旁转 spinner（tab-spinner 同款小尺寸）——
            只靠 5px 蓝点扫一眼找不到哪个在跑（用户报的「不够明显」）。 */}
        {busy && <span className="mset-spinner session-spinner" aria-hidden />}
        <span className="time">{s.updatedAt}</span>
        {!renaming && (
          <button
            type="button"
            className="session-more"
            aria-label="会话操作"
            onPointerDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              menuOpen ? closeMenu() : onOpenMenu(s.id);
            }}
          >
            <svg width="12" height="12" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
              <circle cx="5" cy="12" r="1.7" />
              <circle cx="12" cy="12" r="1.7" />
              <circle cx="19" cy="12" r="1.7" />
            </svg>
          </button>
        )}
      </div>
      {menuOpen && (
        <div className="session-menu" role="menu" onPointerDown={(e) => e.stopPropagation()} onClick={(e) => e.stopPropagation()}>
          <button type="button" role="menuitem" onClick={() => { closeMenu(); onStartRename(s.id); }}>
            <IconPencil />
            重命名
          </button>
          <button type="button" role="menuitem" onClick={(e) => { e.stopPropagation(); closeMenu(); openArchive(); }}>
            <IconArchive />
            归档
          </button>
          {onDelete && (
            <button type="button" role="menuitem" className="danger" onClick={(e) => { e.stopPropagation(); closeMenu(); openDelete(); }}>
              <IconTrash />
              删除
            </button>
          )}
        </div>
      )}
      {archiveOpen && (
        <div
          className="proj-add-mask"
          role="alertdialog"
          aria-modal="true"
          aria-label="归档会话"
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === "Escape" && !archiveBusy) closeArchive();
          }}
          onPointerDown={(e) => {
            e.stopPropagation();
            if (e.target === e.currentTarget) closeArchive();
          }}
          onClick={(e) => e.stopPropagation()}
        >
          <div className="proj-add session-release">
            <div className="proj-add-head">
              <span className="proj-add-title">{archiveDone ? "已归档" : "归档会话？"}</span>
              {!archiveBusy && (
                <button type="button" className="proj-add-close" aria-label="关闭" onClick={closeArchive}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
                    <path d="m18 6-12 12M6 6l12 12" />
                  </svg>
                </button>
              )}
            </div>
            <div className="proj-add-body">
              {archiveDone ? (
                <p className="proj-field-hint">{archiveMessage}</p>
              ) : (
                <>
                  <p className="proj-field-hint">归档后会话从侧栏收起，记录仍保留，可在设置里恢复。</p>
                  {archiveError && <div className="proj-add-error" role="alert">{archiveError}</div>}
                </>
              )}
            </div>
            <div className="proj-add-foot">
              {archiveDone ? (
                <button type="button" className="proj-add-ok" autoFocus onClick={closeArchive}>完成</button>
              ) : (
                <>
                  <button type="button" className="proj-add-cancel" disabled={archiveBusy} autoFocus onClick={closeArchive}>取消</button>
                  <button type="button" className="proj-add-ok" disabled={archiveBusy} aria-busy={archiveBusy} onClick={() => void confirmArchive()}>
                    {archiveBusy ? "正在归档…" : "归档"}
                  </button>
                </>
              )}
            </div>
          </div>
        </div>
      )}
      {deleteOpen && (
        <div
          className="proj-add-mask"
          role="alertdialog"
          aria-modal="true"
          aria-label="删除会话"
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === "Escape" && !deleteBusy) closeDelete();
          }}
          onPointerDown={(e) => {
            e.stopPropagation();
            if (e.target === e.currentTarget) closeDelete();
          }}
          onClick={(e) => e.stopPropagation()}
        >
          <div className="proj-add session-release">
            <div className="proj-add-head">
              <span className="proj-add-title">永久删除会话？</span>
              {!deleteBusy && (
                <button type="button" className="proj-add-close" aria-label="关闭" onClick={closeDelete}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
                    <path d="m18 6-12 12M6 6l12 12" />
                  </svg>
                </button>
              )}
            </div>
            <div className="proj-add-body">
              <p className="proj-field-hint">
                将永久删除「{s.title || "未命名会话"}」及其消息历史、子会话与附件，此操作无法恢复。
              </p>
              {deleteError && <div className="proj-add-error" role="alert">{deleteError}</div>}
            </div>
            <div className="proj-add-foot">
              <button type="button" className="proj-add-cancel" disabled={deleteBusy} autoFocus onClick={closeDelete}>取消</button>
              <button type="button" className="proj-add-ok danger" disabled={deleteBusy} aria-busy={deleteBusy} onClick={() => void confirmDelete()}>
                {deleteBusy ? "正在删除…" : "永久删除"}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
});
