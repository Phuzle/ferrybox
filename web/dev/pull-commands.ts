// The commands the dashboard's forms give to copy, as JSON, for
// TestDashboardCommands (cmd/ferrybox): it runs them in a shell and
// compares what is saved with `sources`.

const { loginProblem, noLogin, pullCommands } = await import("../src/lib/pulls")

const what = "/srv/it's a $(touch x) `y` \"z\" \\ ü;&|*"
const commands = [
  pullCommands.addConnection("vps", "web-1"),
  pullCommands.addConnection("here", ""),
  pullCommands.setApp({ app: "shop", connection: "here", runtime: "docker", target: "shop_web.1", node: "" }),
  pullCommands.setApp({ app: "shop", connection: "vps", runtime: "systemd", target: "shop@1.service", node: "" }),
  pullCommands.setApp({ app: "shop", connection: "vps", runtime: "pm2", target: "shop", node: "" }),
  pullCommands.setApp({ app: "shop", connection: "here", runtime: "host", target: "", node: "/opt/my node/bin/node" }),
  pullCommands.setJob({
    app: "shop",
    job: "data",
    sources: [
      { kind: "folder", name: "files", what },
      { kind: "folder", name: "home", what: "~/uploads" },
      { kind: "file", name: "env", what: "/srv/a=b" },
      { kind: "sqlite", name: "db", what: "/srv/app.db" },
      { kind: "postgres", name: "main", what: "shop" },
      { kind: "mysql", name: "old", what: "shop old" },
      { kind: "mongodb", name: "events", what: "" },
      { kind: "redis", name: "cache", what: "" },
    ],
    login: { container: "db", host: "10.0.0.5", port: "05433", user: "backup", passwordEnv: "PGPASSWORD" },
    maxSize: "200G",
  }),
  pullCommands.setJob({ app: "shop", job: "small", sources: [{ kind: "folder", name: "files", what: "/srv" }], login: noLogin, maxSize: "" }),
  pullCommands.setSchedule("shop", "data", { kind: "hours", hours: 6, alertAfter: 0 }),
  pullCommands.setSchedule("shop", "data", { kind: "daily", at: "03:00", alertAfter: -1 }),
  pullCommands.setSchedule("shop", "data", { kind: "weekly", at: "23:30", weekday: "sun", alertAfter: 200 * 3600 }),
  pullCommands.removeJob("shop", "small"),
]
const undo = [pullCommands.removeJob("shop", "data"), pullCommands.removeApp("shop"), pullCommands.removeConnection("here"), pullCommands.removeConnection("vps")]
// Logins the form takes or refuses: the daemon must say the same.
const values = ["backup", "backup_user-1.x", "10.0.0.5", "db.internal", "fd00::5", "a:b", "a@b", "backup:s3cret@tcp(10.0.0.5:3306)", "postgres://h", "password=x", "-x", "a b"]
const logins = (["user", "host"] as const).flatMap((k) =>
  values.map((v) => {
    const login = { ...noLogin, [k]: v }
    const command = pullCommands.setJob({ app: "shop", job: "data", sources: [{ kind: "mysql", name: "main", what: "shop" }], login, maxSize: "" })
    return { command, refused: !!loginProblem(login) }
  })
)
console.log(JSON.stringify({ commands, logins, undo, what }))

export {}
