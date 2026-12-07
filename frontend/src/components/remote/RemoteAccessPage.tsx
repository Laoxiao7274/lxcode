// 远程访问与控制页：双分区架构——
// 1) 「远程桌面控制」：选择已保存的远程主机一键连接并全屏操控（WebCodecs H.264 + 完整 PC 键鼠），
//    亦支持在当前页直接添加远程主机或开启本机画面自测预览；
// 2) 「本机被控配置」：实时被控/投屏状态监控（含强制断开）+ 全局「允许远程操控」开关 +
//    局域网 / 樱花frp / Tailscale 接入模式配置。
import { useEffect, useState, type ReactNode } from "react";
import type { AgentSource, ScreenState } from "../../shared/types";
import type { SakuraBridge } from "../../agent/sakura";
import type { TailscaleBridge } from "../../agent/tailscale";
import type { RemoteControlBridge } from "../../agent/host";
import { maskToken, useConnections } from "../../shared/connections";
import { Button, Segmented, Toggle } from "../form";
import { SakuraBlock } from "../connections/SakuraBlock";
import { RemoteForm } from "../connections/RemoteForm";
import { LanAccessBlock } from "./LanAccessBlock";
import { TailscaleBlock } from "./TailscaleBlock";
import { RemoteDesktopView } from "./RemoteDesktopView";

export type RemoteAccessTab = "control" | "host";

interface RemoteMode {
  id: string;
  title: string;
  desc: string;
  render: () => ReactNode;
}

function buildModes(_sakura: SakuraBridge | null, tailscale: TailscaleBridge | null): RemoteMode[] {
  return [
    { id: "sakura", title: "公网穿透", desc: "公网穿透——任何设备可连（流量双向计费）", render: () => <SakuraBlock /> },
    { id: "lan", title: "局域网直连", desc: "同一网络内的设备直连（默认，零配置）", render: () => <LanAccessBlock /> },
    { id: "tailscale", title: "Tailscale", desc: "虚拟组网——tailnet 内设备可连（需要 Tailscale 客户端）", render: () => <TailscaleBlock bridge={tailscale} /> },
  ];
}

export function RemoteAccessPage({
  sakuraBridge,
  tailscaleBridge,
  source,
  connected = true,
  preferredTab,
  tabSignal = 0,
}: {
  sakuraBridge: SakuraBridge | null;
  tailscaleBridge: TailscaleBridge | null;
  remoteControlBridge: RemoteControlBridge | null;
  source?: AgentSource;
  connected?: boolean;
  preferredTab?: RemoteAccessTab;
  tabSignal?: number;
}) {
  const {
    remoteAllowControl,
    setRemoteAllowControl,
    remoteBusy,
    remotes,
    active,
    setActive,
    addRemote,
  } = useConnections();
  const modes = buildModes(sakuraBridge, tailscaleBridge);

  const [tab, setTab] = useState<RemoteAccessTab>(() =>
    preferredTab ?? (active !== "local" ? "control" : "host"),
  );
  const [addingHost, setAddingHost] = useState(false);
  const [localPreview, setLocalPreview] = useState(false);

  // 本机/当前后端的实时投屏状态（用于在「本机被控配置」展示是否正在被观看并允许一键断开）
  const [liveScreen, setLiveScreen] = useState<ScreenState | null>(null);
  const [stoppingScreen, setStoppingScreen] = useState(false);
  const screen = source?.screen;

  useEffect(() => {
    if (tabSignal > 0 && preferredTab) {
      setTab(preferredTab);
    }
  }, [tabSignal, preferredTab]);

  // 切到远程主机时自动落在「远程桌面控制」
  useEffect(() => {
    if (active !== "local") {
      setLocalPreview(false);
    }
  }, [active]);

  useEffect(() => {
    if (!screen || tab !== "host") return;
    let alive = true;
    void screen
      .state()
      .then((st) => {
        if (alive) setLiveScreen(st);
      })
      .catch(() => {
        if (alive) setLiveScreen(null);
      });
    const off = screen.onStateChanged((st) => setLiveScreen(st));
    return () => {
      alive = false;
      off();
    };
  }, [screen, tab, connected]);

  const forceStopScreen = async () => {
    if (!screen || stoppingScreen) return;
    setStoppingScreen(true);
    try {
      const st = await screen.stop();
      setLiveScreen(st);
    } catch {
      // ignore
    } finally {
      setStoppingScreen(false);
    }
  };

  const activeRemote = active !== "local" ? remotes.find((r) => r.id === active) : undefined;
  const showingViewer = tab === "control" && Boolean(screen) && (active !== "local" || localPreview);

  return (
    <div className={"ra-page" + (showingViewer ? " viewer-mode" : "")}>
      <div className={"ra-top-bar" + (showingViewer ? " compact" : "")}>
        <div className="ra-head-inline">
          <div className="ra-title">远程访问与控制</div>
          {!showingViewer && (
            <div className="ra-sub">
              {tab === "control"
                ? "通过桌面端直接查看并操控其他已开启远程访问的电脑"
                : "把这台机器的后端（127.0.0.1:7789）暴露给手机或其它电脑——按网络环境选一种或多种接入方式"}
            </div>
          )}
        </div>
        <div className="ra-tabs">
          <Segmented
            ariaLabel="远程模式切换"
            value={tab}
            onChange={(v) => setTab(v)}
            options={[
              { value: "control", label: "远程桌面控制" },
              { value: "host", label: "本机被控配置" },
            ]}
          />
        </div>
      </div>

      {tab === "control" ? (
        !screen ? (
          <div className="ra-inner">
            <div className="ra-mode">
              <div className="conn-sub">当前数据源不支持远程桌面控制（演示模式无后端连接）。</div>
            </div>
          </div>
        ) : active !== "local" || localPreview ? (
          !connected ? (
            <div className="ra-inner">
              <div className="ra-connecting-card">
                <span className="mset-spinner rd-spinner" aria-hidden />
                <div className="ra-connecting-title">
                  正在连接 {activeRemote ? activeRemote.name : "远程主机"}…
                </div>
                {activeRemote && <div className="conn-sub mono">{activeRemote.addr}</div>}
                <Button onClick={() => { setLocalPreview(false); setActive("local"); }}>
                  取消并切回本机
                </Button>
              </div>
            </div>
          ) : (
            <div className="ra-viewer-wrap">
              <RemoteDesktopView
                key={active !== "local" ? active : "local-preview"}
                screen={screen}
                hostName={active !== "local" ? (activeRemote?.name ?? "远程主机") : "本机（预览自测）"}
                hostAddr={active !== "local" ? (activeRemote?.addr ?? "") : "127.0.0.1:7789"}
                autoStart={active !== "local"}
                onBack={() => {
                  if (active !== "local") setActive("local");
                  else setLocalPreview(false);
                }}
                backLabel={active !== "local" ? "断开并切回本机" : "退出本机预览"}
              />
            </div>
          )
        ) : (
          <div className="ra-inner">
            <section className="ra-mode">
              <div className="ra-mode-head ra-host-list-head">
                <div>
                  <div className="conn-name">选择要远控的电脑</div>
                  <div className="ra-mode-desc">点击任意已保存的远程主机即可切换连接并进入桌面远控画面</div>
                </div>
                {!addingHost && (
                  <Button variant="primary" onClick={() => setAddingHost(true)}>
                    + 添加远程主机
                  </Button>
                )}
              </div>

              {addingHost ? (
                <RemoteForm
                  initial={{ id: crypto.randomUUID(), name: "", addr: "", token: "" }}
                  onCancel={() => setAddingHost(false)}
                  onSave={(saved) => {
                    addRemote(saved);
                    setAddingHost(false);
                    setActive(saved.id);
                  }}
                />
              ) : remotes.length === 0 ? (
                <div className="ra-empty-hosts">
                  <div className="ra-empty-title">还没有添加远程主机</div>
                  <div className="conn-sub">
                    先在目标电脑的 Lxcode「本机被控配置」中开启局域网 / 樱花frp / Tailscale 与「允许远程操控」，然后把地址和 Token 添加到这里。
                  </div>
                  <div className="ra-empty-actions">
                    <Button variant="primary" onClick={() => setAddingHost(true)}>
                      + 添加第一台远程主机
                    </Button>
                    <Button onClick={() => setLocalPreview(true)}>
                      本机画面自测预览
                    </Button>
                  </div>
                </div>
              ) : (
                <div className="ra-host-grid">
                  {remotes.map((c) => (
                    <div key={c.id} className="ra-host-card">
                      <div className="ra-host-info">
                        <div className="conn-name">{c.name}</div>
                        <div className="conn-sub mono">{c.addr} · {maskToken(c.token)}</div>
                      </div>
                      <Button variant="primary" onClick={() => setActive(c.id)}>
                        连接并远控
                      </Button>
                    </div>
                  ))}
                  <div className="ra-local-preview-row">
                    <span className="conn-sub">想测试当前电脑的屏幕采集与 WebCodecs 播放？</span>
                    <Button onClick={() => setLocalPreview(true)}>本机画面自测预览</Button>
                  </div>
                </div>
              )}
            </section>
          </div>
        )
      ) : (
        <div className="ra-inner">
          {screen && (
            <section className="ra-live-card" data-active={liveScreen?.active ? "true" : "false"}>
              <div className="conn-ra-row">
                <div className="conn-ra-text">
                  <div className="conn-name">
                    <span className={"rd-status-dot " + (liveScreen?.active ? "live" : "")} aria-hidden />
                    投屏与被控状态
                    <span className={"ag-pill " + (liveScreen?.active ? "risk-low" : "src")}>
                      {liveScreen?.active ? "正在投屏中" : "空闲"}
                    </span>
                  </div>
                  <div className="conn-sub">
                    {liveScreen?.active
                      ? [
                          liveScreen.width && liveScreen.height ? `${liveScreen.width}×${liveScreen.height}` : "",
                          liveScreen.fps ? `${liveScreen.fps} fps` : "",
                          liveScreen.encoder ? `编码器 ${liveScreen.encoder}` : "",
                          liveScreen.receiver ? `观看端 ${liveScreen.receiver}` : "",
                        ]
                          .filter(Boolean)
                          .join(" · ") || "远端正在查看当前主机画面"
                      : "当前没有设备在观看或操控这台电脑的画面。"}
                  </div>
                </div>
                {liveScreen?.active && (
                  <Button variant="danger" disabled={stoppingScreen} onClick={() => void forceStopScreen()}>
                    {stoppingScreen ? "正在断开…" : "强制断开投屏"}
                  </Button>
                )}
              </div>
            </section>
          )}

          {/* 远程操控权限（全局独立卡）：适用于局域网、樱花frp 与 Tailscale 全部入口 */}
          <section className="ra-control-card" data-on={remoteAllowControl ? "true" : "false"}>
            <div className="conn-ra-row">
              <div className="conn-ra-text">
                <div className="conn-name">
                  允许远程操控
                  <span className={"ag-pill " + (remoteAllowControl ? "risk-low" : "src")}>
                    {remoteAllowControl ? "已允许操控" : "仅允许观看"}
                  </span>
                </div>
                <div className="conn-sub">
                  适用于局域网、樱花frp 与 Tailscale 全部入口。开启后手机端或其他电脑的 Lxcode 可在远控画面上操控此电脑（点击 / 滚动 / 键盘），被控期间电脑托盘会显示「正在被控制」。
                </div>
              </div>
              <Toggle
                on={remoteAllowControl}
                onChange={setRemoteAllowControl}
                disabled={remoteBusy}
                ariaLabel="允许投屏控制"
              />
            </div>
          </section>

          {modes.map((m) => (
            <section key={m.id} className="ra-mode" data-mode={m.id}>
              <div className="ra-mode-head">
                <span className="ra-mode-desc">{m.desc}</span>
              </div>
              {m.render()}
            </section>
          ))}
        </div>
      )}
    </div>
  );
}
