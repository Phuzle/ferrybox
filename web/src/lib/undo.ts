// The ways back (docs/site/undo.md). Everything the dashboard changes has
// one of three, whichever is honest:
//
//   - an Undo in the success toast, for what can be taken back at once;
//   - a Remove or Revert button whose dialog lists what will change. A
//     toast's Undo may open that dialog: by its address, as a toast stays
//     when the page it came from is gone;
//   - the exact command to copy, for what is only done in a terminal.
//
// An Undo never writes over something that changed since: undoIf looks
// first.

import { toast } from "sonner"

import { runAction, undoOptions, type ActionResult, type Undo } from "@/lib/actions"
import { buildPath, withSearch } from "@/lib/paths"
import type { KeyMatch } from "@/lib/query"

export type { Undo } from "@/lib/actions"

// undoToast is a success toast with an Undo button, for a change that did
// not go through runAction (there, success takes the same undo).
export function undoToast(success: string | { title: string; description?: string }, u: Undo) {
  const t = typeof success === "string" ? { title: success } : success
  return toast.success(t.title, { description: t.description, ...undoOptions(u) })
}

export const changedSince = "It was changed since, so ferrybox left it as it is now."

// undoIf takes a change back when unchanged says that it is still as the
// change left it. unchanged asks the daemon, not the cache.
export function undoIf<T>(o: {
  unchanged: () => Promise<boolean>
  undo: () => Promise<T>
  success: string
  error: string
  invalidate: KeyMatch
}): Promise<ActionResult<T>> {
  return runAction(
    async () => {
      if (!(await o.unchanged())) throw new Error(changedSince)
      return o.undo()
    },
    { success: o.success, error: o.error, invalidate: o.invalidate }
  )
}

// ---- addresses that open a page with its question asked

// removeFromHostPath is key id's page, asking to take the key off host.
export const removeFromHostPath = (id: string, host: string) => withSearch(buildPath("/keys/:id", { id }), { remove: host })

// removeHostPath is a host's page, asking to remove it from ferrybox.
export const removeHostPath = (name: string) => withSearch(buildPath("/ssh/hosts/:name", { name }), { remove: "1" })

// removeIncludePath is the Hosts page, asking to remove the Include line.
export const removeIncludePath = "/ssh/hosts?include=remove"

// removeContextPath is the kubectl contexts, asking to remove one.
export const removeContextPath = (context: string) => withSearch("/aws/contexts", { remove: context })
