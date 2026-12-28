// The Apps mockup (T-109) on one command: the mock API and the web server,
// together. The Apps pages use made-up data in the page itself; the mock API
// only serves the rest of the dashboard (hosts, Docker) around them.
//
//	PORT=7631 bun dev/apps-mockup.ts      # the page; the mock API is on PORT + 1
//
// Nothing here runs ferrybox, ssh or aws.

const port = Number(Bun.env.PORT ?? 7631)
const api = port + 1
const env = {
  ...Bun.env,
  MOCK_PORT: String(api),
  MOCK_FIXTURE: "servers",
  FERRYBOX_API: `http://127.0.0.1:${api}`,
}
const web = new URL("..", import.meta.url).pathname

const start = (...command: string[]) =>
  Bun.spawn(command, { cwd: web, env, stdout: "inherit", stderr: "inherit" })

// The web server first: alm links the first port that listens.
const children = [
  start(
    "bun",
    "node_modules/vite/bin/vite.js",
    "--host",
    "127.0.0.1",
    "--port",
    String(port),
    "--strictPort"
  ),
]
for (let i = 0; i < 100; i++) {
  if (
    await fetch(`http://127.0.0.1:${port}/favicon.svg`).then(
      (r) => r.ok,
      () => false
    )
  )
    break
  await new Promise((r) => setTimeout(r, 100))
}
await new Promise((r) => setTimeout(r, 1500))
children.push(start("bun", "dev/mock.ts"))

const stop = () => children.forEach((c) => c.kill())
process.on("SIGTERM", stop)
process.on("SIGINT", stop)
const code = await Promise.race(children.map((c) => c.exited))
stop()
process.exit(code || 1)
