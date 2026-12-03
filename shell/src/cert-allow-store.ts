// cert-allow-store.ts —— 自签证书白名单的持久化与学习（**不 import electron**，
// userData 路径由调用方传入——纯函数可单测；IPC 接线在 main.ts）。
//
// 存储：userData/cert-allow.json，形状 `{"hosts": ["frp-era.com", ...]}`。
// 写入走「临时文件 + rename」原子替换（与 updater.ts 清单落盘同一手法）——
// 半写的白名单不该让下一次证书判定抛错（读失败按空清单处理，见 loadAllowedHosts）。
//
// 信任边界（2026-12 收窄）：main.ts 的 certificate-error handler 首次遇到某
// host 的自签错误时 learnHost 记入清单并放行（console.warn 落审计行），行为与
// 收窄前一致，但清单**显式可见可删减**——用户手工从 JSON 里删掉某 host 后，
// 它再报自签错误即被拒绝。主进程 console 与这份 JSON 本身就是审计面。

import { readFileSync, renameSync, writeFileSync } from "node:fs";
import { join } from "node:path";

export const CERT_ALLOW_FILE = "cert-allow.json";

export interface CertAllowFile {
  hosts: string[];
}

/** 读白名单：文件缺失/损坏/形状不对 → 空清单（不抛——白名单读不出来不能把
 *  证书判定整个带崩；下一次学习会重建文件）。host 一律小写归一（DNS 不分
 *  大小写；学习与判定两侧同一口径，否则「FRP-Era.com」学进去「frp-era.com」
 *  查不到——与 2026-11 裸名/前缀那次同一类两侧口径漂移的坑）。 */
export function loadAllowedHosts(dir: string): Set<string> {
  try {
    const raw = JSON.parse(readFileSync(join(dir, CERT_ALLOW_FILE), "utf8")) as unknown;
    if (!raw || typeof raw !== "object" || !Array.isArray((raw as CertAllowFile).hosts)) return new Set();
    return new Set((raw as CertAllowFile).hosts.filter((h): h is string => typeof h === "string" && h !== "").map((h) => h.toLowerCase()));
  } catch {
    return new Set();
  }
}

/** 学习一个 host：已在清单内返回 false（不重写文件）；否则追加并原子落盘，
 *  返回 true。失败如实上抛（main.ts 捕获后降级为「不学习也不放行」——写不进
 *  去就退回安全默认，不静默放行）。 */
export function learnHost(dir: string, host: string): boolean {
  const key = host.toLowerCase();
  const hosts = [...loadAllowedHosts(dir)];
  if (hosts.includes(key)) return false;
  hosts.push(key);
  writeAllowedHosts(dir, hosts);
  return true;
}

/** 原子写：tmp + rename（同目录内 rename 是原子的）。 */
export function writeAllowedHosts(dir: string, hosts: string[]): void {
  const path = join(dir, CERT_ALLOW_FILE);
  const tmp = `${path}.tmp`;
  writeFileSync(tmp, JSON.stringify({ hosts }, null, 2), "utf8");
  renameSync(tmp, path);
}
