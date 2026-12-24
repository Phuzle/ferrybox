import { expect, test } from "bun:test"

import { needsSummary, unreadText, type NeedPart } from "../src/lib/needs"

const part = (name: string, read: boolean, failed = false): NeedPart => ({ name, read, failed })

test("nothing urgent is said only once all is read", () => {
  expect(needsSummary([], [part("hosts", true), part("backups", false)]).words).toBe("Reading the rest")
  expect(needsSummary([], [part("hosts", true), part("backups", false, true)]).words).toBe("Not all could be read")
  // One that was read before and failed now still counts as read.
  expect(needsSummary([], [part("hosts", true, true)]).words).toBe("Nothing urgent")
  expect(needsSummary([{ level: "warning" }, { level: "error" }], [part("hosts", false)])).toEqual({ tone: "bad", words: "1 urgent" })
  expect(needsSummary([{ level: "warning" }], []).words).toBe("1 to look at")
  expect(unreadText([part("hosts", false, true), part("backups", false, true)])).toBe("Hosts and backups could not be read, so they are not checked here.")
})
