import { expect, test } from "bun:test"

import { busy } from "../dev/fixtures/mockup"
import { appOut } from "../dev/sync"
import { exampleStorage } from "../src/mockup/proposed/model"

const now = new Date(2026, 11, 23, 12).getTime()

test("every page has the same sizes: the backups, the trend and the forecast", () => {
  const f = busy(now)
  const said = f.sync!.apps.map((a) => [a.name, appOut(f.sync!, a.name).storedBytes] as const)
  const forecast = exampleStorage(now)
  expect(forecast.apps.length).toBe(said.length)
  for (const [name, bytes] of said) {
    const there = forecast.apps.find((a) => a.app === name)!
    expect(Math.abs(there.bytes - bytes) / bytes).toBeLessThan(0.001)
    expect(f.mockupHistory!.storage!.apps[name].at(-1)).toBe(there.bytes)
  }
})

test("a server's last measured answer is the one its row has", () => {
  const f = busy(now)
  for (const h of f.hosts.hosts) if (h.health.latency_ms !== undefined) expect(f.mockupHistory!.hosts[h.name].day.at(-1)).toBe(h.health.latency_ms)
})
