// The redesign's mockup (T-93) on one command: the mock API and the web
// server, together.
//
//	PORT=7610 bun dev/mockup.ts      # the page; the mock API is on PORT + 1
//
// The example data's times are relative to when the mock read it, so it is
// read again every 30 minutes: "ends in 40 min" stays true for as long as
// this runs. Nothing here runs ferrybox, ssh or aws.

const port = Number(Bun.env.PORT ?? 7610)
const api = port + 1
const env = { ...Bun.env, MOCK_PORT: String(api), MOCK_FIXTURE: "mockup-busy", FERRYBOX_API: `http://127.0.0.1:${api}` }
const web = new URL("..", import.meta.url).pathname

const start = (...command: string[]) => Bun.spawn(command, { cwd: web, env, stdout: "inherit", stderr: "inherit" })

// The web server first: alm links the first port that listens.
const children = [start("bun", "node_modules/vite/bin/vite.js", "--config", "vite.mockup.config.ts", "--host", "127.0.0.1", "--port", String(port), "--strictPort")]
for (let i = 0; i < 100; i++) {
  if (await fetch(`http://127.0.0.1:${port}/favicon.svg`).then((r) => r.ok, () => false)) break
  await new Promise((r) => setTimeout(r, 100))
}
// alm looks twice a second.
await new Promise((r) => setTimeout(r, 1500))
children.push(start("bun", "dev/mock.ts"))

setInterval(() => void fetch(`http://127.0.0.1:${api}/__mock/reset?all=1`, { method: "POST" }).catch(() => {}), 30 * 60_000)

const stop = () => children.forEach((c) => c.kill())
process.on("SIGTERM", stop)
process.on("SIGINT", stop)
// One without the other is no use: end both, and say so with the exit code.
const code = await Promise.race(children.map((c) => c.exited))
stop()
process.exit(code || 1)
