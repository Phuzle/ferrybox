// Starts a server for a test on ports that were free a moment ago. Another
// program can take one before the server has it: then it is started again on
// new ones.
import { createServer } from "node:net";

const never = new Set([7319, 7320, 7419, 7420]); // a ferrybox of the user's
const taken = /address already in use|EADDRINUSE|Only one usage of each socket address/i;

/** n ports that nothing listens on now. */
export async function freePorts(n) {
  const open = [];
  const ports = [];
  while (ports.length < n) {
    const s = createServer();
    await new Promise((resolve, reject) => {
      s.once("error", reject);
      s.listen(0, "127.0.0.1", resolve);
    });
    open.push(s); // all stay open until the end, so that no port comes twice
    if (!never.has(s.address().port)) ports.push(s.address().port);
  }
  await Promise.all(open.map((s) => new Promise((r) => s.close(r))));
  return ports;
}

/**
 * configure(ports) writes the ports down, start() gives the child process (with
 * stderr as a pipe), and ready(ports) says whether it answers. The first try is
 * with ports, if there are any. Only a port that is taken is tried again, at
 * most `again` times. Gives the child and its ports.
 */
export async function serve({ ports, pick = () => freePorts(2), configure, start, ready, again = 3, wait = 20_000 }) {
  for (let left = again; ; left--) {
    ports ??= await pick();
    configure(ports);
    const child = start();
    let said = "";
    child.stderr.on("data", (b) => {
      process.stderr.write(b);
      said = (said + b).slice(-10_000);
    });
    let ended = "";
    child.once("error", (e) => (ended = `did not start: ${e.message}`));
    // "close" comes after the last of stderr, "exit" may not.
    const closed = new Promise((r) => {
      child.once("close", (code, signal) => {
        ended ||= `exited with ${code ?? signal}`;
        r(false);
      });
    });
    const pause = (ms) => new Promise((r) => setTimeout(r, ms, false));
    for (const end = Date.now() + wait; !ended && Date.now() < end; await pause(50)) {
      // Whoever has the port may accept a connection and never say a word.
      if ((await Promise.race([ready(ports).catch(() => false), closed, pause(2000)])) && !ended) return { child, ports };
    }
    if (!ended) {
      child.kill("SIGKILL");
      throw new Error(`the server did not answer in ${wait / 1000} s`);
    }
    if (left <= 0 || !taken.test(said)) throw new Error(`the server ${ended}`);
    console.log(`# a port was taken by another program (${ports.join(", ")}): once more with others`);
    ports = undefined;
  }
}
