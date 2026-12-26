import type { HistoryRange } from "@/lib/docker-api"

export const ranges: { id: HistoryRange; name: string; words: string }[] = [
  { id: "1h", name: "1 h", words: "last hour" },
  { id: "24h", name: "24 h", words: "last 24 hours" },
  { id: "7d", name: "7 d", words: "last 7 days" },
  { id: "30d", name: "30 d", words: "last 30 days" },
  { id: "1y", name: "1 y", words: "last year" },
]

// A long range has a new point once in minutes or hours.
export const historyPoll = (r: HistoryRange) => (r === "1h" ? 15_000 : 60_000)
