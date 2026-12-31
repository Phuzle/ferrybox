import { expect, test } from "bun:test"
import type { Domain, Plan } from "../src/pages/apps/api"
import { planSteps } from "../src/pages/apps/plan-view"
import { domainTone, domainWord } from "../src/pages/apps/words"

// The daemon's real answer (TestRev116RefusedPlan): a refused plan.
const refused = JSON.parse(`{"app":"two","environment":"production","host":"app-1","from":0,"to":null,"services":null,"room":{"disk_free":0,"disk_needed":0,"memory_free":0,"memory_needed":0},"rehearsal":false,"gap":false,"refused":"That name is in use."}`) as Plan
test("a refused plan can be drawn", () => {
  expect(() => planSteps(refused)).not.toThrow()
})
test("a domain whose ports are closed is not ok", () => {
  const d = { name: "a.example.com", service: "web", dns: { state: "no_ports", want: { name: "a.example.com", type: "A", values: ["192.0.2.1"], ttl: 300 }, ports: false, checked: "2026-12-29T00:00:00Z" } } as unknown as Domain
  console.log(domainTone(d), domainWord(d))
  expect(domainTone(d)).not.toBe("ok")
})
