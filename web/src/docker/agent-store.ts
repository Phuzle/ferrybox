// What agents such as Claude may do with Docker, in the mockup.

import { remember } from "@/docker/alert-store"
import { ago, DAY, GB, HOUR, MIN } from "@/docker/data"
import { dockerState, setDocker, showDemo, type Demo } from "@/docker/store"
import type { Tone } from "@/lib/tone"

export type Request = {
  id: string
  what: string
  who: string
  at: number
  // In the agent's own words: never more than a quote.
  reason: string
  effects: string[]
  stops?: boolean // it stops containers
  when: Demo[] // the mockup's states that have it
  run: () => void
}
export const requests = remember<Request[]>([
  {
    id: "limit",
    what: "Set a memory limit of 7 GB on analytics-clickhouse",
    who: "Claude Code, session in analytics",
    at: ago(3 * MIN),
    reason: "It has no limit and keeps growing",
    effects: ["Now it has no limit and uses 5.6 GB.", "Nothing restarts.", "If it ever needs more than 7 GB, it is ended and starts again. Other containers are safe."],
    when: ["normal"],
    run: () => setDocker({ containers: dockerState().containers.map((c) => (c.name === "analytics-clickhouse" ? { ...c, memLimit: 7 * GB } : c)) }),
  },
  {
    id: "resize",
    what: "Give Docker 18 GB of memory instead of 16 GB",
    who: "Claude Code, session in shop",
    at: ago(8 * MIN),
    reason: "The tests start three databases at once",
    effects: ["Docker restarts. All running containers stop for about a minute, databases too, then start again.", "This Mac keeps 6 GB of its 24 GB for everything else."],
    stops: true,
    when: ["normal"],
    run: () => setDocker({ vm: { ...dockerState().vm, memory: 18 * GB } }),
  },
  {
    id: "repair",
    what: "Restart Docker to repair the connection",
    who: "Claude Code, session in shop",
    at: ago(MIN),
    reason: "The gentle fix did not help",
    effects: ["All running containers stop for about a minute, databases too.", "ferrybox starts the same ones again and checks them."],
    stops: true,
    when: ["unreachable"],
    run: () => showDemo("normal"),
  },
])

export type Said = "looked" | "done" | "approved" | "refused"
export const saids: Record<Said, [Tone, string]> = {
  looked: ["ok", "Looked"],
  done: ["ok", "Done"],
  approved: ["ok", "Approved by you"],
  refused: ["idle", "Refused by you"],
}
export type Entry = { id: string; at: number; who: string; text: string; said: Said; href?: string }
export const entries = remember<Entry[]>([
  { id: "e1", at: ago(4 * MIN), who: "Claude Code, session in analytics", text: "Read the memory history of analytics-clickhouse", said: "looked", href: "/docker/containers/analytics-clickhouse" },
  { id: "e2", at: ago(9 * MIN), who: "Claude Code, session in shop", text: "Read the log of shop-worker", said: "looked", href: "/docker/containers/shop-worker" },
  { id: "e3", at: ago(36 * MIN), who: "Claude Code, session in shop", text: "Held off restarts of Docker for 1 h", said: "approved", href: "/docker/rules/repair" },
  { id: "e4", at: ago(5 * HOUR), who: "Claude Code, session in shop", text: "Started test-mongo-1", said: "approved", href: "/docker/containers/test-mongo-1" },
  { id: "e5", at: ago(DAY + HOUR), who: "Claude Desktop", text: "Read what happened when Docker ran out of memory", said: "looked", href: "/docker/alerts/i1" },
  { id: "e6", at: ago(DAY + 3 * HOUR), who: "Claude Code, session in shop", text: "Remove unused volumes", said: "refused", href: "/docker/cleanup" },
  { id: "e7", at: ago(2 * DAY + 4 * HOUR), who: "Claude Code, session in docs", text: "Listed all containers", said: "looked", href: "/docker/containers" },
])
export function note(text: string, who: string, said: Said, href?: string) {
  entries.set((l) => [{ id: `e${Date.now()}`, at: Date.now(), who, text, said, href }, ...l])
}

export const levels = remember({ look: true, act: false })

export type Agent = { id: string; name: string; how: string; last: number }
export const agents = remember<Agent[]>([
  { id: "code", name: "Claude Code", how: "3 sessions: shop, analytics, docs", last: ago(3 * MIN) },
  { id: "desktop", name: "Claude Desktop", how: "On this Mac", last: ago(DAY + HOUR) },
])

export const inFile = remember(false)
export const connectCommand = "claude mcp add ferrybox -- ferrybox docker mcp"

// Example text: the section that is there, and the one that takes its place.
export const oldSection = `# Docker on this Mac (Colima)

- Never run \`colima start\` or \`colima restart\`.
  Use \`docker-vm start\` or \`docker-vm restart\`.
- If Docker can't be reached, run \`docker-vm status\` first.
- A restart stops every container, so ask the user before.`
export const newSection = `<!-- ferrybox:docker:start -->
# Docker on this Mac (ferrybox)

- If Docker can't be reached, run \`ferrybox docker diagnose\` first.
  \`colima status\` can say "running" while the connection is dead,
  and containers may still be running.
- Never run \`colima start\`, \`stop\` or \`restart\`.
  Use \`ferrybox docker start\` or \`ferrybox docker repair\`.
- A repair or resize can stop every container, including those of
  other sessions. ferrybox asks the user; don't work around it.
- Before long work that needs Docker, run
  \`ferrybox docker hold --for 30m --reason "..."\`,
  and release it when done.
- Before starting many containers, check free memory with
  \`ferrybox docker status\`. Stop the test containers you started.
<!-- ferrybox:docker:end -->`
