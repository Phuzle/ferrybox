import { mkdtempSync, rmSync, realpathSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const dirs = [];
/** A new temporary folder, removed when the process exits. Short, for unix sockets. */
export function tempDir(prefix = "fbjs-") {
  const base = process.platform === "win32" ? tmpdir() : "/tmp";
  const d = realpathSync(mkdtempSync(join(base, prefix)));
  dirs.push(d);
  return d;
}
process.on("exit", () => {
  if (process.env.KEEP_TEMP) return;
  for (const d of dirs) rmSync(d, { recursive: true, force: true });
});
