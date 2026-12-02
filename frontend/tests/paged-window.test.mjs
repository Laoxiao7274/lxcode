// 分页前插的窗口平移（pagedWindowTransition）——「上翻点『加载更早的历史』后
// 跳顶、中间消息滑不到」修复的钉子。
//
// 根因回顾：mergeOlderHistory 把更早一页前插进 state.blocks，但渲染窗口
// （span/end）不随前插平移 → 正在看的块被挤出窗口（跳顶）、中间块永远不在
// [hidden, end) 切片内（滑不到）。修复 = 前插 N 块后 end += N（钳到 total）、
// span = min(span + N, WINDOW_MAX)——旧窗口的每一块平移后都仍在窗内。
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  WINDOW_INITIAL,
  WINDOW_BATCH,
  WINDOW_MAX,
  pagedWindowTransition,
} from '../src/components/thread/useWindowedHistory.ts';

const display = (w) => ({ head: Math.max(0, w.end - w.span), size: w.span });

// ---------- ① 基本平移：旧可见块整窗保留，新块出现在上方 ----------

test('前插 N 块：end += N、span += N——旧窗口整窗保留（内容不下滑）', () => {
  // 首屏尾部窗口 40 块（数据 200 条）：旧窗口头 = 160。
  const w = pagedWindowTransition({ span: WINDOW_INITIAL, end: 200 }, 240, 40);
  assert.deepEqual(w, { span: 80, end: 240 });
  const d = display(w);
  // 平移前可见块 = 数据下标 [160, 200)；平移后数据整体后移 40，它们变成 [200, 240)。
  // 新窗口头 = 160 → 新块 [160, 200) 出现在其上方——旧可见块一个不少。
  assert.equal(d.head, 160, '新块占据前插区间');
  assert.equal(d.size, 80, '窗口随前插变长（未触上界）');
});

test('连续分页：每页 N 块进窗口，旧可见块始终保留', () => {
  let w = { span: WINDOW_INITIAL, end: 1000 };
  // 首屏头 = 960（数据坐标）；此后每页新块落在窗口头上方，窗口头下标不动
  //（旧可见块下标随前插整体 +N，窗口 span 同步 +N 把它们全罩住）。
  for (let i = 0; i < 3; i++) {
    w = pagedWindowTransition(w, 2000, 40);
    assert.equal(w.end - w.span, 960, `第 ${i + 1} 页后窗口头不动（新块在上方累积）`);
    assert.ok(w.span > WINDOW_INITIAL, `第 ${i + 1} 页后窗口变长`);
  }
  assert.equal(w.span, WINDOW_INITIAL + 3 * 40, 'span 随页数累加（未触上界）');
});

// ---------- ② 触上界：span 钳到 WINDOW_MAX，窗口整体平移 ----------

test('span 触 WINDOW_MAX：窗口整体平移（span 不变、end += N）——旧可见块恰好占满新窗口', () => {
  // 已在 WINDOW_MAX（160），数据 1000 条，前插 40：旧可见块 [800,960) 平移成
  // [840,1000)——新窗口 [840,1000) 正好罩住它们，新块 [800,840) 在其上方。
  const w = pagedWindowTransition({ span: WINDOW_MAX, end: 960 }, 1000, 40);
  assert.deepEqual(w, { span: WINDOW_MAX, end: 1000 });
  assert.equal(display(w).head, 840, '新窗口头 = 旧可见块平移后的第一块');
});

// ---------- ③ 钳制：end 永不越 total、span 永不越 total / WINDOW_MAX ----------

test('end 钳到 total（前插量 + 当前 end 超过 total 时）', () => {
  // 短会话：total=50，前插 40，end 已是 45（被整备收口过）。
  const w = pagedWindowTransition({ span: 40, end: 45 }, 50, 40);
  assert.equal(w.end, 50, 'end 钳到 total');
  assert.ok(w.span >= Math.min(80, 50), 'span 至少覆盖到钳后的 end');
});

test('span 钳到 total（total < WINDOW_MAX 的短会话）', () => {
  const w = pagedWindowTransition({ span: 30, end: 40 }, 60, 20);
  assert.equal(w.span, 50, 'span + N 超过 total → 钳到 total');
});

// ---------- ④ 不变式：平移不丢旧可见块 ----------

test('不变式：平移前可见块（按平移后的新下标）仍在窗口内', () => {
  // 任意窗口形态（含软上限跳转撑出的超大窗口）下，纯前插不丢块：
  // 旧可见块旧下标 [head, end)，平移后变成 [head+N, end+N)，必须 ⊆ [newHead, newEnd)。
  for (const [span, end, total, n] of [
    [WINDOW_INITIAL, 1000, 1100, 40],
    [WINDOW_MAX, 960, 1000, 40],
    [WINDOW_MAX, 900, 950, 50],
    [200, 1000, 1100, 100],   // 超大窗口（软上限跳转后）：span 触上界，头部被挤出
    [40, 45, 50, 40],
    [30, 40, 60, 20],
  ]) {
    const w = pagedWindowTransition({ span, end: Math.min(end, total) }, total, n);
    const oldHead = Math.min(end, total) - span;
    const newHead = Math.max(0, w.end - w.span);
    // 旧可见块在数据里的最后一块（旧下标 end-1）平移后 = end+N-1 ≤ newEnd。
    assert.ok(Math.min(end, total) + n <= w.end + 1 || w.end === total,
      `end 侧：span=${span},end=${end},total=${total},n=${n}`);
    // 旧可见块的**全部**（span ≤ WINDOW_MAX 时）平移后 = [oldHead+N, end+N)，
    // 必须 ⊆ [newHead, newEnd)：newHead ≤ oldHead+N 且 newEnd ≥ end+N（end 钳
    // 例外已单独测）。超大窗口（span > WINDOW_MAX）头部被挤出是允许的特例。
    if (span <= WINDOW_MAX) {
      assert.ok(newHead <= oldHead + n, `头部保留：span=${span},end=${end},n=${n}`);
    } else {
      assert.ok(newHead >= oldHead, '超大窗口平移：新头 ≥ 旧头');
    }
  }
});
