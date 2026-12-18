// A small test runner that works the same under Node 20, Node 22 and bun.
const tests = [];
export function test(name, fn) {
  tests.push({ name, fn });
}
export class AssertionError extends Error {}
export function assert(cond, msg = "assertion failed") {
  if (!cond) throw new AssertionError(msg);
}
export function equal(a, b, msg) {
  if (a !== b) throw new AssertionError(`${msg ?? "not equal"}: ${JSON.stringify(a)} !== ${JSON.stringify(b)}`);
}
export function deepEqual(a, b, msg) {
  const ja = JSON.stringify(a), jb = JSON.stringify(b);
  if (ja !== jb) throw new AssertionError(`${msg ?? "not equal"}:\n  ${ja.slice(0, 400)}\n  ${jb.slice(0, 400)}`);
}
export async function rejects(p, match, msg) {
  try {
    await (typeof p === "function" ? p() : p);
  } catch (e) {
    if (match && !String(e?.message ?? e).match(match)) throw new AssertionError(`${msg ?? "wrong error"}: ${e?.message ?? e}`);
    return e;
  }
  throw new AssertionError(`${msg ?? "did not throw"}`);
}
export async function run(filter = process.env.TEST_FILTER) {
  const runtime = typeof Bun !== "undefined" ? `bun ${Bun.version}` : `node ${process.version}`;
  let failed = 0, ran = 0;
  for (const t of tests) {
    if (filter && !t.name.includes(filter)) continue;
    ran++;
    const start = Date.now();
    if (process.env.E2E_VERBOSE) console.log(`run  ${t.name}`);
    try {
      await t.fn();
      console.log(`ok   ${t.name} (${Date.now() - start} ms)`);
    } catch (e) {
      failed++;
      console.log(`FAIL ${t.name}\n     ${(e?.stack ?? String(e)).split("\n").slice(0, 6).join("\n     ")}`);
    }
  }
  tests.length = 0;
  console.log(`${failed ? "FAIL" : "PASS"} ${ran - failed}/${ran} on ${runtime}`);
  return failed;
}
