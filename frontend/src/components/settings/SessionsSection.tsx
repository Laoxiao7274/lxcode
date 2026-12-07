// 设置页「会话管理」分区：统一管理项目会话与助手会话（默认聚焦「已归档」，
// 支持搜索、按状态/来源筛选、恢复/归档、单条永久删除、多选批量删除与一键清空已归档）。
import { useCallback, useEffect, useMemo, useState } from "react";
import type { AgentSource, SessionMeta } from "../../shared/types";
import { Button, Segmented } from "../form";
import { IconArchive, IconTrash } from "../icons";
import { Section } from "./rows";

type StatusFilter = "archived" | "active" | "all";
type DomainFilter = "all" | "project" | "assistant";

interface ManagedSession {
  id: string;
  title: string;
  updatedAt: string;
  messages: number;
  archived: boolean;
  running: boolean;
  workspace: string;
  domain: "project" | "assistant";
}

interface DeletePlan {
  title: string;
  description: string;
  ids: string[];
}

export function SessionsSection({
  source,
  onModalChange,
}: {
  source: AgentSource;
  onModalChange?: (open: boolean) => void;
}) {
  const [projectSessions, setProjectSessions] = useState<SessionMeta[]>(() => source.sessions());
  const [assistantSessions, setAssistantSessions] = useState<SessionMeta[]>([]);
  const [projects, setProjects] = useState(() => source.projects());
  const [loadingAssistant, setLoadingAssistant] = useState(false);

  const [statusFilter, setStatusFilter] = useState<StatusFilter>("archived");
  const [domainFilter, setDomainFilter] = useState<DomainFilter>("all");
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<Set<string>>(() => new Set());
  const [busyIds, setBusyIds] = useState<Set<string>>(() => new Set());
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  const [deletePlan, setDeletePlan] = useState<DeletePlan | null>(null);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    onModalChange?.(Boolean(deletePlan));
    return () => onModalChange?.(false);
  }, [deletePlan, onModalChange]);

  const refreshAssistant = useCallback(async () => {
    if (!source.assistant) {
      setAssistantSessions([]);
      return;
    }
    setLoadingAssistant(true);
    try {
      const list = await source.assistant.list();
      setAssistantSessions(list);
    } catch {
      // 助手列表拉取失败不阻塞项目会话管理
    } finally {
      setLoadingAssistant(false);
    }
  }, [source]);

  useEffect(() => {
    setProjectSessions(source.sessions());
    setProjects(source.projects());
    void refreshAssistant();
    return source.subscribe((ev) => {
      if (ev.type === "sessionsChanged" || ev.type === "sessionChanged") {
        setProjectSessions(source.sessions());
        void refreshAssistant();
      } else if (ev.type === "projectsChanged") {
        setProjects(source.projects());
      }
    });
  }, [source, refreshAssistant]);

  const projectNames = useMemo(
    () => new Map(projects.map((p) => [p.id, p.name])),
    [projects],
  );

  const allItems = useMemo<ManagedSession[]>(() => {
    const out: ManagedSession[] = [];
    const seen = new Set<string>();
    for (const s of projectSessions) {
      seen.add(s.id);
      out.push({
        id: s.id,
        title: s.title || "（空会话）",
        updatedAt: s.updatedAt,
        messages: s.messages,
        archived: Boolean(s.archived),
        running: Boolean(s.running),
        workspace: s.workspace ?? "",
        domain: "project",
      });
    }
    for (const s of assistantSessions) {
      if (seen.has(s.id)) continue;
      out.push({
        id: s.id,
        title: s.title || "（空会话）",
        updatedAt: s.updatedAt,
        messages: s.messages,
        archived: Boolean(s.archived),
        running: Boolean(s.running),
        workspace: "",
        domain: "assistant",
      });
    }
    return out;
  }, [projectSessions, assistantSessions]);

  const counts = useMemo(() => {
    let archived = 0;
    let active = 0;
    for (const item of allItems) {
      if (item.archived) archived++;
      else active++;
    }
    return { archived, active, all: allItems.length };
  }, [allItems]);

  const visibleItems = useMemo(() => {
    const q = query.trim().toLowerCase();
    return allItems.filter((item) => {
      if (statusFilter === "archived" && !item.archived) return false;
      if (statusFilter === "active" && item.archived) return false;
      if (domainFilter !== "all" && item.domain !== domainFilter) return false;
      if (!q) return true;
      const projName = item.workspace ? (projectNames.get(item.workspace) ?? "") : "";
      return (
        item.title.toLowerCase().includes(q) ||
        projName.toLowerCase().includes(q) ||
        item.id.toLowerCase().includes(q)
      );
    });
  }, [allItems, statusFilter, domainFilter, query, projectNames]);

  // 列表变化时剔除已不存在或正在运行的选中项
  useEffect(() => {
    const deletable = new Set(allItems.filter((x) => !x.running).map((x) => x.id));
    setSelected((prev) => {
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (deletable.has(id)) next.add(id);
        else changed = true;
      }
      return changed ? next : prev;
    });
  }, [allItems]);

  const visibleDeletableIds = useMemo(
    () => visibleItems.filter((x) => !x.running).map((x) => x.id),
    [visibleItems],
  );
  const allVisibleSelected =
    visibleDeletableIds.length > 0 && visibleDeletableIds.every((id) => selected.has(id));

  const toggleSelect = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };

  const toggleSelectAllVisible = () => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (allVisibleSelected) {
        for (const id of visibleDeletableIds) next.delete(id);
      } else {
        for (const id of visibleDeletableIds) next.add(id);
      }
      return next;
    });
  };

  const handleRestore = (item: ManagedSession) => {
    setError("");
    setNotice("");
    source.unarchiveSession(item.id);
    setNotice(`已恢复「${item.title}」`);
  };

  const handleArchive = async (item: ManagedSession) => {
    setError("");
    setNotice("");
    setBusyIds((prev) => new Set(prev).add(item.id));
    try {
      await source.archiveSession(item.id);
      setNotice(`已归档「${item.title}」`);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusyIds((prev) => {
        const next = new Set(prev);
        next.delete(item.id);
        return next;
      });
    }
  };

  const requestDeleteSingle = (item: ManagedSession) => {
    setError("");
    setNotice("");
    setDeletePlan({
      title: "永久删除会话？",
      description: `将永久删除「${item.title}」及其消息历史、子会话与附件，此操作无法恢复。`,
      ids: [item.id],
    });
  };

  const requestDeleteSelected = () => {
    const ids = Array.from(selected);
    if (ids.length === 0) return;
    setError("");
    setNotice("");
    setDeletePlan({
      title: `永久删除已选的 ${ids.length} 条会话？`,
      description: `将永久删除这 ${ids.length} 条会话及其全部消息历史、子会话与附件，此操作无法恢复。`,
      ids,
    });
  };

  const requestClearArchived = () => {
    const ids = allItems.filter((x) => x.archived && !x.running).map((x) => x.id);
    if (ids.length === 0) return;
    setError("");
    setNotice("");
    setDeletePlan({
      title: `清空全部已归档会话（${ids.length} 条）？`,
      description: `将永久删除全部 ${ids.length} 条已归档会话及其消息历史、子会话与附件，此操作无法恢复。`,
      ids,
    });
  };

  const executeDeletePlan = async () => {
    if (!deletePlan || deleting) return;
    setDeleting(true);
    setError("");
    setNotice("");
    let okCount = 0;
    const failures: string[] = [];
    for (const id of deletePlan.ids) {
      try {
        await source.deleteSession(id);
        okCount++;
      } catch (err) {
        failures.push(err instanceof Error ? err.message : String(err));
      }
    }
    setDeleting(false);
    setDeletePlan(null);
    setSelected((prev) => {
      const next = new Set(prev);
      for (const id of deletePlan.ids) next.delete(id);
      return next;
    });
    setProjectSessions(source.sessions());
    void refreshAssistant();
    if (failures.length > 0) {
      setError(`已删除 ${okCount} 条，${failures.length} 条失败：${failures[0]}`);
    } else if (okCount > 0) {
      setNotice(`已永久删除 ${okCount} 条会话`);
    }
  };

  const archivedDeletableCount = useMemo(
    () => allItems.filter((x) => x.archived && !x.running).length,
    [allItems],
  );

  return (
    <Section
      title="会话管理"
      desc="查看、恢复或永久删除已归档与活跃的会话（含项目与助手两个空间）。永久删除会同步清理消息历史、子会话与附件。"
    >
      {error && <div className="error-block" role="alert">{error}</div>}
      {notice && <div className="sm-notice" role="status">{notice}</div>}

      <div className="sm-toolbar">
        <Segmented
          ariaLabel="按会话状态筛选"
          value={statusFilter}
          onChange={setStatusFilter}
          options={[
            { value: "archived", label: `已归档 (${counts.archived})` },
            { value: "active", label: `活跃 (${counts.active})` },
            { value: "all", label: `全部 (${counts.all})` },
          ]}
        />
        <Segmented
          ariaLabel="按会话来源筛选"
          value={domainFilter}
          onChange={setDomainFilter}
          options={[
            { value: "all", label: "全部来源" },
            { value: "project", label: "项目" },
            { value: "assistant", label: "助手" },
          ]}
        />
      </div>

      <div className="sm-actions-bar">
        <input
          type="search"
          className="set-row-input sm-search"
          placeholder="搜索会话标题或项目名…"
          aria-label="搜索会话"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
        />
        <div className="sm-bulk-actions">
          {selected.size > 0 && (
            <Button variant="danger" onClick={requestDeleteSelected}>
              <IconTrash size={12} />
              删除已选 ({selected.size})
            </Button>
          )}
          {archivedDeletableCount > 0 && (
            <Button variant="danger" onClick={requestClearArchived}>
              清空已归档 ({archivedDeletableCount})
            </Button>
          )}
        </div>
      </div>

      <div className="sm-list-wrap">
        <div className="sm-list-head">
          <label className="sm-check-label">
            <input
              type="checkbox"
              checked={allVisibleSelected}
              disabled={visibleDeletableIds.length === 0}
              onChange={toggleSelectAllVisible}
            />
            <span>全选当前 ({visibleItems.length})</span>
          </label>
          {loadingAssistant && <span className="sm-loading">同步助手会话中…</span>}
        </div>

        {visibleItems.length === 0 ? (
          <div className="sm-empty">
            {query.trim()
              ? "没有匹配的会话。"
              : statusFilter === "archived"
                ? "暂无已归档会话。"
                : "暂无会话记录。"}
          </div>
        ) : (
          <div className="sm-list" role="list">
            {visibleItems.map((item) => {
              const projLabel =
                item.domain === "assistant"
                  ? "助手"
                  : item.workspace
                    ? (projectNames.get(item.workspace) ?? "已移除项目")
                    : "未分组";
              const isBusy = busyIds.has(item.id);
              const isChecked = selected.has(item.id);
              return (
                <div
                  key={item.id}
                  role="listitem"
                  className={"sm-row" + (item.archived ? " archived" : "") + (isChecked ? " selected" : "")}
                >
                  <input
                    type="checkbox"
                    className="sm-row-check"
                    aria-label={`选择会话 ${item.title}`}
                    checked={isChecked}
                    disabled={item.running || isBusy}
                    onChange={() => toggleSelect(item.id)}
                  />
                  <div className="sm-row-main">
                    <div className="sm-row-title-line">
                      <span className="sm-row-title" title={item.title}>{item.title}</span>
                      <span className={"sm-pill" + (item.domain === "assistant" ? " asst" : "")}>
                        {projLabel}
                      </span>
                      {item.archived && <span className="sm-pill muted">已归档</span>}
                      {item.running && <span className="sm-pill live">运行中</span>}
                    </div>
                    <div className="sm-row-meta">
                      <span>{item.messages} 条消息</span>
                      <span>·</span>
                      <span>{item.updatedAt || "刚刚"}</span>
                      <span className="sm-row-id mono">{item.id}</span>
                    </div>
                  </div>
                  <div className="sm-row-actions">
                    {item.archived ? (
                      <Button disabled={isBusy} onClick={() => handleRestore(item)}>
                        恢复
                      </Button>
                    ) : (
                      <Button disabled={isBusy || item.running} onClick={() => void handleArchive(item)}>
                        <IconArchive size={12} />
                        归档
                      </Button>
                    )}
                    <Button
                      variant="danger"
                      disabled={isBusy || item.running}
                      title={item.running ? "运行中的会话需先停止再删除" : "永久删除会话"}
                      onClick={() => requestDeleteSingle(item)}
                    >
                      <IconTrash size={12} />
                      删除
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {deletePlan && (
        <div
          className="proj-add-mask"
          role="alertdialog"
          aria-modal="true"
          aria-label={deletePlan.title}
          onKeyDown={(e) => {
            e.stopPropagation();
            if (e.key === "Escape" && !deleting) setDeletePlan(null);
          }}
          onPointerDown={(e) => {
            e.stopPropagation();
            if (e.target === e.currentTarget && !deleting) setDeletePlan(null);
          }}
        >
          <div className="proj-add session-release">
            <div className="proj-add-head">
              <span className="proj-add-title">{deletePlan.title}</span>
              {!deleting && (
                <button type="button" className="proj-add-close" aria-label="关闭" onClick={() => setDeletePlan(null)}>
                  <svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
                    <path d="m18 6-12 12M6 6l12 12" />
                  </svg>
                </button>
              )}
            </div>
            <div className="proj-add-body">
              <p className="proj-field-hint">{deletePlan.description}</p>
            </div>
            <div className="proj-add-foot">
              <button type="button" className="proj-add-cancel" disabled={deleting} autoFocus onClick={() => setDeletePlan(null)}>
                取消
              </button>
              <button type="button" className="proj-add-ok danger" disabled={deleting} aria-busy={deleting} onClick={() => void executeDeletePlan()}>
                {deleting ? "正在删除…" : "永久删除"}
              </button>
            </div>
          </div>
        </div>
      )}
    </Section>
  );
}
