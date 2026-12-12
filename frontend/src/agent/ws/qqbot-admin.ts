import type { QQBotConfigView, QQBotSetPatch, QQBotSource, QQBotTestResult } from "../../shared/types";
import type { WsConnection } from "./connection";

function normalizeView(raw: unknown): QQBotConfigView {
  const r = (raw ?? {}) as Partial<QQBotConfigView>;
  const st = (r.status ?? {}) as Partial<QQBotConfigView["status"]>;
  return {
    enabled: Boolean(r.enabled),
    app_id: r.app_id ?? "",
    has_secret: Boolean(r.has_secret),
    mode: r.mode === "webhook" ? "webhook" : "websocket",
    sandbox: Boolean(r.sandbox),
    allow_users: Array.isArray(r.allow_users) ? r.allow_users : [],
    allow_groups: Array.isArray(r.allow_groups) ? r.allow_groups : [],
    session_id: r.session_id,
    webhook_path: r.webhook_path || "/qqbot/webhook",
    status: {
      state:
        st.state === "connecting" || st.state === "connected" || st.state === "webhook" || st.state === "error"
          ? st.state
          : "disabled",
      bot_name: st.bot_name,
      last_error: st.last_error,
      connected_at: st.connected_at,
      messages_in: typeof st.messages_in === "number" ? st.messages_in : 0,
      messages_out: typeof st.messages_out === "number" ? st.messages_out : 0,
      last_user_id: st.last_user_id,
      last_group_id: st.last_group_id,
    },
  };
}

export class QQBotAdmin implements QQBotSource {
  private listeners = new Set<(state: QQBotConfigView) => void>();

  constructor(private readonly conn: WsConnection) {
    conn.onEventSideEffect((method, params) => {
      if (method !== "qqbot.changed") return;
      const view = normalizeView(params);
      for (const fn of this.listeners) fn(view);
    });
  }

  async get(): Promise<QQBotConfigView> {
    return normalizeView(await this.conn.call("qqbot.get"));
  }

  async set(patch: QQBotSetPatch): Promise<QQBotConfigView> {
    return normalizeView(await this.conn.call("qqbot.set", patch));
  }

  async test(draft?: { app_id?: string; client_secret?: string; mode?: "websocket" | "webhook"; sandbox?: boolean }): Promise<QQBotTestResult> {
    const r = (await this.conn.call("qqbot.test", draft ?? {})) as Partial<QQBotTestResult> | null;
    return {
      ok: Boolean(r?.ok),
      message: r?.message ?? "未知响应",
      gateway_url: r?.gateway_url,
      expires_in: r?.expires_in,
    };
  }

  onChanged(listener: (state: QQBotConfigView) => void): () => void {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  }
}
