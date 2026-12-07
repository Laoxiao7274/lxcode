// 系统提示条（notice）的前缀 → 标签表：与 Go 侧常量逐字一致 + 两条渲染路径
// （历史回放 / 实时事件）都不能把提示条变成用户气泡。
//
// 为什么这些断言值得单独一个文件：这类消息在历史里是**真实 user 角色消息**
// （模型必须把它当用户回合才会回应），所以前端识别**只能按文本前缀**。前缀写错
// 一个字/少一个尾空格不会让任何东西编译失败——只会静默把一句用户没说过的话渲染
// 成用户自己的气泡（用户以为会话被串了）。这是 jobs.test.mjs 那条通告断言的泛化版：
// 新增一类提示条（如重复调用提醒）时，这里必须同时钉住「标签取自表」与「两条路径
// 都变提示条」。
import test from 'node:test';
import assert from 'node:assert/strict';
import { REPEAT_NOTICE_PREFIX } from '../src/shared/jobs.ts';
import { NOTICE_KINDS, SYSTEM_NOTICE_PREFIX, isHiddenNotice, noticeBody, noticeLabel } from '../src/shared/notices.ts';
import { reduce } from '../src/shared/store.ts';

const base = { blocks: [], busy: false, pending: null, todos: [], currentId: '', operationError: null, context: null, historyReady: false };

// ---------- 与 Go 侧常量逐字一致 ----------

test('REPEAT_NOTICE_PREFIX 与后端 agent.RepeatNoticePrefix 逐字一致（含尾空格）', () => {
  // 尾空格是契约的一部分：后端用它做前缀匹配，前端少一个空格就永远认不出来
  //（重复调用提醒会静默变回用户气泡——用户以为是自己说的话）
  assert.equal(REPEAT_NOTICE_PREFIX, '[重复调用提醒] ');
  assert.equal(REPEAT_NOTICE_PREFIX.length, '[重复调用提醒] '.length);
  assert.equal(REPEAT_NOTICE_PREFIX.endsWith(' '), true, '尾空格必须保留');
});

// ---------- 前缀表：两种前缀各一条 + 没命中 = 原样 ----------

test('noticeLabel / noticeBody：两种前缀各一条，没命中的普通用户文本原样返回', () => {
  assert.equal(noticeLabel('[后台任务通告] 后台任务 go test 结束（退出码 0）。'), '后台任务通告');
  assert.equal(noticeBody('[后台任务通告] 正文在此 '), '正文在此');

  assert.equal(noticeLabel(REPEAT_NOTICE_PREFIX + '你在重复完全相同的工具调用。'), '重复调用提醒');
  assert.equal(noticeBody(REPEAT_NOTICE_PREFIX + '你在重复完全相同的工具调用。'), '你在重复完全相同的工具调用。');

  // 没命中：null / 原样（调用方可以直接把它当普通文本用）
  assert.equal(noticeLabel('用户自己打的一句话'), null);
  assert.equal(noticeBody('用户自己打的一句话'), '用户自己打的一句话');
  assert.equal(noticeLabel(''), null);
  assert.equal(noticeBody(''), '');
});

test('前缀在中间出现不算（只有开头才算——否则用户引用提示条文本会被误判）', () => {
  assert.equal(noticeLabel('看看这个 [后台任务通告] 是什么'), null);
  assert.equal(noticeBody('看看这个 [后台任务通告] 是什么'), '看看这个 [后台任务通告] 是什么');
  assert.equal(noticeLabel('引用一下 ' + REPEAT_NOTICE_PREFIX + '你在重复调用'), null);
  assert.equal(noticeBody('引用一下 ' + REPEAT_NOTICE_PREFIX + '你在重复调用'), '引用一下 ' + REPEAT_NOTICE_PREFIX + '你在重复调用');
});

test('前缀表顺序敏感：取数组里第一个命中的前缀', () => {
  // 表是导出的可变数组（新增一类就是往它加一行）。这里临时插一个「更长、包含已有
  // 前缀」的假种类，验证匹配真的是按数组顺序取第一个——若实现改成取最长匹配或取
  // 最后一个，这条会红。
  const probe = { prefix: '[后台任务通告] 后台任务', label: '探针种类' };
  NOTICE_KINDS.unshift(probe);
  try {
    assert.equal(noticeLabel('[后台任务通告] 后台任务 go test 结束'), '探针种类');
    assert.equal(noticeBody('[后台任务通告] 后台任务 go test 结束'), 'go test 结束');
  } finally {
    NOTICE_KINDS.shift();
  }
  assert.equal(noticeLabel('[后台任务通告] 后台任务 go test 结束'), '后台任务通告', '临时插入必须还原');
});

test('标签取自 NOTICE_KINDS：后台任务通告（hidden，2026-12 用户拍板：不上对话时间线）', () => {
  assert.equal(NOTICE_KINDS.length, 3, '后台任务通告 + 重复调用提醒 + 系统通告（hidden）');
  const job = NOTICE_KINDS.find((k) => k.label === '后台任务通告');
  assert.ok(job, '后台任务通告必须在表里');
  assert.equal(job.prefix, '[后台任务通告] ');
  assert.equal(job.hidden, true, '后台任务通告对用户隐藏（写给模型的唤醒注记，任务状态在任务卡与 Jobs 面板）');
  const repeat = NOTICE_KINDS.find((k) => k.label === '重复调用提醒');
  assert.ok(repeat, '重复调用提醒必须在表里');
  assert.equal(repeat.prefix, REPEAT_NOTICE_PREFIX);
  assert.equal(repeat.hidden, undefined, '重复调用提醒照旧渲染提示条');
  const sys = NOTICE_KINDS.find((k) => k.label === '系统通告');
  assert.ok(sys, '系统通告必须在表里');
  assert.equal(sys.prefix, SYSTEM_NOTICE_PREFIX);
  assert.equal(sys.hidden, true, '系统通告是对用户隐藏的（写给模型的注记）');
});

// ---------- 回归钉子：两条路径都不能变成用户气泡 ----------

// 刻意写**字面量**（照抄 Go 的 RepeatNoticePrefix）而不是拼 REPEAT_NOTICE_PREFIX：
// 后端真正发出来的是 Go 那份常量，若前端常量漂移（少尾空格/改字），用常量拼出来的
// 样本会跟着一起漂、断言照样绿——那是假绿。字面量才能让漂移表现为「提醒变成了用户气泡」。
const REPEAT_TEXT = '[重复调用提醒] 你在重复完全相同的工具调用，参数一个字都没变。先仔细看上一次的结果再决定下一步。';

test('重复调用提醒在实时路径上是提示条（label 来自表，不是用户气泡）', () => {
  const s = reduce(base, { type: 'userMessage', sessionId: 's1', text: REPEAT_TEXT });
  assert.equal(s.blocks.length, 1);
  assert.equal(s.blocks[0].kind, 'notice', 'user 角色的提醒不能变成用户气泡');
  assert.equal(s.blocks[0].label, '重复调用提醒');
  assert.equal(s.blocks[0].text, '你在重复完全相同的工具调用，参数一个字都没变。先仔细看上一次的结果再决定下一步。', '前缀由标签承担，正文不带前缀');
  // 普通用户消息照旧是气泡
  const s2 = reduce(s, { type: 'userMessage', sessionId: 's1', text: '帮我看下构建' });
  assert.equal(s2.blocks.at(-1).kind, 'user');
});

test('重复调用提醒在历史回放里同样是提示条（两条路径必须一致）', () => {
  const s = reduce(base, {
    type: 'historyLoaded', sessionId: 's1',
    history: {
      sessionId: 's1', busy: false, pending: null, todos: [],
      messages: [
        { role: 'user', content: '帮我看下构建' },
        { role: 'assistant', content: '好' },
        { role: 'user', content: REPEAT_TEXT },
      ],
    },
  });
  assert.equal(s.blocks[0].kind, 'user');
  const last = s.blocks.at(-1);
  assert.equal(last.kind, 'notice', '刷新后同一句话不能换张脸');
  assert.equal(last.label, '重复调用提醒');
  assert.equal(last.text, '你在重复完全相同的工具调用，参数一个字都没变。先仔细看上一次的结果再决定下一步。');
});

// ---------- 系统通告（hidden，2026-10-10）：对用户隐藏，模型照常可见 ----------

// 刻意写字面量（照抄 Go 的 agent.SystemNoticePrefix + userAbortedNotice）而不是拼
// 常量：前端常量漂移时用常量拼的样本会跟着漂、断言照样绿——那是假绿。
const SYSTEM_TEXT = '[系统通告] 用户中断了这次生成（刚才算到一半的回答没有完成）。不要自行续写或重试刚才的任务；等用户的下一条指示，按新指示行动。';

test('SYSTEM_NOTICE_PREFIX 与后端 agent.SystemNoticePrefix 逐字一致（含尾空格）', () => {
  assert.equal(SYSTEM_NOTICE_PREFIX, '[系统通告] ');
  assert.equal(SYSTEM_NOTICE_PREFIX.endsWith(' '), true, '尾空格必须保留');
});

test('isHiddenNotice：系统通告与后台任务通告命中 hidden，其他种类与普通文本不命中', () => {
  assert.equal(isHiddenNotice(SYSTEM_TEXT), true);
  assert.equal(isHiddenNotice('看这条 [系统通告] 没在开头'), false, '只有开头才算');
  assert.equal(isHiddenNotice('[后台任务通告] go test 结束。'), true, '后台任务通告对用户隐藏（2026-12）');
  assert.equal(isHiddenNotice('用户自己打的一句话'), false);
  assert.equal(isHiddenNotice(''), false);
});

test('hidden 的系统注记在实时路径上不产生任何块（不渲染气泡也不渲染提示条）', () => {
  const s = reduce(base, { type: 'userMessage', sessionId: 's1', text: SYSTEM_TEXT });
  assert.equal(s.blocks.length, 0, '写给模型的注记，界面上当它不存在');
  // 前后的普通消息不受影响
  let s2 = reduce(base, { type: 'userMessage', sessionId: 's1', text: '帮我跑下测试' });
  s2 = reduce(s2, { type: 'userMessage', sessionId: 's1', text: SYSTEM_TEXT });
  s2 = reduce(s2, { type: 'userMessage', sessionId: 's1', text: '好了继续' });
  assert.deepEqual(s2.blocks.map((b) => b.text), ['帮我跑下测试', '好了继续']);
});

test('hidden 的系统注记在历史回放里同样不产生任何块（两条路径一致）', () => {
  const s = reduce(base, {
    type: 'historyLoaded', sessionId: 's1',
    history: {
      sessionId: 's1', busy: false, pending: null, todos: [],
      messages: [
        { role: 'user', content: '帮我看下构建' },
        { role: 'assistant', content: '好' },
        { role: 'user', content: SYSTEM_TEXT },
        { role: 'user', content: '换个方向' },
      ],
    },
  });
  assert.deepEqual(
    s.blocks.filter((b) => b.kind === 'user' || b.kind === 'notice').map((b) => b.text ?? b.content),
    ['帮我看下构建', '换个方向'],
    '刷新后系统注记同样不可见（不换张脸）',
  );
});

test('后台任务通告（hidden）在两条路径上都不产生任何块——模型可见、界面不渲染', () => {
  // 2026-12 用户拍板：后台任务通告不上对话时间线（任务状态在任务卡与 Jobs 面板）。
  // 两条路径（实时 userMessage / 回放 historyLoaded）共用 isHiddenNotice 判定。
  const job = '[后台任务通告] 后台任务 go test 结束（退出码 0）。';
  const live = reduce(base, { type: 'userMessage', sessionId: 's1', text: job });
  assert.equal(live.blocks.length, 0, '实时路径：通告不产生任何块');
  const replay = reduce(base, {
    type: 'historyLoaded', sessionId: 's1',
    history: { sessionId: 's1', busy: false, pending: null, todos: [], messages: [{ role: 'user', content: job }] },
  });
  assert.equal(replay.blocks.length, 0, '历史回放：刷新后同样不可见');
  // 前后的普通消息不受影响，重复调用提醒照旧渲染提示条
  let s = reduce(base, { type: 'userMessage', sessionId: 's1', text: '帮我跑下测试' });
  s = reduce(s, { type: 'userMessage', sessionId: 's1', text: job });
  s = reduce(s, { type: 'userMessage', sessionId: 's1', text: REPEAT_TEXT });
  s = reduce(s, { type: 'userMessage', sessionId: 's1', text: '好了继续' });
  assert.deepEqual(s.blocks.map((b) => b.text), ['帮我跑下测试', '你在重复完全相同的工具调用，参数一个字都没变。先仔细看上一次的结果再决定下一步。', '好了继续']);
});

test('事实账本与优雅交接注记（含 0.4.10/0.4.11 历史无前缀消息）在实时与回放两条路径都隐藏，绝不渲染为用户气泡', () => {
  const newFacts = '[系统通告] [系统事实账本] 以下是当前会话树共享的事实账本：\n- [已实证] k: v';
  const legacyFacts = '[系统事实账本] 以下是当前会话树共享的事实账本：\n- [已实证] k: v';
  const legacyHandoff = '[系统优雅交接] 本轮因预算上限即将终止，请总结交接信息';

  assert.equal(isHiddenNotice(newFacts), true);
  assert.equal(isHiddenNotice(legacyFacts), true);
  assert.equal(isHiddenNotice(legacyHandoff), true);
  assert.equal(isHiddenNotice('请看下 [系统事实账本] 里写了啥'), false, '用户正文引用不误伤');

  const live = reduce(base, { type: 'userMessage', sessionId: 's1', text: newFacts });
  assert.equal(live.blocks.length, 0);

  const replay = reduce(base, {
    type: 'historyLoaded', sessionId: 's1',
    history: {
      sessionId: 's1', busy: false, pending: null, todos: [],
      messages: [
        { role: 'user', content: '查下参数' },
        { role: 'user', content: legacyFacts },
        { role: 'user', content: legacyHandoff },
        { role: 'user', content: newFacts },
        { role: 'assistant', content: '好的' },
      ],
    },
  });
  assert.deepEqual(
    replay.blocks.filter((b) => b.kind === 'user' || b.kind === 'notice').map((b) => b.text),
    ['查下参数'],
  );
});
