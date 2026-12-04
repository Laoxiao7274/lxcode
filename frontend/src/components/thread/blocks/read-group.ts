// 连续同文件 read_file 块归并纯函数：
// 当模型对同一文件连续分段读取（如 L1-800、L801-1600）时，将相邻同路径的 read_file
// 归并为一个紧凑折叠项，避免时间线被连续多行相同文件名的「读文件」刷屏；
// 单次读取或跨不同文件读取保持独立原样。
import type { ThreadBlock } from "../../../shared/store";
import { parseReadFileArgs } from "../helpers";

export type ReadToolBlock = Extract<ThreadBlock, { kind: "tool" }>;

export type GroupedThreadItem =
  | { kind: "block"; block: ThreadBlock }
  | { kind: "readGroup"; key: number; path: string; blocks: ReadToolBlock[] };

function normalizeReadPathKey(p: string): string {
  return p.trim().replace(/\\/g, "/").replace(/^\.\//, "");
}

function readFilePathOf(block: ThreadBlock): string | null {
  if (block.kind !== "tool" || block.name !== "read_file") return null;
  const meta = parseReadFileArgs(block.arguments);
  return meta?.path ?? null;
}

export function groupReadFileBlocks(blocks: readonly ThreadBlock[]): GroupedThreadItem[] {
  const out: GroupedThreadItem[] = [];
  let i = 0;
  while (i < blocks.length) {
    const cur = blocks[i];
    const path = readFilePathOf(cur);
    if (!path) {
      out.push({ kind: "block", block: cur });
      i += 1;
      continue;
    }
    const norm = normalizeReadPathKey(path);
    const run: ReadToolBlock[] = [cur as ReadToolBlock];
    let j = i + 1;
    while (j < blocks.length) {
      const nextPath = readFilePathOf(blocks[j]);
      if (!nextPath || normalizeReadPathKey(nextPath) !== norm) break;
      run.push(blocks[j] as ReadToolBlock);
      j += 1;
    }
    if (run.length >= 2) {
      out.push({ kind: "readGroup", key: run[0].uid, path, blocks: run });
    } else {
      out.push({ kind: "block", block: cur });
    }
    i = j;
  }
  return out;
}
