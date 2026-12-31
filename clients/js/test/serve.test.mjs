import { spawn } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { deepEqual, equal, rejects, test } from "./harness.mjs";
import { freePorts, serve } from "./serve.mjs";
import { tempDir } from "./util.mjs";

const dir = tempDir();
const config = join(dir, "ports.json");
const program = join(dir, "server.mjs");
// Like ferrybox: it reads its ports from a file, and ends if it cannot have one.
writeFileSync(
  program,
  `import { readFileSync } from "node:fs";
import { createServer } from "node:http";
if (process.argv[3]) { console.error(process.argv[3]); process.exit(1); }
for (const p of JSON.parse(readFileSync(process.argv[2], "utf8"))) {
  createServer((_, res) => res.end("here")).on("error", () => {
    console.error("listen tcp 127.0.0.1:" + p + ": bind: address already in use");
    process.exit(1);
  }).listen(p, "127.0.0.1");
}
`,
);

function rig(says) {
  const g = { starts: 0 };
  g.with = {
    configure: (ports) => writeFileSync(config, JSON.stringify(ports)),
    start: () => {
      g.starts++;
      return spawn(process.execPath, says ? [program, config, says] : [program, config], { stdio: ["ignore", "inherit", "pipe"] });
    },
    ready: async (ports) => (await (await fetch(`http://127.0.0.1:${ports[1]}/`)).text()) === "here",
  };
  return g;
}

// A port that another program has, which takes connections and says nothing.
async function lost(t) {
  const open = [];
  const s = createServer((c) => open.push(c.on("error", () => {})));
  await new Promise((r) => s.listen(0, "127.0.0.1", r));
  try {
    return await t(s.address().port);
  } finally {
    for (const c of open) c.destroy();
    await new Promise((r) => s.close(r));
  }
}

test("serve: a port that was taken meanwhile, then others", () =>
  lost(async (port) => {
    const g = rig();
    const [other] = await freePorts(1);
    const picks = [[other, port], [port, other]];
    const { child, ports } = await serve({ ...g.with, pick: async () => picks.shift() ?? freePorts(2) });
    child.kill("SIGKILL");
    equal(g.starts, 3);
    equal(ports.includes(port), false);
    deepEqual(JSON.parse(readFileSync(config, "utf8")), ports);
  }));

test("serve: the ports from before come first", async () => {
  const g = rig();
  const before = await freePorts(2);
  const { child, ports } = await serve({ ...g.with, ports: before });
  child.kill("SIGKILL");
  deepEqual([g.starts, ports], [1, before]);
});

test("serve: it gives up, and never tries again after another end", async () => {
  const g = rig();
  await lost((port) => rejects(serve({ ...g.with, pick: async () => [port, port] }), /exited with 1/));
  equal(g.starts, 4);
  const h = rig("the database is damaged");
  await rejects(serve(h.with), /exited with 1/);
  equal(h.starts, 1);
});
