// A click on a desktop notification is shown in a tab that is open already.
// The daemon asks every tab (a "show" event on the notification stream), and
// one that would lose nothing by it takes the page.
import { api } from "@/lib/api"
import { navigate } from "@/lib/router"

export type Show = {
  id: string
  path: string
  // stay: the dashboard was asked for, not a page of it.
  stay?: boolean
}

type Field = Pick<HTMLElement, "isConnected"> & { value?: unknown; type?: string; className?: unknown }

// The fields that somebody typed in, or changed, since they appeared.
const touched = new Set<Field>()

export function touch(f: Field) {
  // What is typed in a terminal goes there at once, and terminals stay open
  // from page to page. A search is no work that is lost.
  if (f.type === "search" || String(f.className ?? "").includes("xterm")) return
  touched.add(f)
}

if (typeof document !== "undefined") {
  // "change" is for a list in a form: it has a real one behind it.
  for (const kind of ["input", "change"]) document.addEventListener(kind, (e) => touch(e.target as HTMLElement), { capture: true, passive: true })
}

// busy says whether going to another page could take something away: a dialog
// is open, or a field on the page has something in it that was put there.
export function busy(doc: Pick<Document, "querySelector"> = document): boolean {
  for (const f of touched) if (!f.isConnected) touched.delete(f)
  if (doc.querySelector('[data-slot="dialog-content"], [data-slot="alert-dialog-content"]')) return true
  return [...touched].some((f) => f.value === undefined || f.value !== "")
}

// answer takes the page when this tab is free. Another tab may be faster.
export async function answer(
  s: Show,
  here: Pick<Location, "origin" | "pathname" | "search" | "href"> = window.location,
  { isBusy = busy, take = api.takeShow, go = navigate }: { isBusy?: () => boolean; take?: (id: string, url: string) => Promise<void>; go?: (to: string) => void } = {}
) {
  if (!s.id || !s.path?.startsWith("/") || s.path.startsWith("//")) return
  const there = s.stay || s.path === here.pathname + here.search
  if (!there && isBusy()) return
  try {
    await take(s.id, there ? here.href : here.origin + s.path)
  } catch {
    return
  }
  if (!there) go(s.path)
}
