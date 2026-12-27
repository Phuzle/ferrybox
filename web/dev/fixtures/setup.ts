// setup: servers in every state a server setup can be in (M4b; what each
// host does is in dev/setup.ts). vps1 is new and its run works.

import type { HostStatus } from "../../src/lib/api"
import type { RunStep, SetupRun } from "../../src/lib/server-setup"
import { lookFor, setLog } from "../setup"
import base, { hostList } from "./default"
import { day, iso, min, type FixtureFn } from "./types"

const fixture: FixtureFn = (now) => {
  const f = base(now)
  let line = 30
  const host = (
    name: string,
    hostname: string,
    user = "root",
    over: Partial<HostStatus> = {}
  ): HostStatus => ({
    name,
    source: "ferrybox",
    file: "/Users/you/.ssh/ferrybox/config",
    line: (line += 6),
    hostname,
    user,
    port: 22,
    identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub"],
    health: { state: "up", latency_ms: 41, checked_at: iso(now - 20_000) },
    ...over,
  })
  const hosts = [
    host("vps1", "203.0.113.41"),
    host("web-live", "203.0.113.42", "deploy"),
    host("old-centos", "203.0.113.43"),
    host("shared-box", "203.0.113.44", "maya"),
    host("guarded", "203.0.113.45"),
    host("flaky", "203.0.113.46"),
    host("far-away", "203.0.113.47"),
    host("badapt", "203.0.113.48"),
    host("busybox", "203.0.113.49", "admin"),
    host("mine", "203.0.113.50", "root", {
      source: "config",
      file: "/Users/you/.ssh/config",
      line: 40,
    }),
    host("changing", "203.0.113.52"),
    host("late-yes", "203.0.113.53"),
    host("new-key", "203.0.113.54"),
    host("untouched", "203.0.113.51"),
    host("small", "203.0.113.55"),
  ]
  const looked = (name: string, ago: number) =>
    lookFor(
      hosts.find((h) => h.name === name)!,
      now - ago
    )
  const at = now - 23 * day
  const step = (
    id: string,
    name: string,
    i: number,
    over: Partial<RunStep> = {}
  ): RunStep => {
    setLog("live1", id, `${name}: done\n`)
    return {
      id,
      name,
      state: "done",
      guarded: id === "firewall" || id === "sshd",
      started: iso(at + i * min),
      ended: iso(at + i * min + 34_000),
      ...over,
    }
  }
  const live: SetupRun = {
    id: "live1",
    host: "web-live",
    state: "done",
    guard_seconds: 90,
    stopping: false,
    started: iso(at),
    ended: iso(at + 6 * min),
    steps: [
      step("updates", "Updates", 0),
      step("user", "Login user", 1),
      step("firewall", "Firewall", 2),
      step("sshd", "SSH login", 3),
      step("auto-updates", "Automatic updates", 4),
      step("docker", "Docker", 5),
    ],
    after: {
      host_entry: "changed",
      lines:
        "User deploy\nIdentityFile ~/.ssh/ferrybox/pubkeys/5e1f0a2b3c4d.pub\nIdentitiesOnly yes",
    },
  }
  return {
    ...f,
    hosts: {
      ...f.hosts,
      hosts: [
        ...hosts,
        ...hostList(now).filter(
          (h) => h.name === "staging" || h.name === "github.com"
        ),
      ],
    },
    setups: {
      vps1: { look: looked("vps1", 2 * min), runs: [] },
      "web-live": { look: looked("web-live", 3 * min), runs: [live] },
      "old-centos": { look: looked("old-centos", 5 * min), runs: [] },
      "shared-box": { look: looked("shared-box", 5 * min), runs: [] },
      guarded: { look: looked("guarded", 5 * min), runs: [] },
      flaky: { look: looked("flaky", 5 * min), runs: [] },
      badapt: { look: looked("badapt", 5 * min), runs: [] },
      busybox: { look: looked("busybox", 5 * min), runs: [] },
      changing: { look: looked("changing", 5 * min), runs: [] },
      "late-yes": { look: looked("late-yes", 5 * min), runs: [] },
      mine: { look: looked("mine", 5 * min), runs: [] },
      small: { look: looked("small", 5 * min), runs: [] },
    },
  }
}

export default fixture
