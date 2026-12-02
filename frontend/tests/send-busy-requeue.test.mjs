// 发送被后端 busy 拒收后的自愈与不丢消息（2026-12 安卓切后台 bug 链的前端侧）：
// 本地 busy 过期为 false → routeSubmit 判直发 → 后端 CodeBusy 拒 → 原先只弹
// 4s 错误、文本实打实丢、busy 位不修正（继续发继续被拒）。
//
// 被钉住的行为（全部驱动真实现——isBusySendRejection 纯函数与 handleAgentEvent，
// 不复刻副本）：
// ① isBusySendRejection：匹配后端 errorCode 的两个 busy 拒绝源文案（ErrBusy
//    「会话正在生成中」/ busyChildAnywhere「正在派发中」）；「有挂起的确认」不匹配
//    （那是会话切换的拒绝源，send 路径不会返回它——保持既有报错行为的取舍依据）；
// ② sendRejectedBusy 事件：busy 位自愈置 true（以后端为准）+ 消息入队尾（含附件）
//    + 一次性提示「已排队」；后续 busy=false 边沿照常触发补发（自愈闭环）；
// ③ drain 路径被拒：staged 槽把原条目回队首（原顺序保持），不产生新 id；
// ④ 自愈后队列补发链不断：busy=true → busy=false 发出队首。
import test from 'node:test';
import assert from 'node:assert/strict';
import { isBusySendRejection } from '../src/shared/send-queue.ts';
import { drainQueueHead, handleAgentEvent, reduce } from '../src/shared/store.ts';
import { initial } from '../src/shared/blocks.ts';

function makeController() {
  return {
    currentId: '',
    sessionStates: {},
    assistantStates: {},
    childLinks: { childParents: {}, dispatchChild: {} },
    sendQueues: {},
    prevBusy: {},
    prevCompacting: {},
    prevAssistantBusy: {},
    stagedBusy: {},
    revisions: 0,
    sent: [],
    operationError: null,
    getCurrentId() { return this.currentId; },
    getSessionStates() { return this.sessionStates; },
    getAssistantStates() { return this.assistantStates; },
    getChildLinks() { return this.childLinks; },
    getSendQueues() { return this.sendQueues; },
    getPrevBusy() { return this.prevBusy; },
    setCurrentId(id) { this.currentId = id; },
    setSessionStates(next) { this.sessionStates = next; },
    setAssistantStates(next) { this.assistantStates = next; },
    setOperationError(message) { this.operationError = message; },
    bumpRevision() { this.revisions += 1; },
    setChildLinks(next) { this.childLinks = next; },
    setSendQueues(next) { this.sendQueues = next; },
    setPrevBusy(next) { this.prevBusy = next; },
    getPrevCompacting() { return this.prevCompacting; },
    setPrevCompacting(next) { this.prevCompacting = next; },
    getPrevAssistantBusy() { return this.prevAssistantBusy; },
    setPrevAssistantBusy(next) { this.prevAssistantBusy = next; },
    getStagedBusy() { return this.stagedBusy; },
    setStagedBusy(next) { this.stagedBusy = next; },
    autoSend(sessionId, text, atts) { this.sent.push({ sessionId, text, atts }); },
    autoSendAssistant(sessionId, text, atts) { this.sent.push({ sessionId, text, atts }); },
    reset() {},
  };
}

// ---------- ① busy 拒绝文案的判定面 ----------

test('① isBusySendRejection：匹配后端两个 busy 拒绝源；确认挂起不匹配', () => {
  assert.ok(isBusySendRejection('会话正在生成中'), 'agent.ErrBusy 的原文');
  assert.ok(isBusySendRejection('会话正在生成中（先取消当前生成）'), '带补充说明的 ErrBusy 包装');
  assert.ok(isBusySendRejection('该子会话正在派发中，请稍候或先停止'), 'busyChildAnywhere 的原文');
  assert.ok(!isBusySendRejection('有挂起的确认，先处理确认再切换会话'),
    'ErrPendingConfirm 不匹配——send 路径不返回它；确认后立即发排队消息与用户意图脱节');
  assert.ok(!isBusySendRejection('后端连接已断开'), '断连不是 busy');
  assert.ok(!isBusySendRejection('default 模型未配置'), '其他错误码不是 busy');
});

// ---------- ② sendRejectedBusy：自愈 + 入队 + 提示 ----------

const rejectedEv = (sessionId, text, atts) => ({
  type: 'sendRejectedBusy', sessionId, text, ...(atts ? { atts } : {}),
});

test('② 手动直发被拒：busy 置 true + 文本与附件入队尾 + 一次性提示', () => {
  const c = makeController();
  c.currentId = 's1';
  const atts = { images: [{ mime: 'image/png', name: 'a.png', data: 'AA==' }], files: [] };
  handleAgentEvent(rejectedEv('s1', '帮我看看这个', atts), c);
  // 状态自愈：本地 busy 位以后端为准置 true（后续 busy=false 照常解除）
  assert.equal(c.sessionStates.s1.busy, true, 'busy 自愈（本地过期的 false 被后端拒绝推翻）');
  assert.equal(c.sessionStates.s1.sending, false, '直发已终止，sending 收尾');
  assert.ok(c.sessionStates.s1.busySince, 'busySince 起算（假忙基线同形态）');
  // 消息不丢：文本 + 附件一起入队
  assert.deepEqual(c.sendQueues.s1, [{ id: c.sendQueues.s1[0].id, text: '帮我看看这个', images: atts.images }]);
  // 提示是「已排队」而不是只报错
  assert.equal(c.operationError, '会话正忙，消息已排队，空闲后自动发送');
  // 边沿基线同步置 true：下一条真 busy=false 才会被判成翻转（触发补发）
  assert.equal(c.prevBusy.s1, true, 'prevBusy 基线跟着置 true（否则 busy=false 判成 false→false）');
});

test('② sendRejectedBusy 归约收尾：移除最旧 pending 块 + sending=false，不动输入框', () => {
  const c = makeController();
  c.currentId = 's1';
  // 模拟直发后的乐观 pending 块（正常路径先发了 optimisticUser）
  const afterOptimistic = reduce(
    { ...initial, currentId: 's1' },
    { type: 'optimisticUser', sessionId: 's1', text: '被拒的那条' },
  );
  assert.equal(afterOptimistic.sending, true);
  c.sessionStates = { s1: afterOptimistic };
  handleAgentEvent(rejectedEv('s1', '被拒的那条'), c);
  const st = c.sessionStates.s1;
  assert.ok(!st.blocks.some((b) => b.kind === 'user' && b.pending), '本条 send 的乐观 pending 块被移除（ws 层不再发 failed 变体，这里等价收尾）');
  assert.equal(st.sending, false, 'sending 收尾');
  assert.equal(st.busy, true, 'busy 自愈照做');
  assert.ok(st.busySince, 'busySince 基线照常起算（收尾不含该键，不覆盖）');
  assert.deepEqual(c.sendQueues.s1.map((it) => it.text), ['被拒的那条'], '消息照常入队（文本不回填输入框——无双动作）');
});

test('② 自愈闭环：拒绝置 busy=true 后，busy=false 边沿照常触发队列补发', () => {
  const c = makeController();
  c.currentId = 's1';
  handleAgentEvent(rejectedEv('s1', '被拒的那条'), c);
  assert.equal(c.sessionStates.s1.busy, true);
  // 后端真正的那一轮结束（busy=false 边沿）：队首（被拒的那条）自动发出
  handleAgentEvent({ type: 'busy', sessionId: 's1', busy: false }, c);
  assert.deepEqual(c.sent, [{ sessionId: 's1', text: '被拒的那条', atts: undefined }]);
  assert.deepEqual(c.sendQueues.s1, [], '发出即移除');
  assert.equal(c.sessionStates.s1.busy, false, 'busy 位被真事件解除');
});

test('② 先入队的消息顺序不被打断：拒绝的那条排到既有队列尾部', () => {
  const c = makeController();
  c.currentId = 's1';
  // 用户在忙时已排队一条（正常路径）
  c.sendQueues = { s1: [{ id: 'q-old', text: '先排队的' }] };
  // 本地忙闲过期 → 直发被拒 → 入队尾
  handleAgentEvent(rejectedEv('s1', '后来被拒的'), c);
  assert.deepEqual(
    c.sendQueues.s1.map((it) => it.text),
    ['先排队的', '后来被拒的'],
    '拒绝的条目追加队尾——先提交的先发',
  );
});

// ---------- ③ drain 被拒：回队首（原顺序） ----------

test('③ drain 路径被拒：staged 槽把原条目回队首，原顺序保持', () => {
  const c = makeController();
  c.currentId = 's1';
  c.sendQueues = { s1: [{ id: 'q-a', text: '队首' }, { id: 'q-b', text: '第二条' }] };
  c.sessionStates = { s1: { ...initial, currentId: 's1', busy: true, sending: false } };
  // 后端真忙的那一轮：先记 busy=true 基线，轮末的 busy=false 边沿触发 drain
  //（队首 q-a 移除并发出——模拟后端拒收）
  handleAgentEvent({ type: 'busy', sessionId: 's1', busy: true }, c);
  handleAgentEvent({ type: 'busy', sessionId: 's1', busy: false }, c);
  assert.deepEqual(c.sent, [{ sessionId: 's1', text: '队首', atts: undefined }]);
  assert.deepEqual(c.sendQueues.s1, [{ id: 'q-b', text: '第二条' }]);
  assert.equal(c.stagedBusy.s1.text, '队首', 'staged 槽暂存了被发出的队首');
  // 后端以 busy 拒收 → sendRejectedBusy：staged 命中 → 回队首（原 id 原顺序）
  handleAgentEvent(rejectedEv('s1', '队首'), c);
  assert.deepEqual(
    c.sendQueues.s1.map((it) => it.id),
    ['q-a', 'q-b'],
    '原条目（原 id）回到队首，剩余队列顺序不变',
  );
  assert.equal(c.stagedBusy.s1, undefined, '回队后 staged 槽清账');
  assert.equal(c.sessionStates.s1.busy, true, 'busy 自愈照做');
});

test('③ staged 与文本不匹配（陈旧槽）：不误回，按队尾追加兜底（消息不丢）', () => {
  const c = makeController();
  c.currentId = 's1';
  // 槽里是上一轮的残留（发送成功没清账的防御场景）
  c.stagedBusy = { s1: { id: 'q-stale', text: '更早的一条' } };
  c.sendQueues = { s1: [{ id: 'q-b', text: '第二条' }] };
  handleAgentEvent(rejectedEv('s1', '手动发被拒的'), c);
  assert.deepEqual(
    c.sendQueues.s1.map((it) => it.text),
    ['第二条', '手动发被拒的'],
    'staged 未命中 → 追加队尾，消息不丢',
  );
});

// ---------- 助手域（space=assistant）：同判、状态落 assistantStates ----------

test('助手域被拒：busy 自愈落 assistantStates、边沿基线同步、消息入队', () => {
  const c = makeController();
  handleAgentEvent({ ...rejectedEv('as1', '助手域被拒的'), space: 'assistant' }, c);
  assert.equal(c.assistantStates.as1.busy, true, '助手域 busy 自愈');
  assert.equal(c.sessionStates.as1, undefined, '不串主域');
  assert.equal(c.prevAssistantBusy.as1, true, '助手域边沿基线同步');
  assert.deepEqual(c.sendQueues.as1.map((it) => it.text), ['助手域被拒的']);
  // 后续助手域 busy=false 边沿经 autoSendAssistant 出口补发（先记 true 基线）
  handleAgentEvent({ type: 'busy', sessionId: 'as1', busy: true, space: 'assistant' }, c);
  handleAgentEvent({ type: 'busy', sessionId: 'as1', busy: false, space: 'assistant' }, c);
  assert.deepEqual(c.sent.map((s) => s.text), ['助手域被拒的']);
});

// ---------- 非 busy 失败：文本与附件一起回填（第 3 条要求） ----------

test('非 busy 失败（断连/超时）：failed 乐观块把文本与附件一起交给回填出口', () => {
  const c = makeController();
  const calls = [];
  c.sendFailed = (sessionId, text, atts) => calls.push({ sessionId, text, atts });
  const atts = { images: [], files: [{ name: 'x.txt', data: 'QQ==' }] };
  handleAgentEvent({ type: 'optimisticUser', sessionId: 's1', text: '断连时发的话', failed: true, atts }, c);
  assert.deepEqual(calls, [{ sessionId: 's1', text: '断连时发的话', atts }],
    '文本不再只丢——回填出口拿到完整文本');
  // 纯文本失败也回填（原先 atts 缺席时整个分支被跳过）；无附件时以空附件表
  // 交给出口（回填侧按长度判「纯文本」）。
  handleAgentEvent({ type: 'optimisticUser', sessionId: 's1', text: '纯文本失败', failed: true }, c);
  assert.deepEqual(calls[1], { sessionId: 's1', text: '纯文本失败', atts: { images: [], files: [] } });
});
