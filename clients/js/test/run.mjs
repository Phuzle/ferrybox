// Runs every unit test file (not the end-to-end test, which needs Go).
import { run } from "./harness.mjs";

const files = ["./vectors.test.mjs", "./unit.test.mjs", "./outbox.test.mjs", "./command.test.mjs", "./dumps.test.mjs", "./cjs.test.mjs", "./serve.test.mjs"];
let failed = 0;
for (const f of files) {
  try {
    await import(f);
  } catch (e) {
    if (e?.code === "ERR_MODULE_NOT_FOUND" && String(e.message).includes(f.slice(2))) continue;
    throw e;
  }
  console.log(`# ${f.slice(2)}`);
  failed += await run();
}
process.exit(failed ? 1 : 0);
