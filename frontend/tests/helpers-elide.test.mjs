// elide（中间省略）的钉子：edit/diff 块标题的超长路径截断显示——**文件名（末段）
// 必须留在省略号之后**（CSS ellipsis 截尾会切掉文件名，所以走 JS 中间省略），
// 完整路径走 title 悬停。短路径原样返回（无省略号、长度不变）。
import test from 'node:test';
import assert from 'node:assert/strict';

import { elide } from '../src/components/thread/helpers.ts';

test('elide: 短串原样返回', () => {
  const s = 'C:\\proj\\service_stub.cpp';
  assert.equal(elide(s, 96), s);
});

test('elide: 超长截到 max 且以省略号占 1 字符', () => {
  const s = 'C:\\Users\\xzy\\AppData\\Roaming\\lxcode\\assistant\\deep\\nested\\dir\\service_stub.cpp';
  const out = elide(s, 40);
  assert.equal(out.length, 40);
  assert.ok(out.includes('…'));
});

test('elide: 文件名（末段）保留在省略号之后', () => {
  const s = 'C:\\Users\\xzy\\AppData\\Roaming\\lxcode\\assistant\\service_stub.cpp';
  const out = elide(s, 30);
  assert.ok(out.endsWith('service_stub.cpp'));
  assert.ok(out.startsWith('C:'));
  assert.ok(out.includes('…'));
});

test('elide: max=1 极端值不越界', () => {
  assert.equal(elide('abcdef', 1), '…');
});
