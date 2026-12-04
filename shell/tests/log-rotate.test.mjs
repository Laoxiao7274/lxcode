import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync, readFileSync, existsSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { rotateLogIfNeeded } from "../src/log-rotate.ts";

describe("rotateLogIfNeeded", () => {
  it("does not rotate when missing or below maxBytes", () => {
    const dir = mkdtempSync(join(tmpdir(), "lxcode-log-rot-"));
    try {
      const logPath = join(dir, "backend.log");
      assert.equal(rotateLogIfNeeded(logPath, 100, 3), false);
      writeFileSync(logPath, "hello");
      assert.equal(rotateLogIfNeeded(logPath, 100, 3), false);
      assert.equal(existsSync(`${logPath}.1`), false);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it("rotates up to maxBackups and drops oldest", () => {
    const dir = mkdtempSync(join(tmpdir(), "lxcode-log-rot-"));
    try {
      const logPath = join(dir, "backend.log");
      for (let i = 1; i <= 4; i++) {
        writeFileSync(logPath, `run-${i}-` + "x".repeat(60));
        assert.equal(rotateLogIfNeeded(logPath, 50, 2), true);
      }
      assert.equal(existsSync(logPath), false);
      assert.ok(readFileSync(`${logPath}.1`, "utf8").startsWith("run-4-"));
      assert.ok(readFileSync(`${logPath}.2`, "utf8").startsWith("run-3-"));
      assert.equal(existsSync(`${logPath}.3`), false);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });
});
