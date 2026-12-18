// The CommonJS build loads and matches the ESM one.
import { createRequire } from "node:module";
import * as esm from "../dist/index.mjs";
import { test, equal, deepEqual } from "./harness.mjs";

test("require() gets the same API", () => {
  const cjs = createRequire(import.meta.url)("../dist/index.cjs");
  deepEqual(Object.keys(cjs).sort(), Object.keys(esm).sort());
  equal(typeof cjs.Ferry, "function");
  equal(cjs.canonical({ b: 1, a: "x" }), '{"a":"x","b":1}');
});
