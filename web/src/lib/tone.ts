// Tone is what a state's colour means (dashboard convention 12): it works,
// it needs a look, it is broken, or it is off or not known.
export type Tone = "ok" | "warn" | "bad" | "idle"

const order: Tone[] = ["bad", "warn", "ok", "idle"]

// worstTone is the one that matters most; idle when there is none.
export const worstTone = (tones: Tone[]): Tone => order.find((t) => tones.includes(t)) ?? "idle"

// byTone sorts trouble first and what is off last.
export const byTone = (a: Tone, b: Tone) => order.indexOf(a) - order.indexOf(b)

// folded is how much of a long list shows at first (convention 15): list has
// trouble first, and everything that is not healthy always shows, with
// healthy ones up to most in all. rest is how many are left out, all healthy.
export function folded<T>(list: T[], healthy: (x: T) => boolean, open: boolean, most = 12): { shown: T[]; rest: number } {
  if (open || list.length <= most + 3) return { shown: list, rest: 0 }
  const show = Math.max(most, list.filter((x) => !healthy(x)).length)
  const shown = [...list.filter((x) => !healthy(x)), ...list.filter(healthy)].slice(0, show)
  return { shown, rest: list.length - shown.length }
}
