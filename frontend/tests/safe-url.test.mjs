// 外部 URL scheme 校验：搜索渠道返回的 url 进 href 前只放行 http/https
// （javascript:/data: 可执行内容不放出去；用 URL 解析判 protocol，不用 includes）。
import test from 'node:test';
import assert from 'node:assert/strict';
import { isHttpUrl } from '../src/shared/safe-url.ts';

test('放行 http/https（含非默认端口与路径）', () => {
  assert.equal(isHttpUrl('https://example.com/a?q=1'), true);
  assert.equal(isHttpUrl('http://10.0.0.8:7789'), true);
  assert.equal(isHttpUrl('HTTPS://EXAMPLE.COM'), true);
});

test('拒绝可执行/非 http scheme', () => {
  assert.equal(isHttpUrl('javascript:alert(1)'), false);
  assert.equal(isHttpUrl('JAVASCRIPT:alert(1)'), false);
  assert.equal(isHttpUrl('data:text/html,<script>1</script>'), false);
  assert.equal(isHttpUrl('vbscript:msgbox'), false);
  assert.equal(isHttpUrl('file:///C:/x'), false);
  assert.equal(isHttpUrl('ftp://x'), false);
});

test('拒绝坏输入与伪装', () => {
  assert.equal(isHttpUrl(''), false);
  assert.equal(isHttpUrl('not a url'), false);
  // 查询串里的 javascript: 不误伤——协议判定不看子串
  assert.equal(isHttpUrl('https://x.com/?u=javascript:alert(1)'), true);
});
