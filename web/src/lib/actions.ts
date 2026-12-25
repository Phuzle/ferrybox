// runAction (dashboard convention 8): every action the user takes (add,
// edit, delete, refresh, sign in, tunnel on/off, copy) goes through it, so
// none forgets its toast: success says what happened, failure gives the
// daemon's message. It also invalidates the cache keys the action touched
// and counts as in flight for the header's spinner.

import { toast as sonner } from "sonner"

import { sentence } from "@/lib/format"
import { queryCache, type KeyMatch, type QueryCache } from "@/lib/query"

// An Undo is the button of a success toast: what takes the change back, or
// opens the question that does (lib/undo). label says so when "Undo" is
// not enough.
export type Undo = { label?: string; undo: () => void }

type ToastOptions = { id?: string | number; description?: string; action?: { label: string; onClick: () => void }; duration?: number }

// The part of sonner's toast runAction uses (tests pass a fake).
export type Toaster = {
  success: (title: string, opts?: ToastOptions) => string | number
  error: (title: string, opts?: ToastOptions) => string | number
  loading: (title: string, opts?: ToastOptions) => string | number
  dismiss: (id?: string | number) => unknown
}

type Toast = { title: string; description?: string; undo?: Undo }

// undoOptions is the toast's part of an Undo: the button, and longer on
// screen, as it is no use once it is gone.
export const undoOptions = (u: Undo | undefined) => (u ? { action: { label: u.label ?? "Undo", onClick: u.undo }, duration: 10_000 } : {})

// A function message may answer undefined: no toast for that outcome.
type Message<T> = string | Toast | ((value: T) => string | Toast | undefined)

export type ActionOptions<T> = {
  // success is the toast when it worked; leave it out (or answer
  // undefined) for steps whose outcome shows otherwise (a confirm dialog
  // that opens).
  success?: Message<T>
  // error titles the failure toast ("Could not remove the tunnel"); the
  // daemon's message is its description.
  error: string
  // loading shows a toast while it runs, replaced by the outcome.
  loading?: string
  // invalidate: cache keys (exact or path prefixes) to ask again after,
  // whether it worked or not.
  invalidate?: KeyMatch
  // quiet: no failure toast (a dialog shows the error itself).
  quiet?: boolean
}

export type ActionResult<T> = { ok: true; value: T } | { ok: false; error: unknown }

export function errorMessage(e: unknown): string {
  return sentence(e instanceof Error ? e.message : String(e))
}

function message<T>(m: Message<T> | undefined, value: T): Toast | undefined {
  const r = typeof m === "function" ? m(value) : m
  return typeof r === "string" ? { title: r } : r
}

export function createRunAction(deps: { toast: Toaster; cache: QueryCache }) {
  return async function runAction<T>(fn: () => Promise<T>, opts: ActionOptions<T>): Promise<ActionResult<T>> {
    const id = opts.loading ? deps.toast.loading(opts.loading) : undefined
    let result: ActionResult<T>
    try {
      result = { ok: true, value: await deps.cache.track(Promise.resolve().then(fn)) }
    } catch (error) {
      result = { ok: false, error }
    }
    if (opts.invalidate) deps.cache.invalidate(opts.invalidate)
    if (result.ok) {
      const m = message(opts.success, result.value)
      if (m) deps.toast.success(m.title, { id, description: m.description, ...undoOptions(m.undo) })
      else if (id !== undefined) deps.toast.dismiss(id)
    } else if (!opts.quiet || id !== undefined) {
      deps.toast.error(opts.error, { id, description: errorMessage(result.error) })
    }
    return result
  }
}

export const runAction = createRunAction({ toast: sonner, cache: queryCache })

// copyText copies to the clipboard with a toast ("Copied the endpoint").
export function copyText(text: string, what: string) {
  return runAction(() => navigator.clipboard.writeText(text), {
    success: { title: `Copied ${what}`, description: text.length > 80 ? undefined : text },
    error: `Could not copy ${what}`,
  })
}
