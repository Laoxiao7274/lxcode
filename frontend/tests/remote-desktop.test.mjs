// 桌面端远控解码帧解析、键鼠映射与会话删除单元测试。
import test from 'node:test';
import assert from 'node:assert/strict';

import {
  FRAME_FLAG_KEYFRAME,
  FRAME_FLAG_STOP,
  FRAME_HEADER_SIZE,
  FRAME_VERSION_1,
  extractSpsPps,
  parseFrameHeader,
  splitAnnexBNals,
  spsToCodecString,
} from '../src/components/remote/webcodecs-decoder.ts';
import {
  clientToNormalized,
  mapKeyboardEventToInput,
  mouseButtonName,
} from '../src/components/remote/remote-input.ts';
import { DemoAgent } from '../src/agent/demo/index.ts';

function buildFrame(flags, tsMs, payloadBytes) {
  const out = new Uint8Array(FRAME_HEADER_SIZE + payloadBytes.length);
  out[0] = FRAME_VERSION_1;
  out[1] = flags;
  out[2] = (payloadBytes.length >> 16) & 0xff;
  out[3] = (payloadBytes.length >> 8) & 0xff;
  out[4] = payloadBytes.length & 0xff;
  const dv = new DataView(out.buffer);
  const hi = Math.floor(tsMs / 4294967296);
  const lo = tsMs >>> 0;
  dv.setUint32(5, hi, false);
  dv.setUint32(9, lo, false);
  out.set(payloadBytes, FRAME_HEADER_SIZE);
  return out.buffer;
}

test('parseFrameHeader parses keyframe, stop frame, and rejects malformed frames', () => {
  const payload = new Uint8Array([0, 0, 0, 1, 0x67, 0x64, 0x00, 0x2a]);
  const keyBuf = buildFrame(FRAME_FLAG_KEYFRAME, 1733550000123, payload);
  const parsed = parseFrameHeader(keyBuf);
  assert.ok(parsed);
  assert.equal(parsed.isKeyframe, true);
  assert.equal(parsed.isStop, false);
  assert.equal(parsed.payloadLength, payload.length);
  assert.equal(parsed.timestampMs, 1733550000123);
  assert.deepEqual(Array.from(parsed.payload), Array.from(payload));

  const stopBytes = new TextEncoder().encode('用户断开');
  const stopParsed = parseFrameHeader(buildFrame(FRAME_FLAG_STOP, 42, stopBytes));
  assert.ok(stopParsed);
  assert.equal(stopParsed.isStop, true);
  assert.equal(stopParsed.stopReason, '用户断开');

  assert.equal(parseFrameHeader(new Uint8Array(5)), null);
  const badVer = new Uint8Array(FRAME_HEADER_SIZE);
  badVer[0] = 9;
  assert.equal(parseFrameHeader(badVer), null);
});

test('splitAnnexBNals & spsToCodecString extract SPS/PPS/IDR and derive avc1 codec', () => {
  const stream = new Uint8Array([
    0x00, 0x00, 0x00, 0x01, 0x67, 0x64, 0x00, 0x2a, // SPS (type 7)
    0x00, 0x00, 0x01, 0x68, 0xee, 0x3c, 0x80,       // PPS (type 8)
    0x00, 0x00, 0x00, 0x01, 0x65, 0x88, 0x84,       // IDR (type 5)
  ]);
  const nals = splitAnnexBNals(stream);
  assert.equal(nals.length, 3);
  assert.deepEqual(nals.map((n) => n.type), [7, 8, 5]);

  const { sps, pps, hasIdr } = extractSpsPps(stream);
  assert.ok(sps);
  assert.ok(pps);
  assert.equal(hasIdr, true);
  assert.equal(spsToCodecString(sps), 'avc1.64002a');
});

test('clientToNormalized accounts for object-fit contain letterboxing and clamps to [0,1]', () => {
  // 16:9 video (1920x1080) inside 1000x1000 square container -> video drawn at y=[218.75..781.25]
  const rect = { left: 0, top: 0, width: 1000, height: 1000 };
  const center = clientToNormalized(500, 500, rect, 1920, 1080, 'contain');
  assert.deepEqual(center, { x: 0.5, y: 0.5 });

  // Clicking inside top letterbox bar clamps y to 0
  const topBar = clientToNormalized(250, 10, rect, 1920, 1080, 'contain');
  assert.deepEqual(topBar, { x: 0.25, y: 0 });

  assert.equal(mouseButtonName(0), 'left');
  assert.equal(mouseButtonName(1), 'middle');
  assert.equal(mouseButtonName(2), 'right');
  assert.equal(mouseButtonName(4), null);
});

test('mapKeyboardEventToInput maps named keys, combos, unicode chars, and skips pure modifiers', () => {
  assert.equal(
    mapKeyboardEventToInput({ key: 'Control', code: 'ControlLeft', ctrlKey: true, altKey: false, shiftKey: false, metaKey: false }),
    null,
  );
  assert.deepEqual(
    mapKeyboardEventToInput({ key: 'Enter', code: 'Enter', ctrlKey: false, altKey: false, shiftKey: false, metaKey: false }, 1),
    { type: 'key', key: 'enter', monitor: 1 },
  );
  assert.deepEqual(
    mapKeyboardEventToInput({ key: 'c', code: 'KeyC', ctrlKey: true, altKey: false, shiftKey: false, metaKey: false }),
    { type: 'key', key: 'c', modifiers: ['ctrl'] },
  );
  assert.deepEqual(
    mapKeyboardEventToInput({ key: 'F5', code: 'F5', ctrlKey: false, altKey: false, shiftKey: true, metaKey: false }),
    { type: 'key', key: 'f5', modifiers: ['shift'] },
  );
  assert.deepEqual(
    mapKeyboardEventToInput({ key: '你', code: '', ctrlKey: false, altKey: false, shiftKey: false, metaKey: false }),
    { type: 'char', text: '你' },
  );
  assert.equal(
    mapKeyboardEventToInput({ key: 'a', code: 'KeyA', ctrlKey: false, altKey: false, shiftKey: false, metaKey: false, isComposing: true }),
    null,
  );
});

test('DemoAgent.deleteSession removes archived/active sessions cleanly', async () => {
  const demo = new DemoAgent();
  const initial = demo.sessions();
  assert.ok(initial.length > 0);
  const target = initial[0].id;
  await demo.archiveSession(target);
  assert.equal(demo.sessions().find((s) => s.id === target)?.archived, true);
  await demo.deleteSession(target);
  assert.equal(demo.sessions().find((s) => s.id === target), undefined);
});
