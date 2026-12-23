import { WaitingPrompts } from "@/pages/keys"
import type { KeyDetail, KeyLocation } from "@/lib/keys-api"

import { span, type Tone, type World } from "./world"

export const keyPlace: Record<KeyLocation, string> = { store: "In the Keychain", file: "In a file", "security-key": "On a security key", "public-only": "Only its public half" }

/** keyAge asks for a look after a year; nothing breaks at that age. */
export function keyAge(k: Pick<KeyDetail, "created">, now: number): { tone: Tone; words: string } {
  const age = now - Date.parse(k.created)
  return { tone: age > 365 * 86_400_000 ? "warn" : "ok", words: `${span(age)} old` }
}

/** KeyPrompts is where ssh's waiting questions are answered. */
export function KeyPrompts({ w }: { w: World }) {
  if (!w.prompts.data?.prompts.length) return null
  return <WaitingPrompts prompts={w.prompts} />
}
