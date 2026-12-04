// 连续同文件 read_file 归并与行号区间摘要单测。
import test from "node:test";
import assert from "node:assert/strict";
import { formatReadRange, parseReadFileArgs, prettyCmdline, shortArgs } from "../src/components/thread/helpers.ts";
import { groupReadFileBlocks } from "../src/components/thread/blocks/read-group.ts";

function readBlock(uid, path, offset, limit) {
  const args = { path };
  if (offset !== undefined) args.offset = offset;
  if (limit !== undefined) args.limit = limit;
  return {
    uid,
    kind: "tool",
    id: `call-${uid}`,
    name: "read_file",
    arguments: JSON.stringify(args),
    result: "1→ok",
  };
}

test("formatReadRange 与 shortArgs：read_file 显示精确行号区间", () => {
  assert.equal(formatReadRange(undefined, undefined), "");
  assert.equal(formatReadRange(1, 800), "L1-800");
  assert.equal(formatReadRange(801, 400), "L801-1200");
  assert.equal(formatReadRange(601, undefined), "L601+");
  assert.equal(formatReadRange(undefined, 200), "L1-200");

  assert.equal(
    shortArgs({ name: "read_file", arguments: JSON.stringify({ path: "src/App.tsx", offset: 601, limit: 600 }) }),
    "src/App.tsx · L601-1200",
  );
  assert.equal(
    shortArgs({ name: "read_file", arguments: JSON.stringify({ path: "src/App.tsx" }) }),
    "src/App.tsx",
  );
  assert.equal(
    prettyCmdline("read_file", JSON.stringify({ path: "src/App.tsx", offset: 1, limit: 800 })),
    "cat src/App.tsx (L1-800)",
  );
});

test("parseReadFileArgs：非法 JSON 或空 path 返回 null", () => {
  assert.equal(parseReadFileArgs("not-json"), null);
  assert.equal(parseReadFileArgs(JSON.stringify({ path: "  " })), null);
  assert.deepEqual(
    parseReadFileArgs(JSON.stringify({ path: "a.go", offset: 10, limit: 50 })),
    { path: "a.go", offset: 10, limit: 50 },
  );
});

test("groupReadFileBlocks：相邻同文件 read_file 自动归并，不同文件或被其他块打断则保持独立", () => {
  const blocks = [
    { uid: 1, kind: "user", text: "看下 App.tsx" },
    readBlock(2, "src/App.tsx", 1, 800),
    readBlock(3, "./src\\App.tsx", 801, 800),
    readBlock(4, "src/App.tsx", 1601, 200),
    readBlock(5, "src/Other.tsx", 1, 100),
    { uid: 6, kind: "tool", id: "call-6", name: "search", arguments: JSON.stringify({ pattern: "foo" }), result: "hit" },
    readBlock(7, "src/App.tsx", 1, 100),
  ];
  const grouped = groupReadFileBlocks(blocks);
  assert.equal(grouped.length, 5);
  assert.equal(grouped[0].kind, "block");
  assert.equal(grouped[1].kind, "readGroup");
  assert.equal(grouped[1].path, "src/App.tsx");
  assert.equal(grouped[1].blocks.length, 3);
  assert.equal(grouped[2].kind, "block");
  assert.equal(grouped[2].block.uid, 5);
  assert.equal(grouped[3].kind, "block");
  assert.equal(grouped[3].block.uid, 6);
  assert.equal(grouped[4].kind, "block");
  assert.equal(grouped[4].block.uid, 7);
});
