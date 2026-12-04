import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { createLineSplitter, isSakuraRateLimitError, parseFrpcLogLine } from "../src/sakura-frpc-log.ts";

describe("sakura-frpc-log", () => {
  it("detects Chinese and English proxy startup success lines", () => {
    assert.equal(parseFrpcLogLine("2026/12/04 12:11:50 [I] [85/169838/9f47] [s46**pv7.lxcode_backend] 隧道启动成功").signal, "online");
    assert.equal(parseFrpcLogLine("TCP 隧道启动成功").signal, "online");
    assert.equal(parseFrpcLogLine("2026/12/04 12:11:50 [I] [lxcode] start proxy success").signal, "online");
  });

  it("detects reconnect and failure lines without false positives on single data timeouts", () => {
    assert.equal(parseFrpcLogLine("2026/12/04 12:11:49 [E] 网络波动导致数据连接断开, 正在重试: wsarecv").signal, "reconnecting");
    assert.equal(parseFrpcLogLine("2026/12/04 12:11:49 [I] 正在重试连接节点...").signal, "reconnecting");
    assert.equal(parseFrpcLogLine("2026/12/04 12:16:51 [W] 新数据连接建立失败: i/o timeout").signal, null);
    const failed = parseFrpcLogLine("2026/10/18 11:42:53 [W] 隧道启动失败: 当前隧道已在线, 请勿重复开启");
    assert.equal(failed.signal, "failed");
    assert.ok(failed.detail?.includes("当前隧道已在线"));
  });

  it("splits arbitrary chunks into complete lines", () => {
    const seen = [];
    const push = createLineSplitter((line) => seen.push(line));
    push(Buffer.from("第一行\r\n第二"));
    push(Buffer.from("行\n隧道启动成功\n"));
    assert.deepEqual(seen, ["第一行", "第二行", "隧道启动成功"]);
  });

  it("identifies Sakura 429 rate-limit messages", () => {
    assert.equal(isSakuraRateLimitError("请求过于频繁（API 限频），稍后再试"), true);
    assert.equal(isSakuraRateLimitError("HTTP 429"), true);
    assert.equal(isSakuraRateLimitError("网络超时"), false);
  });
});
