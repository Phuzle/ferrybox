// Runs as `node -e` (or `bun -e`) on the server: takes one JSON line and the
// client's code from stdin, checks the code's hash and runs it. The rest of
// stdin is the client's. Nothing here is secret: `ps` shows this text.
const i = process.stdin, o = process.stdout;
let b = Buffer.alloc(0), h;
const f = () => {
  let c;
  while ((c = i.read())) b = Buffer.concat([b, c]);
  if (!h) {
    const n = b.indexOf(10);
    if (n < 0) return;
    h = JSON.parse(b.subarray(0, n));
    b = b.subarray(n + 1);
  }
  if (b.length < h.size) return;
  i.removeListener("readable", f);
  const s = b.subarray(0, h.size), r = b.subarray(h.size);
  if (require("crypto").createHash("sha256").update(s).digest("hex") !== h.sha256) {
    console.error("the client was damaged on its way here");
    process.exit(70);
  }
  if (r.length) i.unshift(r);
  const m = new (require("module"))("ferrybox-pull");
  m.paths = [];
  m._compile(s.toString(), "ferrybox-pull.js");
  m.exports.run(h.config, i, o);
};
if (parseInt(process.versions.node) < 20) {
  o.write("FBX:old " + process.versions.node + "\n");
} else {
  i.on("readable", f);
  i.on("end", () => h || process.exit(75));
  o.write("FBX:ready\n");
  f();
}
