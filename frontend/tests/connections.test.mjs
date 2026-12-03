// 连接域的纯函数测试——token 遮罩（凭证展示的安全形态）。
import test from 'node:test';
import assert from 'node:assert/strict';
import { maskToken } from '../src/shared/connections.tsx';

test('遮罩：保头尾各 4 位，中间打点', () => {
  assert.equal(maskToken('a3f8b2c1-9d4e-4f2a-8c6b-7e1d5a9f0b3c'), 'a3f8••••0b3c');
});

test('短 token 不遮（<=8 位原样），9 位起遮', () => {
  assert.equal(maskToken('abcd1234'), 'abcd1234');
  assert.equal(maskToken('12345678'), '12345678');
  assert.equal(maskToken('123456789'), '1234••••6789');
});

// 持久化不落 token：明文凭证进 localStorage 是 XSS 可读的——序列化时剥离。
// 彻底消除要壳主进程配合（Electron safeStorage），本轮最小修只保证盘上无 token。
import { serializeRemotes } from '../src/shared/connections.tsx';

test('serializeRemotes：产物不含 token 字段（其余字段保留）', () => {
  const out = serializeRemotes([
    { id: 'dev', name: '公司开发机', addr: '10.0.0.8:7789', token: 'secret-abc-123' },
    { id: 'lab', name: '实验室', addr: 'https://lab.example.com', token: 'another-secret' },
  ]);
  assert.equal(out.includes('secret-abc-123'), false);
  assert.equal(out.includes('another-secret'), false);
  assert.equal(out.includes('"token"'), false);
  const parsed = JSON.parse(out);
  assert.deepEqual(parsed, [
    { id: 'dev', name: '公司开发机', addr: '10.0.0.8:7789' },
    { id: 'lab', name: '实验室', addr: 'https://lab.example.com' },
  ]);
});

test('serializeRemotes：空列表合法', () => {
  assert.equal(serializeRemotes([]), '[]');
});
