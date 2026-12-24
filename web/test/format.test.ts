import { expect, test } from "bun:test"

import { clockText, dateTime } from "../src/lib/format"

test("times are 24-hour, whatever the browser's language", () => {
  const at = new Date(2026, 11, 23, 21, 0, 5).toISOString()
  expect(dateTime(at)).toBe("Dec 23, 2026, 21:00")
  expect(clockText(at, true)).toBe("21:00:05")
  expect(clockText(new Date(2026, 11, 23, 0, 5).toISOString())).toBe("00:05")
})
