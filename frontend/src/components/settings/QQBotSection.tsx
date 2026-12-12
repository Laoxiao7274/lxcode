// QQ 官方机器人接入设置分区（AppID + ClientSecret，纯 Go 直连官方网关或 Webhook 回调）。
import { useEffect, useState } from "react";
import type { QQBotConfigView, QQBotMode, QQBotSource, QQBotTestResult } from "../../shared/types";
import { Button, Segmented, TextInput } from "../form";
import { Section, SegRow, ToggleRow } from "./rows";

function parseList(raw: string): string[] {
  return raw
    .split(/[\s,，;；]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function statusLabel(view: QQBotConfigView | null): { text: string; color: string } {
  if (!view) return { text: "加载中…", color: "var(--ink-3)" };
  switch (view.status.state) {
    case "connected":
      return {
        text: `已连接${view.status.bot_name ? `（${view.status.bot_name}）` : ""}`,
        color: "var(--ok, #16a34a)",
      };
    case "webhook":
      return { text: "Webhook 回调监听中", color: "var(--ok, #16a34a)" };
    case "connecting":
      return { text: "正在连接 QQ 网关…", color: "var(--warn, #d97706)" };
    case "error":
      return { text: "连接异常", color: "var(--danger, #dc2626)" };
    default:
      return { text: "未启用", color: "var(--ink-3)" };
  }
}

export function QQBotSection({ admin }: { admin?: QQBotSource }) {
  const [view, setView] = useState<QQBotConfigView | null>(null);
  const [enabled, setEnabled] = useState(false);
  const [appId, setAppId] = useState("");
  const [secret, setSecret] = useState("");
  const [mode, setMode] = useState<QQBotMode>("websocket");
  const [sandbox, setSandbox] = useState(false);
  const [allowUsersText, setAllowUsersText] = useState("");
  const [allowGroupsText, setAllowGroupsText] = useState("");
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [saveMsg, setSaveMsg] = useState<string | null>(null);
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const [testRes, setTestRes] = useState<QQBotTestResult | null>(null);

  const hydrate = (next: QQBotConfigView, syncDraft: boolean) => {
    setView(next);
    if (syncDraft) {
      setEnabled(next.enabled);
      setAppId(next.app_id);
      setMode(next.mode);
      setSandbox(next.sandbox);
      setAllowUsersText(next.allow_users.join(", "));
      setAllowGroupsText(next.allow_groups.join(", "));
    }
  };

  useEffect(() => {
    if (!admin) return;
    let alive = true;
    admin
      .get()
      .then((res) => {
        if (alive) hydrate(res, true);
      })
      .catch((e) => {
        if (alive) setErrMsg(e instanceof Error ? e.message : String(e));
      });
    const off = admin.onChanged((next) => {
      if (alive) hydrate(next, false);
    });
    return () => {
      alive = false;
      off();
    };
  }, [admin]);

  if (!admin) {
    return (
      <Section title="QQ 机器人" desc="通过 QQ 开放平台官方机器人直连 Lxcode 助手。">
        <div className="error-block">当前数据源（演示模式）不支持 QQ 机器人接入，请连接到本地或远程 Lxcode 后端。</div>
      </Section>
    );
  }

  const badge = statusLabel(view);

  const onSave = async (overrideEnabled?: boolean) => {
    const nextEnabled = overrideEnabled !== undefined ? overrideEnabled : enabled;
    setSaving(true);
    setErrMsg(null);
    setSaveMsg(null);
    try {
      const users = parseList(allowUsersText);
      const groups = parseList(allowGroupsText);
      const res = await admin.set({
        enabled: nextEnabled,
        app_id: appId.trim(),
        ...(secret.trim() ? { client_secret: secret.trim() } : {}),
        mode,
        sandbox,
        allow_users: users,
        clear_users: users.length === 0,
        allow_groups: groups,
        clear_groups: groups.length === 0,
      });
      setSecret("");
      hydrate(res, true);
      setSaveMsg(nextEnabled ? "已保存并应用（重启 Lxcode 后会自动保持连接）" : "已保存并停用 QQ 机器人");
    } catch (e) {
      setErrMsg(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  const onTest = async () => {
    setTesting(true);
    setErrMsg(null);
    setTestRes(null);
    try {
      const res = await admin.test({
        app_id: appId.trim() || undefined,
        client_secret: secret.trim() || undefined,
        mode,
        sandbox,
      });
      setTestRes(res);
    } catch (e) {
      setTestRes({ ok: false, message: e instanceof Error ? e.message : String(e) });
    } finally {
      setTesting(false);
    }
  };

  const appendId = (cur: string, setter: (v: string) => void, id: string) => {
    const list = parseList(cur);
    if (!list.includes(id)) list.push(id);
    setter(list.join(", "));
  };

  return (
    <Section
      title="QQ 机器人助手"
      desc="接入 QQ 开放平台官方机器人（bot.q.qq.com），无需额外挂机软件。QQ 私聊或群 @机器人 的消息会直接同步到 Lxcode 共享助手主会话，支持发图与 /new、/stop、/status 指令。"
    >
      <div className="srow" style={{ flexDirection: "column", alignItems: "stretch", gap: 4 }}>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 12 }}>
          <div className="srow-label">运行状态</div>
          <span style={{ display: "inline-flex", alignItems: "center", gap: 8 }}>
            <span
              style={{
                width: 8,
                height: 8,
                borderRadius: "50%",
                background: badge.color,
                display: "inline-block",
              }}
            />
            <span style={{ color: badge.color, fontWeight: 500 }}>{badge.text}</span>
            {view && (view.status.messages_in > 0 || view.status.messages_out > 0) && (
              <span className="mono" style={{ color: "var(--ink-3)", fontSize: 12 }}>
                · 收 {view.status.messages_in} / 发 {view.status.messages_out}
              </span>
            )}
          </span>
        </div>
        <div className="srow-hint">
          {view?.status.last_error
            ? `最近错误：${view.status.last_error}`
            : view?.session_id
              ? `当前绑定的共享助手会话：${view.session_id}（桌面端/手机端/QQ 同一条上下文）`
              : "启用后收到第一条 QQ 消息时自动绑定助手主会话"}
        </div>
      </div>

      <ToggleRow
        label="启用 QQ 机器人助手"
        checked={enabled}
        onChange={(v) => {
          setEnabled(v);
          // 已配置凭证时切开关立即生效，重启后自动保留状态
          if (appId.trim() && (secret.trim() || view?.has_secret)) {
            void onSave(v);
          }
        }}
        hint="开启后随 Lxcode 启动自动重连；配置保存在 config/qqbot.json"
      />

      <div className="srow" style={{ flexDirection: "column", alignItems: "stretch", gap: 10 }}>
        <div style={{ display: "grid", gridTemplateColumns: "1fr 1fr", gap: 12 }}>
          <div>
            <div className="srow-label" style={{ marginBottom: 6 }}>AppID（机器人 ID）</div>
            <TextInput
              value={appId}
              onChange={setAppId}
              placeholder="例如 102012345"
              aria-label="QQ 机器人 AppID"
            />
          </div>
          <div>
            <div className="srow-label" style={{ marginBottom: 6 }}>
              ClientSecret（机器人密钥）{view?.has_secret ? " · 已保存" : ""}
            </div>
            <TextInput
              type="password"
              value={secret}
              onChange={setSecret}
              placeholder={view?.has_secret ? "已保存，留空保持不变" : "在 QQ 开放平台开发设置中获取"}
              aria-label="QQ 机器人 ClientSecret"
            />
          </div>
        </div>
      </div>

      <SegRow label="接入方式">
        <Segmented
          ariaLabel="QQ 机器人接入方式"
          value={mode}
          onChange={(v) => setMode(v as QQBotMode)}
          options={[
            { value: "websocket", label: "WebSocket 长连接" },
            { value: "webhook", label: "Webhook 回调" },
          ]}
        />
      </SegRow>
      <div className="srow-hint" style={{ marginTop: -6, marginBottom: 6 }}>
        {mode === "websocket"
          ? "WebSocket 模式：Lxcode 主动出站连腾讯官方网关，无需公网域名与 HTTPS 证书。"
          : `Webhook 模式：后端已在 ${view?.webhook_path ?? "/qqbot/webhook"} 挂载 Ed25519 验签回调（自动响应 Op 13 验证）；请将你的公网 HTTPS 域名 + ${view?.webhook_path ?? "/qqbot/webhook"} 填入 QQ 开放平台回调地址。`}
      </div>

      <ToggleRow
        label="沙箱测试环境"
        checked={sandbox}
        onChange={setSandbox}
        hint="开启后使用 sandbox.api.bot.qq.com；正式环境使用 api.bot.qq.com（注意与 QQ 开放平台后台沙箱状态保持一致）"
      />

      <div className="srow" style={{ flexDirection: "column", alignItems: "stretch", gap: 10 }}>
        <div>
          <div className="srow-label" style={{ marginBottom: 4 }}>允许的私聊 OpenID（可选白名单，逗号分隔）</div>
          <TextInput
            value={allowUsersText}
            onChange={setAllowUsersText}
            placeholder="留空 = 允许所有私聊消息"
            aria-label="允许的私聊 OpenID"
          />
          {view?.status.last_user_id && (
            <div style={{ marginTop: 6, fontSize: 12, color: "var(--ink-3)", display: "flex", alignItems: "center", gap: 8 }}>
              <span className="mono">最近来信用户：{view.status.last_user_id}</span>
              <button
                type="button"
                className="sp-act-link"
                onClick={() => appendId(allowUsersText, setAllowUsersText, view.status.last_user_id!)}
              >
                + 加入白名单
              </button>
            </div>
          )}
        </div>
        <div>
          <div className="srow-label" style={{ marginBottom: 4 }}>允许的群 OpenID（可选白名单，逗号分隔）</div>
          <TextInput
            value={allowGroupsText}
            onChange={setAllowGroupsText}
            placeholder="留空 = 允许所有群 @机器人 消息"
            aria-label="允许的群 OpenID"
          />
          {view?.status.last_group_id && (
            <div style={{ marginTop: 6, fontSize: 12, color: "var(--ink-3)", display: "flex", alignItems: "center", gap: 8 }}>
              <span className="mono">最近来信群：{view.status.last_group_id}</span>
              <button
                type="button"
                className="sp-act-link"
                onClick={() => appendId(allowGroupsText, setAllowGroupsText, view.status.last_group_id!)}
              >
                + 加入白名单
              </button>
            </div>
          )}
        </div>
      </div>

      {errMsg && <div className="error-block" role="alert">{errMsg}</div>}
      {saveMsg && (
        <div style={{ fontSize: 12.5, color: "var(--ok, #16a34a)", padding: "6px 2px" }}>
          {saveMsg}
        </div>
      )}
      {testRes && (
        <div
          style={{
            fontSize: 12.5,
            padding: "8px 12px",
            borderRadius: 8,
            background: testRes.ok ? "rgba(22, 163, 74, 0.08)" : "rgba(220, 38, 38, 0.08)",
            color: testRes.ok ? "var(--ok, #16a34a)" : "var(--danger, #dc2626)",
          }}
        >
          {testRes.message}
        </div>
      )}

      <div style={{ display: "flex", gap: 10, justifyContent: "flex-end", marginTop: 12 }}>
        <Button onClick={() => void onTest()} disabled={testing || saving}>
          {testing ? "测试中…" : "测试连接"}
        </Button>
        <Button variant="primary" onClick={() => void onSave()} disabled={saving || testing}>
          {saving ? "保存中…" : "保存并应用"}
        </Button>
      </div>

      <div style={{ marginTop: 14, fontSize: 12, color: "var(--ink-3)", lineHeight: 1.7 }}>
        <div>常用指令：<span className="mono">/new</span> 开启新助手会话 · <span className="mono">/stop</span> 中断当前任务 · <span className="mono">/status</span> 查看状态 · <span className="mono">/help</span> 帮助</div>
        <div>提示：首次接入请在 QQ 开放平台后台将本机公网 IP 加入「IP 白名单」，并确认已在沙箱成员列表添加你的 QQ 号或测试群。</div>
      </div>
    </Section>
  );
}
