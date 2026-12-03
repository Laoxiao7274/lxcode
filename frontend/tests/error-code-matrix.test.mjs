// 错误语义通道矩阵（2026-12 降级兜底专项·批一）：前端三处语义判定改为
// 「优先判协议 error.code，文案匹配留作老后端兼容回落」。矩阵覆盖：
//   - busy（isBusySendRejection）：code=1003 命中 / code=其它不命中 / 无 code
//     回落文案命中与不命中 / 裸字符串（非 RpcError，最老调用形态）；
//   - 附件（isPathReadError）：code=1008 命中 / code=其它不命中 / 无 code 回落
//     文案命中与不命中；
//   - 「结果未知」（sendUnknownOutcomeMessage）：保持前端本地文案判定（超时/
//     断线是本地原因，协议上无 code 可判）——按方法收口 + 原样透传 raw。
// RpcError 是 connection.ts 里 settlePending 的真实 reject 形态（code 挂
// err.code），测试驱动真实类而不是造鸭子。
import test from 'node:test';
import assert from 'node:assert/strict';
import { isBusySendRejection } from '../src/shared/send-queue.ts';
import { isPathReadError } from '../src/shared/attachment-send.ts';
import { sendUnknownOutcomeMessage, RpcError } from '../src/agent/ws/connection.ts';

const errWith = (code, message) => new RpcError(message, code);
const plainErr = (message) => new Error(message);

// ---------- ① busy：code 优先 / 文案回落 ----------

test('busy 矩阵：code=CodeBusy 命中（两个拒绝源文案都不需要）', () => {
  // 后端 errorCode：ErrBusy / ErrPendingConfirm / busyChildAnywhere 都映射 1003
  assert.equal(isBusySendRejection(errWith(1003, '会话正在生成中')), true);
  assert.equal(isBusySendRejection(errWith(1003, '该子会话正在派发中，请稍候或先停止')), true);
  // 文案被后端改掉也不影响判定（这是本次改造的根治理由）
  assert.equal(isBusySendRejection(errWith(1003, '随便什么新文案')), true);
});

test('busy 矩阵：带 code 但非 busy → 不命中（明确错误应答不进自愈链）', () => {
  assert.equal(isBusySendRejection(errWith(1001, 'default 模型未配置')), false);
  assert.equal(isBusySendRejection(errWith(-32602, '参数解析失败')), false);
  assert.equal(isBusySendRejection(errWith(1008, '本地文件读取失败：x')), false, '附件错不是 busy');
});

test('busy 矩阵：无 code（老后端）→ 文案回落照常工作', () => {
  assert.equal(isBusySendRejection(plainErr('会话正在生成中')), true);
  assert.equal(isBusySendRejection(plainErr('该子会话正在派发中，请稍候或先停止')), true);
  assert.equal(isBusySendRejection(plainErr('后端连接已断开')), false, '断连不是 busy');
  assert.equal(isBusySendRejection(plainErr('default 模型未配置')), false);
});

test('busy 矩阵：裸字符串（旧调用形态）仍按文案判定（兼容）', () => {
  assert.equal(isBusySendRejection('会话正在生成中'), true);
  assert.equal(isBusySendRejection('该子会话正在派发中'), true);
  assert.equal(isBusySendRejection('后端未连接'), false);
});

// ---------- ② 附件：code 优先 / 文案回落 ----------

test('附件矩阵：code=CodeAttachmentRead 命中（文案无关）', () => {
  assert.equal(isPathReadError(errWith(1008, '第 1 张图片: 本地文件读取失败：C:\\gone.png')), true);
  assert.equal(isPathReadError(errWith(1008, '新文案')), true);
});

test('附件矩阵：带 code 但非附件读取失败 → 不命中（不白读降级）', () => {
  assert.equal(isPathReadError(errWith(-32602, '第 1 张图片类型不支持')), false, 'mime 白名单错不降级');
  assert.equal(isPathReadError(errWith(-32602, '一条消息最多带 4 个文件')), false);
  assert.equal(isPathReadError(errWith(1003, '本地文件读取失败：x')), false, 'busy 码不是附件错');
});

test('附件矩阵：无 code（老后端）→ 特征串回落照常工作', () => {
  assert.equal(isPathReadError(plainErr('第 1 个文件: 本地文件读取失败：C:\\gone.txt（文件不存在或无法访问）')), true);
  assert.equal(isPathReadError(plainErr('第 1 张图片: 本地文件读取失败：/tmp/x.png（no such file）')), true);
  assert.equal(isPathReadError(plainErr('当前模型不支持视觉')), false);
});

// ---------- ③「结果未知」：保持前端本地判定（收口，非协议错误） ----------

test('结果未知矩阵：超时/断线文案命中（仅 send 类方法）', () => {
  assert.ok(sendUnknownOutcomeMessage('chat.send', '请求超时'));
  assert.ok(sendUnknownOutcomeMessage('assistant.send', '后端连接已断开'));
  assert.ok(sendUnknownOutcomeMessage('chat.send', '后端未连接'));
  assert.equal(sendUnknownOutcomeMessage('chat.history', '请求超时'), null, '非 send 类不警告');
  assert.equal(sendUnknownOutcomeMessage('chat.send', '参数解析失败'), null, '明确错误应答不警告');
});

test('结果未知：RpcError 也走同一文案口径（这些错误没有协议 code）', () => {
  // 超时/断线的 reject 是本地构造的 Error（无 code）——与协议应答分属两条路，
  // 这里只钉「即便传进来 RpcError 形态也按 raw 文案判」的口径不漂移。
  assert.ok(sendUnknownOutcomeMessage('chat.send', errWith(undefined, '请求超时').message));
});
