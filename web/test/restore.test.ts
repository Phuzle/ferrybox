import { describe, expect, test } from "bun:test"

import { lastGoodBefore, loadSteps, localInput } from "@/lib/restore"

describe("which backup", () => {
  const list = [
    { tag: "c", committed: "2026-12-03T00:00:00Z", damaged: false },
    { tag: "b", committed: "2026-12-02T00:00:00Z", damaged: true },
    { tag: "a", committed: "2026-12-01T00:00:00Z", damaged: false },
  ]
  test("the newest good one that is old enough", () => {
    expect(lastGoodBefore(list, Date.parse("2026-12-03T00:00:00Z"))?.tag).toBe("c")
    expect(lastGoodBefore(list, Date.parse("2026-12-02T12:00:00Z"))?.tag).toBe("a")
    expect(lastGoodBefore(list, Date.parse("2026-11-30T00:00:00Z"))).toBeUndefined()
  })
  test("a field's value is read back as the same minute", () => {
    const at = Date.parse("2026-12-03T10:20:00Z")
    expect(Date.parse(localInput(at))).toBe(at)
  })
})

describe("loading a dump", () => {
  test("into a new database, as docs/site/sync/databases.md says", () => {
    expect(loadSteps("postgres", "/tmp/x/", "main/shop.sql")).toEqual(["createdb shop_restored", "psql -X -v ON_ERROR_STOP=1 -1 -d shop_restored -f /tmp/x/main/shop.sql"])
    expect(loadSteps("mysql", "/tmp/x", "main/shop.sql")[1]).toBe("mysql shop_restored < /tmp/x/main/shop.sql")
    expect(loadSteps("mongodb", "/tmp/x", "main/shop.archive")).toEqual(["mongorestore --archive=/tmp/x/main/shop.archive --nsFrom='shop.*' --nsTo='shop_restored.*'"])
    expect(loadSteps("sqlite", "/tmp/x", "db/data.db")).toEqual(["sqlite3 /tmp/x/db/data.db .tables"])
  })
  test("a name from the backup stays one word, and never becomes a command", () => {
    expect(loadSteps("postgres", "/tmp/x", "main/a'; rm -rf ~;.sql")).toEqual(["createdb restored", `psql -X -v ON_ERROR_STOP=1 -1 -d restored -f '/tmp/x/main/a'\\''; rm -rf ~;.sql'`])
    expect(loadSteps("sqlite", "/tmp/x", "db/a\nb.db")).toEqual([])
    expect(loadSteps("redis", "/tmp/x", "cache/dump.rdb")).toEqual([])
  })
})
