// The daemon runs the same guard and dump scripts, from generated files.
import { outOfDate } from "../scripts/gen-dumps.mjs";
import { deepEqual, test } from "./harness.mjs";

test("the files generated for the daemon are up to date", async () => {
  deepEqual(await outOfDate(), [], "run: node scripts/gen-dumps.mjs");
});
