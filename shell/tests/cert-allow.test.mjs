// cert-allow.test.mjs —— certificate-error 自签放行判定的单测。
//
// 钉住的根因（2026-11 用户「公网入口一直正在重连」）：Electron 40 实测
// certificate-error 事件的 error 值带 `net::` 前缀，白名单存裸名——
// `Set.has()` 恒 false，放行条件从未命中。剥前缀后判定必须命中，
// 同时安全边界（回环不放行、非自签错误不放行、非法 URL 不放行）原样保住。
import test from "node:test";
import assert from "node:assert/strict";
import { certErrorHost, checkSelfSignedCert, isSelfSignedCertError, shouldAllowSelfSigned } from "../src/cert-allow.ts";

const TUNNEL = "https://frp-era.com:19211";
const EMPTY = new Set();

test("net:: 前缀的自签错误 + wss 非回环 → 白名单内 host 放行（根因回归：事件值实测带前缀）", () => {
  assert.equal(
    shouldAllowSelfSigned("wss://frp-era.com:19211/rpc?token=x", "net::ERR_CERT_AUTHORITY_INVALID", new Set(["frp-era.com"])),
    true,
  );
});

test("裸 ERR_CERT_COMMON_NAME_INVALID + https 非回环 → 白名单内 host 放行", () => {
  assert.equal(
    shouldAllowSelfSigned(`${TUNNEL}/attachments/a.png`, "ERR_CERT_COMMON_NAME_INVALID", new Set(["frp-era.com"])),
    true,
  );
});

test("host 不在白名单 → 不放行（2026-12 信任边界收窄：任意主机不再默认放行）", () => {
  assert.equal(shouldAllowSelfSigned("wss://frp-era.com:19211/rpc", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned(`${TUNNEL}/x`, "net::ERR_CERT_AUTHORITY_INVALID", new Set(["other-host.com"])), false);
});

test("host 大小写不敏感（清单归一小写，判定两侧同口径）", () => {
  assert.equal(shouldAllowSelfSigned("wss://FRP-Era.com:19211/rpc", "net::ERR_CERT_AUTHORITY_INVALID", new Set(["frp-era.com"])), true);
});

test("回环 / 非自签错误 / 非 wss-https / 非法 URL → 不放行且**不标记 learnable**（永不学习）", () => {
  assert.equal(shouldAllowSelfSigned("wss://127.0.0.1:7789/rpc", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("https://localhost:7789/x", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("https://[::1]:7789/x", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("wss://frp-era.com:19211/rpc", "net::ERR_CERT_DATE_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("app://bundle/index.html", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("ws://192.168.1.105:7789/rpc", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  assert.equal(shouldAllowSelfSigned("::not a url::", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY), false);
  // learnable 位只对「基础四条全过、仅差白名单」为 true
  assert.equal(checkSelfSignedCert("wss://127.0.0.1:7789/rpc", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY).learnable, false);
  assert.equal(checkSelfSignedCert("wss://frp-era.com:19211/rpc", "net::ERR_CERT_DATE_INVALID", EMPTY).learnable, false);
  assert.equal(checkSelfSignedCert("::bad::", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY).learnable, false);
});

test("checkSelfSignedCert：learnable=true 时不放行——学习决策由调用方做（带副作用的写盘不在纯函数里）", () => {
  const r = checkSelfSignedCert("wss://frp-era.com:19211/rpc", "net::ERR_CERT_AUTHORITY_INVALID", EMPTY);
  assert.deepEqual(r, { allow: false, host: "frp-era.com", learnable: true });
  const r2 = checkSelfSignedCert("wss://frp-era.com:19211/rpc", "net::ERR_CERT_AUTHORITY_INVALID", new Set(["frp-era.com"]));
  assert.deepEqual(r2, { allow: true, host: "frp-era.com", learnable: false });
});

test("certErrorHost：剥 IPv6 方括号、非法 URL 返回 null", () => {
  assert.equal(certErrorHost("wss://frp-era.com:19211/rpc"), "frp-era.com");
  assert.equal(certErrorHost("https://[::1]:7789/x"), "::1");
  assert.equal(certErrorHost("::bad::"), null);
});

test("isSelfSignedCertError：前缀/裸名都命中，其余错误不命中", () => {
  assert.equal(isSelfSignedCertError("net::ERR_CERT_AUTHORITY_INVALID"), true);
  assert.equal(isSelfSignedCertError("ERR_CERT_COMMON_NAME_INVALID"), true);
  assert.equal(isSelfSignedCertError("net::ERR_CERT_WEAK_KEY"), false);
});
