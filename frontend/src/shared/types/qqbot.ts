export type QQBotMode = "websocket" | "webhook";

export interface QQBotStatus {
  state: "disabled" | "connecting" | "connected" | "webhook" | "error";
  bot_name?: string;
  last_error?: string;
  connected_at?: number;
  messages_in: number;
  messages_out: number;
  last_user_id?: string;
  last_group_id?: string;
}

export interface QQBotConfigView {
  enabled: boolean;
  app_id: string;
  has_secret: boolean;
  mode: QQBotMode;
  sandbox: boolean;
  allow_users: string[];
  allow_groups: string[];
  session_id?: string;
  webhook_path: string;
  status: QQBotStatus;
}

export interface QQBotSetPatch {
  enabled?: boolean;
  app_id?: string;
  client_secret?: string;
  mode?: QQBotMode;
  sandbox?: boolean;
  allow_users?: string[];
  allow_groups?: string[];
  clear_users?: boolean;
  clear_groups?: boolean;
}

export interface QQBotTestResult {
  ok: boolean;
  message: string;
  gateway_url?: string;
  expires_in?: number;
}

export interface QQBotSource {
  get(): Promise<QQBotConfigView>;
  set(patch: QQBotSetPatch): Promise<QQBotConfigView>;
  test(draft?: { app_id?: string; client_secret?: string; mode?: QQBotMode; sandbox?: boolean }): Promise<QQBotTestResult>;
  onChanged(listener: (state: QQBotConfigView) => void): () => void;
}
