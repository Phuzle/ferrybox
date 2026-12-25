// Commands to copy. How this ferrybox is called in a terminal is the
// daemon's to say: on a development build, or in another workspace,
// "ferrybox" on PATH is the installed one and reaches the wrong daemon.

import type { Status } from "@/lib/api"
import { releaseNamespace } from "@/lib/namespace"
import { queryCache, type QueryCache } from "@/lib/query"

// program is the start of a command that reaches this daemon: "ferrybox",
// "~/ferrybox-dev/bin/ferrybox", "FERRYBOX_WORKSPACE=/x ~/bin/ferrybox".
// It is shell text, quoted already: never put it through shellWord. Call it
// when rendering, not on import: it is known once the status is.
export function program(cache: QueryCache = queryCache): string {
  return cache.state<Status>("/v1/status").data?.program || releaseNamespace
}

// programLine is the whole command. args is shell text too: a word that is
// not ours (a name, a path) goes through shellWord first.
export const programLine = (args: string, cache?: QueryCache) => `${program(cache)} ${args}`

// shellWord quotes w for sh, bash and zsh unless every character of it is
// plain. "~" is quoted too: it means the server's home, not this Mac's.
export function shellWord(w: string): string {
  return /^[A-Za-z0-9_@%+:,./-][A-Za-z0-9_@%+=:,./-]*$/.test(w) ? w : `'${w.replaceAll("'", `'\\''`)}'`
}

export const shellLine = (words: string[]) => words.map(shellWord).join(" ")
