// 远程访问页：把这台机器的后端暴露给其它设备的全部配置。
// 多模式架构——模式注册表（REMOTE_MODES）是唯一的扩展点：每个模式一张卡
// （标题 + 一句话说明 + 块组件），新加模式 = 注册表加一项 + 一个块组件。
// 目前：局域网直连（默认形态）/ 樱花frp 公网穿透 / Tailscale 组网。
import type { ReactNode } from "react";
import type { SakuraBridge } from "../../agent/sakura";
import type { TailscaleBridge } from "../../agent/tailscale";
import type { RemoteControlBridge } from "../../agent/host";
import { useConnections } from "../../shared/connections";
import { Toggle } from "../form";
import { SakuraBlock } from "../connections/SakuraBlock";
import { LanAccessBlock } from "./LanAccessBlock";
import { TailscaleBlock } from "./TailscaleBlock";

interface RemoteMode {
  id: string;
  title: string;
  /** 一句话说明（卡片头部）。 */
  desc: string;
  /** 模式配置块（状态与操作都在块里）。 */
  render: () => ReactNode;
}

function buildModes(_sakura: SakuraBridge | null, tailscale: TailscaleBridge | null): RemoteMode[] {
  return [
    { id: "sakura", title: "公网穿透", desc: "公网穿透——任何设备可连（流量双向计费）", render: () => <SakuraBlock /> },
    { id: "lan", title: "局域网直连", desc: "同一网络内的设备直连（默认，零配置）", render: () => <LanAccessBlock /> },
    { id: "tailscale", title: "Tailscale", desc: "虚拟组网——tailnet 内设备可连（需要 Tailscale 客户端）", render: () => <TailscaleBlock bridge={tailscale} /> },
  ];
}

export function RemoteAccessPage({ sakuraBridge, tailscaleBridge }: {
  sakuraBridge: SakuraBridge | null;
  tailscaleBridge: TailscaleBridge | null;
  remoteControlBridge: RemoteControlBridge | null;
}) {
  const { remoteAllowControl, setRemoteAllowControl, remoteBusy } = useConnections();
  const modes = buildModes(sakuraBridge, tailscaleBridge);
  return (
    <div className="ra-page">
      <div className="ra-inner">
        <div className="ra-head">
          <div className="ra-title">远程访问与控制</div>
          <div className="ra-sub">把这台机器的后端（127.0.0.1:7789）暴露给其它设备——按网络环境选一种或多种接入方式</div>
        </div>

        {/* 远程操控权限（全局独立卡）：适用于局域网、樱花frp 与 Tailscale 全部入口，
            不再藏在「局域网直连」展开面板内部，关闭局域网时仍可开关。 */}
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
                适用于局域网、樱花frp 与 Tailscale 全部入口。开启后手机端可在投屏画面上操控此电脑（点击 / 滚动 / 键盘），被控期间电脑托盘会显示「正在被控制」。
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
    </div>
  );
}
